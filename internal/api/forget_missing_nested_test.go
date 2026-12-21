package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// audioBook tracks an audiobook folder row at root/audio/A/B.m4b.
func (f *forgetFixture) audioBook(id string) (*models.Book, string) {
	p := filepath.Join(f.root, "audio", "A", id+".m4b")
	return f.book(id, models.MediaTypeAudiobook, 0, map[string]string{"audiobook": p}), p
}

// liveInAudio tracks a file that exists under root/audio/A, so the first level
// folder has a live tracked row.
func (f *forgetFixture) liveInAudio(id string) string {
	f.t.Helper()
	p := filepath.Join(f.root, "audio", "A", id+".m4b")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	f.book(id, models.MediaTypeAudiobook, 0, map[string]string{"audiobook": p}, p)
	return p
}

func (f *forgetFixture) mustBlock(format string, b *models.Book, wantBlocked string) {
	f.t.Helper()
	dry := decodeForget(f.t, f.call(`{"format":"`+format+`"}`))
	if dry.Files != 0 || len(dry.BlockedRoots) != 1 || dry.BlockedRoots[0] != wantBlocked {
		f.t.Fatalf("dry run = %+v, want 0 files and %s blocked", dry, wantBlocked)
	}
	if rec := f.apply(format, 0); rec.Code != http.StatusConflict {
		f.t.Fatalf("apply status %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if f.fileCount(b.ID) != 1 || f.status(b.ID) != models.BookStatusImported {
		f.t.Fatalf("book changed: files=%d status=%s", f.fileCount(b.ID), f.status(b.ID))
	}
}

func TestForgetMissingBlocksAnEmptyNestedMountpoint(t *testing.T) {
	f := newForgetFixture(t)
	b, _ := f.audioBook("fm-nest-empty")
	if err := os.Mkdir(filepath.Join(f.root, "audio"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.mustBlock("audiobook", b, filepath.Join(f.root, "audio"))
}

func TestForgetMissingBlocksADanglingSymlinkSubfolder(t *testing.T) {
	f := newForgetFixture(t)
	b, _ := f.audioBook("fm-nest-link")
	if err := os.Symlink(filepath.Join(t.TempDir(), "no-volume"), filepath.Join(f.root, "audio")); err != nil {
		t.Fatal(err)
	}
	f.mustBlock("audiobook", b, filepath.Join(f.root, "audio"))
}

// An absent subfolder is indistinguishable from a deleted author folder, so
// the person must confirm it by name.
func TestForgetMissingNeedsConfirmationForAnAbsentSubfolder(t *testing.T) {
	f := newForgetFixture(t)
	b, _ := f.audioBook("fm-nest-absent")
	sub := filepath.Join(f.root, "audio")

	dry := decodeForget(t, f.call(`{"format":"audiobook"}`))
	if dry.Files != 1 || len(dry.PendingConfirmations) != 1 || dry.PendingConfirmations[0] != sub {
		t.Fatalf("dry run = %+v, want 1 file and %s pending", dry, sub)
	}
	// Without the confirmation, and with a wrong token or count, it is refused.
	for _, confirm := range []string{`"confirmToken":"","confirmCount":0`, `"confirmToken":"nope","confirmCount":1`, `"confirmToken":"` + dry.PendingToken + `","confirmCount":2`} {
		body := `{"format":"audiobook","dryRun":false,"expectedFiles":1,"expectedHash":"` + dry.SetHash + `",` + confirm + `}`
		if rec := f.call(body); rec.Code != http.StatusConflict {
			t.Fatalf("confirm %s: status %d, want 409", confirm, rec.Code)
		}
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatal("an unconfirmed apply removed a row")
	}
	if rec := f.apply("audiobook", 0); rec.Code != http.StatusOK || f.fileCount(b.ID) != 0 {
		t.Fatalf("confirmed apply: status %d files %d", rec.Code, f.fileCount(b.ID))
	}
}

func TestForgetMissingForgetsAMissingFileInAHealthySubfolder(t *testing.T) {
	f := newForgetFixture(t)
	b, _ := f.audioBook("fm-nest-ok")
	f.liveInAudio("alive")
	dry := decodeForget(t, f.call(`{"format":"audiobook"}`))
	if dry.Files != 1 || len(dry.BlockedRoots) != 0 || len(dry.PendingConfirmations) != 0 {
		t.Fatalf("dry run = %+v, want a plain 1 file", dry)
	}
	if rec := f.apply("audiobook", 0); rec.Code != http.StatusOK || f.fileCount(b.ID) != 0 {
		t.Fatalf("status %d files %d", rec.Code, f.fileCount(b.ID))
	}
}

func TestForgetMissingForgetsARootLevelFile(t *testing.T) {
	f := newForgetFixture(t)
	b := f.book("fm-rootlevel", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "x.epub")})
	dry := decodeForget(t, f.call(`{"format":"ebook"}`))
	if dry.Files != 1 || len(dry.PendingConfirmations) != 0 || len(dry.BlockedRoots) != 0 {
		t.Fatalf("dry run = %+v", dry)
	}
	if rec := f.apply("ebook", 0); rec.Code != http.StatusOK || f.fileCount(b.ID) != 0 {
		t.Fatalf("status %d", rec.Code)
	}
}

// The subfolder is judged again for each row: a mount that drops during the
// run stops it and keeps the remaining rows.
func TestForgetMissingStopsWhenTheRootDropsMidRun(t *testing.T) {
	f := newForgetFixture(t)
	a := f.book("fm-drop-a", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "a.epub")})
	forgetMissingClassified = func() {
		if err := os.Remove(filepath.Join(f.root, "keep.epub")); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { forgetMissingClassified = nil })
	rec := f.apply("ebook", 0)
	if rec.Code != http.StatusConflict || f.fileCount(a.ID) != 1 || f.status(a.ID) != models.BookStatusImported {
		t.Fatalf("status %d files %d", rec.Code, f.fileCount(a.ID))
	}
}

// F2: a failure on the Nth row leaves history for every row already dropped,
// and a rerun finishes the rest without duplicating or losing events.
func TestForgetMissingWritesHistoryAsItGoesAndRerunsCleanly(t *testing.T) {
	f := newForgetFixture(t)
	var ids []int64
	for i := range 3 {
		b := f.book("fm-fail-"+itoa(i), models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "f"+itoa(i)+".epub")})
		ids = append(ids, b.ID)
	}
	calls := 0
	real := f.h.remove
	f.h.remove = func(ctx2 context.Context, path string) (*models.Book, error) {
		calls++
		if calls == 2 {
			return nil, errors.New("injected")
		}
		return real(ctx2, path)
	}
	rec := f.apply("ebook", 0)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	var partial map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &partial); err != nil || partial["forgottenFiles"] != float64(1) {
		t.Fatalf("partial body %s", rec.Body.String())
	}
	events := func(id int64) int {
		e, err := f.history.ListByBook(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return len(e)
	}
	if f.fileCount(ids[0]) != 0 || events(ids[0]) != 1 || f.fileCount(ids[1]) != 1 || events(ids[1]) != 0 {
		t.Fatalf("after failure: rows %d/%d events %d/%d", f.fileCount(ids[0]), f.fileCount(ids[1]), events(ids[0]), events(ids[1]))
	}
	f.h.remove = real
	if rec := f.apply("ebook", 0); rec.Code != http.StatusOK {
		t.Fatalf("rerun status %d", rec.Code)
	}
	for _, id := range ids {
		if f.fileCount(id) != 0 || events(id) != 1 {
			t.Fatalf("book %d: rows %d events %d, want 0 and 1", id, f.fileCount(id), events(id))
		}
	}
}

// F3: the dry run's booksToWanted equals what the apply really changes, over
// dual format, skipped, excluded and one format kept books.
func TestForgetMissingDryRunCountEqualsTheRealResult(t *testing.T) {
	f := newForgetFixture(t)
	dead := func(n string) string { return filepath.Join(f.root, n) }
	live := dead("live-audio.m4b")
	single := f.book("fm-mix-single", models.MediaTypeEbook, 0, map[string]string{"ebook": dead("s.epub")})
	dualKeeps := f.book("fm-mix-dual", models.MediaTypeBoth, 0, map[string]string{"ebook": dead("d.epub"), "audiobook": live}, live)
	dualBothGone := f.book("fm-mix-dual2", models.MediaTypeBoth, 0, map[string]string{"ebook": dead("d2.epub"), "audiobook": dead("d2.m4b")})
	skipped := f.book("fm-mix-skipped", models.MediaTypeEbook, 0, map[string]string{"ebook": dead("sk.epub")})
	excluded := f.book("fm-mix-excluded", models.MediaTypeEbook, 0, map[string]string{"ebook": dead("ex.epub")})
	for id, set := range map[int64]string{skipped.ID: "skipped"} {
		if _, err := f.dbh.ExecContext(t.Context(), `UPDATE books SET status=? WHERE id=?`, set, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.dbh.ExecContext(t.Context(), `UPDATE books SET excluded=1, monitored=0 WHERE id=?`, excluded.ID); err != nil {
		t.Fatal(err)
	}
	_ = single
	_ = dualKeeps
	_ = dualBothGone

	dry := decodeForget(t, f.call(`{"format":"both"}`))
	rec := f.apply("both", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeForget(t, rec)
	actual := 0
	for _, id := range []int64{single.ID, dualKeeps.ID, dualBothGone.ID, skipped.ID, excluded.ID} {
		if f.status(id) == models.BookStatusWanted {
			actual++
		}
	}
	// skipped stays skipped; the excluded book is imported until the forget.
	if dry.BooksToWanted != got.ReturnedToWanted {
		t.Fatalf("dry run booksToWanted %d != returnedToWanted %d", dry.BooksToWanted, got.ReturnedToWanted)
	}
	if f.status(skipped.ID) != "skipped" {
		t.Fatal("a skipped book changed status")
	}
	wantFlips := 0
	for _, id := range []int64{single.ID, dualKeeps.ID, dualBothGone.ID, excluded.ID} {
		if f.status(id) == models.BookStatusWanted {
			wantFlips++
		}
	}
	if got.ReturnedToWanted != wantFlips || dry.BooksToWanted != wantFlips || wantFlips != 4 {
		t.Fatalf("dry %d returned %d flipped %d, want 4", dry.BooksToWanted, got.ReturnedToWanted, wantFlips)
	}
	// Three monitored books flip; the excluded and unmonitored one does not get searched.
	if dry.BooksToSearch != 3 {
		t.Fatalf("booksToSearch = %d, want 3", dry.BooksToSearch)
	}
	_ = actual
}

// F6: a sibling that differs only in case or normalisation counts as present.
func TestForgetMissingKeepsRowsWhoseFileDiffersOnlyInCaseOrNormalisation(t *testing.T) {
	f := newForgetFixture(t)
	nfc := "Caf\u00e9.epub"
	nfd := "Cafe\u0301.epub"
	if err := os.WriteFile(filepath.Join(f.root, nfd), []byte("x"), 0o644); err != nil {
		t.Skipf("filesystem does not keep NFD names: %v", err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "Book.EPUB"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.root, nfc)); err == nil {
		t.Skip("filesystem normalises names itself")
	}
	a := f.book("fm-nfc", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, nfc)})
	b := f.book("fm-case", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "book.epub")})
	if got := decodeForget(t, f.call(`{"format":"ebook"}`)); got.Files != 0 {
		t.Fatalf("dry run = %+v, want both rows kept", got)
	}
	f.apply("ebook", 0)
	if f.fileCount(a.ID) != 1 || f.fileCount(b.ID) != 1 {
		t.Fatal("a look alike file lost its row")
	}
}

// Fail toward keeping rows: a dangling symlink, an over long name and a path
// through a regular file all keep the row.
func TestForgetMissingKeepsRowsItCannotConfirmGone(t *testing.T) {
	f := newForgetFixture(t)
	link := filepath.Join(f.root, "dangling.epub")
	if err := os.Symlink(filepath.Join(t.TempDir(), "nowhere"), link); err != nil {
		t.Fatal(err)
	}
	long := filepath.Join(f.root, strings.Repeat("x", 300)+".epub")
	viaFile := filepath.Join(f.root, "keep.epub", "inside.epub")
	var books []*models.Book
	for i, p := range []string{link, long, viaFile} {
		books = append(books, f.book("fm-keep-"+itoa(i), models.MediaTypeEbook, 0, map[string]string{"ebook": p}))
	}
	if got := decodeForget(t, f.call(`{"format":"ebook"}`)); got.Files != 0 {
		t.Fatalf("dry run = %+v, want 0 files", got)
	}
	f.apply("ebook", 0)
	for _, b := range books {
		if f.fileCount(b.ID) != 1 {
			t.Fatalf("book %d lost its row", b.ID)
		}
	}
}

// A root that can be searched but not read cannot be vouched for. The row is
// kept (the folder listing that confirms a file is gone fails first) and the
// root check itself refuses it.
func TestForgetMissingKeepsRowsUnderAnUnreadableRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any directory")
	}
	f := newForgetFixture(t)
	b := f.book("fm-0111", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "gone.epub")})
	if err := os.Chmod(f.root, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.root, 0o755) })
	if rootLooksMounted(f.root) {
		t.Fatal("a root that cannot be listed passed the mount check")
	}
	if got := decodeForget(t, f.call(`{"format":"ebook"}`)); got.Files != 0 {
		t.Fatalf("dry run = %+v, want 0 files", got)
	}
	f.apply("ebook", 0)
	if f.fileCount(b.ID) != 1 {
		t.Fatal("row removed under an unreadable root")
	}
}

func TestForgetMissingBothIncludesAnAudiobookOnlyRow(t *testing.T) {
	f := newForgetFixture(t)
	b := f.book("fm-both-audio", models.MediaTypeAudiobook, 0, map[string]string{"audiobook": filepath.Join(f.root, "a.m4b")})
	if rec := f.apply("both", 0); rec.Code != http.StatusOK || f.fileCount(b.ID) != 0 {
		t.Fatalf("status %d files %d", rec.Code, f.fileCount(b.ID))
	}
}

// With nested roots the deepest one decides: an empty inner root blocks even
// though the outer root is healthy.
func TestForgetMissingDeepestRootWins(t *testing.T) {
	f := newForgetFixture(t)
	inner := filepath.Join(f.root, "mnt", "audio")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	f.h.roots = NewLibraryRoots(nil, f.root, inner)
	b := f.book("fm-nested-roots", models.MediaTypeAudiobook, 0, map[string]string{"audiobook": filepath.Join(inner, "gone.m4b")})
	dry := decodeForget(t, f.call(`{"format":"audiobook"}`))
	if dry.Files != 0 || len(dry.BlockedRoots) != 1 || dry.BlockedRoots[0] != inner {
		t.Fatalf("dry run = %+v, want the inner root blocked", dry)
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatal("row removed")
	}
}

// The immediate subfolder is judged again per row: one that empties during the
// run stops it.
func TestForgetMissingStopsWhenASubfolderEmptiesMidRun(t *testing.T) {
	f := newForgetFixture(t)
	b, _ := f.audioBook("fm-sub-drop")
	f.liveInAudio("alive")
	forgetMissingClassified = func() {
		if err := os.RemoveAll(filepath.Join(f.root, "audio", "A")); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { forgetMissingClassified = nil })
	if rec := f.apply("audiobook", 0); rec.Code != http.StatusConflict || f.fileCount(b.ID) != 1 {
		t.Fatalf("status %d files %d, want 409 and the row kept", rec.Code, f.fileCount(b.ID))
	}
}

func TestForgetMissingApplyNeedsTheSetHash(t *testing.T) {
	f := newForgetFixture(t)
	b := f.book("fm-hash", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "x.epub")})
	for _, body := range []string{
		`{"format":"ebook","dryRun":false,"expectedFiles":1}`,
		`{"format":"ebook","dryRun":false,"expectedFiles":1,"expectedHash":"deadbeef"}`,
	} {
		if rec := f.call(body); rec.Code != http.StatusConflict {
			t.Fatalf("%s: status %d, want 409", body, rec.Code)
		}
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatal("row removed")
	}
}

var (
	_ = auth.RoleAdmin
	_ = db.BookFilePathResolves
)
