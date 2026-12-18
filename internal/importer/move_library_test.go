package importer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

var userExtras = []string{"checksums.sfv", "My Book.nzb", "repair.vol00+01.par2", "book.par2"}

func writeFolder(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		writeFileAt(t, filepath.Join(dir, n))
	}
}

// A library-internal folder move (Rename files) is not a download import. The
// .nzb, .par2 and .sfv files the user keeps beside an audiobook are theirs and
// must arrive with the folder.
func TestMoveDirCtxKeepsTheUsersOwnReceiptAndRepairFiles(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "Author", "Old Title")
	writeFolder(t, src, append([]string{"book.m4b"}, userExtras...)...)
	dst := filepath.Join(root, "Author", "New Title")
	if err := MoveDirCtx(context.Background(), src, dst); err != nil {
		t.Fatal(err)
	}
	for _, n := range append([]string{"book.m4b"}, userExtras...) {
		if _, err := os.Lstat(filepath.Join(dst, n)); err != nil {
			t.Errorf("%s did not arrive: %v", n, err)
		}
	}
}

// The same through Rename files, which reaches MoveDirCtx from moveTrackedFile.
func TestReorganizeKeepsReceiptFilesInTheLibraryFolder(t *testing.T) {
	env, _, audiobookDir, ctx := reorgFixture(t)
	book := env.seed(t, ctx, "Jane Doe", "My Book")
	folder := filepath.Join(audiobookDir, "unsorted", "My Book audio")
	writeFolder(t, folder, append([]string{"part1.mp3"}, userExtras...)...)
	if err := env.books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, folder); err != nil {
		t.Fatal(err)
	}
	moves, _ := env.s.PreviewReorganizeBook(ctx, book.ID)
	res := env.s.ApplyReorganize(ctx, []int64{moves[0].FileID})
	if len(res) != 1 || res[0].Status != ReorgStatusMoved {
		t.Fatalf("apply = %+v", res)
	}
	for _, n := range userExtras {
		if _, err := os.Stat(filepath.Join(res[0].Proposed, n)); err != nil {
			t.Errorf("%s was deleted from the library folder by Rename files: %v", n, err)
		}
	}
}

// The copy route a rename takes when the destination is on another filesystem
// (forced here with allowRename=false) keeps symlinks as symlinks and keeps
// the user's receipt files, and only then removes the source.
func TestMoveLibraryDirCopyRouteKeepsLinksAndReceipts(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Book")
	dst := filepath.Join(t.TempDir(), "Book moved")
	target := filepath.Join(t.TempDir(), "real-part1.mp3")
	writeFileAt(t, target)
	writeFolder(t, src, "part2.mp3", "checksums.sfv", filepath.Join("disc 2", "part3.mp3"))
	if err := os.Symlink(target, filepath.Join(src, "part1.mp3")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := moveLibraryDir(context.Background(), src, dst, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(src); !os.IsNotExist(err) {
		t.Fatalf("source should be gone after a verified copy, err=%v", err)
	}
	for _, n := range []string{"part2.mp3", "checksums.sfv", filepath.Join("disc 2", "part3.mp3")} {
		if fi, err := os.Lstat(filepath.Join(dst, n)); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s did not survive the move: %v", n, err)
		}
	}
	got, err := os.Readlink(filepath.Join(dst, "part1.mp3"))
	if err != nil || got != target {
		t.Errorf("part1.mp3 link = %q (err %v), want a symlink to %s", got, err, target)
	}
}

// A download folder import still sweeps receipt and repair files, which are
// not part of a book: only library-internal moves leave them alone.
func TestMoveDownloadDirCtxStillSweepsDownloadArtifacts(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "job")
	writeFolder(t, src, "book.m4b", "release.nzb", "repair.par2", "checksums.sfv")
	dst := filepath.Join(root, "lib", "Book")
	if err := MoveDownloadDirCtx(context.Background(), src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "book.m4b")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"release.nzb", "repair.par2", "checksums.sfv"} {
		if _, err := os.Lstat(filepath.Join(dst, n)); !os.IsNotExist(err) {
			t.Errorf("%s reached the library from a download (err %v)", n, err)
		}
	}
}
