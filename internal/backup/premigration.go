package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

// usable reports whether the file looks like a database: not empty and starting
// with the SQLite header. An empty or truncated file is left alone, but it
// covers nothing and is not counted among the backups kept.
func (s *Store) usable(f preMigrationFile) bool {
	h, err := os.Open(filepath.Join(s.Dir(), f.name))
	if err != nil {
		return false
	}
	defer h.Close()
	buf := make([]byte, len(sqliteHeader))
	if _, err := io.ReadFull(h, buf); err != nil {
		return false
	}
	return string(buf) == sqliteHeader
}

// CreatePreMigration writes the backup taken before pending migrations are
// applied to a database at schema version from whose newest pending migration is
// to. It goes through the same write as every other backup.
//
// No file is written when one already covers this run: a start after a partial
// apply (some migrations applied, a later one failed) sees a higher from, but
// the file taken before the first attempt, within the last 24 hours, already
// reaches the same to. An older file does not count: after a rollback a retry
// needs a rollback point of its own. Without
// that, every restart would write another copy and, the number kept being
// fixed, push the rollback point out. The Snapshot then has Skipped set.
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
	s.prunePreMigration(snap.Name)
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

// explain says where the backup was going and how much room there is, and what
// the operator can do. The migrations were not applied.
func (s *Store) explain(err error) error {
	attrs := []any{"backup_dir", s.Dir(), "error", err, "what_to_do", PreMigrationOffHint}
	if free, ok := freeSpace(s.dataDir); ok {
		attrs = append(attrs, "free_mib", free>>20)
	}
	slog.Error("backup before migrating failed, no migration was applied", attrs...)
	return fmt.Errorf("write backup in %s: %w; no migration was applied and the schema version is unchanged; %s",
		s.Dir(), err, PreMigrationOffHint)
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
// to, written within coverWindow and valid, so this attempt's rollback point
// already exists.
func (s *Store) covering(from, to int) (preMigrationFile, bool) {
	for _, f := range s.listPreMigration() {
		if f.from <= from && f.to >= to && time.Since(f.modTime) <= coverWindow && s.usable(f) {
			return f, true
		}
	}
	return preMigrationFile{}, false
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
func (s *Store) prunePreMigration(fresh string) {
	files := s.listPreMigration()
	files = slices.DeleteFunc(files, func(f preMigrationFile) bool { return f.name == fresh || !s.usable(f) })
	for i := 0; i < len(files)-(PreMigrationKeep-1); i++ {
		if err := os.Remove(filepath.Join(s.Dir(), files[i].name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("old backup made before migrating was not removed", "file", files[i].name, "error", err)
			continue
		}
		slog.Info("old backup made before migrating removed", "file", files[i].name)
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
