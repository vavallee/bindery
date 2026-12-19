package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/api"
	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
)

// The pending restore status and cancel routes are admin only, and a refused
// cancel leaves the staged file alone.
func TestPendingRestoreRoutesRequireAdmin(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := os.WriteFile(db.PendingRestorePath(dbPath), []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	registerBackupRoutes(router, api.NewBackupHandler(database, dbPath, dir))

	for _, tc := range []struct{ method string }{{http.MethodGet}, {http.MethodDelete}} {
		for _, role := range []string{"user", "requester"} {
			req := httptest.NewRequest(tc.method, "/backup/pending-restore", nil)
			req = req.WithContext(auth.WithUserRole(req.Context(), role))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s as %s = %d, want 403", tc.method, role, rec.Code)
			}
		}
	}
	if _, err := os.Stat(db.PendingRestorePath(dbPath)); err != nil {
		t.Errorf("a refused cancel removed the staged file: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/backup/pending-restore", nil)
	req = req.WithContext(auth.WithUserRole(req.Context(), "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET as admin = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodDelete, "/backup/pending-restore", nil)
	req = req.WithContext(auth.WithUserRole(req.Context(), "admin"))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("DELETE as admin = %d, want 204: %s", rec.Code, rec.Body.String())
	}
}
