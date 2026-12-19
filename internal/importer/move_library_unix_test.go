//go:build unix

package importer

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A copy that cannot reproduce every entry must leave the source exactly as it
// was: a named pipe cannot be copied, so the move is refused, the partial
// destination is removed and nothing is deleted from the source.
func TestMoveLibraryDirCopyRouteKeepsTheSourceWhenAnEntryCannotBeCopied(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Book")
	dst := filepath.Join(t.TempDir(), "Book moved")
	writeFolder(t, src, "part1.mp3", "part2.mp3")
	if err := syscall.Mkfifo(filepath.Join(src, "pipe"), 0o600); err != nil {
		t.Skip("mkfifo unavailable")
	}
	if err := moveLibraryDir(context.Background(), src, dst, false); err == nil {
		t.Fatal("expected the move to be refused")
	}
	for _, n := range []string{"part1.mp3", "part2.mp3", "pipe"} {
		if _, err := os.Lstat(filepath.Join(src, n)); err != nil {
			t.Errorf("source lost %s: %v", n, err)
		}
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Errorf("partial destination left behind: %v", err)
	}
}
