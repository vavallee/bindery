package db

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
)

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// recoverInterruptedRestore puts the files of a restore that a kill cut short
// back into a state ApplyPendingRestore and Open can act on. It runs before
// anything else on every start, and it moves files only; it never deletes one.
//
// setLiveAside makes three kinds of move, and a kill between two of them leaves
// a recognisable state:
//
//  1. Rotating the kept copy, main file first, then its log: a kill between the
//     two leaves <db>.pre-restore.1 with no log and <db>.pre-restore-wal beside
//     no main file. The log is moved to <db>.pre-restore.1-wal, where it belongs.
//  2. Setting the live database aside, main file first, then its log: a kill
//     between the two leaves no live database, <db>.pre-restore, and the live
//     log still at <db>-wal.
//  3. Moving the staged file in: a kill before it leaves no live database and
//     the staged file still pending.
//
// States 2 and 3 are the same as far as this function can tell: no live
// database, a kept copy. If a staged file is waiting, the kept copy is moved
// back (log first, so a kill during the move leaves state 2 again) and the
// normal path then decides about the staged file, applying or refusing it on
// its own rules. The user asked for that restore, but a refusal (expired note,
// log beside it, not a sound file) is the safety net working, and the database
// that was live is a correct place to stand while it does. If no staged file is
// waiting, the start is refused with a message naming the file: Bindery cannot
// tell a restore that was cut short from a database deleted on purpose, and
// creating an empty one over a possible copy of someone's library is the one
// outcome that cannot be undone.
func recoverInterruptedRestore(dbPath string) error {
	pre := dbPath + PreRestoreSuffix
	older := pre + ".1"

	// State 1.
	if !fileExists(pre) && fileExists(pre+"-wal") {
		if !fileExists(dbPath) || !fileExists(older) || fileExists(older+"-wal") {
			return fmt.Errorf("%q has no database file beside it and cannot be matched to %q; "+
				"Bindery will not guess which database it belongs to. Move it out of the data directory, or "+
				"rename it to the -wal of the file it came from, and start again", pre+"-wal", older)
		}
		if err := renameFile(pre+"-wal", older+"-wal"); err != nil {
			return fmt.Errorf("finish an interrupted restore: move %q beside %q: %w", pre+"-wal", older, err)
		}
		slog.Warn("finished an interrupted restore: moved a write ahead log beside the older kept copy",
			"log", older+"-wal", "database", older)
	}

	if fileExists(dbPath) {
		return nil
	}

	// No live database from here on.
	if !fileExists(pre) {
		if fileExists(older) {
			return missingLiveError(dbPath, older)
		}
		return nil
	}
	pending := PendingRestorePath(dbPath)
	if info, err := os.Stat(pending); err != nil || info.IsDir() {
		return missingLiveError(dbPath, pre)
	}

	// States 2 and 3: give the live database back.
	preWAL, liveWAL := pre+"-wal", dbPath+"-wal"
	if fileExists(preWAL) {
		if fileExists(liveWAL) {
			return fmt.Errorf("both %q and %q exist and the live database %q is missing; "+
				"Bindery will not choose between two logs. Keep the one that belongs to %q and start again",
				preWAL, liveWAL, dbPath, pre)
		}
		if err := renameFile(preWAL, liveWAL); err != nil {
			return fmt.Errorf("give back the live database: move %q to %q: %w", preWAL, liveWAL, err)
		}
	}
	if err := renameFile(pre, dbPath); err != nil {
		return fmt.Errorf("give back the live database: move %q to %q: %w", pre, dbPath, err)
	}
	for _, p := range []string{dbPath + "-shm", pre + "-shm"} {
		if err := removeFile(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("remove the shared memory file of an interrupted restore", "path", p, "error", err)
		}
	}
	slog.Warn("a restore was interrupted after the live database was set aside; the live database was put back and the staged restore will be checked again",
		"database", dbPath, "put_back_from", pre)
	return nil
}

func missingLiveError(dbPath, kept string) error {
	return fmt.Errorf("the database %q is missing but %q exists, which is a database set aside by a restore. "+
		"Bindery will not start an empty database beside it. If a restore was cut short, rename %q (and its -wal file) back to %q; "+
		"if you removed the database on purpose, rename or delete %q and start again",
		dbPath, kept, kept, dbPath, kept)
}
