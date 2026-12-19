package db

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestUsesAFPLocking(t *testing.T) {
	cases := []struct {
		fsType   string
		readOnly bool
		want     bool
	}{
		{"smbfs", false, true},
		{"afpfs", false, true},
		// A read-only mount gets SQLite's no-lock methods whatever its type.
		{"smbfs", true, false},
		{"afpfs", true, false},
		{"apfs", false, false},
		{"hfs", false, false},
		{"ufs", false, false},
		{"webdav", false, false},
		{"nfs", false, false},
		{"exfat", false, false},
		{"", false, false},
		{"SMBFS", false, false},
	}
	for _, c := range cases {
		if got := usesAFPLocking(c.fsType, c.readOnly); got != c.want {
			t.Errorf("usesAFPLocking(%q, %v) = %v, want %v", c.fsType, c.readOnly, got, c.want)
		}
	}
}

func TestAFPLockFilesystem(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "not-created-yet.db")

	// Unstubbed, on the platform the tests run on, a temp dir is local.
	if got := AFPLockFilesystem(missing); got != "" {
		t.Fatalf("local temp dir reported %q", got)
	}

	var asked []string
	prev := statFilesystem
	statFilesystem = func(p string) (string, bool, error) {
		asked = append(asked, p)
		return "smbfs", false, nil
	}
	t.Cleanup(func() { statFilesystem = prev })

	if got := AFPLockFilesystem(missing); got != "smbfs" {
		t.Errorf("AFPLockFilesystem = %q, want smbfs", got)
	}
	if len(asked) != 1 || asked[0] != dir {
		t.Errorf("a file that does not exist must ask its directory: asked %v, want [%s]", asked, dir)
	}
	for _, p := range []string{"", ":memory:", "file:x?mode=memory"} {
		if got := AFPLockFilesystem(p); got != "" {
			t.Errorf("AFPLockFilesystem(%q) = %q, want empty", p, got)
		}
	}

	statFilesystem = func(string) (string, bool, error) { return "", false, errors.New("statfs failed") }
	if got := AFPLockFilesystem(missing); got != "" {
		t.Errorf("a failed statfs must not block the open, got %q", got)
	}
}

// TestOpen_RefusesAFPLockFilesystem: Bindery's own database on a macOS SMB or
// AFP volume must fail at startup with a message, before SQLite touches the
// file (#4515).
func TestOpen_RefusesAFPLockFilesystem(t *testing.T) {
	t.Cleanup(StubFilesystemForTest("smbfs", false))
	dbPath := filepath.Join(t.TempDir(), "bindery.db")

	database, err := Open(dbPath)
	if err == nil {
		database.Close()
		t.Fatal("Open succeeded on a stubbed smbfs volume")
	}
	if !strings.Contains(err.Error(), "smbfs") || !strings.Contains(err.Error(), "local disk") {
		t.Errorf("error does not name the filesystem and the remedy: %v", err)
	}
	if matches, _ := filepath.Glob(dbPath + "*"); len(matches) != 0 {
		t.Errorf("Open created files before refusing: %v", matches)
	}

	if _, err := OpenForMaintenance(context.Background(), dbPath); err == nil || !strings.Contains(err.Error(), "smbfs") {
		t.Errorf("OpenForMaintenance: want smbfs refusal, got %v", err)
	}
}

func TestCheckSQLiteFile_RefusesAFPLockFilesystem(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bindery.db")
	database, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	database.Close()
	if err := CheckSQLiteFile(context.Background(), dbPath); err != nil {
		t.Fatalf("local file: %v", err)
	}

	t.Cleanup(StubFilesystemForTest("afpfs", false))
	err = CheckSQLiteFile(context.Background(), dbPath)
	if err == nil || !strings.Contains(err.Error(), "afpfs") {
		t.Errorf("want afpfs refusal, got %v", err)
	}
}
