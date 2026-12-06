//go:build unix

package importer

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The ACL collapse in #4213 only happens on Linux with a parent default ACL.
// These tests cover the part that is portable: the importer must request a
// wide mode (0666) and never chmod, so the umask (or the ACL) decides the
// result. With an explicit 0644 request, the result ignores the umask.

func TestCopyFileRootedModeFollowsUmask(t *testing.T) {
	for _, tc := range []struct {
		name  string
		umask int
		want  os.FileMode
	}{
		{"umask 000", 0o000, 0o666},
		{"umask 002", 0o002, 0o664},
		{"umask 022", 0o022, 0o644},
		{"umask 077", 0o077, 0o600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := syscall.Umask(tc.umask)
			t.Cleanup(func() { syscall.Umask(old) })

			src, dst := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(src, "a.mp3"), []byte("audio"), 0o600); err != nil {
				t.Fatal(err)
			}
			srcRoot, err := os.OpenRoot(src)
			if err != nil {
				t.Fatal(err)
			}
			defer srcRoot.Close()
			dstRoot, err := os.OpenRoot(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer dstRoot.Close()

			if err := copyFileRooted(srcRoot, dstRoot, "a.mp3"); err != nil {
				t.Fatalf("copyFileRooted: %v", err)
			}
			assertFileMode(t, filepath.Join(dst, "a.mp3"), tc.want)
		})
	}
}

func TestWriteOPFSidecarFileModeFollowsUmask(t *testing.T) {
	for _, tc := range []struct {
		name  string
		umask int
		want  os.FileMode
	}{
		{"umask 000", 0o000, 0o666},
		{"umask 022", 0o022, 0o644},
		{"umask 077", 0o077, 0o600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := syscall.Umask(tc.umask)
			t.Cleanup(func() { syscall.Umask(old) })

			base := t.TempDir()
			roots := []string{base}
			bookDir := filepath.Join(base, "Author", "Book (2020)")
			book, author, edition := fullBookFixture()
			if err := WriteOPFSidecarFile(bookDir, roots, book, author, edition, "", ""); err != nil {
				t.Fatalf("WriteOPFSidecarFile: %v", err)
			}
			assertFileMode(t, filepath.Join(bookDir, "metadata.opf"), tc.want)
		})
	}
}

func assertFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s mode = %#o, want %#o", path, got, want)
	}
}
