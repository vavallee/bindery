package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/db"
)

// PreMigrationKeep is how many backups taken before a migration are kept.
const PreMigrationKeep = 3

// PreMigrationOffHint is what an operator can do when the backup cannot be
// written and they want to start anyway.
const PreMigrationOffHint = "to start without a backup, set BINDERY_PRE_MIGRATION_BACKUP=off"

// preMigrationMarker makes a backup recognisable:
// bindery_<time>__premigration_from_<N>_to_<M>.db, where N is the schema version
// the database was at and M the newest migration that run was about to apply.
// The name fits the shape the backup list and restore accept, and is not a
// scheduled backup's, so neither kind of retention counts or removes the other's.
const preMigrationMarker = "__premigration_from_"

var preMigrationNameRe = regexp.MustCompile(`^bindery_(\d{8}_\d{6})__premigration_from_(\d+)_to_(\d+)\.db$`)

// coverWindow is how recent a backup must be to stand in for a new one. A
// restart inside the same attempt comes within minutes; a retry after a
// rollback, days later, needs a rollback point of its own.
const coverWindow = 24 * time.Hour

// probePrefix names the files probeWritable creates and removes.
const probePrefix = ".premigration-probe-"

const sqliteHeader = "SQLite format 3\x00"

// preMigrationFile is a pre migration backup found in the backups folder.
type preMigrationFile struct {
	name     string
	stamp    string
	from, to int
	modTime  time.Time
}

// usable reports whether the file can serve as a rollback point: large enough
// to be a database, a sound header, quick_check ok and a readable
// schema_migrations. A file that fails is left alone, but it covers nothing and
// is not counted among the backups kept.
func (s *Store) usable(f preMigrationFile) bool {
	_, err := db.CheckBackupFile(context.Background(), filepath.Join(s.Dir(), f.name))
	return err == nil
}

// CreatePreMigration writes the backup taken before pending migrations are
// applied to a database at schema version from whose newest pending migration is
// to. It goes through the same write as every other backup.
//
// Before anything else the live database gets a quick_check: a damaged file is
// refused with advice to restore a backup, and no migration runs on it.
//
// No file is written when one already covers this run: a restart that wrote
// nothing since (the first migration failed and was rolled back, so the
// database file is as it was) finds the file taken within the last 24 hours and
// reuses it. A database written after the backup, by a partial apply, by an
// older build after a rollback or by anything else, is not covered and gets a
// copy of its own; the oldest copy for these migrations is kept regardless of
// rank, so those copies cannot push the original rollback point out. The
// Snapshot then has Skipped set when nothing was written.
//
// Afterwards all but the newest PreMigrationKeep of its own kind are removed,
// ranked by the schema version they came from and not by file name, so a clock
// that jumped does not decide which go. The file just written is never one of
// them. A failure to remove old files is logged and not returned.
func (s *Store) CreatePreMigration(ctx context.Context, from, to int) (Snapshot, error) {
	if err := os.MkdirAll(s.Dir(), 0o700); err != nil {
		return Snapshot{}, s.explain(fmt.Errorf("%w: the folder %s is not writable: %w", ErrDir, s.Dir(), err))
	}
	s.removePreMigrationTemp()
	if err := s.checkLive(ctx); err != nil {
		return Snapshot{}, s.explain(err)
	}
	if covering, ok := s.covering(from, to); ok {
		slog.Info("a backup from schema version "+strconv.Itoa(covering.from)+" already exists, not writing another",
			"file", covering.name, "from_version", from, "to_version", to)
		return Snapshot{Skipped: true}, nil
	}
	// After the skip check: a folder that cannot be written is no reason to stop
	// when nothing needs writing.
	if err := probeWritable(s.Dir()); err != nil {
		return Snapshot{}, s.explain(fmt.Errorf("the folder %s is not writable: %w", s.Dir(), err))
	}
	sched := &Schedule{store: s, freeSpace: freeSpace}
	if err := sched.checkSpace(); err != nil {
		return Snapshot{}, s.explain(err)
	}
	slog.Info("backing up the database before migrating", "from_version", from, "to_version", to, "backup_dir", s.Dir())
	start := time.Now()
	name := "bindery_" + start.UTC().Format(timestampLayout) + preMigrationMarker +
		strconv.Itoa(from) + "_to_" + strconv.Itoa(to) + ".db"
	snap, err := s.write(ctx, start, name)
	if err != nil {
		return Snapshot{}, s.explain(err)
	}
	slog.Info("backup before migrating written", "path", snap.Path, "size", snap.Size,
		"duration_ms", snap.Duration.Milliseconds(), "from_version", from)
	s.prunePreMigration(preMigrationFile{name: snap.Name, from: from, to: to})
	return snap, nil
}

// probeWritable fails when a file cannot be created in dir, which names the
// cause (permissions, read only filesystem, a file in the way) before SQLite
// reports it as "unable to open database file".
func probeWritable(dir string) error {
	f, err := os.CreateTemp(dir, probePrefix+"*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// ErrDamaged marks a failure that points at the live database itself and not at
// the backup folder: SQLite reported corruption, or quick_check did.
var ErrDamaged = errors.New("the database file may be damaged")

// damagedAdvice is what the error says for a damaged database. It does not
// mention BINDERY_PRE_MIGRATION_BACKUP: switching the backup off would run the
// migrations on a file that is already failing, with no rollback point.
const damagedAdvice = "the database file may be damaged and no migration was attempted. " +
	"Stop Bindery, keep a copy of the file, and restore the newest good backup from the backups folder, " +
	"or run an integrity check on a copy (sqlite3 <copy> \"PRAGMA integrity_check\") before upgrading"

// looksDamaged reports whether err is SQLite saying the file is corrupt or not a
// database: result codes 11 (SQLITE_CORRUPT) and 26 (SQLITE_NOTADB), by code
// where the driver exposes it and by message otherwise.
func looksDamaged(err error) bool {
	if errors.Is(err, ErrDamaged) {
		return true
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		if c := coded.Code() & 0xff; c == 11 || c == 26 {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "malformed") || strings.Contains(msg, "disk image") ||
		strings.Contains(msg, "not a database") || strings.Contains(msg, "sqlite_corrupt")
}

// explain says where the backup was going and how much room there is, and what
// the operator can do. The migrations were not applied. A damaged database gets
// different advice from a full disk.
func (s *Store) explain(err error) error {
	if looksDamaged(err) {
		slog.Error("backup before migrating failed because the database may be damaged, no migration was attempted",
			"backup_dir", s.Dir(), "error", err, "what_to_do", "restore the newest good backup or check a copy of the database")
		return fmt.Errorf("write backup in %s: %w; %s", s.Dir(), err, damagedAdvice)
	}
	attrs := []any{"backup_dir", s.Dir(), "error", err, "what_to_do", PreMigrationOffHint}
	if free, ok := freeSpace(s.dataDir); ok {
		attrs = append(attrs, "free_mib", free>>20)
	}
	slog.Error("backup before migrating failed, no migration was applied", attrs...)
	return fmt.Errorf("write backup in %s: %w; no migration was applied and the schema version is unchanged; %s",
		s.Dir(), err, PreMigrationOffHint)
}

// checkLive runs quick_check on the live database before anything is copied or
// migrated. A start with migrations pending is the one moment Bindery reads the
// whole file anyway, and the only moment it can refuse before a migration makes
// the damage harder to recover from. A file that reports damage is not migrated.
func (s *Store) checkLive(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	query := s.db.QueryRowContext
	if db.IsReopenablePath(s.dbPath) {
		ro, err := sql.Open("sqlite", db.SQLiteFileURI(s.dbPath, "mode=ro&_pragma=busy_timeout(5000)"))
		if err != nil {
			return fmt.Errorf("open %q read-only: %w", s.dbPath, err)
		}
		defer func() { _ = ro.Close() }()
		ro.SetMaxOpenConns(1)
		query = ro.QueryRowContext
	}
	var result string
	if err := query(ctx, `PRAGMA quick_check`).Scan(&result); err != nil {
		return fmt.Errorf("quick_check on the database: %w", err)
	}
	if !strings.EqualFold(result, "ok") {
		return fmt.Errorf("%w: quick_check reported %q", ErrDamaged, result)
	}
	return nil
}

// list returns the pre migration backups, lowest from version first.
func (s *Store) listPreMigration() []preMigrationFile {
	entries, err := os.ReadDir(s.Dir())
	if err != nil {
		return nil
	}
	var files []preMigrationFile
	for _, e := range entries {
		m := preMigrationNameRe.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		f, errF := strconv.Atoi(m[2])
		t, errT := strconv.Atoi(m[3])
		info, errI := e.Info()
		if errF != nil || errT != nil || errI != nil {
			continue // a number too large to be a schema version, or a vanished file
		}
		files = append(files, preMigrationFile{name: e.Name(), stamp: m[1], from: f, to: t, modTime: info.ModTime()})
	}
	slices.SortFunc(files, func(a, b preMigrationFile) int {
		if a.from != b.from {
			return a.from - b.from
		}
		if a.to != b.to {
			return a.to - b.to
		}
		return slices.Compare([]byte(a.stamp), []byte(b.stamp))
	})
	return files
}

// covering finds a backup taken at or before from, made for a run that reached
// to, written within coverWindow and sound, whose rollback point is still the
// state of the live database: nothing wrote to the database file or its WAL
// after the backup was written.
//
// The last condition is what makes the skip sound. A retry after a rollback
// (the backup restored, the older build run, new rows written, then the upgrade
// again) matches the name, version and age of the first backup, but the live
// files were written after it, so it is not covering and a new one is taken.
// Any write moves a file's modification time past the backup's, so the test
// errs toward writing another copy: a clock that stepped back, or a restore
// that keeps the backup's own timestamps, are the cases it could miss. A
// database it cannot stat (in memory, a file: URI) never counts as unchanged.
func (s *Store) covering(from, to int) (preMigrationFile, bool) {
	live, ok := s.liveModTime()
	if !ok {
		return preMigrationFile{}, false
	}
	for _, f := range s.listPreMigration() {
		if f.from <= from && f.to >= to && time.Since(f.modTime) <= coverWindow &&
			!live.After(f.modTime) && s.usable(f) {
			return f, true
		}
	}
	return preMigrationFile{}, false
}

// liveModTime is the newest modification time of the database file and its WAL.
func (s *Store) liveModTime() (time.Time, bool) {
	if !db.IsReopenablePath(s.dbPath) {
		return time.Time{}, false
	}
	info, err := os.Stat(s.dbPath)
	if err != nil {
		return time.Time{}, false
	}
	newest := info.ModTime()
	if w, err := os.Stat(s.dbPath + "-wal"); err == nil && w.ModTime().After(newest) {
		newest = w.ModTime()
	}
	return newest, true
}

// removePreMigrationTemp drops the partial files and write probes a crash left behind.
// Only the pre migration temp names are touched.
func (s *Store) removePreMigrationTemp() {
	for _, pattern := range []string{"bindery_*" + preMigrationMarker + "*.db.tmp", probePrefix + "*"} {
		matches, err := filepath.Glob(filepath.Join(s.Dir(), pattern))
		if err != nil {
			continue
		}
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
}

// prunePreMigration removes the pre migration backups past the newest
// PreMigrationKeep by schema version. fresh is never removed, and a file that is
// not a database is neither counted nor removed.
//
// The oldest backup made for the same newest migration as fresh is kept as well,
// whatever its rank. Restarts after a partial apply each write a copy of a
// database that already carries some of the migrations, and a copy from a
// higher schema version outranks the first one; without this, a crash loop of
// three restarts would delete the only copy of the schema from before the
// upgrade, which is the one an older build can use.
func (s *Store) prunePreMigration(fresh preMigrationFile) {
	files := s.listPreMigration()
	files = slices.DeleteFunc(files, func(f preMigrationFile) bool { return f.name == fresh.name || !s.usable(f) })
	pinned := ""
	for _, f := range files { // ascending by from, so the first match is the oldest
		if f.to == fresh.to {
			pinned = f.name
			break
		}
	}
	slots := PreMigrationKeep - 1
	if pinned != "" {
		slots--
	}
	candidates := slices.DeleteFunc(slices.Clone(files), func(f preMigrationFile) bool { return f.name == pinned })
	for i := 0; i < len(candidates)-slots; i++ {
		if err := os.Remove(filepath.Join(s.Dir(), candidates[i].name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("old backup made before migrating was not removed", "file", candidates[i].name, "error", err)
			continue
		}
		slog.Info("old backup made before migrating removed", "file", candidates[i].name)
	}
}

// PreMigrationHook returns the function db.WithPreMigrationBackup takes, for
// the database at dbPath and the data directory dataDir.
func PreMigrationHook(dbPath, dataDir string) db.PreMigrationBackup {
	return func(ctx context.Context, database *sql.DB, from, to, _ int) error {
		_, err := NewStore(database, dbPath, dataDir).CreatePreMigration(ctx, from, to)
		return err
	}
}
