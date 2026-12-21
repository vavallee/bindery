package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
)

type stubForgetMissing struct{ calls int }

func (s *stubForgetMissing) Run(w http.ResponseWriter, _ *http.Request) {
	s.calls++
	w.WriteHeader(http.StatusNoContent)
}

// TestForgetMissingRouteRequiresAdmin: the action drops rows across every
// user's books, so a user role, or no role, is refused before the handler.
func TestForgetMissingRouteRequiresAdmin(t *testing.T) {
	for _, role := range []string{"user", ""} {
		h := &stubForgetMissing{}
		router := chi.NewRouter()
		registerForgetMissingRoute(router, h)
		req := httptest.NewRequest(http.MethodPost, "/library/forget-missing", nil)
		if role != "" {
			req = req.WithContext(auth.WithUserRole(req.Context(), role))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || h.calls != 0 {
			t.Fatalf("role %q: status %d, calls %d; want 403 and none", role, rec.Code, h.calls)
		}
	}
}

func TestForgetMissingRouteAllowsAdminPostOnly(t *testing.T) {
	h := &stubForgetMissing{}
	router := chi.NewRouter()
	registerForgetMissingRoute(router, h)
	for method, want := range map[string]int{http.MethodPost: http.StatusNoContent, http.MethodGet: http.StatusMethodNotAllowed} {
		req := httptest.NewRequest(method, "/library/forget-missing", nil)
		req = req.WithContext(auth.WithUserRole(req.Context(), "admin"))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: status %d, want %d", method, rec.Code, want)
		}
	}
}
