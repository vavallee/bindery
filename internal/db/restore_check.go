package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// minDatabaseBytes is the smallest file that can hold a Bindery database: one
// default page is 4096 bytes and schema_migrations alone needs more than the
// header page.
const minDatabaseBytes = 4096

// KnownSchemaVersion is the highest migration version this build embeds.
func KnownSchemaVersion() (int, error) {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return 0, fmt.Errorf("read migrations dir: %w", err)
	}
	known := 0
	for _, e := range entries {
		if v, err := migrationVersion(e.Name()); err == nil {
			known = max(known, v)
		}
	}
	return known, nil
}

// ErrNotBinderyDatabase says a file is a sound SQLite database that has no
// schema_migrations rows, so it cannot be a database Bindery wrote.
var ErrNotBinderyDatabase = errors.New("not a Bindery database: schema_migrations is missing or empty")

// NewerSchemaError says a database was written by a newer Bindery than this
// build: its schema_migrations lists a version this build has no migration for.
type NewerSchemaError struct{ Found, Known int }

func (e *NewerSchemaError) Error() string {
	return fmt.Sprintf("the database is at schema version %d but this Bindery only knows up to %d", e.Found, e.Known)
}

// SchemaVersionOf opens path read-only and returns MAX(version) of its
// schema_migrations. It returns ErrNotBinderyDatabase when the table is missing
// or has no rows.
func SchemaVersionOf(ctx context.Context, path string) (int, error) {
	if err := RejectAFPLockFilesystem("backup file", path); err != nil {
		return 0, err
	}
	d, err := sql.Open("sqlite", SQLiteFileURI(path, "mode=ro&_pragma=busy_timeout(5000)"))
	if err != nil {
		return 0, fmt.Errorf("open %q read-only: %w", path, err)
	}
	defer func() { _ = d.Close() }()
	d.SetMaxOpenConns(1)
	var v sql.NullInt64
	if err := d.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return 0, ErrNotBinderyDatabase
		}
		return 0, fmt.Errorf("read schema_migrations of %q: %w", path, err)
	}
	if !v.Valid {
		return 0, ErrNotBinderyDatabase
	}
	return int(v.Int64), nil
}

// CheckRestorable is CheckSQLiteFile plus the two questions a restore must
// answer before a file may replace the live database: is it a Bindery database,
// and can this build start on it. It returns the file's schema version.
func CheckRestorable(ctx context.Context, path string) (int, error) {
	if err := CheckSQLiteFile(ctx, path); err != nil {
		return 0, err
	}
	v, err := SchemaVersionOf(ctx, path)
	if err != nil {
		return 0, err
	}
	known, err := KnownSchemaVersion()
	if err != nil {
		return 0, err
	}
	if v > known {
		return v, &NewerSchemaError{Found: v, Known: known}
	}
	return v, nil
}

// CheckBackupFile is the cheap test for a file that is to serve as a rollback
// point: big enough to hold a database, a sound SQLite header, quick_check ok,
// and a readable schema_migrations. It returns the schema version. It does not
// run integrity_check, which reads every index entry and is slow on a large
// file; CheckSQLiteFile does, and the restore path uses it.
func CheckBackupFile(ctx context.Context, path string) (int, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if info.Size() < minDatabaseBytes {
		return 0, fmt.Errorf("%q is %d bytes, too small to be a database", path, info.Size())
	}
	if err := checkHeader(path); err != nil {
		return 0, err
	}
	// Before the first open: a locked open on a macOS SMB or AFP volume ends the
	// process (#4515), and usable() runs this on every file in the backups folder.
	if err := RejectAFPLockFilesystem("backup file", path); err != nil {
		return 0, err
	}
	d, err := sql.Open("sqlite", SQLiteFileURI(path, "mode=ro&_pragma=busy_timeout(5000)"))
	if err != nil {
		return 0, fmt.Errorf("open %q read-only: %w", path, err)
	}
	var result string
	err = d.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&result)
	_ = d.Close()
	if err != nil {
		return 0, fmt.Errorf("quick_check on %q: %w", path, err)
	}
	if !strings.EqualFold(result, "ok") {
		return 0, fmt.Errorf("quick_check on %q reported %q", path, result)
	}
	return SchemaVersionOf(ctx, path)
}

// checkHeader reads the 16 byte SQLite magic.
func checkHeader(path string) error {
	f, err := os.Open(path) // #nosec G304 -- callers pass a backups/ entry or the staging path
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return fmt.Errorf("open %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	header := make([]byte, len(sqliteHeaderMagic))
	n, err := f.Read(header)
	if err != nil || n != len(sqliteHeaderMagic) || string(header) != string(sqliteHeaderMagic) {
		return fmt.Errorf("%q is not a SQLite database file", path)
	}
	return nil
}
