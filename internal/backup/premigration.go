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
	"time"

	"github.com/vavallee/bindery/internal/db"
)

// PreMigrationKeep is how many backups taken before a migration are kept.
const PreMigrationKeep = 3

// preMigrationMarker makes a backup recognisable: bindery_<time>__premigration_from_<N>.db,
// where N is the schema version the database was at. The name fits the shape the
// backup list and restore accept, and is not a scheduled backup's, so neither
// kind of retention counts or removes the other's files.
const preMigrationMarker = "__premigration_from_"

var preMigrationNameRe = regexp.MustCompile(`^bindery_\d{8}_\d{6}__premigration_from_\d+\.db$`)

// CreatePreMigration writes the backup taken before pending migrations are
// applied to a database at schema version from, then removes all but the
// newest PreMigrationKeep of its own kind. It goes through the same write as
// every other backup. A failure to remove old files is logged and not returned:
// the backup that matters exists.
func (s *Store) CreatePreMigration(ctx context.Context, from int) (Snapshot, error) {
	if err := os.MkdirAll(s.Dir(), 0o700); err != nil {
		return Snapshot{}, s.explain(fmt.Errorf("%w: %w", ErrDir, err))
	}
	sched := &Schedule{store: s, freeSpace: freeSpace}
	if err := sched.checkSpace(); err != nil {
		return Snapshot{}, s.explain(err)
	}
	slog.Info("backing up the database before migrating", "from_version", from, "backup_dir", s.Dir())
	start := time.Now()
	name := "bindery_" + start.UTC().Format(timestampLayout) + preMigrationMarker + strconv.Itoa(from) + ".db"
	snap, err := s.write(ctx, start, name)
	if err != nil {
		return Snapshot{}, s.explain(err)
	}
	slog.Info("backup before migrating written", "path", snap.Path, "size", snap.Size,
		"duration_ms", snap.Duration.Milliseconds(), "from_version", from)
	s.prunePreMigration()
	return snap, nil
}

// explain adds where the backup was going and how much room there is.
func (s *Store) explain(err error) error {
	attrs := []any{"backup_dir", s.Dir(), "error", err}
	if free, ok := freeSpace(s.dataDir); ok {
		attrs = append(attrs, "free_mib", free>>20)
	}
	slog.Error("backup before migrating failed", attrs...)
	return fmt.Errorf("write backup in %s: %w", s.Dir(), err)
}

// prunePreMigration removes the oldest pre migration backups past the number
// to keep. Only files of that kind are looked at.
func (s *Store) prunePreMigration() {
	entries, err := os.ReadDir(s.Dir())
	if err != nil {
		slog.Warn("old backups made before migrating were not removed", "error", err)
		return
	}
	var names []string
	for _, e := range entries { // sorted by name, so by timestamp
		if e.Type().IsRegular() && preMigrationNameRe.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for i := 0; i < len(names)-PreMigrationKeep; i++ {
		if err := os.Remove(filepath.Join(s.Dir(), names[i])); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("old backup made before migrating was not removed", "file", names[i], "error", err)
			continue
		}
		slog.Info("old backup made before migrating removed", "file", names[i])
	}
}

// PreMigrationHook returns the function db.WithPreMigrationBackup takes, for
// the database at dbPath and the data directory dataDir.
func PreMigrationHook(dbPath, dataDir string) db.PreMigrationBackup {
	return func(ctx context.Context, database *sql.DB, from, _ int) error {
		_, err := NewStore(database, dbPath, dataDir).CreatePreMigration(ctx, from)
		return err
	}
}
