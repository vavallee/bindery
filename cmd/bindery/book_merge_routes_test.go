package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
)

// TestBookMergeRouteIsAdminOnly pins the gate on POST /book/{id}/merge (#1358):
// a merge deletes a book, so a role=user caller is refused before the handler
// runs, and a requester is refused by the allow list (see
// TestRequesterGuard_BothAPITreesAndURLBase).
func TestBookMergeRouteIsAdminOnly(t *testing.T) {
	for role, want := range map[string]int{
		auth.RoleUser:  http.StatusForbidden,
		auth.RoleAdmin: http.StatusNoContent,
	} {
		h := &stubAuthzGateHandler{}
		r := chi.NewRouter()
		registerBookMergeRoutes(r, stubMergeHandler{h})
		req := httptest.NewRequest(http.MethodPost, "/book/7/merge", strings.NewReader(`{"winnerId":8}`))
		req = req.WithContext(auth.WithUserRole(req.Context(), role))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("role %s: status %d, want %d", role, rec.Code, want)
		}
		if called := len(h.called) == 1; called != (want == http.StatusNoContent) {
			t.Errorf("role %s: handler called = %v", role, h.called)
		}
	}
}

type stubMergeHandler struct{ *stubAuthzGateHandler }

func (s stubMergeHandler) Merge(w http.ResponseWriter, _ *http.Request) { s.record("merge", w) }
