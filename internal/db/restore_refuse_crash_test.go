package db

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seamCrash makes the at-th call through renameFile, removeFile, statFile or
// writeFile panic with crashSignal, as a kill would, and counts the calls. at 0
// only counts.
func seamCrash(t *testing.T, at int) *int {
	t.Helper()
	n := new(int)
	hit := func() {
		*n++
		if *n == at {
			panic(crashSignal{})
		}
	}
	renameFile = func(a, b string) error { hit(); return os.Rename(a, b) }
	removeFile = func(a string) error { hit(); return os.Remove(a) }
	statFile = func(a string) (fs.FileInfo, error) { hit(); return os.Stat(a) }
	writeFile = func(a string, d []byte, m os.FileMode) error { hit(); return os.WriteFile(a, d, m) }
	t.Cleanup(func() { renameFile, removeFile, statFile, writeFile = os.Rename, os.Remove, os.Stat, os.WriteFile })
	return n
}

func healthySeams() {
	renameFile, removeFile, statFile, writeFile = os.Rename, os.Remove, os.Stat, os.WriteFile
}

// logsBesideTheirOwnFiles fails for any -wal file whose main file is missing.
func logsBesideTheirOwnFiles(t *testing.T, dir, when string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "-wal") {
			if _, err := os.Stat(filepath.Join(dir, strings.TrimSuffix(e.Name(), "-wal"))); err != nil {
				t.Errorf("%s: %s sits beside no file of its own", when, e.Name())
			}
		}
	}
}

func refuseFixture(t *testing.T) (dbPath string, live []byte) {
	t.Helper()
	dir := t.TempDir()
	dbPath = filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live-data")
	stageWithWAL(t, dbPath)
	live, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return dbPath, live
}

// A kill at any file operation of a start that refuses a staged file with a
// log must never let a later start install that file without its log, must
// leave no log beside a file that is not its own, and must leave the way clear
// for a good restore.
func TestApplyPendingRestore_KillAtEverySeamWhileRefusingALogNeverInstallsTheFile(t *testing.T) {
	injectCrash(t, 0)
	probe, _ := refuseFixture(t)
	count := seamCrash(t, 0)
	if _, err := applyOnce(probe); err != nil {
		t.Fatal(err)
	}
	total := *count
	healthySeams()
	if total < 5 {
		t.Fatalf("only %d seam calls counted", total)
	}
	for at := 1; at <= total; at++ {
		dbPath, live := refuseFixture(t)
		seamCrash(t, at)
		crashed, err := applyOnce(dbPath)
		if err != nil || !crashed {
			t.Fatalf("at %d: crashed=%v err=%v", at, crashed, err)
		}
		healthySeams()
		dir := filepath.Dir(dbPath)
		for round := 1; round <= 2; round++ {
			if err := ApplyPendingRestore(dbPath); err != nil {
				t.Fatalf("at %d restart %d: %v", at, round, err)
			}
			got, _ := os.ReadFile(dbPath)
			if !bytes.Equal(got, live) {
				t.Fatalf("at %d restart %d: the live database changed", at, round)
			}
			logsBesideTheirOwnFiles(t, dir, "after restart")
		}
		if fileExists(PendingRestorePath(dbPath)) {
			t.Errorf("at %d: the refused file is still pending", at)
		}
		// A good restore staged afterwards still applies.
		good := filepath.Join(t.TempDir(), "good.db")
		migratedDB(t, good, "from-backup")
		if err := ParkPendingRestoreLog(dbPath); err != nil {
			t.Fatal(err)
		}
		stage(t, dbPath, good)
		if err := ApplyPendingRestore(dbPath); err != nil {
			t.Fatal(err)
		}
		if got := markerOf(t, dbPath); got != "from-backup" {
			t.Errorf("at %d: a good restore after the kill left marker %q", at, got)
		}
		logsBesideTheirOwnFiles(t, dir, "after the good restore")
		_ = os.RemoveAll(dir)
	}
}

// The start itself, not only the staging endpoint, must set a stray log aside
// so that a good file staged by hand is not refused for it.
func TestApplyPendingRestore_StrayLogWithNoStagedFileIsKeptAndSetAside(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live-data")
	wal := PendingRestorePath(dbPath) + "-wal"
	if err := os.WriteFile(wal, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if fileExists(wal) {
		t.Fatal("the stray log is still beside the staging name")
	}
	got, err := os.ReadFile(dbPath + RestoreOrphanedLogSuffix)
	if err != nil || string(got) != "keep me" {
		t.Fatalf("the log was not kept: %q %v", got, err)
	}
	// A second one does not overwrite the first.
	if err := os.WriteFile(wal, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ParkPendingRestoreLog(dbPath); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dbPath + RestoreOrphanedLogSuffix); string(b) != "keep me" {
		t.Errorf("the first parked log was overwritten: %q", b)
	}
}

// If the staged log cannot be moved, the main file has still moved, so nothing
// can be installed; the log is set aside by the next start.
func TestRefusePending_LogThatCannotBeMovedLeavesNothingToInstall(t *testing.T) {
	dbPath, live := refuseFixture(t)
	pending := PendingRestorePath(dbPath)
	renameFile = func(from, to string) error {
		if strings.HasSuffix(from, "-wal") {
			return &fs.PathError{Op: "rename", Path: from, Err: fs.ErrPermission}
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { renameFile = os.Rename })
	refusePending(dbPath, pending, os.ErrInvalid)
	renameFile = os.Rename

	if fileExists(pending) || !fileExists(dbPath+RestoreFailedSuffix) {
		t.Fatal("the main file was not moved to the failed name")
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dbPath); !bytes.Equal(got, live) {
		t.Error("the live database changed")
	}
	if !fileExists(dbPath + RestoreOrphanedLogSuffix) {
		t.Error("the stranded log was not kept")
	}
	logsBesideTheirOwnFiles(t, filepath.Dir(dbPath), "after the start")
}

// An earlier failed set is replaced by a rename, never deleted ahead of it: a
// move that fails leaves it as it was.
func TestRefusePending_FailedMoveLeavesTheEarlierFailedSetIntact(t *testing.T) {
	dbPath, _ := refuseFixture(t)
	failed := dbPath + RestoreFailedSuffix
	for sfx, c := range map[string]string{"": "old main", "-wal": "old wal", "-shm": "old shm"} {
		if err := os.WriteFile(failed+sfx, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	renameFile = func(string, string) error { return &fs.PathError{Op: "rename", Err: fs.ErrPermission} }
	t.Cleanup(func() { renameFile = os.Rename })
	refusePending(dbPath, PendingRestorePath(dbPath), os.ErrInvalid)
	renameFile = os.Rename

	for sfx, c := range map[string]string{"": "old main", "-wal": "old wal", "-shm": "old shm"} {
		if b, _ := os.ReadFile(failed + sfx); string(b) != c {
			t.Errorf("earlier failed%s = %q, want %q", sfx, b, c)
		}
	}
	if !fileExists(PendingRestorePath(dbPath)) || !fileExists(PendingRestorePath(dbPath)+"-wal") {
		t.Error("the pair did not stay together")
	}
}

func TestCancelPendingRestore_RemovesTheStagedLogToo(t *testing.T) {
	dbPath, _ := refuseFixture(t)
	ok, err := CancelPendingRestore(dbPath)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	for _, sfx := range []string{"", "-wal", "-shm"} {
		if fileExists(PendingRestorePath(dbPath) + sfx) {
			t.Errorf("%s survived the cancel", PendingRestorePath(dbPath)+sfx)
		}
	}
	good := filepath.Join(t.TempDir(), "good.db")
	migratedDB(t, good, "from-backup")
	stage(t, dbPath, good)
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "from-backup" {
		t.Errorf("a good restore after a cancel was refused: marker %q", got)
	}
}

func TestCancelPendingRestore_NothingStagedKeepsAStrayLog(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	wal := PendingRestorePath(dbPath) + "-wal"
	if err := os.WriteFile(wal, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	ok, err := CancelPendingRestore(dbPath)
	if err != nil || ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if b, _ := os.ReadFile(dbPath + RestoreOrphanedLogSuffix); string(b) != "keep" {
		t.Errorf("stray log not kept: %q", b)
	}
}
