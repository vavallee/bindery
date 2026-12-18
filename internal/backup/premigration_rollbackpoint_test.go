package backup

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// fileHolds reports whether the database file at path has a settings row whose
// value is value.
func fileHolds(t *testing.T, path, value string) bool {
	t.Helper()
	d, err := sql.Open("sqlite", db.SQLiteFileURI(path, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM settings WHERE value = ?`, value).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// A rollback by restoring the pre migration backup, work under the older build,
// and an upgrade again the same day: the second upgrade must leave a rollback
// point that holds the work done in between.
func TestPreMigration_RetryAfterRollbackWritesBackupWithTheNewRows(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "b.db")
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	rewind(t, dbPath)

	d, err = hookOpen(t, dbPath, dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	first := preMigrationFiles(t, dir)
	if len(first) != 1 {
		t.Fatalf("want one backup after the first upgrade, got %v", first)
	}

	raw, err := os.ReadFile(first[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db.PendingRestorePath(dbPath), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", dbPath) // the older build: no migration 147
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO settings (key, value) VALUES ('after.rollback', 'ten hours of work')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	d, err = hookOpen(t, dbPath, dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()

	held := false
	for _, f := range preMigrationFiles(t, dir) {
		if fileHolds(t, f, "ten hours of work") {
			held = true
		}
	}
	if !held {
		t.Errorf("no backup holds the rows written after the rollback; backups: %v", preMigrationFiles(t, dir))
	}
}

// The older build ran on the database in place (no restore) after a failed
// upgrade, wrote, and the upgrade is retried: the same rule applies.
func TestPreMigration_WritesSinceTheBackupMeanANewBackup(t *testing.T) {
	st, bdir := storeAt(t)
	from, to := schemaVersion(t, st.db), schemaVersion(t, st.db)+1
	if _, err := st.CreatePreMigration(t.Context(), from, to); err != nil {
		t.Fatal(err)
	}
	if snap, err := st.CreatePreMigration(t.Context(), from, to); err != nil || !snap.Skipped {
		t.Fatalf("nothing was written since: snap=%+v err=%v, want skipped", snap, err)
	}
	if _, err := st.db.Exec(`INSERT INTO settings (key, value) VALUES ('written.later', 'later')`); err != nil {
		t.Fatal(err)
	}
	snap, err := st.CreatePreMigration(t.Context(), from, to)
	if err != nil || snap.Skipped {
		t.Fatalf("a write since the backup: snap=%+v err=%v, want a new backup", snap, err)
	}
	if !fileHolds(t, filepath.Join(bdir, snap.Name), "later") {
		t.Error("the new backup does not hold the later write")
	}
}

// Restarts after a partial apply write the live file, so each takes its own
// copy. The first copy, the one from the schema before any migration, must
// survive however many there are.
func TestPreMigration_OriginalRollbackPointSurvivesRestartsAfterPartialApply(t *testing.T) {
	st, bdir := storeAt(t)
	first, err := st.CreatePreMigration(t.Context(), 146, 149)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		// A migration applied between restarts writes the live file.
		if _, err := st.db.Exec(`INSERT INTO settings (key, value) VALUES (?, 'x')`, "partial."+strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
		// A different from each time, so each copy has its own file name.
		if _, err := st.CreatePreMigration(t.Context(), 147+i, 149); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(bdir, first.Name)); err != nil {
		t.Errorf("the backup from before the first migration was evicted: %v", err)
	}
	if n := len(st.listPreMigration()); n > PreMigrationKeep {
		t.Errorf("%d backups kept, want at most %d", n, PreMigrationKeep)
	}
}
