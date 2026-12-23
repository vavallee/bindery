package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/api"
	"github.com/vavallee/bindery/internal/auth"
)

// stubManualImportRoutes answers 204 for every route. The two body routes
// report how many bytes they could read.
type stubManualImportRoutes struct {
	called []string
	read   int64
	err    error
}

func (s *stubManualImportRoutes) ok(name string, w http.ResponseWriter) {
	s.called = append(s.called, name)
	w.WriteHeader(http.StatusNoContent)
}
func (s *stubManualImportRoutes) drain(name string, w http.ResponseWriter, r *http.Request) {
	s.read, s.err = io.Copy(io.Discard, r.Body)
	s.ok(name, w)
}
func (s *stubManualImportRoutes) Lookup(w http.ResponseWriter, _ *http.Request) { s.ok("lookup", w) }
func (s *stubManualImportRoutes) BrowseFolders(w http.ResponseWriter, _ *http.Request) {
	s.ok("folders", w)
}
func (s *stubManualImportRoutes) Scan(w http.ResponseWriter, _ *http.Request) { s.ok("scan", w) }
func (s *stubManualImportRoutes) Import(w http.ResponseWriter, r *http.Request) {
	s.drain("import", w, r)
}
func (s *stubManualImportRoutes) UploadEPUB(w http.ResponseWriter, r *http.Request) {
	s.drain("upload", w, r)
}
func (s *stubManualImportRoutes) ImportBatch(w http.ResponseWriter, _ *http.Request) {
	s.ok("batch", w)
}
func (s *stubManualImportRoutes) Reassign(w http.ResponseWriter, _ *http.Request) {
	s.ok("reassign", w)
}
func (s *stubManualImportRoutes) ReassignPreview(w http.ResponseWriter, _ *http.Request) {
	s.ok("preview", w)
}
func (s *stubManualImportRoutes) MatchDownload(w http.ResponseWriter, _ *http.Request) {
	s.ok("match", w)
}
func (s *stubManualImportRoutes) StartMatchAll(w http.ResponseWriter, _ *http.Request) {
	s.ok("match-all-start", w)
}
func (s *stubManualImportRoutes) MatchAllStatus(w http.ResponseWriter, _ *http.Request) {
	s.ok("match-all-status", w)
}
func (s *stubManualImportRoutes) CancelMatchAll(w http.ResponseWriter, _ *http.Request) {
	s.ok("match-all-cancel", w)
}

func serveManualImportRoute(method, path, role string, body io.Reader) (*httptest.ResponseRecorder, *stubManualImportRoutes) {
	stub := &stubManualImportRoutes{}
	router := chi.NewRouter()
	// The body limit chain main.go installs at the router root.
	router.Use(api.PreserveRawBody, api.MaxRequestBody)
	registerManualImportRoutes(router, stub)
	req := httptest.NewRequest(method, path, body)
	req = req.WithContext(auth.WithUserRole(req.Context(), role))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec, stub
}

func TestManualImportRoutesAreAdminOnlyIncludingTheEPUBUpload(t *testing.T) {
	routes := []struct{ method, path, called string }{
		{http.MethodGet, "/queue/manual-import/lookup", "lookup"},
		{http.MethodGet, "/queue/manual-import/folders", "folders"},
		{http.MethodGet, "/queue/manual-import/scan", "scan"},
		{http.MethodPost, "/queue/manual-import", "import"},
		{http.MethodPost, "/book/7/epub", "upload"},
		{http.MethodPost, "/queue/manual-import/batch", "batch"},
		{http.MethodPost, "/queue/manual-import/reassign", "reassign"},
		{http.MethodGet, "/queue/manual-import/reassign/preview", "preview"},
		{http.MethodPost, "/queue/manual-import/match", "match"},
		{http.MethodPost, "/queue/manual-import/match-all", "match-all-start"},
		{http.MethodGet, "/queue/manual-import/match-all", "match-all-status"},
		{http.MethodDelete, "/queue/manual-import/match-all", "match-all-cancel"},
	}
	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			rec, stub := serveManualImportRoute(rt.method, rt.path, "user", strings.NewReader("{}"))
			if rec.Code != http.StatusForbidden || len(stub.called) != 0 {
				t.Fatalf("user: status = %d, called = %v, want 403 and nothing called", rec.Code, stub.called)
			}
			rec, stub = serveManualImportRoute(rt.method, rt.path, "admin", strings.NewReader("{}"))
			if rec.Code != http.StatusNoContent || len(stub.called) != 1 || stub.called[0] != rt.called {
				t.Fatalf("admin: status = %d, called = %v, want 204 and [%s]", rec.Code, stub.called, rt.called)
			}
		})
	}
}

func TestEPUBUploadRouteRaisesTheBodyLimitForItselfOnly(t *testing.T) {
	big := strings.Repeat("a", int(api.DefaultMaxRequestBody)*2)
	_, stub := serveManualImportRoute(http.MethodPost, "/book/7/epub", "admin", strings.NewReader(big))
	if stub.err != nil || stub.read != int64(len(big)) {
		t.Fatalf("upload read %d of %d bytes, err = %v: the route is still capped at the default", stub.read, len(big), stub.err)
	}
	_, stub = serveManualImportRoute(http.MethodPost, "/queue/manual-import", "admin", strings.NewReader(big))
	if stub.err == nil {
		t.Fatalf("manual import read %d bytes: the default cap must still apply to other routes", stub.read)
	}
}
