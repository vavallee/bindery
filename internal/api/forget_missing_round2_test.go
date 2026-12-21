package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// R2-1: a first level folder that vanishes after the gates is not forgotten
// without confirmation.
func TestForgetMissingStopsWhenASubfolderVanishesMidRun(t *testing.T) {
	f := newForgetFixture(t)
	var ids []int64
	for i := range 3 {
		b, _ := f.audioBook("fm-vanish-" + itoa(i))
		ids = append(ids, b.ID)
	}
	f.liveInAudio("alive") // the folder is healthy at the gates
	forgetMissingClassified = func() {
		if err := os.RemoveAll(filepath.Join(f.root, "audio")); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { forgetMissingClassified = nil })
	if rec := f.apply("audiobook", 0); rec.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409: %s", rec.Code, rec.Body.String())
	}
	for _, id := range ids {
		if f.fileCount(id) != 1 || f.status(id) != models.BookStatusImported {
			t.Fatalf("book %d changed", id)
		}
	}
}

// R2-3: a folder that exists but holds none of its tracked files must be
// confirmed, whatever junk it contains.
func TestForgetMissingConfirmsAFolderWithNoLiveTrackedFile(t *testing.T) {
	for name, setup := range map[string]func(dir string) error{
		"ds_store":  func(d string) error { return os.WriteFile(filepath.Join(d, ".DS_Store"), []byte("x"), 0o644) },
		"thumbs_db": func(d string) error { return os.WriteFile(filepath.Join(d, "Thumbs.db"), []byte("x"), 0o644) },
		"empty_tree": func(d string) error {
			return os.MkdirAll(filepath.Join(d, "Author", "Title"), 0o755)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newForgetFixture(t)
			b, _ := f.audioBook("fm-placeholder-" + name)
			dir := filepath.Join(f.root, "audio")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := setup(dir); err != nil {
				t.Fatal(err)
			}
			dry := decodeForget(t, f.call(`{"format":"audiobook"}`))
			if dry.Files != 1 || dry.PendingCount != 1 || dry.PendingConfirmations[0] != dir || len(dry.BlockedRoots) != 0 {
				t.Fatalf("dry run = %+v, want 1 file with %s pending", dry, dir)
			}
			body := `{"format":"audiobook","dryRun":false,"expectedFiles":1,"expectedHash":"` + dry.SetHash + `","confirmToken":"","confirmCount":0}`
			if rec := f.call(body); rec.Code != http.StatusConflict || f.fileCount(b.ID) != 1 {
				t.Fatalf("unconfirmed apply: status %d files %d", rec.Code, f.fileCount(b.ID))
			}
			if rec := f.apply("audiobook", 0); rec.Code != http.StatusOK || f.fileCount(b.ID) != 0 {
				t.Fatalf("confirmed apply: status %d files %d", rec.Code, f.fileCount(b.ID))
			}
		})
	}
}

// R2-2: the confirmation is a token and a count, so it scales past the body
// limit. At 1200 and 5000 pending folders the list itself would not fit in 64 KB.
func TestForgetMissingConfirmationScales(t *testing.T) {
	for _, n := range []int{1200, 5000} {
		t.Run(itoa(n), func(t *testing.T) {
			f := newForgetFixture(t)
			for i := range n {
				if err := f.books.Create(t.Context(), &models.Book{ForeignID: "fm-scale-" + itoa(i), AuthorID: f.author.ID, Title: "t", SortTitle: "t",
					Status: models.BookStatusWanted, Monitored: true, MediaType: models.MediaTypeAudiobook}); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := f.dbh.QueryContext(t.Context(), `SELECT id FROM books ORDER BY id`)
			if err != nil {
				t.Fatal(err)
			}
			var ids []int64
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, id)
			}
			rows.Close()
			for i, id := range ids {
				p := filepath.Join(f.root, "Author-with-a-long-name-"+itoa(i), "Some Book Title", "book.m4b")
				if err := f.books.AddBookFile(t.Context(), id, "audiobook", p); err != nil {
					t.Fatal(err)
				}
			}
			dry := decodeForget(t, f.call(`{"format":"audiobook"}`))
			if dry.Files != n || dry.PendingCount != n {
				t.Fatalf("dry run files %d pending %d, want %d", dry.Files, dry.PendingCount, n)
			}
			if listLen := len(strings.Join(dry.PendingConfirmations, ",")); listLen < 1<<16 {
				t.Fatalf("the pending list is only %d bytes, so this does not exercise the old limit", listLen)
			}
			if rec := f.apply("audiobook", 0); rec.Code != http.StatusOK {
				t.Fatalf("apply status %d: %.200s", rec.Code, rec.Body.String())
			}
			if got := decodeForget(t, f.call(`{"format":"audiobook"}`)); got.Files != 0 {
				t.Fatalf("%d rows left", got.Files)
			}
		})
	}
}

// N10: history for rows already removed is still written when a later row of
// the same book fails to remove.
func TestForgetMissingFlushesHistoryWhenALaterRowOfTheSameBookFails(t *testing.T) {
	f := newForgetFixture(t)
	b := f.book("fm-two-rows", models.MediaTypeBoth, 0, map[string]string{
		"ebook": filepath.Join(f.root, "a.epub"), "audiobook": filepath.Join(f.root, "a.m4b")})
	calls := 0
	real := f.h.remove
	f.h.remove = func(ctx2 context.Context, path string) (*models.Book, error) {
		calls++
		if calls == 2 {
			return nil, errors.New("injected")
		}
		return real(ctx2, path)
	}
	if rec := f.apply("both", 0); rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	ev, err := f.history.ListByBook(t.Context(), b.ID)
	if err != nil || len(ev) != 1 || !strings.Contains(ev[0].Data, "a.") {
		t.Fatalf("history = %v %v, want one event for the removed row", ev, err)
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatalf("rows left = %d, want 1", f.fileCount(b.ID))
	}
}

// R2-5: the row is deleted but the status refresh fails. The row counts as
// forgotten, its history is written, and the refresh is tried again.
func TestForgetMissingRetriesAFailedStatusRefresh(t *testing.T) {
	setup := func(t *testing.T) (*forgetFixture, *models.Book) {
		f := newForgetFixture(t)
		b := f.book("fm-refresh", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "x.epub")})
		if _, err := f.dbh.ExecContext(t.Context(), `CREATE TRIGGER fm_block BEFORE UPDATE ON books BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
			t.Fatal(err)
		}
		return f, b
	}
	t.Run("retry succeeds", func(t *testing.T) {
		f, b := setup(t)
		realRefresh := f.h.refresh
		f.h.refresh = func(ctx2 context.Context, id int64) error {
			if _, err := f.dbh.ExecContext(ctx2, `DROP TRIGGER fm_block`); err != nil {
				t.Fatal(err)
			}
			return realRefresh(ctx2, id)
		}
		rec := f.apply("ebook", 0)
		if rec.Code != http.StatusOK || f.fileCount(b.ID) != 0 || f.status(b.ID) != models.BookStatusWanted {
			t.Fatalf("status %d files %d book %s: %s", rec.Code, f.fileCount(b.ID), f.status(b.ID), rec.Body.String())
		}
		if ev, _ := f.history.ListByBook(t.Context(), b.ID); len(ev) != 1 {
			t.Fatalf("history events = %d, want 1", len(ev))
		}
	})
	t.Run("retry fails too", func(t *testing.T) {
		f, b := setup(t)
		rec := f.apply("ebook", 0)
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"forgottenFiles":1`) {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		if ev, _ := f.history.ListByBook(t.Context(), b.ID); len(ev) != 1 {
			t.Fatalf("history events = %d, want 1 for the removed row", len(ev))
		}
	})
}
