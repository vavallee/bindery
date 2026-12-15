package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/backup"
	"github.com/vavallee/bindery/internal/db"
)

// A backup taken before migrating shows in the Settings list and restores
// through the same handler as any other (#4489).
func TestBackup_PreMigrationFileListsAndRestores(t *testing.T) {
	database, dbPath, dataDir := backupTestDB(t)
	if _, err := database.Exec(`INSERT INTO notes (id, body) VALUES (1, 'before')`); err != nil {
		t.Fatal(err)
	}
	snap, err := backup.NewStore(database, dbPath, dataDir).CreatePreMigration(t.Context(), 146, 147)
	if err != nil {
		t.Fatal(err)
	}
	h := NewBackupHandler(database, dbPath, dataDir)

	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/backup", nil))
	var listed []struct{ Name string }
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range listed {
		found = found || f.Name == snap.Name
	}
	if !found {
		t.Fatalf("%s missing from the backup list: %s", snap.Name, rec.Body.String())
	}

	if rec := callRestore(t, h, snap.Name); rec.Code != http.StatusOK {
		t.Fatalf("restore: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(db.PendingRestorePath(dbPath)); err != nil {
		t.Fatalf("restore staged nothing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "backups", snap.Name)); err != nil {
		t.Fatal(err)
	}
}
