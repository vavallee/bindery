package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
)

// TestAuthChangePasswordCoverageRefusals covers the refusals in front of the
// hash update. Each one must leave the stored hash untouched.
func TestAuthChangePasswordCoverageRefusals(t *testing.T) {
	h, users, _, ctx := newAuthFixture(t)
	hash, err := auth.HashPassword("original-password")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := users.Create(ctx, "alice", hash)
	if err != nil {
		t.Fatal(err)
	}

	change := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ChangePassword(rec, req)
		return rec
	}
	post := func(body string) *http.Request {
		return httptest.NewRequest(http.MethodPost, "/api/v1/auth/password", strings.NewReader(body))
	}
	asAlice := func(r *http.Request) *http.Request {
		return r.WithContext(auth.WithUserID(r.Context(), alice.ID))
	}
	good := `{"currentPassword":"original-password","newPassword":"brand-new-password"}`

	if rec := change(asAlice(post(`{`))); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad body: %d, want 400", rec.Code)
	}
	if rec := change(asAlice(post(`{"currentPassword":"original-password","newPassword":"short"}`))); rec.Code != http.StatusBadRequest {
		t.Fatalf("short password: %d, want 400", rec.Code)
	}
	// A session for a user id that no longer exists.
	rec := change(post(good).WithContext(auth.WithUserID(post(good).Context(), alice.ID+100)))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "user not found") {
		t.Fatalf("ghost user: %d %s, want 401 user not found", rec.Code, rec.Body.String())
	}

	// With no identity the handler only acts when exactly one user exists.
	if _, err := users.Create(ctx, "bob", hash); err != nil {
		t.Fatal(err)
	}
	rec = change(post(good))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "not logged in") {
		t.Fatalf("anonymous with two users: %d %s, want 401 not logged in", rec.Code, rec.Body.String())
	}

	after, err := users.GetByID(ctx, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.PasswordHash != hash {
		t.Fatal("a refused change rewrote the password hash")
	}
}
