package db

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckBackupFile(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	good := filepath.Join(dir, "good.db")
	migratedDB(t, good, "x")
	known, _ := KnownSchemaVersion()
	if v, err := CheckBackupFile(ctx, good); err != nil || v != known {
		t.Errorf("good file: version %d err %v, want %d", v, err, known)
	}

	if _, err := CheckBackupFile(ctx, filepath.Join(dir, "missing.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file err = %v, want not exist", err)
	}

	small := filepath.Join(dir, "small.db")
	if err := os.WriteFile(small, []byte(sqliteHeaderMagic), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckBackupFile(ctx, small); err == nil {
		t.Error("a 16 byte file passed")
	}

	notSQLite := filepath.Join(dir, "text.db")
	if err := os.WriteFile(notSQLite, make([]byte, 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckBackupFile(ctx, notSQLite); err == nil {
		t.Error("8 KiB of zeros passed")
	}

	plain := filepath.Join(dir, "plain.db")
	writePlainSQLiteFile(t, plain, "x")
	pad(t, plain)
	if _, err := CheckBackupFile(ctx, plain); !errors.Is(err, ErrNotBinderyDatabase) {
		t.Errorf("no schema_migrations err = %v, want ErrNotBinderyDatabase", err)
	}

	damaged := filepath.Join(dir, "damaged.db")
	raw, _ := os.ReadFile(good)
	if err := os.WriteFile(damaged, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(damaged, os.O_RDWR, 0)
	junk := make([]byte, 4096)
	for i := range junk {
		junk[i] = byte(i*7 + 3)
	}
	_, _ = f.WriteAt(junk, int64(len(raw)/4096/2)*4096)
	f.Close()
	if _, err := CheckBackupFile(ctx, damaged); err == nil {
		t.Error("a file with a damaged page passed")
	}
}

// pad grows a small database past one page so the size floor is not what a test
// is exercising.
func pad(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if info, _ := f.Stat(); info.Size() >= minDatabaseBytes {
		return
	}
	if _, err := f.Write(make([]byte, minDatabaseBytes)); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaVersionOf_Errors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.db")
	d, err := openRawForTest(empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME)`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := SchemaVersionOf(ctx, empty); !errors.Is(err, ErrNotBinderyDatabase) {
		t.Errorf("empty table err = %v, want ErrNotBinderyDatabase", err)
	}
	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, []byte("this is not a database at all, just text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SchemaVersionOf(ctx, garbage); err == nil || errors.Is(err, ErrNotBinderyDatabase) {
		t.Errorf("garbage err = %v, want a read error", err)
	}
}

func TestWritePendingRestoreMeta_NeedsAStagedFile(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bindery.db")
	if err := WritePendingRestoreMeta(dbPath, "x.db", time.Now()); err == nil {
		t.Error("a note was written with no staged file")
	}
	if _, err := os.Stat(pendingMetaPath(dbPath)); err == nil {
		t.Error("a note exists for no file")
	}
}
