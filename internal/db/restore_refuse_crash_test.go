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

type refuseState struct {
	dbPath     string
	live       []byte
	stagedMain []byte
	stagedWAL  []byte
	earlier    bool
}

const (
	oldFailedMain = "OLD-FAILED-MAIN"
	oldFailedWAL  = "OLD-FAILED-WAL"
)

func refuseFixture(t *testing.T) (dbPath string, live []byte) {
	st := refuseFixtureWith(t, false)
	return st.dbPath, st.live
}

func refuseFixtureWith(t *testing.T, earlier bool) refuseState {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live-data")
	stageWithWAL(t, dbPath)
	live, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	st := refuseState{dbPath: dbPath, live: live, earlier: earlier}
	st.stagedMain, _ = os.ReadFile(PendingRestorePath(dbPath))
	st.stagedWAL, _ = os.ReadFile(PendingRestorePath(dbPath) + "-wal")
	if earlier {
		failed := dbPath + RestoreFailedSuffix
		if err := os.WriteFile(failed, []byte(oldFailedMain), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(failed+"-wal", []byte(oldFailedWAL), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// logsKeepTheirBytesAndOwners fails when a log's bytes are gone, or when a
// failed-wal sits beside a failed file it does not belong to (matched by
// content: the staged log goes with the staged main file, the earlier one with
// the earlier main file).
func logsKeepTheirBytesAndOwners(t *testing.T, st refuseState, when string) {
	t.Helper()
	dir := filepath.Dir(st.dbPath)
	entries, _ := os.ReadDir(dir)
	found := map[string]bool{}
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, "-wal") && !strings.Contains(n, "orphaned-log") {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(dir, n))
		found[string(b)] = true
	}
	if !found[string(st.stagedWAL)] {
		t.Errorf("%s: the staged log's bytes are gone", when)
	}
	if st.earlier && !found[oldFailedWAL] {
		t.Errorf("%s: the earlier failed log's bytes are gone", when)
	}
	failed := st.dbPath + RestoreFailedSuffix
	if wal, err := os.ReadFile(failed + "-wal"); err == nil {
		main, _ := os.ReadFile(failed)
		switch {
		case string(main) == string(st.stagedMain) && string(wal) != string(st.stagedWAL):
			t.Errorf("%s: the staged file has a foreign log beside it", when)
		case string(main) == oldFailedMain && string(wal) != oldFailedWAL:
			t.Errorf("%s: the earlier failed file has a foreign log beside it", when)
		}
	}
}

// A kill at any file operation of a start that refuses a staged file with a
// log must never let a later start install that file without its log, must
// leave no log beside a file that is not its own, and must leave the way clear
// for a good restore.
func TestApplyPendingRestore_KillAtEverySeamWhileRefusingALogNeverInstallsTheFile(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		t.Run(map[bool]string{false: "first refusal", true: "earlier failed set present"}[earlier], func(t *testing.T) {
			killAtEverySeam(t, earlier)
		})
	}
}

func killAtEverySeam(t *testing.T, earlier bool) {
	injectCrash(t, 0)
	probe := refuseFixtureWith(t, earlier).dbPath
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
		st := refuseFixtureWith(t, earlier)
		dbPath, live := st.dbPath, st.live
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
			logsKeepTheirBytesAndOwners(t, st, "after restart")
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
		logsKeepTheirBytesAndOwners(t, st, "after the good restore")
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

// A move that fails leaves the earlier failed file as it was and the staged
// pair together. The earlier failed log is kept, set aside before the move.
func TestRefusePending_FailedMoveKeepsTheEarlierFailedFileAndAllLogBytes(t *testing.T) {
	st := refuseFixtureWith(t, true)
	dbPath := st.dbPath
	failed := dbPath + RestoreFailedSuffix
	renameFile = func(from, to string) error {
		if from == PendingRestorePath(dbPath) {
			return &fs.PathError{Op: "rename", Path: from, Err: fs.ErrPermission}
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { renameFile = os.Rename })
	refusePending(dbPath, PendingRestorePath(dbPath), os.ErrInvalid)
	renameFile = os.Rename

	if b, _ := os.ReadFile(failed); string(b) != oldFailedMain {
		t.Errorf("earlier failed file = %q", b)
	}
	if !fileExists(PendingRestorePath(dbPath)) || !fileExists(PendingRestorePath(dbPath)+"-wal") {
		t.Error("the pair did not stay together")
	}
	if b, _ := os.ReadFile(dbPath + RestoreOrphanedLogSuffix); string(b) != oldFailedWAL {
		t.Errorf("earlier failed log not kept: %q", b)
	}
}

func TestApplyPendingRestore_FailedLogWithNoFailedFileIsSetAside(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bindery.db")
	migratedDB(t, dbPath, "live-data")
	if err := os.WriteFile(dbPath+RestoreFailedSuffix+"-wal", []byte("lone"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if fileExists(dbPath + RestoreFailedSuffix + "-wal") {
		t.Error("lone failed log stayed")
	}
	if b, _ := os.ReadFile(dbPath + RestoreOrphanedLogSuffix); string(b) != "lone" {
		t.Errorf("not kept: %q", b)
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
