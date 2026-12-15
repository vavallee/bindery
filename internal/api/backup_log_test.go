package api

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestBackupLog_RestoreAndDelete(t *testing.T) {
	database, dbPath, dataDir := backupTestDB(t)
	h := NewBackupHandler(database, dbPath, dataDir)

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	if rec := callCreate(t, h); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	name := latestBackupName(t, dataDir)
	if rec := callRestore(t, h, name); rec.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	route := chi.NewRouteContext()
	route.URLParams.Add("filename", name)
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/backup/"+name, nil)
	rec := httptest.NewRecorder()
	h.Delete(rec, req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, route)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}

	got := logs.String()
	for _, want := range []string{
		`msg="backup created"`, `msg="database restore staging started" path=`,
		`msg="database restore staged"`, "duration_ms=", `msg="backup deleted" path=`, "size=",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
}
