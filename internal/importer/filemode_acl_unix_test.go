//go:build unix

package importer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestImporterFilesKeepParentDefaultACLMask reproduces #4213 end to end: the
// parent has a default ACL granting a named user rwx. Files the importer
// creates (folder copy and the metadata sidecar) must keep a mask of rw- so the
// named user can write them. Skips when setfacl or getfacl are missing or the
// filesystem has no ACL support.
func TestImporterFilesKeepParentDefaultACLMask(t *testing.T) {
	setfacl, err := exec.LookPath("setfacl")
	if err != nil {
		t.Skip("setfacl not installed")
	}
	getfacl, err := exec.LookPath("getfacl")
	if err != nil {
		t.Skip("getfacl not installed")
	}

	dst := t.TempDir()
	out, err := exec.Command(setfacl, "-d", "-m", "u:12345:rwx,g::r-x,o::---", dst).CombinedOutput()
	if err != nil {
		t.Skipf("filesystem does not support default ACLs: %v: %s", err, out)
	}
	mask := func(path string) string {
		out, err := exec.Command(getfacl, "-c", "-p", path).CombinedOutput()
		if err != nil {
			t.Fatalf("getfacl: %v: %s", err, out)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "mask::") {
				return strings.TrimPrefix(line, "mask::")
			}
		}
		t.Fatalf("no mask line in %q", out)
		return ""
	}

	src := t.TempDir()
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
		t.Fatal(err)
	}
	if got := mask(filepath.Join(dst, "a.mp3")); got != "rw-" {
		t.Errorf("copied file mask = %q, want rw- (the #4213 collapse is r--)", got)
	}

	book, author, edition := fullBookFixture()
	bookDir := filepath.Join(dst, "Author", "Book (2020)")
	if err := WriteOPFSidecarFile(bookDir, []string{dst}, book, author, edition, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := mask(filepath.Join(bookDir, "metadata.opf")); got != "rw-" {
		t.Errorf("sidecar mask = %q, want rw-", got)
	}
}
