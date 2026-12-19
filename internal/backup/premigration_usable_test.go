package backup

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// A file with the right name and header but no content is not a rollback
// point.
func TestPreMigration_TruncatedFileDoesNotCover(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "b.db")
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := NewStore(d, dbPath, dir)
	if err := os.MkdirAll(s.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(s.Dir(), "bindery_20260101_000000__premigration_from_5_to_10.db")
	if err := os.WriteFile(stub, []byte(sqliteHeader+"truncated"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := s.CreatePreMigration(context.Background(), 5, 10)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Skipped {
		t.Error("a 25 byte file was accepted as the rollback point")
	}
}

// A database with a sound structure but no schema_migrations is not a Bindery
// backup either.
func TestPreMigration_SoundFileWithoutSchemaMigrationsDoesNotCover(t *testing.T) {
	st, bdir := storeAt(t)
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(bdir, "bindery_20260101_000000__premigration_from_5_to_10.db")
	o, err := sql.Open("sqlite", other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Exec(`CREATE TABLE unrelated (a TEXT); INSERT INTO unrelated VALUES (randomblob(8000))`); err != nil {
		t.Fatal(err)
	}
	o.Close()
	snap, err := st.CreatePreMigration(t.Context(), 5, 10)
	if err != nil || snap.Skipped {
		t.Fatalf("snap=%+v err=%v, want a new backup", snap, err)
	}
}
