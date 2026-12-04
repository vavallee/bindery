package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
)

// TestUserManagementResetPasswordCoverage covers the admin reset: id, body
// and length refusals leave the hash alone, a valid reset replaces it.
func TestUserManagementResetPasswordCoverage(t *testing.T) {
	h, users := newUserMgmtFixture(t)
	ctx := t.Context()
	oldHash, err := auth.HashPassword("old-password-1")
	if err != nil {
		t.Fatal(err)
	}
	u, err := users.Create(ctx, "carol", oldHash)
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(u.ID, 10)
	reset := func(id, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ResetPassword(rec, withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/auth/users/"+id+"/reset-password", strings.NewReader(body)), "id", id))
		return rec
	}

	for _, c := range []struct {
		name, id, body string
	}{
		{"bad id", "zz", `{"password":"long-enough-pw"}`},
		{"bad body", id, `{"password":`},
		{"short password", id, `{"password":"short"}`},
	} {
		if rec := reset(c.id, c.body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s, want 400", c.name, rec.Code, rec.Body.String())
		}
	}
	if got, _ := users.GetByID(ctx, u.ID); got.PasswordHash != oldHash {
		t.Fatal("a refused reset changed the hash")
	}

	if rec := reset(id, `{"password":"a-new-password-9"}`); rec.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", rec.Code, rec.Body.String())
	}
	got, _ := users.GetByID(ctx, u.ID)
	if !auth.VerifyPassword("a-new-password-9", got.PasswordHash) || auth.VerifyPassword("old-password-1", got.PasswordHash) {
		t.Fatal("reset did not replace the password")
	}
}
