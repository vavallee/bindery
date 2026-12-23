package backup

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// testStore returns a Store over a real file database, so VACUUM INTO runs on
// its own read only connection as it does in production.
func testStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return NewStore(database, dbPath, dir), database
}

// A path with a single quote confirms the quote doubling in VACUUM INTO, and a
// second write to the same path confirms SQLite's refusal reaches the caller.
func TestVacuumInto_QuotedPathAndCollision(t *testing.T) {
	store, _ := testStore(t)
	dst := filepath.Join(t.TempDir(), "name'with'quote.db")
	if err := store.vacuumInto(context.Background(), dst); err != nil {
		t.Fatalf("vacuumInto with quoted path: %v", err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("expected file at %q: %v", dst, err)
	}
	if err := store.vacuumInto(context.Background(), dst); err == nil {
		t.Fatal("expected error when destination exists")
	}
}

// The scheduled copy must not take the application's one pool connection.
func TestCreate_DoesNotUseThePoolConnection(t *testing.T) {
	store, database := testStore(t)
	conn, err := database.Conn(context.Background())
	if err != nil {
		t.Fatalf("hold pool connection: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := store.Create(context.Background(), ""); err != nil {
		t.Fatalf("create while the pool is busy: %v", err)
	}
}

// TestCreate_RefusesAFPLockFilesystem: a backups directory on a macOS SMB or
// AFP volume must fail with an error and leave nothing behind, rather than
// reach SQLite's lock on the destination (#4515).
func TestCreate_RefusesAFPLockFilesystem(t *testing.T) {
	s, _ := testStore(t)
	t.Cleanup(db.StubFilesystemForTest("smbfs", false))

	_, err := s.Create(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "smbfs") {
		t.Fatalf("want smbfs refusal, got %v", err)
	}
	entries, _ := os.ReadDir(s.Dir())
	if len(entries) != 0 {
		t.Errorf("refused backup left files: %v", entries)
	}
}
