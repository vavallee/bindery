package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// writeBackupWithVersion puts a backup in the backups folder whose
// schema_migrations top version is version.
func writeBackupWithVersion(t *testing.T, dataDir, name string, version int) {
	t.Helper()
	dir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(filepath.Join(t.TempDir(), "donor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if version > 0 {
		if _, err := d.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, version); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(`VACUUM INTO '` + filepath.Join(dir, name) + `'`); err != nil {
		t.Fatal(err)
	}
}

func TestRestore_RefusesABackupFromANewerBuildNamingBothVersions(t *testing.T) {
	database, dbPath, dataDir := backupTestDB(t)
	h := NewBackupHandler(database, dbPath, dataDir)
	writeBackupWithVersion(t, dataDir, "bindery_20261201_000000.db", 9999)

	rec := callRestore(t, h, "bindery_20261201_000000.db")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body %s", rec.Code, rec.Body.String())
	}
	known, _ := db.KnownSchemaVersion()
	for _, want := range []string{"9999", strconv.Itoa(known)} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body %s lacks %s", rec.Body.String(), want)
		}
	}
	if _, err := os.Stat(db.PendingRestorePath(dbPath)); !os.IsNotExist(err) {
		t.Errorf("a refused restore was staged: %v", err)
	}
}

func TestRestore_RefusesAFileThatIsNotABinderyDatabase(t *testing.T) {
	database, dbPath, dataDir := backupTestDB(t)
	h := NewBackupHandler(database, dbPath, dataDir)
	dir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`DROP TABLE schema_migrations`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`VACUUM INTO '` + filepath.Join(dir, "bindery_20261201_000001.db") + `'`); err != nil {
		t.Fatal(err)
	}
	rec := callRestore(t, h, "bindery_20261201_000001.db")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "schema_migrations") {
		t.Fatalf("status = %d body %s, want 400 naming schema_migrations", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(db.PendingRestorePath(dbPath)); !os.IsNotExist(err) {
		t.Errorf("a refused restore was staged: %v", err)
	}
}

func pendingRequest(method string) *http.Request {
	return httptest.NewRequest(method, "/api/v1/system/backup/pending-restore", nil)
}

func TestPendingRestore_StatusAndCancel(t *testing.T) {
	database, dbPath, dataDir := backupTestDB(t)
	h := NewBackupHandler(database, dbPath, dataDir)

	rec := httptest.NewRecorder()
	h.PendingRestore(rec, pendingRequest(http.MethodGet))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":false`) {
		t.Fatalf("nothing staged: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.CancelPendingRestore(rec, pendingRequest(http.MethodDelete))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cancel with nothing staged = %d, want 404", rec.Code)
	}

	if _, err := database.Exec(`INSERT INTO notes (id, body) VALUES (1, 'x')`); err != nil {
		t.Fatal(err)
	}
	snap, err := h.CreateSnapshot(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if rec := callRestore(t, h, snap.Name); rec.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.PendingRestore(rec, pendingRequest(http.MethodGet))
	var got struct {
		Pending       bool   `json:"pending"`
		Source        string `json:"source"`
		StagedAt      string `json:"stagedAt"`
		ExpiresAt     string `json:"expiresAt"`
		SchemaVersion int    `json:"schemaVersion"`
		Problem       string `json:"problem"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Pending || got.Source != snap.Name || got.StagedAt == "" || got.ExpiresAt == "" || got.SchemaVersion != 1 || got.Problem != "" {
		t.Errorf("status = %+v", got)
	}

	rec = httptest.NewRecorder()
	h.CancelPendingRestore(rec, pendingRequest(http.MethodDelete))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(db.PendingRestorePath(dbPath)); !os.IsNotExist(err) {
		t.Errorf("the staged file survived the cancel: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "backups", snap.Name)); err != nil {
		t.Errorf("cancel removed the backup itself: %v", err)
	}
}

// A file staged by hand has no source and no expiry, and a newer schema shows as
// a problem the next start would refuse.
func TestPendingRestore_HandStagedFileWithANewerSchema(t *testing.T) {
	database, dbPath, dataDir := backupTestDB(t)
	h := NewBackupHandler(database, dbPath, dataDir)
	writeBackupWithVersion(t, dataDir, "donor.db", 9999)
	raw, err := os.ReadFile(filepath.Join(dataDir, "backups", "donor.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db.PendingRestorePath(dbPath), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.PendingRestore(rec, pendingRequest(http.MethodGet))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["pending"] != true || got["source"] != "" || got["problem"] == "" {
		t.Errorf("status = %v", got)
	}
	if _, has := got["expiresAt"]; has {
		t.Errorf("a hand staged file reports an expiry: %v", got)
	}
}

// A corrupt backup keeps its own answer, distinct from the version and the
// foreign database refusals.
func TestRestore_RefusesATruncatedBackup(t *testing.T) {
	database, dbPath, dataDir := backupTestDB(t)
	h := NewBackupHandler(database, dbPath, dataDir)
	dir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bindery_20261201_000002.db"), []byte("SQLite format 3\x00 cut short"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := callRestore(t, h, "bindery_20261201_000002.db")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not a valid SQLite") {
		t.Errorf("status %d body %s", rec.Code, rec.Body.String())
	}
}
