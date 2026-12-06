package importer

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/downloader/nzbget"
	"github.com/vavallee/bindery/internal/downloader/sabnzbd"
	"github.com/vavallee/bindery/internal/models"
)

const abortedMsg = "Post-processing was aborted"

// usenetLoop replays the #4272 loop: poll a failed job, let hours pass, send
// the same row again.
type usenetLoop struct {
	contentFailureFixture
	t      *testing.T
	ctx    context.Context
	client *models.DownloadClient
	poll   func()
	others int
}

// newSABLoop has one download per id, all parked as failed until attempt.
func newSABLoop(t *testing.T, message string, ids ...string) *usenetLoop {
	t.Helper()
	ctx := context.Background()
	slots := make([]sabnzbd.HistorySlot, len(ids))
	for i, id := range ids {
		slots[i] = sabnzbd.HistorySlot{NzoID: id, Name: "Broken Book", Status: "Failed", FailMessage: message}
	}
	srv := httptest.NewServer(sabHistoryHandler(t, slots, nil))
	t.Cleanup(srv.Close)
	f := newContentFailureFixture(t)
	client := sabClient(t, ctx, f.clients, srv.URL)
	l := &usenetLoop{contentFailureFixture: f, t: t, ctx: ctx, client: client,
		poll: func() { f.scanner.checkSABnzbdDownloads(ctx, client) }}
	for _, id := range ids {
		l.addWanted(id, f.addBook(t, ctx, id), models.MediaTypeEbook)
	}
	return l
}

func (l *usenetLoop) exec(query string, args ...any) {
	l.t.Helper()
	if _, err := l.database.Exec(query, args...); err != nil {
		l.t.Fatal(err)
	}
}

// addWanted adds a download of a book, parked as failed until attempt.
func (l *usenetLoop) addWanted(id string, bookID int64, mediaType string) {
	l.t.Helper()
	l.addDownload(l.t, l.ctx, l.client, "guid-"+id, id, &bookID)
	l.exec("UPDATE downloads SET media_type = ? WHERE guid = ?", mediaType, "guid-"+id)
	l.setStatus(id, models.StateFailed)
}

func (l *usenetLoop) setStatus(id string, status models.DownloadState) {
	l.t.Helper()
	l.exec("UPDATE downloads SET status = ? WHERE guid = ?", status, "guid-"+id)
}

// pass moves every history event and completion d into the past.
func (l *usenetLoop) pass(d time.Duration) {
	l.t.Helper()
	for _, c := range []struct{ table, column string }{{"history", "created_at"}, {"downloads", "completed_at"}, {"downloads", "imported_at"}} {
		rows, err := l.database.Query("SELECT id, " + c.column + " FROM " + c.table + " WHERE " + c.column + " IS NOT NULL")
		if err != nil {
			l.t.Fatal(err)
		}
		at := map[int64]time.Time{}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var when time.Time
			if err := rows.Scan(&id, &when); err != nil {
				l.t.Fatal(err)
			}
			at[id] = when
		}
		if err := rows.Err(); err != nil {
			l.t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			l.t.Fatal(err)
		}
		for id, when := range at {
			l.exec("UPDATE "+c.table+" SET "+c.column+" = ? WHERE id = ?", when.Add(-d).UTC(), id)
		}
	}
}

// completeOther records another ebook the client finished just now.
func (l *usenetLoop) completeOther() {
	l.t.Helper()
	l.complete(models.MediaTypeEbook)
}

func (l *usenetLoop) complete(mediaType string) {
	l.t.Helper()
	l.others++
	id := fmt.Sprintf("ok-%d", l.others)
	l.addDownload(l.t, l.ctx, l.client, "guid-"+id, id, nil)
	l.exec("UPDATE downloads SET status = ?, media_type = ?, completed_at = ? WHERE guid = ?",
		models.StateImported, mediaType, time.Now().UTC(), "guid-"+id)
}

// attempt fails one job again, as if it had just been re-grabbed.
func (l *usenetLoop) attempt(id string) {
	l.t.Helper()
	l.setStatus(id, models.StateDownloading)
	l.poll()
}

func (l *usenetLoop) assertBlocked(want int) {
	l.t.Helper()
	if got := l.entries(l.t, l.ctx); len(got) != want {
		l.t.Fatalf("blocklist has %d entries, want %d: %+v", len(got), want, got)
	}
}

// The #4272 report: one release fails the same way every time while the client
// completes other jobs.
func TestUsenetRepeatFailure_LoopStops(t *testing.T) {
	l := newSABLoop(t, abortedMsg, "a")
	for range 3 {
		l.assertBlocked(0)
		l.completeOther()
		l.attempt("a")
		l.pass(13 * time.Hour)
	}
	l.assertBlocklisted(t, l.ctx, "guid-a", true,
		"downloadFailed: the download client could not process the release, failed 3 times in a row")
}

func TestUsenetRepeatFailure_NotBlocklisted(t *testing.T) {
	cases := []struct {
		name      string
		message   string
		gap       time.Duration
		completes bool
	}{
		{"client completes nothing", abortedMsg, 13 * time.Hour, false},
		{"all attempts inside a day", abortedMsg, 2 * time.Hour, true},
		{"German disk full", "Entpacken fehlgeschlagen, Schreibfehler oder Festplatte voll?", 13 * time.Hour, true},
		{"German failed move", "Verschieben der Dateien fehlgeschlagen", 13 * time.Hour, true},
		{"repair out of space", "Repairing failed, [Errno 28] No space left on device", 13 * time.Hour, true},
		{"unpack permission", "Unpacking failed, [Errno 13] Permission denied: '/x'", 13 * time.Hour, true},
		{"script permission", "Exit(1): permission denied", 13 * time.Hour, true},
		{"full disk", "Unpacking failed, write error or disk is full?", 13 * time.Hour, true},
		{"failed move", "Failed to move files", 13 * time.Hour, true},
		{"NZB fetch", "URL Fetching failed; 429", 13 * time.Hour, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := newSABLoop(t, tc.message, "a")
			for range 5 {
				if tc.completes {
					l.completeOther()
				}
				l.attempt("a")
				l.pass(tc.gap)
			}
			l.assertBlocked(0)
		})
	}
}

// A fault of the client fails whatever is sent, one release after another over
// days. Nothing is blocklisted, whether it stops every job or only some.
func TestUsenetRepeatFailure_ClientWideFault(t *testing.T) {
	for _, completes := range []bool{false, true} {
		t.Run(fmt.Sprintf("other jobs complete %v", completes), func(t *testing.T) {
			ids := []string{"a", "b", "c"}
			l := newSABLoop(t, abortedMsg, ids...)
			// A healthy completion just before the fault began.
			l.completeOther()
			for range 5 {
				for _, id := range ids {
					if completes {
						l.completeOther()
					}
					l.attempt(id)
					l.pass(5 * time.Hour)
				}
			}
			l.assertBlocked(0)
		})
	}
}

// The other two shapes the allowlist takes, besides the reporter's message.
func TestUsenetRepeatFailure_CountedMessages(t *testing.T) {
	for _, msg := range []string{"Unpacking failed, see logfile", "Repairing failed, list index out of range"} {
		t.Run(msg, func(t *testing.T) {
			l := newSABLoop(t, msg, "a")
			for range 3 {
				l.completeOther()
				l.attempt("a")
				l.pass(13 * time.Hour)
			}
			l.assertBlocked(1)
		})
	}
}

// oneBookReleases is five releases of one wanted audiobook, each failing every
// 12 hours until it is blocklisted, one after another, while the client keeps
// completing jobs of the given media type.
func oneBookReleases(t *testing.T, completes string) *usenetLoop {
	t.Helper()
	ids := []string{"r1", "r2", "r3", "r4", "r5"}
	slots := make([]sabnzbd.HistorySlot, len(ids))
	for i, id := range ids {
		slots[i] = sabnzbd.HistorySlot{NzoID: id, Name: "Broken Book", Status: "Failed", FailMessage: abortedMsg}
	}
	srv := httptest.NewServer(sabHistoryHandler(t, slots, nil))
	t.Cleanup(srv.Close)
	l := newSABLoop(t, abortedMsg)
	l.client.Host, l.client.Port = scannerTestHostPort(t, srv.URL)
	bookID := l.addBook(t, l.ctx, "one")
	for _, id := range ids {
		l.addWanted(id, bookID, models.MediaTypeAudiobook)
	}
	for _, id := range ids {
		// The next release is tried once this one is blocklisted, or given up.
		for range 5 {
			l.complete(completes)
			before := len(l.entries(t, l.ctx))
			l.attempt(id)
			l.pass(12 * time.Hour)
			if len(l.entries(t, l.ctx)) > before {
				break
			}
		}
		// Let the "another release failed" day go by.
		l.pass(25 * time.Hour)
	}
	return l
}

// A fault that only hits audiobooks, while ebooks keep completing.
func TestUsenetRepeatFailure_OtherMediaTypeProvesNothing(t *testing.T) {
	oneBookReleases(t, models.MediaTypeEbook).assertBlocked(0)
}

// A fault narrower than the media type gets one release, not all of them.
func TestUsenetRepeatFailure_OneBlockPerBookAndFormat(t *testing.T) {
	oneBookReleases(t, models.MediaTypeAudiobook).assertBlocked(1)
}

// Removing the entry does not let the next failure add it back, and an import
// of the book's format earns it one more.
func TestUsenetRepeatFailure_RemovedEntryAndImport(t *testing.T) {
	l := newSABLoop(t, abortedMsg, "a")
	round := func(n int) {
		for range n {
			l.completeOther()
			l.attempt("a")
			l.pass(13 * time.Hour)
		}
	}
	round(3)
	l.assertBlocked(1)
	if err := l.blocklist.DeleteByID(l.ctx, l.entries(t, l.ctx)[0].ID); err != nil {
		t.Fatal(err)
	}
	round(4)
	l.assertBlocked(0)
	l.exec("UPDATE downloads SET imported_at = ?, book_id = (SELECT book_id FROM downloads WHERE guid = 'guid-a') WHERE guid = 'guid-ok-1'", time.Now().UTC())
	round(1)
	l.assertBlocked(1)
}

// NZBGet had the same loop for the statuses that are not content failures.
func TestUsenetRepeatFailure_NZBGet(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   int
	}{
		{"FAILURE/INTERNAL_ERROR", 1},
		{"FAILURE/MOVE", 0},
		{"SCRIPT/FAILURE", 0},
		{"FAILURE/FETCH", 0},
	} {
		t.Run(tc.status, func(t *testing.T) {
			ctx := context.Background()
			srv := httptest.NewServer(nzbgetHandler(t, []nzbget.HistoryItem{{NZBID: 77, Status: tc.status}}, nil))
			defer srv.Close()
			f := newContentFailureFixture(t)
			client := nzbgetClient(t, ctx, f.clients, srv.URL)
			l := &usenetLoop{contentFailureFixture: f, t: t, ctx: ctx, client: client,
				poll: func() { f.scanner.checkNZBGetDownloads(ctx, client) }}
			l.addWanted("77", f.addBook(t, ctx, "ng"), models.MediaTypeEbook)
			for range 3 {
				l.completeOther()
				l.attempt("77")
				l.pass(13 * time.Hour)
			}
			l.assertBlocked(tc.want)
		})
	}
}
