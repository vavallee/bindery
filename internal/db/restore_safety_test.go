package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// migratedDB opens a fresh, fully migrated database at path with one settings
// row (key restore.marker) and closes it.
func migratedDB(t *testing.T, path, marker string) {
	t.Helper()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO settings (key, value) VALUES ('restore.marker', ?)`, marker); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
}

// markerOf reads restore.marker from a database file without migrating it.
func markerOf(t *testing.T, path string) string {
	t.Helper()
	d, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var v string
	if err := d.QueryRow(`SELECT value FROM settings WHERE key = 'restore.marker'`).Scan(&v); err != nil {
		t.Fatalf("read marker of %s: %v", path, err)
	}
	return v
}

// stage copies src to the pending restore path of dbPath, the way the restore
// handler does, and returns nothing: the marker tells which file went in.
func stage(t *testing.T, dbPath, src string) {
	t.Helper()
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PendingRestorePath(dbPath), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// newerBackup writes a migrated database whose schema_migrations lists a
// version this build does not know, as a newer Bindery would leave.
func newerBackup(t *testing.T, path string) {
	t.Helper()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`INSERT INTO schema_migrations (version) VALUES (9999)`); err != nil {
		t.Fatal(err)
	}
	// Checkpoint into the main file so a plain copy carries the row.
	if _, err := d.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
}

func TestApplyPendingRestore_NewerSchemaKeepsTheLiveDatabase(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live-data")
	donor := filepath.Join(dir, "donor.db")
	newerBackup(t, donor)
	stage(t, dbPath, donor)

	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "live-data" {
		t.Errorf("live database marker = %q, want live-data", got)
	}
	if _, err := os.Stat(dbPath + RestoreFailedSuffix); err != nil {
		t.Errorf("the refused file was not moved aside: %v", err)
	}
	if _, err := os.Stat(PendingRestorePath(dbPath)); err == nil {
		t.Error("the refused file is still pending")
	}
	d, err := Open(dbPath)
	if err != nil {
		t.Fatalf("the instance does not start after the refused restore: %v", err)
	}
	d.Close()
}

func TestApplyPendingRestore_FileWithoutSchemaMigrationsIsRefused(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live-data")
	other := filepath.Join(dir, "other.db")
	writePlainSQLiteFile(t, other, "not bindery")
	stage(t, dbPath, other)

	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "live-data" {
		t.Errorf("live database marker = %q, want live-data", got)
	}
	if _, err := os.Stat(dbPath + RestoreFailedSuffix); err != nil {
		t.Errorf("the refused file was not moved aside: %v", err)
	}
}

func TestCheckRestorable_NamesBothVersions(t *testing.T) {
	dir := t.TempDir()
	donor := filepath.Join(dir, "donor.db")
	newerBackup(t, donor)
	_, err := CheckRestorable(context.Background(), donor)
	var newer *NewerSchemaError
	if !errors.As(err, &newer) {
		t.Fatalf("err = %v, want a NewerSchemaError", err)
	}
	known, _ := KnownSchemaVersion()
	if newer.Found != 9999 || newer.Known != known {
		t.Errorf("found %d known %d, want 9999 and %d", newer.Found, newer.Known, known)
	}
	if !strings.Contains(err.Error(), "9999") || !strings.Contains(err.Error(), strconv.Itoa(known)) {
		t.Errorf("message %q lacks the versions", err)
	}
	plain := filepath.Join(dir, "plain.db")
	writePlainSQLiteFile(t, plain, "x")
	if _, err := CheckRestorable(context.Background(), plain); !errors.Is(err, ErrNotBinderyDatabase) {
		t.Errorf("err = %v, want ErrNotBinderyDatabase", err)
	}
}

// The replaced database is kept, with its WAL beside it under the matching
// name so SQLite pairs them, and only the most recent one is kept.
func TestApplyPendingRestore_KeepsTheReplacedDatabaseAsPreRestore(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "first-live")
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "from-backup")
	// A WAL and SHM left by a killed process.
	if err := os.WriteFile(dbPath+"-wal", []byte("wal bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+"-shm", []byte("shm bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage(t, dbPath, good)

	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "from-backup" {
		t.Fatalf("live marker = %q, want from-backup", got)
	}
	// Read the WAL before opening the database: SQLite discards a WAL it cannot use.
	if b, err := os.ReadFile(dbPath + PreRestoreSuffix + "-wal"); err != nil || string(b) != "wal bytes" {
		t.Errorf("the replaced WAL was not kept beside it: %q %v", b, err)
	}
	if got := markerOf(t, dbPath+PreRestoreSuffix); got != "first-live" {
		t.Errorf("pre-restore marker = %q, want first-live", got)
	}
	for _, p := range []string{dbPath + "-wal", dbPath + "-shm", dbPath + PreRestoreSuffix + "-shm"} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s was left behind", filepath.Base(p))
		}
	}

	// A second restore replaces the kept copy with the database it replaced.
	d, err := Open(dbPath) // normal use between the two restores
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE settings SET value = 'second-live' WHERE key = 'restore.marker'`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	stage(t, dbPath, good)
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath+PreRestoreSuffix); got != "second-live" {
		t.Errorf("pre-restore marker = %q after the second restore, want second-live", got)
	}
	if b, err := os.ReadFile(dbPath + PreRestoreSuffix + "-wal"); err == nil && string(b) == "wal bytes" {
		t.Error("the first restore's WAL outlived the second restore")
	}
}

// A crash after the live database was set aside and before the staged file was
// renamed leaves no live database and a pending file: the next start finishes.
func TestApplyPendingRestore_FinishesAfterACrashMidSwap(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "from-backup")
	migratedDB(t, dbPath, "live")
	if err := os.Rename(dbPath, dbPath+PreRestoreSuffix); err != nil { // the crash point
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+"-wal", []byte("stray wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage(t, dbPath, good)
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "from-backup" {
		t.Errorf("live marker = %q", got)
	}
	if got := markerOf(t, dbPath+PreRestoreSuffix); got != "live" {
		t.Errorf("pre-restore marker = %q, want the database set aside before the crash", got)
	}
	if _, err := os.Stat(dbPath + "-wal"); err == nil {
		t.Error("a stray WAL was left beside the restored database")
	}
}

// A restored file moved in by hand keeps its old modification time; after the
// swap the live database must look written now, or the pre migration backup
// takes an old file for one that is unchanged since its own backup.
func TestApplyPendingRestore_RestoredDatabaseGetsTheCurrentModificationTime(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live")
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "backup")
	stage(t, dbPath, good)
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(PendingRestorePath(dbPath), old, old); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(info.ModTime()) > time.Minute {
		t.Errorf("restored database modification time is %s old, want about now", time.Since(info.ModTime()))
	}
}

// Restoring a wrong file A and then a wrong file B must not delete the
// original: two generations are kept, newest first.
func TestApplyPendingRestore_KeepsTwoGenerations(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "original")
	a := filepath.Join(dir, "a.db")
	migratedDB(t, a, "wrong-a")
	b := filepath.Join(dir, "b.db")
	migratedDB(t, b, "wrong-b")
	stage(t, dbPath, a)
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	stage(t, dbPath, b)
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "wrong-b" {
		t.Errorf("live = %q", got)
	}
	if got := markerOf(t, dbPath+PreRestoreSuffix); got != "wrong-a" {
		t.Errorf("newest kept copy = %q, want wrong-a", got)
	}
	if got := markerOf(t, dbPath+PreRestoreSuffix+".1"); got != "original" {
		t.Errorf("older kept copy = %q, want original", got)
	}
	// A third restore drops the oldest generation.
	stage(t, dbPath, a)
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath+PreRestoreSuffix+".1"); got != "wrong-a" {
		t.Errorf("older kept copy after a third restore = %q, want wrong-a", got)
	}
}

func openRawForTest(path string) (*sql.DB, error) { return sql.Open("sqlite", path) }

// A staged file that cannot be moved aside is reported, not applied.
func TestApplyPendingRestore_DirectoryAsPendingFileIsAnError(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bindery.db")
	if err := os.Mkdir(PendingRestorePath(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err == nil {
		t.Error("a directory at the pending path was accepted")
	}
}

// stageWithWAL stages a database whose last write is only in its WAL, as a file
// copied by hand from a running instance would be.
func stageWithWAL(t *testing.T, dbPath string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "running.db")
	migratedDB(t, src, "in-main-file")
	d, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetMaxOpenConns(1)
	if _, err := d.Exec(`PRAGMA wal_autocheckpoint = 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE settings SET value = 'in-wal' WHERE key = 'restore.marker'`); err != nil {
		t.Fatal(err)
	}
	stage(t, dbPath, src)
	wal, err := os.ReadFile(src + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if len(wal) == 0 {
		t.Fatal("the source WAL is empty")
	}
	if err := os.WriteFile(PendingRestorePath(dbPath)+"-wal", wal, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Only the staged main file is installed, so a staged file whose data is partly
// in a WAL beside it would come up without that data.
func TestApplyPendingRestore_StagedFileWithAWALIsRefused(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live-data")
	stageWithWAL(t, dbPath)

	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "live-data" {
		t.Errorf("live database marker = %q, want live-data", got)
	}
	if _, err := os.Stat(dbPath + RestoreFailedSuffix); err != nil {
		t.Errorf("the refused file was not moved aside: %v", err)
	}
	if got := markerOf(t, dbPath+RestoreFailedSuffix); got != "in-wal" {
		t.Errorf("refused file marker = %q, want in-wal: its WAL must stay beside it", got)
	}
	for _, sfx := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(PendingRestorePath(dbPath) + sfx); err == nil {
			t.Errorf("%s is still pending", PendingRestorePath(dbPath)+sfx)
		}
	}
}

// Checking a staged file must not leave SQLite's sidecars for it behind.
func TestApplyPendingRestore_CheckLeavesNoSidecars(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "from-backup")
	migratedDB(t, dbPath, "live")
	stage(t, dbPath, good)

	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "from-backup" {
		t.Errorf("live marker = %q, want from-backup", got)
	}
	for _, sfx := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(PendingRestorePath(dbPath) + sfx); err == nil {
			t.Errorf("%s was left behind", PendingRestorePath(dbPath)+sfx)
		}
	}
}

func TestStatPendingRestore_SaysAStagedWALIsNotInstalled(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bindery.db")
	stageWithWAL(t, dbPath)
	st, err := StatPendingRestore(dbPath)
	if err != nil || st == nil || !strings.Contains(st.Problem, "write ahead log") {
		t.Errorf("status = %+v, %v, want a problem naming the write ahead log", st, err)
	}
}
