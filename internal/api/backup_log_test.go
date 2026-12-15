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

	// Each line is checked on its own: a field on one line must not satisfy
	// the check for another.
	line := func(msg string) string {
		for _, l := range strings.Split(logs.String(), "\n") {
			if strings.Contains(l, `msg="`+msg+`"`) || strings.Contains(l, "msg="+msg+" ") {
				return l
			}
		}
		t.Errorf("no %q line in:\n%s", msg, logs.String())
		return ""
	}
	for msg, fields := range map[string][]string{
		"backup created":                   {"size=", "duration_ms="},
		"database restore staging started": {"path="},
		"database restore staged":          {"size=", "duration_ms="},
		"backup deleted":                   {"path=", "size="},
	} {
		l := line(msg)
		for _, f := range fields {
			if !strings.Contains(l, f) {
				t.Errorf("%q line lacks %q: %s", msg, f, l)
			}
		}
	}
}
