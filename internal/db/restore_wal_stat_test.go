package db

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A log that cannot be inspected is not a log that is absent: only
// fs.ErrNotExist means there is none.
func TestStagedWALError_StatErrorOtherThanNotExistRefusesTheFile(t *testing.T) {
	pending := filepath.Join(t.TempDir(), "bindery.db.restore-pending")
	statFile = func(name string) (fs.FileInfo, error) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: errors.New("input/output error")}
	}
	t.Cleanup(func() { statFile = os.Stat })

	err := stagedWALError(pending)
	if err == nil {
		t.Fatal("a log that could not be inspected was read as no log")
	}
	if !strings.Contains(err.Error(), pending+"-wal") || !strings.Contains(err.Error(), "input/output error") {
		t.Errorf("the error does not name the path and the cause: %v", err)
	}
}

func TestStagedWALError_MissingLogIsNoLog(t *testing.T) {
	if err := stagedWALError(filepath.Join(t.TempDir(), "none.db")); err != nil {
		t.Fatalf("missing log refused: %v", err)
	}
}

func TestRefuseNonEmptyWAL_NamesTheDisplayNameAndNoServerPath(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	if err := os.WriteFile(p+"-wal", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := RefuseNonEmptyWAL(p, "b.db")
	if err == nil {
		t.Fatal("a non empty log was not refused")
	}
	if strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "stage it again") || !strings.Contains(err.Error(), `"b.db-wal"`) {
		t.Errorf("message: %v", err)
	}
	startup := stagedWALError(p)
	if startup == nil || !strings.Contains(startup.Error(), p+"-wal") || !strings.Contains(startup.Error(), "stage it again") {
		t.Errorf("startup message: %v", startup)
	}
}

func TestRefuseNonEmptyWAL_EmptyOrMissingLogPasses(t *testing.T) {
	p := filepath.Join(t.TempDir(), "b.db")
	if err := RefuseNonEmptyWAL(p, "b.db"); err != nil {
		t.Fatalf("missing log: %v", err)
	}
	if err := os.WriteFile(p+"-wal", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RefuseNonEmptyWAL(p, "b.db"); err != nil {
		t.Fatalf("empty log: %v", err)
	}
}

func TestRefuseNonEmptyWAL_UninspectableLogHidesTheServerPath(t *testing.T) {
	dir := t.TempDir()
	statFile = func(name string) (fs.FileInfo, error) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: errors.New("input/output error")}
	}
	t.Cleanup(func() { statFile = os.Stat })
	err := RefuseNonEmptyWAL(filepath.Join(dir, "b.db"), "b.db")
	if err == nil || strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "input/output error") {
		t.Fatalf("got %v", err)
	}
}
