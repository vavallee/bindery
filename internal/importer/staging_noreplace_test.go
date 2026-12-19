package importer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// StagedImport's commit must never replace what is already at the destination,
// in any mode: the stat-then-rename gap in callers is not enough, because a
// file can appear between the check and the commit.
func TestStagedImportCommitRefusesAnExistingDestination(t *testing.T) {
	for _, mode := range []string{"move", "hardlink", "copy"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "in", "book.epub")
			dst := filepath.Join(dir, "lib", "book.epub")
			for p, c := range map[string]string{src: "incoming", dst: "already here"} {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, commit, rollback, err := StagedImport(context.Background(), mode, src, dst)
			if err != nil {
				t.Fatal(err)
			}
			cerr := commit()
			if cerr == nil {
				t.Fatal("commit replaced an existing destination")
			}
			if !errors.Is(cerr, os.ErrExist) {
				t.Fatalf("commit error = %v, want it to wrap os.ErrExist", cerr)
			}
			rollback()
			got, _ := os.ReadFile(dst)
			if !bytes.Equal(got, []byte("already here")) {
				t.Fatalf("destination content = %q", got)
			}
			if b, err := os.ReadFile(src); err != nil || string(b) != "incoming" {
				t.Fatalf("source not preserved after rollback: %q %v", b, err)
			}
			entries, _ := os.ReadDir(filepath.Dir(dst))
			if len(entries) != 1 {
				t.Fatalf("stage file left behind: %v", entries)
			}
		})
	}
}

// Where hardlinks are unsupported the commit falls back to an exclusive copy
// and still refuses an existing destination.
func TestStagedImportCommitFallbackIsExclusiveToo(t *testing.T) {
	orig := commitLink
	commitLink = func(_, _ string) error { return errors.New("operation not supported") }
	t.Cleanup(func() { commitLink = orig })

	dir := t.TempDir()
	src := filepath.Join(dir, "book.epub")
	dst := filepath.Join(dir, "lib", "book.epub")
	if err := os.WriteFile(src, []byte("incoming"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, commit, _, err := StagedImport(context.Background(), "copy", src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := commit(); err != nil {
		t.Fatalf("fallback commit onto a free destination: %v", err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "incoming" {
		t.Fatalf("destination = %q", b)
	}

	if err := os.WriteFile(src, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	var rollback func()
	_, commit, rollback, err = StagedImport(context.Background(), "copy", src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := commit(); !errors.Is(err, os.ErrExist) {
		t.Fatalf("fallback commit over an existing file = %v, want ErrExist", err)
	}
	rollback()
	if b, _ := os.ReadFile(dst); string(b) != "incoming" {
		t.Fatalf("destination replaced: %q", b)
	}
}
