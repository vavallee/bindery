package db

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// crashSignal is what the injected file operations panic with to stand for a
// kill: nothing after that operation runs.
type crashSignal struct{}

// injectCrash makes the at-th rename or remove (counted together, 1 based) of
// ApplyPendingRestore not happen and end the call, as a kill would. at 0 only
// counts. The returned pointer holds the number of operations seen.
func injectCrash(t *testing.T, at int) *int {
	t.Helper()
	ops := new(int)
	origLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(origLog) })
	origRename, origRemove := os.Rename, os.Remove
	writeFile = func(name string, data []byte, perm os.FileMode) error {
		*ops++
		if *ops == at {
			panic(crashSignal{})
		}
		return os.WriteFile(name, data, perm)
	}
	renameFile = func(a, b string) error {
		*ops++
		if *ops == at {
			panic(crashSignal{})
		}
		return origRename(a, b)
	}
	removeFile = func(a string) error {
		*ops++
		if *ops == at {
			panic(crashSignal{})
		}
		return origRemove(a)
	}
	t.Cleanup(func() { renameFile, removeFile, statFile, writeFile = os.Rename, os.Remove, os.Stat, os.WriteFile })
	return ops
}

// injectFailure makes the at-th rename or remove return an error and lets every
// other one through, as a full disk or a permission error would.
func injectFailure(t *testing.T, at int) {
	t.Helper()
	n := 0
	renameFile = func(a, b string) error {
		n++
		if n == at {
			return errors.New("injected failure")
		}
		return os.Rename(a, b)
	}
	removeFile = func(a string) error {
		n++
		if n == at {
			return errors.New("injected failure")
		}
		return os.Remove(a)
	}
	writeFile = func(name string, data []byte, perm os.FileMode) error {
		n++
		if n == at {
			return errors.New("injected failure")
		}
		return os.WriteFile(name, data, perm)
	}
	t.Cleanup(func() { renameFile, removeFile, statFile, writeFile = os.Rename, os.Remove, os.Stat, os.WriteFile })
}

// applyOnce runs ApplyPendingRestore and reports whether the injected crash hit.
func applyOnce(dbPath string) (crashed bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(crashSignal); !ok {
				panic(r)
			}
			crashed = true
		}
	}()
	err = ApplyPendingRestore(dbPath)
	return false, err
}

// generation tags: a main file holds "MAIN-<tag>" and its log "WAL-<tag>".
func writeGen(t *testing.T, path, tag string, withWAL bool) {
	t.Helper()
	if err := os.WriteFile(path, []byte("MAIN-"+tag), 0o600); err != nil {
		t.Fatal(err)
	}
	if withWAL {
		if err := os.WriteFile(path+"-wal", []byte("WAL-"+tag), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func slurp(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return string(b), true
}

var (
	stagedOnce  sync.Once
	stagedBytes []byte
)

// stagedFileBytes is a migrated database, built once because the tests below
// make thousands of copies of it.
func stagedFileBytes(t *testing.T) []byte {
	t.Helper()
	stagedOnce.Do(func() {
		p := filepath.Join(t.TempDir(), "staged.db")
		migratedDB(t, p, "staged")
		stagedBytes, _ = os.ReadFile(p)
	})
	if stagedBytes == nil {
		t.Fatal("could not build the staged file")
	}
	return stagedBytes
}

// crashCases are the kept generations present when the restore starts.
var crashCases = []struct {
	name       string
	pre, older bool
}{{"first restore", false, false}, {"one kept generation", true, false}, {"two kept generations", true, true}}

// crashFixture is a database directory with a live database, optionally the
// two kept generations, and a valid staged restore.
type crashFixture struct {
	dir    string
	dbPath string
	staged []byte
	pre    bool
	older  bool
}

func newCrashFixture(t *testing.T, pre, older bool) crashFixture {
	t.Helper()
	dir, err := os.MkdirTemp("", "bindery-crash-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := crashFixture{dir: dir, dbPath: filepath.Join(dir, "bindery.db"), pre: pre, older: older}
	writeGen(t, f.dbPath, "LIVE", true)
	if err := os.WriteFile(f.dbPath+"-shm", []byte("SHM"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pre {
		writeGen(t, f.dbPath+PreRestoreSuffix, "PRE", true)
	}
	if older {
		writeGen(t, f.dbPath+PreRestoreSuffix+".1", "OLD", true)
	}
	f.staged = stagedFileBytes(t)
	if err := os.WriteFile(PendingRestorePath(f.dbPath), f.staged, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingRestoreMeta(f.dbPath, "good.db", time.Now()); err != nil {
		t.Fatal(err)
	}
	return f
}

// checkNoStrayLogs fails when a log has no main file beside it, or belongs to
// another main file than the one it sits beside.
func checkNoStrayLogs(t *testing.T, f crashFixture, when string) {
	t.Helper()
	for _, name := range []string{"", PreRestoreSuffix, PreRestoreSuffix + ".1"} {
		main := f.dbPath + name
		wal, hasWAL := slurp(main + "-wal")
		body, hasMain := slurp(main)
		switch {
		case hasWAL && !hasMain:
			t.Errorf("%s: %s-wal has no main file beside it", when, filepath.Base(main))
		case hasWAL && !bytes.Equal([]byte(body), f.staged) && strings.TrimPrefix(body, "MAIN-") != strings.TrimPrefix(wal, "WAL-"):
			t.Errorf("%s: %s holds %q beside the log %q of another file", when, filepath.Base(main), body, wal)
		case hasWAL && bytes.Equal([]byte(body), f.staged):
			t.Errorf("%s: the restored database has a log beside it: %q", when, wal)
		}
	}
}

// pairExists reports whether a main file holding MAIN-<tag> sits with WAL-<tag>
// beside it, under any of the three names.
func pairExists(f crashFixture, tag string) bool {
	for _, name := range []string{"", PreRestoreSuffix, PreRestoreSuffix + ".1"} {
		body, ok := slurp(f.dbPath + name)
		wal, hasWAL := slurp(f.dbPath + name + "-wal")
		if ok && body == "MAIN-"+tag && hasWAL && wal == "WAL-"+tag {
			return true
		}
	}
	return false
}

// checkApplied is the state after a restore that ran to the end.
func checkApplied(t *testing.T, f crashFixture, when string) {
	t.Helper()
	if body, ok := slurp(f.dbPath); !ok || body != string(f.staged) {
		t.Errorf("%s: the live database is not the staged one (present %v)", when, ok)
	}
	if body, _ := slurp(f.dbPath + PreRestoreSuffix); body != "MAIN-LIVE" {
		t.Errorf("%s: %s holds %q, want the replaced database", when, PreRestoreSuffix, body)
	}
	if wal, _ := slurp(f.dbPath + PreRestoreSuffix + "-wal"); wal != "WAL-LIVE" {
		t.Errorf("%s: the replaced database's log is %q", when, wal)
	}
	if f.pre {
		body, _ := slurp(f.dbPath + PreRestoreSuffix + ".1")
		wal, _ := slurp(f.dbPath + PreRestoreSuffix + ".1-wal")
		if body != "MAIN-PRE" || wal != "WAL-PRE" {
			t.Errorf("%s: the second generation is %q with log %q, want the previous kept copy", when, body, wal)
		}
	}
	for _, p := range []string{"-wal", "-shm", PreRestoreSuffix + "-shm", PreRestoreSuffix + RotatingSuffix} {
		if _, err := os.Stat(f.dbPath + p); err == nil {
			t.Errorf("%s: %s was left behind", when, p)
		}
	}
	checkNoStrayLogs(t, f, when)
}

// A kill at any file operation, followed by a restart, must end with the
// restore applied and every generation beside its own log. The restart may
// itself be killed once, at any operation.
func TestApplyPendingRestore_CrashAtEveryStepEndsAppliedAndPaired(t *testing.T) {
	for _, c := range crashCases {
		t.Run(c.name, func(t *testing.T) {
			probe := newCrashFixture(t, c.pre, c.older)
			ops := injectCrash(t, 0)
			if _, err := applyOnce(probe.dbPath); err != nil {
				t.Fatal(err)
			}
			total := *ops
			if total < 3 {
				t.Fatalf("only %d operations counted", total)
			}
			for first := 1; first <= total; first++ {
				for second := 0; second <= total; second++ {
					f := newCrashFixture(t, c.pre, c.older)
					when := fmt.Sprintf("killed at operation %d, restart killed at %d", first, second)
					injectCrash(t, first)
					if crashed, err := applyOnce(f.dbPath); err != nil || !crashed {
						t.Fatalf("%s: crashed=%v err=%v", when, crashed, err)
					}
					if second > 0 {
						injectCrash(t, second)
						if _, err := applyOnce(f.dbPath); err != nil {
							t.Fatalf("%s: first restart returned %v", when, err)
						}
					}
					injectCrash(t, 0)
					if _, err := applyOnce(f.dbPath); err != nil {
						t.Fatalf("%s: the final restart returned %v", when, err)
					}
					checkApplied(t, f, when)
					_ = os.RemoveAll(f.dir)
				}
			}
		})
	}
}

// The same kills, but the restart refuses the staged file (its note has
// expired by then). The restore does not happen; the live database must be the
// one that was live, with its own log, and no kept copy may be lost.
func TestApplyPendingRestore_CrashThenRefusedRestartKeepsEveryDatabase(t *testing.T) {
	for _, c := range crashCases {
		t.Run(c.name, func(t *testing.T) {
			probe := newCrashFixture(t, c.pre, c.older)
			ops := injectCrash(t, 0)
			if _, err := applyOnce(probe.dbPath); err != nil {
				t.Fatal(err)
			}
			for at := 1; at <= *ops; at++ {
				f := newCrashFixture(t, c.pre, c.older)
				when := fmt.Sprintf("killed at operation %d, expired at restart", at)
				injectCrash(t, at)
				if crashed, err := applyOnce(f.dbPath); err != nil || !crashed {
					t.Fatalf("%s: crashed=%v err=%v", when, crashed, err)
				}
				orig := pendingNow
				pendingNow = func() time.Time { return time.Now().Add(MaxPendingRestoreAge + 24*time.Hour) }
				injectCrash(t, 0)
				_, err := applyOnce(f.dbPath)
				pendingNow = orig
				if err != nil {
					t.Fatalf("%s: restart returned %v", when, err)
				}
				if body, ok := slurp(f.dbPath); !ok || body != "MAIN-LIVE" {
					t.Fatalf("%s: live database is %q (present %v), want the one that was live", when, body, ok)
				}
				if wal, _ := slurp(f.dbPath + "-wal"); wal != "WAL-LIVE" {
					t.Errorf("%s: live log is %q", when, wal)
				}
				if c.pre && !pairExists(f, "PRE") {
					t.Errorf("%s: the kept copy PRE was lost or separated from its log", when)
				}
				checkNoStrayLogs(t, f, when)
				_ = os.RemoveAll(f.dir)
			}
		})
	}
}

// A restore interrupted between setting the live database aside and renaming
// the staged file in leaves no live database. These are the ways the restart
// can then go; none may end with an empty database.
func interrupted(t *testing.T, withOlder bool) (dbPath, dir string) {
	t.Helper()
	dir = t.TempDir()
	dbPath = filepath.Join(dir, "bindery.db")
	writeGen(t, dbPath+PreRestoreSuffix, "LIVE", true) // the live pair, set aside
	if withOlder {
		writeGen(t, dbPath+PreRestoreSuffix+".1", "OLD", true)
	}
	return dbPath, dir
}

func TestApplyPendingRestore_LiveMissingWithExpiredNoteGivesTheDatabaseBack(t *testing.T) {
	dbPath, dir := interrupted(t, false)
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "staged")
	stageWithMeta(t, dbPath, good, time.Now().Add(-MaxPendingRestoreAge-time.Hour))
	if err := os.WriteFile(dbPath+"-shm", []byte("SHM"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if fileExists(dbPath + "-shm") {
		t.Error("the shared memory file of the interrupted restore was left beside the live database")
	}
	if body, ok := slurp(dbPath); !ok || body != "MAIN-LIVE" {
		t.Fatalf("live database = %q (present %v), want the set aside one back", body, ok)
	}
	if wal, _ := slurp(dbPath + "-wal"); wal != "WAL-LIVE" {
		t.Errorf("live log = %q", wal)
	}
	if _, err := os.Stat(dbPath + RestoreFailedSuffix); err != nil {
		t.Errorf("the expired file was not parked: %v", err)
	}
}

func TestApplyPendingRestore_LiveMissingWithRefusedStagedFileGivesTheDatabaseBack(t *testing.T) {
	cases := map[string]func(t *testing.T, dbPath, good string){
		"log beside it": func(t *testing.T, dbPath, good string) {
			stage(t, dbPath, good)
			if err := os.WriteFile(PendingRestorePath(dbPath)+"-wal", []byte("frames"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"dated in the future": func(t *testing.T, dbPath, good string) {
			stageWithMeta(t, dbPath, good, time.Now().Add(48*time.Hour))
		},
		"not a database": func(t *testing.T, dbPath, good string) {
			if err := os.WriteFile(PendingRestorePath(dbPath), []byte("not sqlite at all"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			dbPath, dir := interrupted(t, true)
			good := filepath.Join(dir, "good.db")
			migratedDB(t, good, "staged")
			setup(t, dbPath, good)
			if err := ApplyPendingRestore(dbPath); err != nil {
				t.Fatal(err)
			}
			if body, ok := slurp(dbPath); !ok || body != "MAIN-LIVE" {
				t.Fatalf("live database = %q (present %v)", body, ok)
			}
			if wal, _ := slurp(dbPath + "-wal"); wal != "WAL-LIVE" {
				t.Errorf("live log = %q", wal)
			}
			if body, _ := slurp(dbPath + PreRestoreSuffix + ".1"); body != "MAIN-OLD" {
				t.Errorf("older generation = %q, want it untouched", body)
			}
		})
	}
}

func TestApplyPendingRestore_LiveMissingWithValidStagedFileFinishesAndKeepsGenerations(t *testing.T) {
	dbPath, dir := interrupted(t, true)
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "staged")
	stageWithMeta(t, dbPath, good, time.Now())
	// The crash left the live log beside the absent live file.
	if err := os.Rename(dbPath+PreRestoreSuffix+"-wal", dbPath+"-wal"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+"-shm", []byte("SHM"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "staged" {
		t.Errorf("live marker = %q", got)
	}
	if body, _ := slurp(dbPath + PreRestoreSuffix); body != "MAIN-LIVE" {
		t.Errorf("kept copy = %q", body)
	}
	if wal, _ := slurp(dbPath + PreRestoreSuffix + "-wal"); wal != "WAL-LIVE" {
		t.Errorf("kept log = %q, want the log that sat beside the live file", wal)
	}
	if body, _ := slurp(dbPath + PreRestoreSuffix + ".1"); body != "MAIN-OLD" {
		t.Errorf("older generation = %q", body)
	}
	for _, p := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(dbPath + p); err == nil {
			t.Errorf("%s left beside the restored database", p)
		}
	}
}

func TestApplyPendingRestore_LiveMissingWithNoStagedFileRefusesAndTouchesNothing(t *testing.T) {
	dbPath, _ := interrupted(t, true)
	err := ApplyPendingRestore(dbPath)
	if err == nil {
		t.Fatal("expected an error: the live database is missing and a kept copy exists")
	}
	if !strings.Contains(err.Error(), dbPath+PreRestoreSuffix) {
		t.Errorf("the error does not name the kept file: %v", err)
	}
	if _, serr := os.Stat(dbPath); serr == nil {
		t.Error("a live database was created")
	}
	if body, _ := slurp(dbPath + PreRestoreSuffix); body != "MAIN-LIVE" {
		t.Errorf("kept copy = %q", body)
	}
	if body, _ := slurp(dbPath + PreRestoreSuffix + ".1"); body != "MAIN-OLD" {
		t.Errorf("older copy = %q", body)
	}
}

func TestOpen_LiveMissingWithAKeptCopyDoesNotCreateAnEmptyDatabase(t *testing.T) {
	dbPath, _ := interrupted(t, false)
	d, err := Open(dbPath)
	if err == nil {
		d.Close()
		t.Fatal("Open succeeded on a missing database beside a kept copy")
	}
	if _, serr := os.Stat(dbPath); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("Open left %s behind (%v)", dbPath, serr)
	}
}

// Two logs and one missing database: Bindery cannot tell which one belongs to
// the kept file, so it stops and touches nothing.
func TestApplyPendingRestore_LiveMissingWithTwoLogsRefusesAndTouchesNothing(t *testing.T) {
	dbPath, dir := interrupted(t, false)
	if err := os.WriteFile(dbPath+"-wal", []byte("WAL-OTHER"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "staged")
	stageWithMeta(t, dbPath, good, time.Now())
	err := ApplyPendingRestore(dbPath)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), dbPath+PreRestoreSuffix+"-wal") || !strings.Contains(err.Error(), dbPath+"-wal") {
		t.Errorf("the error does not name both logs: %v", err)
	}
	for path, want := range map[string]string{dbPath + "-wal": "WAL-OTHER", dbPath + PreRestoreSuffix + "-wal": "WAL-LIVE", dbPath + PreRestoreSuffix: "MAIN-LIVE"} {
		if got, _ := slurp(path); got != want {
			t.Errorf("%s = %q, want %q", filepath.Base(path), got, want)
		}
	}
	if fileExists(dbPath) {
		t.Error("a live database appeared")
	}
}

// A kept log with no kept file beside it, and nothing older to pair it with, is
// not guessed at.
func TestApplyPendingRestore_KeptLogWithNoFileAndNoOlderCopyRefuses(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	writeGen(t, dbPath, "LIVE", true)
	if err := os.WriteFile(dbPath+PreRestoreSuffix+"-wal", []byte("WAL-?"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := ApplyPendingRestore(dbPath)
	if err == nil || !strings.Contains(err.Error(), dbPath+PreRestoreSuffix+"-wal") {
		t.Fatalf("error = %v, want one naming the log", err)
	}
	if got, _ := slurp(dbPath + PreRestoreSuffix + "-wal"); got != "WAL-?" {
		t.Errorf("the log was changed: %q", got)
	}
}

// No database, no kept copy, a log left by an earlier crash and a staged file:
// the log must not end up beside the restored database, and it is kept.
func TestApplyPendingRestore_StrayLogWithNoDatabaseIsSetAsideNotReplayed(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	if err := os.WriteFile(dbPath+"-wal", []byte("WAL-STRAY"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "staged")
	stageWithMeta(t, dbPath, good, time.Now())
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "staged" {
		t.Errorf("live marker = %q", got)
	}
	if fileExists(dbPath + "-wal") {
		t.Error("the stray log sits beside the restored database")
	}
	if got, _ := slurp(dbPath + ".orphan-wal"); got != "WAL-STRAY" {
		t.Errorf("the stray log was not kept: %q", got)
	}
}

// A kill between moving the kept copy to .1 and moving its log leaves the log
// beside no file. After the restart the log is beside the copy it came from.
func TestApplyPendingRestore_KeptLogLeftBehindByRotationGoesToItsOwnFile(t *testing.T) {
	f := newCrashFixture(t, true, true)
	// Operations: marker, 3 removes of older, rename pre to older (5th), its log (6th).
	injectCrash(t, 6)
	if crashed, err := applyOnce(f.dbPath); err != nil || !crashed {
		t.Fatalf("crashed=%v err=%v", crashed, err)
	}
	if body, _ := slurp(f.dbPath + PreRestoreSuffix + ".1"); body != "MAIN-PRE" {
		t.Fatalf("setup: older copy = %q, the kill is not where this test assumes", body)
	}
	if got, _ := slurp(f.dbPath + PreRestoreSuffix + "-wal"); got != "WAL-PRE" {
		t.Fatalf("setup: the log is %q, not left behind", got)
	}
	injectCrash(t, 0)
	if err := ApplyPendingRestore(f.dbPath); err != nil {
		t.Fatal(err)
	}
	checkApplied(t, f, "after the kill between the main file and its log")
}

// Only the older generation is left: not a state a kill produces, so Bindery
// stops rather than start empty beside it.
func TestApplyPendingRestore_LiveMissingWithOnlyTheOlderCopyRefuses(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	writeGen(t, dbPath+PreRestoreSuffix+".1", "OLD", true)
	err := ApplyPendingRestore(dbPath)
	if err == nil || !strings.Contains(err.Error(), dbPath+PreRestoreSuffix+".1") {
		t.Fatalf("error = %v, want one naming the older copy", err)
	}
	if fileExists(dbPath) {
		t.Error("a live database was created")
	}
}

// A directory at the staged name is not a staged restore, so there is nothing
// to finish and the kept copy stays where it is.
func TestApplyPendingRestore_LiveMissingWithADirectoryAsStagedFileRefuses(t *testing.T) {
	dbPath, _ := interrupted(t, false)
	if err := os.Mkdir(PendingRestorePath(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err == nil {
		t.Fatal("expected an error")
	}
	if fileExists(dbPath) {
		t.Error("a live database was created")
	}
	if body, _ := slurp(dbPath + PreRestoreSuffix); body != "MAIN-LIVE" {
		t.Errorf("kept copy = %q", body)
	}
}

// A rename or remove that fails (not a kill) must stop the restore without
// losing anything, and the next start must finish it.
func TestApplyPendingRestore_FailedFileOperationStopsSafelyAndTheNextStartFinishes(t *testing.T) {
	for _, c := range crashCases {
		t.Run(c.name, func(t *testing.T) {
			probe := newCrashFixture(t, c.pre, c.older)
			ops := injectCrash(t, 0)
			if _, err := applyOnce(probe.dbPath); err != nil {
				t.Fatal(err)
			}
			for at := 1; at <= *ops; at++ {
				f := newCrashFixture(t, c.pre, c.older)
				when := fmt.Sprintf("operation %d failed", at)
				injectFailure(t, at)
				_, _ = applyOnce(f.dbPath)
				injectCrash(t, 0)
				if _, err := applyOnce(f.dbPath); err != nil {
					t.Fatalf("%s: the next start returned %v", when, err)
				}
				checkApplied(t, f, when)
				_ = os.RemoveAll(f.dir)
			}
		})
	}
}

// snapshot is every file under dir with its content.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		out[e.Name()] = string(b)
	}
	return out
}

// lastFailedStat is the path whose stat failStatAt made fail.
var lastFailedStat string

// failStatAt makes the at-th stat through statFile fail with an error that is
// not "does not exist", as a network file system can, and counts the calls.
func failStatAt(t *testing.T, at int) *int {
	t.Helper()
	calls := new(int)
	lastFailedStat = ""
	statFile = func(name string) (fs.FileInfo, error) {
		*calls++
		if *calls == at {
			lastFailedStat = name
			return nil, &fs.PathError{Op: "stat", Path: name, Err: errors.New("input/output error")}
		}
		return os.Stat(name)
	}
	t.Cleanup(func() { statFile = os.Stat })
	return calls
}

// recoveryStats is how many stats recoverInterruptedRestore makes; a failure in
// one of those must leave the directory exactly as it was.
const recoveryStats = 8

// A stat that fails for any reason but "does not exist" says nothing about
// whether the file is there. Treating it as missing let a staged file replace a
// live database that was never kept, and let a kept copy be renamed over a
// live one. Every stat of the restore path must stop the start with an error and
// move nothing.
func TestApplyPendingRestore_StatErrorStopsTheStartBeforeAnythingMoves(t *testing.T) {
	setups := map[string]func(t *testing.T) crashFixture{
		"live and one kept generation": func(t *testing.T) crashFixture { return newCrashFixture(t, true, false) },
		"live and two generations":     func(t *testing.T) crashFixture { return newCrashFixture(t, true, true) },
		"first restore":                func(t *testing.T) crashFixture { return newCrashFixture(t, false, false) },
		"interrupted after rotation": func(t *testing.T) crashFixture {
			f := newCrashFixture(t, true, true)
			injectCrash(t, 6) // kept moved to older, its log not yet
			if crashed, err := applyOnce(f.dbPath); err != nil || !crashed {
				t.Fatalf("crashed=%v err=%v", crashed, err)
			}
			return f
		},
		"interrupted after the live file was set aside": func(t *testing.T) crashFixture {
			f := newCrashFixture(t, false, false)
			injectCrash(t, 1)
			if crashed, err := applyOnce(f.dbPath); err != nil || !crashed {
				t.Fatalf("crashed=%v err=%v", crashed, err)
			}
			return f
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			var f crashFixture
			injectCrash(t, 0)
			calls := failStatAt(t, 0)
			probe := setup(t)
			*calls = 0
			if _, err := applyOnce(probe.dbPath); err != nil {
				t.Fatal(err)
			}
			total := *calls
			if total == 0 {
				t.Fatal("no stat went through statFile")
			}
			for at := 1; at <= total; at++ {
				f = setup(t)
				before := snapshot(t, f.dir)
				failStatAt(t, at)
				_, err := applyOnce(f.dbPath)
				if err == nil {
					// Only the staged file's own log may end in a refusal instead of
					// an error. Every other stat, the recovery probes above all, must
					// stop the start with an error.
					if lastFailedStat != PendingRestorePath(f.dbPath)+"-wal" {
						t.Fatalf("stat %d of %d (%s) failed and the start went on", at, total, filepath.Base(lastFailedStat))
					}
					// The refusal moves the staged file to the failed name, drops its
					// note and the pending name, and changes nothing else.
					// Recovery of an interrupted earlier restore has already run by then and
					// may have finished it, so the baseline is a fixture that went through
					// recovery alone, with no failing stat.
					live := filepath.Base(f.dbPath)
					statFile = os.Stat
					control := setup(t)
					if err := recoverInterruptedRestore(control.dbPath); err != nil {
						t.Fatal(err)
					}
					want := snapshot(t, control.dir)
					_ = os.RemoveAll(control.dir)
					delete(want, filepath.Base(PendingRestorePath(f.dbPath)))
					delete(want, filepath.Base(pendingMetaPath(f.dbPath)))
					delete(want, filepath.Base(PendingRestorePath(f.dbPath))+"-wal")
					delete(want, filepath.Base(PendingRestorePath(f.dbPath))+"-shm")
					want[live+RestoreFailedSuffix] = string(f.staged)
					after := snapshot(t, f.dir)
					for n, c := range want {
						if got, ok := after[n]; !ok || got != c {
							t.Errorf("stat %d: %s is %q, want %q", at, n, got, c)
						}
					}
					for n := range after {
						if _, ok := want[n]; !ok {
							t.Errorf("stat %d: %s appeared", at, n)
						}
					}
					_ = os.RemoveAll(f.dir)
					continue
				}
				if !strings.Contains(err.Error(), "input/output error") {
					t.Errorf("stat %d: the error does not carry the cause: %v", at, err)
				}
				after := snapshot(t, f.dir)
				if at <= recoveryStats {
					for n, c := range before {
						if after[n] != c {
							t.Errorf("stat %d: %s changed or went missing before the start stopped", at, n)
						}
					}
					for n := range after {
						if _, ok := before[n]; !ok {
							t.Errorf("stat %d: %s appeared before the start stopped", at, n)
						}
					}
				} else {
					// Recovery may already have moved a log beside its own file; nothing
					// may be lost.
					held := map[string]bool{}
					for _, c := range after {
						held[c] = true
					}
					for n, c := range before {
						if c != "" && !held[c] {
							t.Errorf("stat %d: the content of %s is gone", at, n)
						}
					}
				}
				_ = os.RemoveAll(f.dir)
			}
		})
	}
}

// db-check and db-repair open the database without ApplyPendingRestore. With
// the live file missing beside a kept copy they must stop, not create an empty
// database that the next normal start would then take for the real one.
func TestOpenForMaintenance_LiveMissingBesideAKeptCopyCreatesNothing(t *testing.T) {
	dbPath, _ := interrupted(t, false)
	d, err := OpenForMaintenance(context.Background(), dbPath)
	if err == nil {
		d.Close()
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), dbPath+PreRestoreSuffix) {
		t.Errorf("the error does not name the kept file: %v", err)
	}
	if fileExists(dbPath) {
		t.Error("an empty database was created")
	}
}

// A lone .pre-restore-wal is paired with .pre-restore.1 only after the kill the
// rotation can suffer, which leaves a marker. Without it (an undo done by hand
// that left the log behind) the start refuses and keeps everything.
func TestApplyPendingRestore_LoneKeptLogWithoutTheRotationMarkerIsNotPaired(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	writeGen(t, dbPath, "LIVE", true)
	writeGen(t, dbPath+PreRestoreSuffix+".1", "OLD", false)
	if err := os.WriteFile(dbPath+PreRestoreSuffix+"-wal", []byte("WAL-LEFTOVER"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, dir)
	err := ApplyPendingRestore(dbPath)
	if err == nil || !strings.Contains(err.Error(), dbPath+PreRestoreSuffix+"-wal") {
		t.Fatalf("error = %v, want one naming the log", err)
	}
	after := snapshot(t, dir)
	if len(after) != len(before) {
		t.Errorf("files changed: before %v after %v", before, after)
	}
	for n, c := range before {
		if after[n] != c {
			t.Errorf("%s changed", n)
		}
	}
}

// With the marker, an older copy that already has a log of its own is not
// given a second one: the start refuses.
func TestApplyPendingRestore_RotationMarkerDoesNotOverwriteTheOlderCopysLog(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	writeGen(t, dbPath, "LIVE", true)
	writeGen(t, dbPath+PreRestoreSuffix+".1", "OLD", true)
	if err := os.WriteFile(dbPath+PreRestoreSuffix+"-wal", []byte("WAL-LEFTOVER"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+PreRestoreSuffix+RotatingSuffix, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err == nil {
		t.Fatal("expected an error")
	}
	if got, _ := slurp(dbPath + PreRestoreSuffix + ".1-wal"); got != "WAL-OLD" {
		t.Errorf("the older copy's log = %q", got)
	}
	if got, _ := slurp(dbPath + PreRestoreSuffix + "-wal"); got != "WAL-LEFTOVER" {
		t.Errorf("the lone log = %q", got)
	}
}

// A marker left by a rotation that did not finish (killed after it was written,
// then a start that refused the staged file) must not outlive that start while
// .pre-restore is whole. Otherwise a later hand made undo that removes only
// .pre-restore leaves a lone log that the marker would let the start pair with
// .pre-restore.1, a log beside a file it did not come from.
func TestApplyPendingRestore_StaleRotationMarkerDoesNotPairALogAfterAHandMadeUndo(t *testing.T) {
	f := newCrashFixture(t, true, true)
	injectCrash(t, 2) // the marker is written (operation 1); nothing else happened
	if crashed, err := applyOnce(f.dbPath); err != nil || !crashed {
		t.Fatalf("crashed=%v err=%v", crashed, err)
	}
	marker := f.dbPath + PreRestoreSuffix + RotatingSuffix
	if !fileExists(marker) {
		t.Fatal("setup: the marker was not left behind")
	}
	// A start that refuses the staged file.
	orig := pendingNow
	pendingNow = func() time.Time { return time.Now().Add(MaxPendingRestoreAge + 24*time.Hour) }
	injectCrash(t, 0)
	_, err := applyOnce(f.dbPath)
	pendingNow = orig
	if err != nil {
		t.Fatal(err)
	}
	if fileExists(marker) {
		t.Fatal("the marker outlived a start while .pre-restore was whole")
	}
	// The undo by hand that removes only the main file of .pre-restore.
	if err := os.Remove(f.dbPath + PreRestoreSuffix); err != nil {
		t.Fatal(err)
	}
	err = ApplyPendingRestore(f.dbPath)
	if err == nil {
		t.Fatal("the lone log was paired with the older copy")
	}
	if got, _ := slurp(f.dbPath + PreRestoreSuffix + ".1-wal"); got != "WAL-OLD" {
		t.Errorf("the older copy's log = %q", got)
	}
}

// A marker that cannot be written (no free inode or directory entry) stops the
// restore before anything moves: the live database stays live, every kept copy
// stays where it is, and the staged file stays pending.
func TestApplyPendingRestore_FailedMarkerWriteMovesNothing(t *testing.T) {
	f := newCrashFixture(t, true, true)
	before := snapshot(t, f.dir)
	writeFile = func(string, []byte, os.FileMode) error { return errors.New("no space left on device") }
	t.Cleanup(func() { writeFile = os.WriteFile })
	err := ApplyPendingRestore(f.dbPath)
	if err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Fatalf("error = %v", err)
	}
	after := snapshot(t, f.dir)
	if len(after) != len(before) {
		t.Errorf("files before %d, after %d", len(before), len(after))
	}
	for n, c := range before {
		if after[n] != c {
			t.Errorf("%s changed", n)
		}
	}
	// With room again, the next start finishes.
	writeFile = os.WriteFile
	if err := ApplyPendingRestore(f.dbPath); err != nil {
		t.Fatal(err)
	}
	checkApplied(t, f, "after the marker could be written")
}

func TestOpenForMaintenance_StatErrorCreatesNothing(t *testing.T) {
	for at := 1; at <= 3; at++ {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "bindery.db")
		failStatAt(t, at)
		d, err := OpenForMaintenance(context.Background(), dbPath)
		if err == nil {
			d.Close()
			t.Fatalf("stat %d failed and the open went on", at)
		}
		if !strings.Contains(err.Error(), "input/output error") {
			t.Errorf("stat %d: error does not carry the cause: %v", at, err)
		}
		if fileExists(dbPath) {
			t.Errorf("stat %d: a database was created", at)
		}
	}
}

func TestOpenForMaintenance_LiveMissingBesideOnlyTheOlderCopyRefuses(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	writeGen(t, dbPath+PreRestoreSuffix+".1", "OLD", true)
	d, err := OpenForMaintenance(context.Background(), dbPath)
	if err == nil {
		d.Close()
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), dbPath+PreRestoreSuffix+".1") {
		t.Errorf("the error does not name the older copy: %v", err)
	}
	if fileExists(dbPath) {
		t.Error("an empty database was created")
	}
}
