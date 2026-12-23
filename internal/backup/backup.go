// Package backup writes snapshots of the live SQLite database into the backups
// directory and runs the scheduled backups with their rotation (#4425). The
// HTTP handlers live in internal/api; this package holds what the handlers and
// the scheduler job share.
package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/db"
)

// ErrDir marks a failure to create the backups directory.
var ErrDir = errors.New("failed to create backup directory")

const timestampLayout = "20060102_150405"

// Store creates backups of one database.
type Store struct {
	db      *sql.DB
	dbPath  string
	dataDir string
}

// NewStore returns a Store writing to <dataDir>/backups. The *sql.DB is only
// used for databases that cannot be reopened (in-memory and file: URI ones).
func NewStore(database *sql.DB, dbPath, dataDir string) *Store {
	return &Store{db: database, dbPath: dbPath, dataDir: dataDir}
}

// Dir is where backups are kept.
func (s *Store) Dir() string {
	return filepath.Join(s.dataDir, "backups")
}

// Snapshot describes a backup file Create wrote.
type Snapshot struct {
	Name     string
	Path     string
	Size     int64
	Duration time.Duration
	// Skipped is set when no file was written because one already covers it.
	Skipped bool
}

// Create writes a WAL-consistent snapshot of the live database. It is the one
// place that does it: the Settings backup button, the foreign key cleanup
// (#3357) and the scheduled backup all come here. label is already sanitised or
// empty.
func (s *Store) Create(ctx context.Context, label string) (Snapshot, error) {
	start := time.Now()
	name := "bindery_" + start.UTC().Format(timestampLayout)
	if label != "" {
		name += "_" + label
	}
	return s.write(ctx, start, name+".db")
}

func (s *Store) write(ctx context.Context, start time.Time, destName string) (Snapshot, error) {
	dir := s.Dir()
	destPath := filepath.Join(dir, destName)
	slog.Info("backup started", "path", destPath)
	failed := func(msg string, err error) {
		slog.Error(msg, "path", destPath, "duration_ms", time.Since(start).Milliseconds(), "error", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		failed("backup failed", err)
		return Snapshot{}, fmt.Errorf("%w: %w", ErrDir, err)
	}
	// Stage the snapshot under a .tmp name and rename on success. SQLite's
	// VACUUM INTO refuses to overwrite an existing file, and an aborted
	// vacuum (process crash, disk full) on the final path would leave a
	// partial file masquerading as a real backup. The rename is atomic on
	// POSIX so observers either see the old absence or the complete file.
	tmpPath := destPath + ".tmp"
	// VACUUM INTO makes SQLite create and lock the destination. On macOS a
	// backups directory on an SMB or AFP volume would end the process at that
	// lock (#4515), so refuse with an error instead.
	if err := db.RejectAFPLockFilesystem("backup destination", tmpPath); err != nil {
		failed("backup failed", err)
		return Snapshot{}, err
	}
	// Defensive: a previous failed Create in the same UTC second would leave
	// the .tmp lying around and re-fail this call with SQLITE_ERROR.
	_ = os.Remove(tmpPath)

	if err := s.vacuumInto(ctx, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		failed("backup failed", err)
		return Snapshot{}, err
	}
	// Match the live DB file's 0600 mode. VACUUM INTO honours umask, which on
	// many distros leaves the file world-readable, exposing bcrypt hashes,
	// session secrets, and the API key.
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		failed("backup chmod failed", err)
		return Snapshot{}, err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		failed("backup rename failed", err)
		return Snapshot{}, err
	}

	var size int64
	if info, err := os.Stat(destPath); err == nil {
		size = info.Size()
	}

	// Log duration so an operator can see when backup cost is creeping up.
	// VACUUM INTO is O(db size) because it rewrites the entire database into
	// a fresh file (this is the correctness trade vs. a plain file copy that
	// silently omits WAL pages). On a few-hundred-MB database this is
	// sub-second; on multi-GB databases it can be tens of seconds.
	duration := time.Since(start)
	slog.Info("backup created", "file", destName, "path", destPath, "size", size, "duration_ms", duration.Milliseconds())
	return Snapshot{Name: destName, Path: destPath, Size: size, Duration: duration}, nil
}

// vacuumInto runs `VACUUM INTO 'dst'` against the live database. SQLite does
// not accept bind parameters in VACUUM INTO, so the destination is embedded
// in the SQL with single-quotes escaped. dst is a server-generated path
// rooted at Dir(), never user input, so injection is not possible.
func (s *Store) vacuumInto(ctx context.Context, dst string) error {
	if s.db == nil {
		return fmt.Errorf("backup handler has no database handle")
	}
	stmt := `VACUUM INTO '` + strings.ReplaceAll(dst, `'`, `''`) + `'` // #nosec G202 -- dst is server-generated (backup dir + timestamp), never user input; SQLite refuses bind params in VACUUM INTO so interpolation is required
	// VACUUM INTO is O(db size) and only reads the source, so on a real file it
	// runs on its own read only connection. On the pool it would hold the app's
	// ONE connection for the whole copy and stall /health, sign in and the UI
	// (measured in #3357 on a large database). In-memory and file: URI
	// databases cannot be reopened and still use the pool.
	exec := s.db.ExecContext
	if db.IsReopenablePath(s.dbPath) {
		ro, err := sql.Open("sqlite", db.SQLiteFileURI(s.dbPath, "mode=ro&_pragma=busy_timeout(5000)"))
		if err != nil {
			return fmt.Errorf("open %q read-only: %w", s.dbPath, err)
		}
		defer func() { _ = ro.Close() }()
		ro.SetMaxOpenConns(1)
		exec = ro.ExecContext
	}
	if _, err := exec(ctx, stmt); err != nil {
		return fmt.Errorf("vacuum into %q: %w", dst, err)
	}
	return nil
}
