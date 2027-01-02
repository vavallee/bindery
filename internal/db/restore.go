package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RestorePendingSuffix names the staging file a backup restore writes beside
// the live database. internal/api's restore handler copies the chosen backup
// to <dbPath>+RestorePendingSuffix; ApplyPendingRestore swaps it in on the
// next start, before anything opens the pool.
//
// The staging step exists because the obvious implementation is wrong in a
// way that is invisible until the next restart. Bindery runs SQLite in WAL
// mode (see setPragmas), so the live database is three files: the main file,
// <db>-wal and <db>-shm. Copying a backup straight over the main file while
// the process holds the pool open truncates the main file underneath open
// connections, and leaves the old WAL in place. SQLite validates WAL frames
// against the WAL header's own salt, not against the main file, so those
// stale frames are still "valid" and get replayed over the restored pages at
// the next checkpoint. The result is a database that is part backup, part
// whatever was live, or one that no longer passes integrity_check. Writes
// that land between the restore and the restart go into that same WAL and
// survive it too.
//
// Staging sidesteps all of that: nothing touches the live database while the
// process is running, and the swap happens at the one moment when there is
// provably no open connection and no meaningful WAL.
const RestorePendingSuffix = ".restore-pending"

// RestoreFailedSuffix names where a staged restore is parked when it fails
// its startup check. Keeping the file (rather than deleting it) lets an
// operator inspect what they tried to restore; renaming it (rather than
// leaving it in place) stops every subsequent start retrying the same bad
// file forever.
const RestoreFailedSuffix = ".restore-failed"

// renameFile and removeFile are the file operations setLiveAside performs. They
// are variables so a test can stop the process between any two of them, which
// is what a kill does; nothing else replaces them.
var (
	renameFile = os.Rename
	removeFile = os.Remove
	statFile   = os.Stat
	writeFile  = os.WriteFile
)

// RotatingSuffix is added to PreRestoreSuffix for an empty marker file that
// exists only while the kept copy is being rotated to .1. A kill during the
// rotation can leave <db>.pre-restore-wal with no <db>.pre-restore beside it;
// the marker is what tells that apart from a log left by hand.
const RotatingSuffix = ".rotating"

// PreRestoreSuffix names the copy of the live database a restore replaced; the one before it has ".1" added.
const PreRestoreSuffix = ".pre-restore"

// MaxPendingRestoreAge is how long a restore staged through the API stays
// valid. A restart later than that is more likely a container update or a node
// drain than the restart the admin was told to do, and applying the file would
// drop everything written since.
const MaxPendingRestoreAge = 7 * 24 * time.Hour

// sqliteHeaderMagic is the first 16 bytes of every SQLite database file.
var sqliteHeaderMagic = []byte("SQLite format 3\x00")

// PendingRestorePath returns the staging path for dbPath.
func PendingRestorePath(dbPath string) string { return dbPath + RestorePendingSuffix }

// SQLiteFileURI builds a `file:` DSN for path with the given query string
// ("mode=ro&immutable=1"). The `file:` prefix is required: modernc.org/sqlite
// only forwards DSN query parameters to sqlite3_open_v2 when the DSN is a URI,
// and truncates the DSN at the first "?" otherwise, so a plain
// "<path>?mode=ro" silently opens read-write and creates the file if it is
// missing.
//
// The path goes through net/url so every character with syntactic meaning to
// SQLite's URI parser ("?", "#", "%", and spaces) is percent-encoded and the
// path is read back literally. Concatenating it let a directory named
// "lib ?mode=rwc#x" cut the path at the "?" and supply its own parameters,
// opening (and creating) a different file read-write. A Windows drive path
// (C:\lib) becomes "/C:/lib", which is how SQLite spells it in a URI. A network
// share (\\nas\books) keeps its two slashes behind an empty authority
// ("file:////nas/books"): in "file://nas/books" SQLite reads "nas" as the URI
// authority and refuses it, since only an empty one or "localhost" is valid.
func SQLiteFileURI(path, query string) string {
	p := filepath.ToSlash(path)
	if len(p) >= 2 && p[1] == ':' && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z') {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: query, OmitHost: !strings.HasPrefix(p, "//")}
	return u.String()
}

// CheckSQLiteFile reports whether path is a readable, structurally sound
// SQLite database. It opens the file read-only (so a check can never create,
// modify or recover the file it is inspecting) and runs both integrity_check
// and quick_check.
//
// Running both is deliberate rather than redundant: quick_check skips the
// index-content verification integrity_check does, so it is the cheaper of
// the two, but integrity_check on a large database can return "ok" for a file
// whose freelist quick_check flags. Two passes over a file about to replace
// the live database is a cheap price.
//
// The header check in front of the pragmas closes the empty-file hole:
// SQLite treats a zero-byte file as a valid empty database and answers "ok"
// to both pragmas, so a truncated-to-nothing copy would otherwise pass.
func CheckSQLiteFile(ctx context.Context, path string) error {
	f, err := os.Open(path) // #nosec G304 -- path is either <dbPath>+RestorePendingSuffix or a backups/ entry already matched against backupFilenameRe; never a raw request value
	if err != nil {
		return fmt.Errorf("open %q: %w", path, err)
	}
	header := make([]byte, len(sqliteHeaderMagic))
	n, err := f.Read(header)
	_ = f.Close()
	if err != nil || n != len(sqliteHeaderMagic) || string(header) != string(sqliteHeaderMagic) {
		return fmt.Errorf("%q is not a SQLite database file", path)
	}

	// A backups directory can sit on another volume than the database
	// (BINDERY_DATA_DIR), so the startup check in Open does not cover it.
	if err := RejectAFPLockFilesystem("backup file", path); err != nil {
		return err
	}
	database, err := sql.Open("sqlite", SQLiteFileURI(path, "mode=ro&_pragma=busy_timeout(5000)"))
	if err != nil {
		return fmt.Errorf("open %q read-only: %w", path, err)
	}
	defer func() { _ = database.Close() }()
	database.SetMaxOpenConns(1)

	for _, pragma := range []string{"PRAGMA integrity_check", "PRAGMA quick_check"} {
		var result string
		if err := database.QueryRowContext(ctx, pragma).Scan(&result); err != nil {
			return fmt.Errorf("%s on %q: %w", pragma, path, err)
		}
		if !strings.EqualFold(result, "ok") {
			return fmt.Errorf("%s on %q reported %q", pragma, path, result)
		}
	}
	return nil
}

// ApplyPendingRestore swaps a staged backup into place, if one is waiting.
// Open calls it before it opens the pool; that ordering is the whole point,
// so any other caller must do the same.
//
// A staged file is refused, moved aside to <dbPath>+RestoreFailedSuffix, and
// startup continues on the untouched live database when it does not survive
// CheckRestorable (not a sound SQLite file, not a Bindery database, or written
// by a newer Bindery than this build), when the API staged it more than
// MaxPendingRestoreAge ago, or when a non-empty WAL sits beside it. Refusing
// to start would be the wrong call: a bad staged file would then brick the
// instance, and the live database is by definition still fine, since nothing
// has written to it.
//
// The database being replaced is kept as <dbPath>+PreRestoreSuffix, with its
// WAL beside it as <dbPath>+PreRestoreSuffix+"-wal" (the name SQLite looks
// for), so an admin who restored the wrong file can rename it back. The one
// before it is kept as <dbPath>+PreRestoreSuffix+".1"; older ones are deleted.
//
// Every step is safe to repeat after a crash. The previous pre-restore copy is
// deleted only while a live database still exists to take its place; the live
// WAL and SHM are moved or removed before the staged file is renamed in, so a
// WAL belonging to the database being replaced is never left beside the
// restored one, which is the corruption this whole path exists to avoid. A
// crash between setting the live database aside and renaming the staged file
// leaves no live database. recoverInterruptedRestore runs first on every start:
// with a staged file waiting it puts the set aside database back, and the staged
// file is then applied or refused on the ordinary rules; with none waiting the
// start fails naming the kept file, and an empty database is never created.
func ApplyPendingRestore(dbPath string) error {
	if err := recoverInterruptedRestore(dbPath); err != nil {
		return err
	}
	if err := parkFailedLogWithoutFile(dbPath); err != nil {
		return err
	}
	pending := PendingRestorePath(dbPath)
	info, err := os.Stat(pending)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(pendingMetaPath(dbPath)) // a note with no file describes nothing
			if parkErr := ParkPendingRestoreLog(dbPath); parkErr != nil {
				slog.Warn("could not set aside a stray staged write ahead log", "error", parkErr)
			}
			return nil
		}
		return fmt.Errorf("stat pending restore %q: %w", pending, err)
	}
	if info.IsDir() {
		return fmt.Errorf("pending restore %q is a directory", pending)
	}

	meta, state := readPendingMeta(dbPath, info, true)
	hasMeta := state == noteBound
	if state == noteFuture {
		refusePending(dbPath, pending, fmt.Errorf("the note says it was staged at %s, ahead of the clock by more than %s, so its age is unknown",
			meta.StagedAt.UTC().Format(time.RFC3339), futureStagedSkew))
		return nil
	}
	if !hasMeta {
		_ = os.Remove(pendingMetaPath(dbPath)) // absent, or left by a different file
	}
	if hasMeta && pendingNow().Sub(meta.StagedAt) > MaxPendingRestoreAge {
		refusePending(dbPath, pending, fmt.Errorf("staged %s ago from %q, more than the %s limit",
			pendingNow().Sub(meta.StagedAt).Round(time.Hour), meta.Source, MaxPendingRestoreAge))
		return nil
	}

	if walErr := stagedWALError(pending); walErr != nil {
		refusePending(dbPath, pending, walErr)
		return nil
	}

	// context.Background() rather than a caller-supplied context: this runs
	// before Open returns, so there is nothing to cancel it from, and a
	// half-applied restore is worse than a slow one.
	_, checkErr := CheckRestorable(context.Background(), pending)
	// Reading a file whose header says WAL mode leaves an empty -wal and an
	// -shm beside it; nothing in them belongs to the staged file.
	for _, sfx := range []string{"-wal", "-shm"} {
		if err := os.Remove(pending + sfx); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("remove sidecar of the staged restore", "path", pending+sfx, "error", err)
		}
	}
	if checkErr != nil {
		refusePending(dbPath, pending, checkErr)
		return nil
	}

	if err := setLiveAside(dbPath); err != nil {
		return err
	}
	if err := renameFile(pending, dbPath); err != nil {
		return fmt.Errorf("swap pending restore %q into %q: %w", pending, dbPath, err)
	}
	_ = os.Remove(pendingMetaPath(dbPath))
	// The database holds bcrypt hashes, session secrets and the API key.
	// The staged copy was written 0600 too, but re-assert it so a file that
	// arrived by some other route cannot widen the live mode.
	if err := os.Chmod(dbPath, 0o600); err != nil {
		slog.Warn("chmod restored database file", "path", dbPath, "error", err)
	}
	// A file moved in by hand keeps the modification time of the backup it was.
	// Stamp it as written now, so nothing that compares the database's age with a
	// backup's (the pre migration backup's covering test) takes it for unchanged.
	now := time.Now()
	if err := os.Chtimes(dbPath, now, now); err != nil {
		slog.Warn("set modification time of restored database file", "path", dbPath, "error", err)
	}
	slog.Warn("applied pending database restore", "path", dbPath, "bytes", info.Size(),
		"replaced_database_kept_as", dbPath+PreRestoreSuffix)
	return nil
}

// stagedWALError reports a non-empty WAL beside the staged file. Only the main
// file is installed, so whatever the WAL holds would be lost. Backups Bindery
// writes are in rollback mode and have none; a file staged by hand can.
func stagedWALError(pending string) error {
	return walRefusal(pending, pending, "stage it again")
}

// RefuseNonEmptyWAL is the same check for a file that is about to be staged. It
// returns an error when a non-empty, or uninspectable, write ahead log sits
// beside path; a missing or empty log passes. The message names display (the
// backup's file name, not a server path) and asks to try again, so it can be
// shown to an admin.
func RefuseNonEmptyWAL(path, display string) error {
	return walRefusal(path, display, "try again")
}

// walRefusal is the one definition of the message. Only fs.ErrNotExist means
// there is no log: a log that could not be inspected may hold data, so it is
// refused rather than installed without.
func walRefusal(path, display, next string) error {
	info, err := statFile(path + "-wal")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		// The cause without its path, which display already names.
		cause := err
		var pe *fs.PathError
		if errors.As(err, &pe) {
			cause = pe.Err
		}
		return fmt.Errorf("cannot inspect the write ahead log beside %q (%q), refusing it: %w", display, display+"-wal", cause)
	}
	if info.Size() == 0 {
		return nil
	}
	return fmt.Errorf("%q has a write ahead log beside it (%q), which a restore does not install; "+
		"checkpoint it into the main file (PRAGMA wal_checkpoint(TRUNCATE)) or remove the -wal file, and %s",
		display, display+"-wal", next)
}

// RestoreOrphanedLogSuffix names a write ahead log that was found beside the
// staged restore's name with no staged file to belong to. It is kept, not
// deleted, and has no -wal ending so nothing mistakes it for a log.
const RestoreOrphanedLogSuffix = ".restore-orphaned-log"

// refusePending moves a staged file, with any WAL beside it, to the failed name
// and logs why. The main file moves first: once it has, nothing is left that a
// start could install, whatever happens to its log. A kill or an error before
// the log has moved leaves a pending log with no pending file, which
// ParkPendingRestoreLog sets aside on the next start. An earlier failed set is
// replaced by the rename, never deleted ahead of it, so a move that fails
// leaves that set as it was.
func refusePending(dbPath, pending string, cause error) {
	failed := dbPath + RestoreFailedSuffix
	// An earlier refused file's log must not end up beside this file. Set it
	// aside first (kept, never deleted); a kill after this leaves the earlier
	// file without a log, not this one with a foreign log.
	if err := parkLog(dbPath, failed+"-wal"); err != nil {
		slog.Error("pending database restore was refused but an earlier failed log could not be set aside, so nothing was moved",
			"pending", pending, "error", cause, "park_error", err)
		return
	}
	if renameErr := renameFile(pending, failed); renameErr != nil {
		slog.Error("pending database restore was refused and could not be moved aside",
			"pending", pending, "error", cause, "rename_error", renameErr)
		return
	}
	_ = removeFile(pendingMetaPath(dbPath))
	if err := renameFile(pending+"-wal", failed+"-wal"); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Error("refused restore moved aside, but its write ahead log could not follow it; it is set aside at the next start",
				"wal", pending+"-wal", "error", cause, "rename_error", err)
		}
	}
	_ = removeFile(pending + "-shm")
	_ = removeFile(failed + "-shm")
	slog.Error("pending database restore refused; live database left untouched",
		"pending", pending, "moved_to", failed, "error", cause)
}

// ParkPendingRestoreLog moves a write ahead log named for the staged restore
// (<pending>-wal) to dbPath+RestoreOrphanedLogSuffix, with a number added when
// that name is taken. Call it when no staged file is waiting, or before a new
// one is staged: a log that was left behind (a kill during a refusal, a failed
// move) would otherwise be read as the log of the next, good, staged file and
// refuse it. The log is kept, not deleted.
func ParkPendingRestoreLog(dbPath string) error {
	if err := parkLog(dbPath, PendingRestorePath(dbPath)+"-wal"); err != nil {
		return err
	}
	_ = removeFile(PendingRestorePath(dbPath) + "-shm")
	return nil
}

// parkLog moves the log at wal, if there is one, to a free
// dbPath+RestoreOrphanedLogSuffix name. It never deletes it.
func parkLog(dbPath, wal string) error {
	if _, err := statFile(wal); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("check for a stray write ahead log %q: %w", wal, err)
	}
	dest := dbPath + RestoreOrphanedLogSuffix
	for i := 1; ; i++ {
		if _, err := statFile(dest); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return fmt.Errorf("check %q: %w", dest, err)
		}
		dest = fmt.Sprintf("%s%s.%d", dbPath, RestoreOrphanedLogSuffix, i)
	}
	if err := renameFile(wal, dest); err != nil {
		return fmt.Errorf("set aside the stray write ahead log %q: %w", wal, err)
	}
	slog.Warn("a write ahead log with no file of its own was set aside", "wal", wal, "moved_to", dest)
	return nil
}

// parkFailedLogWithoutFile sets aside a .restore-failed-wal that has no
// .restore-failed beside it: nothing can say which file it belonged to.
func parkFailedLogWithoutFile(dbPath string) error {
	failed := dbPath + RestoreFailedSuffix
	if _, err := statFile(failed); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check %q: %w", failed, err)
	}
	return parkLog(dbPath, failed+"-wal")
}

// setLiveAside renames the live database and its WAL to the pre-restore names
// and removes the SHM (an index of the WAL that SQLite rebuilds). Two
// generations are kept, newest first: the pair already at the pre-restore names
// moves to <db>.pre-restore.1, replacing what was there, so restoring a wrong
// file twice does not delete the original.
//
// Each pair moves main file first, then its log, and recoverInterruptedRestore
// reads what a kill between any two steps leaves behind. After a kill at each
// step (live is <db>, kept is <db>.pre-restore, older is <db>.pre-restore.1):
//
//   - after the rotation marker was written: nothing else changed; the next
//     start deletes the marker
//   - while the older copy is deleted, log first: older may lose its log, which
//     is being deleted anyway, and never keeps a log of another file
//   - after kept moved to older, before its log: older has no log, kept-wal has
//     no main file; the next start moves the log beside older
//   - after the log moved: older is whole, kept is empty, the live pair intact
//   - after live moved to kept, before its log: no live file, the live log is
//     still at <db>-wal; the next start moves kept back, or finishes the swap
//   - after the live log moved: no live file, kept is whole
//
// A kill after the rotation also leaves the marker only if it came before its
// removal, which the next start deletes.
//
// The rotation runs only when a pair exists at the pre-restore names, so a
// repeat after a crash between the rotation and the rename of the live file
// finds nothing to rotate and cannot delete the older generation.
func setLiveAside(dbPath string) error {
	pre := dbPath + PreRestoreSuffix
	older := pre + ".1"
	marker := pre + RotatingSuffix
	var pr prober
	hasLive, hasPre, hasLiveWAL := pr.has(dbPath), pr.has(pre), pr.has(dbPath+"-wal")
	if pr.err != nil {
		return pr.err
	}
	if hasLive {
		if hasPre {
			// The marker says the kill that leaves .pre-restore-wal beside no file
			// is the rotation's own; see recoverInterruptedRestore.
			if err := writeFile(marker, nil, 0o600); err != nil {
				return fmt.Errorf("note the rotation of %q: %w", pre, err)
			}
			for _, sfx := range []string{"-shm", "-wal", ""} {
				if err := removeFile(older + sfx); err != nil && !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("remove the older copy %q: %w", older+sfx, err)
				}
			}
			if err := renameFile(pre, older); err != nil {
				return fmt.Errorf("keep %q as %q: %w", pre, older, err)
			}
			if err := renameFile(pre+"-wal", older+"-wal"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("keep %q as %q: %w", pre+"-wal", older+"-wal", err)
			}
			if err := removeFile(pre + "-shm"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove %q: %w", pre+"-shm", err)
			}
			if err := removeFile(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove %q: %w", marker, err)
			}
		}
		if err := renameFile(dbPath, pre); err != nil {
			return fmt.Errorf("keep %q as %q before the restore: %w", dbPath, pre, err)
		}
	} else if hasLiveWAL {
		// No live database, so nothing for this log to belong to: set it aside
		// under a name SQLite does not read, rather than let it replay onto the
		// restored file or delete it.
		if err := renameFile(dbPath+"-wal", dbPath+".orphan-wal"); err != nil {
			return fmt.Errorf("set aside %q: %w", dbPath+"-wal", err)
		}
	}
	if err := renameFile(dbPath+"-wal", pre+"-wal"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("keep %q as %q before the restore: %w", dbPath+"-wal", pre+"-wal", err)
	}
	if err := removeFile(dbPath + "-shm"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %q before restore: %w", dbPath+"-shm", err)
	}
	return nil
}
