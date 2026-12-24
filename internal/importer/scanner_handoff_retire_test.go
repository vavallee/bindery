package importer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// A handed off download leaves the queue only when a library scan matches a
// file that arrived after the hand off to the same book and format (#4257).

// handOffFixture is a content fixture in External mode with a drop folder,
// whose download carries the format stamp a grab records.
func handOffFixture(t *testing.T, bookMediaType, stamp string) (*contentFixture, string) {
	t.Helper()
	f := newContentFixtureFor(t, "Middlemarch", "George Eliot", bookMediaType)
	drop := f.externalDrop(t)
	f.stamp(t, f.dl.ID, stamp)
	f.dl.MediaType = stamp
	return f, drop
}

func (f *contentFixture) stamp(t *testing.T, id int64, mediaType string) {
	t.Helper()
	if _, err := f.sqlDB.Exec("UPDATE downloads SET media_type=? WHERE id=?", mediaType, id); err != nil {
		t.Fatal(err)
	}
}

func (f *contentFixture) handOff(t *testing.T) {
	t.Helper()
	f.writeEpubTitled(t, "book.epub", "Middlemarch", "George Eliot")
	f.importExternal(t)
	if dl, _ := f.reload(t); dl.Status != models.StateImportExternal {
		t.Fatalf("status after hand off = %q (%s)", dl.Status, dl.ErrorMessage)
	}
	// File timestamps come from a coarser clock than time.Now.
	time.Sleep(30 * time.Millisecond)
}

// place writes a book file where the external tool would, with an old mtime as
// a copy that keeps timestamps leaves it.
func (f *contentFixture) place(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(f.library, "George Eliot", "Middlemarch", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, 64*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *contentFixture) status(t *testing.T, id int64) models.DownloadState {
	t.Helper()
	dl, err := f.downloads.GetByID(context.Background(), id)
	if err != nil || dl == nil {
		t.Fatalf("get download %d: %v", id, err)
	}
	return dl.Status
}

func (f *contentFixture) tracked(t *testing.T) int {
	t.Helper()
	files, err := f.books.ListFiles(context.Background(), f.book.ID)
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

func (f *contentFixture) importedEvents(t *testing.T) []map[string]any {
	t.Helper()
	events, err := f.history.ListByType(context.Background(), models.HistoryEventBookImported)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]map[string]any, 0, len(events))
	for _, e := range events {
		var data map[string]any
		if err := json.Unmarshal([]byte(e.Data), &data); err != nil {
			t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

func TestScanLibrary_RetiresHandOffWhenTheFileArrives(t *testing.T) {
	f, _ := handOffFixture(t, models.MediaTypeEbook, models.MediaTypeEbook)
	f.handOff(t)

	f.scanner.ScanLibrary(context.Background())
	if got := f.status(t, f.dl.ID); got != models.StateImportExternal {
		t.Fatalf("status with nothing in the library = %q, want importExternal", got)
	}

	path := f.place(t, "Middlemarch.epub")
	f.scanner.ScanLibrary(context.Background())
	if got := f.status(t, f.dl.ID); got != models.StateImported {
		t.Fatalf("status = %q, want imported", got)
	}
	events := f.importedEvents(t)
	if len(events) != 1 {
		t.Fatalf("bookImported events = %d, want 1", len(events))
	}
	want := map[string]string{"mode": "external", "format": "ebook", "path": path, "guid": "guid-content", "downloadId": strconv.FormatInt(f.dl.ID, 10)}
	for k, v := range want {
		if events[0][k] != v {
			t.Errorf("event %s = %v, want %q", k, events[0][k], v)
		}
	}

	// A second scan finds nothing new.
	f.scanner.ScanLibrary(context.Background())
	if n := len(f.importedEvents(t)); n != 1 {
		t.Errorf("bookImported events after a rescan = %d, want 1", n)
	}
}

// A row with no format, as a manual import creates it, is stamped with the
// format the drop handed off, so the scan can retire it (#4649).
func TestScanLibrary_RetiresHandOffOfUnstampedDownload(t *testing.T) {
	f, _ := handOffFixture(t, models.MediaTypeEbook, "")
	f.handOff(t)
	if dl, _ := f.reload(t); dl.MediaType != models.MediaTypeEbook {
		t.Fatalf("media type after hand off = %q, want ebook", dl.MediaType)
	}

	f.place(t, "Middlemarch.epub")
	f.scanner.ScanLibrary(context.Background())
	if got := f.status(t, f.dl.ID); got != models.StateImported {
		t.Fatalf("status = %q, want imported", got)
	}
}

// Plain External mode: the tool has the files from the moment the download
// completes, so the completion is the line a file must be newer than.
func TestScanLibrary_RetiresInPlaceHandOff(t *testing.T) {
	f, _ := handOffFixture(t, models.MediaTypeEbook, models.MediaTypeEbook)
	f.setMode(t, "import.drop_folder", "")
	completed := time.Now().UTC()
	if _, err := f.sqlDB.Exec("UPDATE downloads SET completed_at=? WHERE id=?", completed, f.dl.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	f.place(t, "Middlemarch.epub")
	// The tool beat Bindery's own tick to it.
	f.handOff(t)

	dl, _ := f.reload(t)
	if dl.HandedOffAt == nil || !dl.HandedOffAt.Equal(completed) {
		t.Fatalf("handedOffAt = %v, want the completion time %v", dl.HandedOffAt, completed)
	}
	f.scanner.ScanLibrary(context.Background())
	if got := f.status(t, f.dl.ID); got != models.StateImported {
		t.Fatalf("status = %q, want imported", got)
	}
}

func TestScanLibrary_KeepsHandOff(t *testing.T) {
	cases := []struct {
		name  string
		media string
		stamp string
		// before runs ahead of the hand off, after behind it.
		before func(t *testing.T, f *contentFixture)
		after  func(t *testing.T, f *contentFixture, drop string)
	}{
		{
			name: "the matched file was there before the hand off", media: models.MediaTypeEbook, stamp: models.MediaTypeEbook,
			before: func(t *testing.T, f *contentFixture) {
				f.place(t, "Middlemarch.epub")
				time.Sleep(30 * time.Millisecond)
			},
		},
		{
			name: "only the other format arrived", media: models.MediaTypeBoth, stamp: models.MediaTypeAudiobook,
			after: func(t *testing.T, f *contentFixture, _ string) { f.place(t, "Middlemarch.epub") },
		},
		{
			name: "the download has no format stamp", media: models.MediaTypeEbook, stamp: models.MediaTypeEbook,
			after: func(t *testing.T, f *contentFixture, _ string) {
				f.stamp(t, f.dl.ID, "")
				f.place(t, "Middlemarch.epub")
			},
		},
		{
			name: "the hand off predates the stamp column", media: models.MediaTypeEbook, stamp: models.MediaTypeEbook,
			after: func(t *testing.T, f *contentFixture, _ string) {
				if _, err := f.sqlDB.Exec("UPDATE downloads SET handed_off_at=NULL"); err != nil {
					t.Fatal(err)
				}
				f.place(t, "Middlemarch.epub")
			},
		},
		{
			name: "the matched file is still in a drop folder", media: models.MediaTypeEbook, stamp: models.MediaTypeEbook,
			after: func(t *testing.T, f *contentFixture, _ string) {
				path := f.place(t, "Middlemarch.epub")
				f.setMode(t, "import.drop_folder", filepath.Dir(path))
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, drop := handOffFixture(t, c.media, c.stamp)
			if c.before != nil {
				c.before(t, f)
			}
			f.handOff(t)
			if c.after != nil {
				c.after(t, f, drop)
			}
			f.scanner.ScanLibrary(context.Background())
			if f.tracked(t) != 1 {
				t.Fatalf("tracked files = %d, want the scan to have matched 1", f.tracked(t))
			}
			if got := f.status(t, f.dl.ID); got != models.StateImportExternal {
				t.Errorf("status = %q, want importExternal", got)
			}
			if n := len(f.importedEvents(t)); n != 0 {
				t.Errorf("bookImported events = %d, want 0", n)
			}
		})
	}
}

// Two releases waiting on one slot are both retired, with one History row that
// names no release. A held download and a download for another book stay.
func TestScanLibrary_RetiresEveryHandOffOfTheSlotOnly(t *testing.T) {
	f, _ := handOffFixture(t, models.MediaTypeEbook, models.MediaTypeEbook)
	f.handOff(t)
	ctx := context.Background()

	other := &models.Book{
		ForeignID: "OL-HO-OTHER", AuthorID: f.author.ID, Title: "Silas Marner", SortTitle: "silas marner",
		Status: models.BookStatusWanted, Monitored: true, MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	if err := f.books.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	row := func(guid string, bookID int64, state models.DownloadState) int64 {
		dl := &models.Download{GUID: guid, BookID: &bookID, Title: guid, Status: state, Protocol: "torrent", MediaType: models.MediaTypeEbook}
		if err := f.downloads.Create(ctx, dl); err != nil {
			t.Fatal(err)
		}
		if err := f.downloads.SetHandedOffAt(ctx, dl.ID, time.Now().Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
		return dl.ID
	}
	second := row("second", f.book.ID, models.StateImportExternal)
	held := row("held", f.book.ID, models.StateImportHeld)
	elsewhere := row("elsewhere", other.ID, models.StateImportExternal)

	f.place(t, "Middlemarch.epub")
	f.scanner.ScanLibrary(ctx)

	for id, want := range map[int64]models.DownloadState{
		f.dl.ID: models.StateImported, second: models.StateImported,
		held: models.StateImportHeld, elsewhere: models.StateImportExternal,
	} {
		if got := f.status(t, id); got != want {
			t.Errorf("download %d = %q, want %q", id, got, want)
		}
	}
	events := f.importedEvents(t)
	if len(events) != 1 {
		t.Fatalf("bookImported events = %d, want 1", len(events))
	}
	if guid, ok := events[0]["guid"]; ok {
		t.Errorf("event names release %v although two were waiting", guid)
	}
}

func TestScanLibrary_RetiresAudiobookHandOff(t *testing.T) {
	f, _ := handOffFixture(t, models.MediaTypeBoth, models.MediaTypeAudiobook)
	if err := f.downloads.SetHandedOffAt(context.Background(), f.dl.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sqlDB.Exec("UPDATE downloads SET status=? WHERE id=?", models.StateImportExternal, f.dl.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	track := f.place(t, "01 - Middlemarch.mp3")
	f.scanner.ScanLibrary(context.Background())

	if got := f.status(t, f.dl.ID); got != models.StateImported {
		t.Fatalf("status = %q, want imported", got)
	}
	events := f.importedEvents(t)
	if len(events) != 1 || events[0]["path"] != filepath.Dir(track) {
		t.Errorf("events = %v, want one naming the audiobook folder %s", events, filepath.Dir(track))
	}
}

// The caller's copy of a row can be older than the row: here it has no format
// while the stored row already has one. The hand off must not overwrite the
// stored format, nor claim a stamp it did not make on the caller's copy.
func TestHandOff_StaleCopyDoesNotOverwriteStoredFormat(t *testing.T) {
	f, _ := handOffFixture(t, models.MediaTypeBoth, models.MediaTypeAudiobook)
	f.dl.MediaType = ""
	f.handOff(t)

	if dl, _ := f.reload(t); dl.MediaType != models.MediaTypeAudiobook {
		t.Errorf("stored media type = %q, want the audiobook stamp kept", dl.MediaType)
	}
	if f.dl.MediaType != "" {
		t.Errorf("caller's copy media type = %q, want it left empty", f.dl.MediaType)
	}
}

// The format stamp is best effort: when it cannot be written the drop still
// completes, and the row is left as it was rather than claimed stamped.
func TestHandOff_FormatStampFailureStillCompletesTheDrop(t *testing.T) {
	f, drop := handOffFixture(t, models.MediaTypeEbook, "")
	if _, err := f.sqlDB.Exec(`CREATE TRIGGER refuse_media_type BEFORE UPDATE OF media_type ON downloads
		BEGIN SELECT RAISE(ABORT, 'media type write refused'); END`); err != nil {
		t.Fatal(err)
	}
	f.handOff(t)

	if entries, err := os.ReadDir(drop); err != nil || len(entries) == 0 {
		t.Fatalf("drop folder = %v, %v; want the dropped book", entries, err)
	}
	if dl, _ := f.reload(t); dl.MediaType != "" {
		t.Errorf("stored media type = %q, want none after the failed stamp", dl.MediaType)
	}
	if f.dl.MediaType != "" {
		t.Errorf("caller's copy media type = %q, want none after the failed stamp", f.dl.MediaType)
	}
}
