package importer

import (
	"os"
	"path/filepath"
	"testing"
)

// pruneEmptyParents walks up from a moved file's old folder and removes what is
// empty. An author folder that is a symlink to a folder holding another book is
// not empty, but os.Remove unlinks a symlink whatever it points at, so the
// link vanished and the library lost the author.
func TestPruneEmptyParents_NeverRemovesASymlinkedAuthorFolder(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "Other Book"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "Other Book", "01.mp3"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "Jane Doe")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// The moved book's folder is already empty and gone; the walk reaches the link.
	if err := os.MkdirAll(filepath.Join(target, "Old Book"), 0o755); err != nil {
		t.Fatal(err)
	}
	pruneEmptyParents(filepath.Join(link, "Old Book"), []string{root})

	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlinked author folder was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "Other Book", "01.mp3")); err != nil {
		t.Fatalf("the other book is gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "Old Book")); !os.IsNotExist(err) {
		t.Errorf("the empty old book folder should have been pruned, stat err = %v", err)
	}
}
