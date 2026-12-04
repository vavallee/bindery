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
		f.addDownload(t, ctx, client, "guid-"+id, id, nil)
		l.setStatus(id, models.StateFailed)
	}
	return l
}

func (l *usenetLoop) exec(query string, args ...any) {
	l.t.Helper()
	if _, err := l.database.Exec(query, args...); err != nil {
		l.t.Fatal(err)
	}
}

func (l *usenetLoop) setStatus(id string, status models.DownloadState) {
	l.t.Helper()
	l.exec("UPDATE downloads SET status = ? WHERE guid = ?", status, "guid-"+id)
}

// pass moves every history event and completion d into the past.
func (l *usenetLoop) pass(d time.Duration) {
	l.t.Helper()
	for _, c := range []struct{ table, column string }{{"history", "created_at"}, {"downloads", "completed_at"}} {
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

// completeOther records another release the client finished just now.
func (l *usenetLoop) completeOther() {
	l.t.Helper()
	l.others++
	id := fmt.Sprintf("ok-%d", l.others)
	l.addDownload(l.t, l.ctx, l.client, "guid-"+id, id, nil)
	l.exec("UPDATE downloads SET status = ?, completed_at = ? WHERE guid = ?",
		models.StateImported, time.Now().UTC(), "guid-"+id)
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

// NZBGet had the same loop for the statuses that are not content failures.
func TestUsenetRepeatFailure_NZBGet(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   int
	}{
		{"FAILURE/INTERNAL_ERROR", 1},
		{"FAILURE/MOVE", 0},
		{"FAILURE/FETCH", 0},
	} {
		t.Run(tc.status, func(t *testing.T) {
			ctx := context.Background()
			srv := httptest.NewServer(nzbgetHandler(t, []nzbget.HistoryItem{{NZBID: 77, Status: tc.status}}, nil))
			defer srv.Close()
			f := newContentFailureFixture(t)
			client := nzbgetClient(t, ctx, f.clients, srv.URL)
			f.addDownload(t, ctx, client, "guid-77", "77", nil)
			l := &usenetLoop{contentFailureFixture: f, t: t, ctx: ctx, client: client,
				poll: func() { f.scanner.checkNZBGetDownloads(ctx, client) }}
			for range 3 {
				l.completeOther()
				l.attempt("77")
				l.pass(13 * time.Hour)
			}
			l.assertBlocked(tc.want)
		})
	}
}
