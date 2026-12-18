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

func TestMoveLibraryDirRefusals(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	file := filepath.Join(root, "file.txt")
	writeFileAt(t, file)
	if err := moveLibraryDir(ctx, file, filepath.Join(root, "x"), true); err == nil {
		t.Error("a file as the source should be refused")
	}
	if err := moveLibraryDir(ctx, filepath.Join(root, "missing"), filepath.Join(root, "x"), true); err == nil {
		t.Error("a missing source should be refused")
	}
	src := filepath.Join(root, "src")
	writeFolder(t, src, "a.mp3")
	taken := filepath.Join(root, "taken")
	writeFolder(t, taken, "b.mp3")
	if err := moveLibraryDir(ctx, src, taken, true); err == nil {
		t.Error("an existing destination should be refused")
	}
	if err := moveLibraryDir(ctx, src, filepath.Join(src, "inside"), true); err == nil {
		t.Error("a destination inside the source should be refused")
	}
	if _, err := os.Stat(filepath.Join(taken, "b.mp3")); err != nil {
		t.Errorf("the existing destination was disturbed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(src, "a.mp3")); err != nil {
		t.Errorf("the source was disturbed: %v", err)
	}
}

func TestMoveLibraryDirCancelledCopyKeepsTheSource(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	writeFolder(t, src, "a.mp3", "b.mp3")
	dst := filepath.Join(root, "dst")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := moveLibraryDir(ctx, src, dst, false); err == nil {
		t.Fatal("a cancelled copy should fail")
	}
	if _, err := os.Stat(filepath.Join(src, "a.mp3")); err != nil {
		t.Errorf("source lost a file: %v", err)
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Errorf("partial destination left behind: %v", err)
	}
}

// The verification that gates removing the source reports what differs.
func TestVerifyTreeCopiedReportsDifferences(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	writeFolder(t, src, "a.mp3")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := verifyTreeCopied(src, dst); err == nil {
		t.Error("a missing file should fail verification")
	}
	if err := os.WriteFile(filepath.Join(dst, "a.mp3"), []byte("longer than the source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.mp3"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyTreeCopied(src, dst); err == nil {
		t.Error("a size difference should fail verification")
	}
	if err := os.Remove(filepath.Join(dst, "a.mp3")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dst, "a.mp3"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := verifyTreeCopied(src, dst); err == nil {
		t.Error("a changed kind should fail verification")
	}
	if err := os.Remove(filepath.Join(dst, "a.mp3")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("one", filepath.Join(src, "l")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := os.WriteFile(filepath.Join(dst, "a.mp3"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("two", filepath.Join(dst, "l")); err != nil {
		t.Fatal(err)
	}
	if err := verifyTreeCopied(src, dst); err == nil {
		t.Error("a different link target should fail verification")
	}
}
