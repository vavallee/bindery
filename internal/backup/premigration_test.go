package backup

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// hookOpen opens path with the pre migration backup wired in, as main does.
func hookOpen(t *testing.T, dbPath, dataDir string) (*sql.DB, error) {
	t.Helper()
	return db.Open(dbPath, db.WithPreMigrationBackup(PreMigrationHook(dbPath, dataDir)))
}

// rewind makes a fully migrated database look one release behind: migration
// 147 is idempotent once its two tables are dropped, so it is pending again. It
// returns the schema version the database is left at.
func rewind(t *testing.T, dbPath string) int {
	t.Helper()
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{`DROP TABLE request_auto_approvals`, `DELETE FROM schema_migrations WHERE version = 147`,
		`INSERT INTO settings (key, value) VALUES ('marker', 'kept') ON CONFLICT(key) DO UPDATE SET value = 'kept'`} {
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return schemaVersion(t, d)
}

func schemaVersion(t *testing.T, d *sql.DB) int {
	t.Helper()
	var v int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func preMigrationFiles(t *testing.T, dataDir string) []string {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(dataDir, "backups", "*"+preMigrationMarker+"*.db"))
	return matches
}

func TestPreMigration_NewDatabaseTakesNoBackup(t *testing.T) {
	dir := t.TempDir()
	d, err := hookOpen(t, filepath.Join(dir, "b.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := os.Stat(filepath.Join(dir, "backups")); err == nil {
		t.Fatal("a new database created a backup directory")
	}
}

func TestPreMigration_NothingPendingTakesNoBackup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	for range 2 {
		d, err := hookOpen(t, p, dir)
		if err != nil {
			t.Fatal(err)
		}
		d.Close()
	}
	if got := preMigrationFiles(t, dir); len(got) != 0 {
		t.Fatalf("restart with nothing pending wrote %v", got)
	}
}

func TestPreMigration_PendingWritesRestorableBackupNamedWithVersion(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	from := rewind(t, p)

	d, err := hookOpen(t, p, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if schemaVersion(t, d) <= from {
		t.Fatal("migrations did not run")
	}
	files := preMigrationFiles(t, dir)
	if len(files) != 1 {
		t.Fatalf("want one pre migration backup, got %v", files)
	}
	name := filepath.Base(files[0])
	if !preMigrationNameRe.MatchString(name) || !strings.HasSuffix(name, "from_"+strconv.Itoa(from)+".db") {
		t.Fatalf("name %q does not record from version %d", name, from)
	}
	if fi, _ := os.Stat(files[0]); fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %v, want 0600", fi.Mode().Perm())
	}

	// Restore it the way the Settings flow does: stage it, then Open applies it.
	d.Close()
	staged := db.PendingRestorePath(p)
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, data, 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := db.Open(p) // no hook: only the restore is under test
	if err != nil {
		t.Fatalf("open after restore: %v", err)
	}
	defer restored.Close()
	// The restored file was at `from`; Open then migrates it forward again.
	var v string
	if err := restored.QueryRow(`SELECT value FROM settings WHERE key = 'marker'`).Scan(&v); err != nil || v != "kept" {
		t.Fatalf("restored database lost its data: %q %v", v, err)
	}
}

func TestPreMigration_FailureLeavesVersionUnchanged(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	from := rewind(t, p)
	if err := os.WriteFile(filepath.Join(dir, "backups"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := hookOpen(t, p, dir)
	if err == nil {
		d.Close()
		t.Fatal("Open succeeded without a backup")
	}
	if !strings.Contains(err.Error(), "back up before migrating") {
		t.Fatalf("unclear error: %v", err)
	}
	raw, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if got := schemaVersion(t, raw); got != from {
		t.Fatalf("schema version %d after failed backup, want %d", got, from)
	}
}

func TestPreMigration_OffRunsMigrationsWithoutBackup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	from := rewind(t, p)
	d, err := db.Open(p) // no hook is what BINDERY_PRE_MIGRATION_BACKUP=off gives
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if schemaVersion(t, d) <= from {
		t.Fatal("migrations did not run")
	}
	if got := preMigrationFiles(t, dir); len(got) != 0 {
		t.Fatalf("backup written while off: %v", got)
	}
}

func TestPreMigration_RetentionKeepsThreeAndTouchesOnlyItsOwn(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	d, err := db.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	bdir := filepath.Join(dir, "backups")
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		t.Fatal(err)
	}
	others := []string{
		"bindery_20200101_000000.db",
		"bindery_20200101_000000_mylabel.db",
		"bindery_20200101_000000__scheduled.db",
		"bindery_20200101_000000__scheduled.db.tmp",
	}
	old := []string{
		"bindery_20200101_000001__premigration_from_100.db",
		"bindery_20200102_000001__premigration_from_101.db",
		"bindery_20200103_000001__premigration_from_102.db",
		"bindery_20200104_000001__premigration_from_103.db",
	}
	for _, n := range append(append([]string{}, others...), old...) {
		if err := os.WriteFile(filepath.Join(bdir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := NewStore(d, p, dir).CreatePreMigration(t.Context(), 146)
	if err != nil {
		t.Fatal(err)
	}
	left := preMigrationFiles(t, dir)
	if len(left) != PreMigrationKeep {
		t.Fatalf("kept %d, want %d: %v", len(left), PreMigrationKeep, left)
	}
	for _, gone := range old[:2] {
		if _, err := os.Stat(filepath.Join(bdir, gone)); err == nil {
			t.Errorf("%s should have been pruned", gone)
		}
	}
	if _, err := os.Stat(snap.Path); err != nil {
		t.Errorf("fresh backup pruned: %v", err)
	}
	for _, n := range others {
		if _, err := os.Stat(filepath.Join(bdir, n)); err != nil {
			t.Errorf("%s was touched by pre migration retention", n)
		}
	}
}

// The scheduled rotation must not count or delete pre migration backups, and a
// pre migration backup must not be taken for a scheduled one.
func TestPreMigration_ScheduledRetentionLeavesThemAlone(t *testing.T) {
	name := "bindery_20200101_000001__premigration_from_100.db"
	if scheduledNameRe.MatchString(name) {
		t.Fatal("a pre migration backup matches the scheduled pattern")
	}
	if !regexp.MustCompile(`^bindery_[A-Za-z0-9_-]+\.db$`).MatchString(name) {
		t.Fatal("name is outside the shape the backup list and restore accept")
	}
}
