//go:build unix

package dirperm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// umaskMu serialises the tests that change the process umask, which is global.
var umaskMu sync.Mutex

// withUmask sets the process umask for the duration of the test.
func withUmask(t *testing.T, mask int) {
	t.Helper()
	umaskMu.Lock()
	old := syscall.Umask(mask)
	t.Cleanup(func() {
		syscall.Umask(old)
		umaskMu.Unlock()
	})
}

// TestInheritModeFollowsUmask: with BINDERY_DIR_MODE=inherit the importer's
// mkdir request is 0777 and nothing is chmod-ed afterwards, so without a
// parent default ACL the process umask decides the result.
func TestInheritModeFollowsUmask(t *testing.T) {
	cases := []struct {
		name  string
		umask int
		want  os.FileMode
	}{
		{"umask 022 gives 0755", 0o022, 0o755},
		{"umask 027 gives 0750", 0o027, 0o750},
		{"umask 077 gives 0700", 0o077, 0o700},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withUmask(t, tc.umask)
			t.Setenv("BINDERY_DIR_MODE", "inherit")

			dir := filepath.Join(t.TempDir(), "author", "book")
			if err := os.MkdirAll(dir, Library()); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			for _, d := range []string{dir, filepath.Dir(dir)} {
				fi, err := os.Stat(d)
				if err != nil {
					t.Fatal(err)
				}
				if got := fi.Mode().Perm(); got != tc.want {
					t.Errorf("%s mode = %#o, want %#o", d, got, tc.want)
				}
			}
		})
	}
}

// TestDefaultModeUnchangedByInheritWork: an unset BINDERY_DIR_MODE still
// creates 0750 under the usual umask.
func TestDefaultModeUnchangedByInheritWork(t *testing.T) {
	withUmask(t, 0o022)
	t.Setenv("BINDERY_DIR_MODE", "")

	dir := filepath.Join(t.TempDir(), "author")
	if err := os.MkdirAll(dir, Library()); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o750 {
		t.Fatalf("default mode = %#o, want 0750", got)
	}
}

// TestInheritKeepsParentDefaultACLMask reproduces #4175. The parent has a
// default ACL granting a named user rwx and the group r-x. A 0750 mkdir drops
// the new directory's mask to r-x, which caps the named user; an inherit
// (0777) mkdir leaves the mask at the default ACL's effective rights. The test
// skips when setfacl or getfacl are missing or the filesystem has no ACL
// support.
func TestInheritKeepsParentDefaultACLMask(t *testing.T) {
	setfacl, err := exec.LookPath("setfacl")
	if err != nil {
		t.Skip("setfacl not installed")
	}
	getfacl, err := exec.LookPath("getfacl")
	if err != nil {
		t.Skip("getfacl not installed")
	}
	withUmask(t, 0o022)

	parent := t.TempDir()
	// Any numeric uid works as the named user; it does not need to exist.
	out, err := exec.Command(setfacl, "-d", "-m", "u:12345:rwx,g::r-x,o::---", parent).CombinedOutput()
	if err != nil {
		t.Skipf("filesystem does not support default ACLs: %v: %s", err, out)
	}

	n := 0
	mask := func(mode os.FileMode) string {
		n++
		dir := filepath.Join(parent, fmt.Sprintf("d%d", n))
		if err := os.Mkdir(dir, mode); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(getfacl, "-c", "-p", dir).CombinedOutput()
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

	t.Setenv("BINDERY_DIR_MODE", "")
	if got := mask(Library()); got != "r-x" {
		t.Errorf("default 0750 mask = %q, want r-x (the #4175 collapse)", got)
	}
	t.Setenv("BINDERY_DIR_MODE", "inherit")
	if got := mask(Library()); got != "rwx" {
		t.Errorf("inherit mask = %q, want rwx", got)
	}
}
