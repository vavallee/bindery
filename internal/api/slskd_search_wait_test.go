package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/soulseek"
)

// #4519: the wait for slskd is a registered setting with a range, and a stored
// value outside it falls back to the default instead of reaching the search.
func TestSlskdSearchWaitSetting(t *testing.T) {
	d, ok := LookupSettingDescriptor(SettingSlskdSearchWaitSeconds)
	if !ok || d.Default != "45" || d.Min != "5" || d.Max != "50" || d.Description == "" {
		t.Fatalf("descriptor = %+v, %v", d, ok)
	}
	for v, wantErr := range map[string]bool{"5": false, "45": false, "50": false, "4": true, "51": true, "100": true, "abc": true, "": false, "45.5": true, "-5": true, "0": true, "1e2": true, " 45": true, "99999999999999999999": true, "9223372036854775807": true} {
		if err := validateSettingValue(SettingSlskdSearchWaitSeconds, v); (err != nil) != wantErr {
			t.Errorf("validate %q: err=%v, wantErr=%v", v, err, wantErr)
		}
	}

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	settings := db.NewSettingsRepo(database)
	h := &IndexerHandler{settings: settings}
	ctx := context.Background()

	if got := h.slskdSearchWait(ctx); got != 45*time.Second {
		t.Errorf("no setting: %s, want the 45s default", got)
	}
	for v, want := range map[string]time.Duration{"50": 50 * time.Second, "5": 5 * time.Second, "3": soulseek.DefaultWait, "500": soulseek.DefaultWait, "51": soulseek.DefaultWait, "x": soulseek.DefaultWait, "45.5": soulseek.DefaultWait, "-5": soulseek.DefaultWait, "": soulseek.DefaultWait, "99999999999999999999": soulseek.DefaultWait} {
		if err := settings.Set(ctx, SettingSlskdSearchWaitSeconds, v); err != nil {
			t.Fatal(err)
		}
		if got := h.slskdSearchWait(ctx); got != want {
			t.Errorf("setting %q: %s, want %s", v, got, want)
		}
	}
}

// The wait is an operator setting: a non admin account neither reads it nor
// writes it.
func TestSlskdSearchWaitSettingIsAdminOnly(t *testing.T) {
	if !isAdminOnlySetting(SettingSlskdSearchWaitSeconds) {
		t.Fatal("the slskd wait is readable by non admin accounts")
	}
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, SettingSlskdSearchWaitSeconds, "60"); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{auth.RoleUser, auth.RoleRequester, ""} {
		if rec := getAs(h, role, SettingSlskdSearchWaitSeconds); rec.Code != http.StatusNotFound {
			t.Errorf("role %q: Get = %d, want 404", role, rec.Code)
		}
		if got := listAs(t, h, role); got[SettingSlskdSearchWaitSeconds] != "" {
			t.Errorf("role %q: List leaked the wait", role)
		}
	}
	gated := auth.RequireAdmin(http.HandlerFunc(h.Set))
	req := userReq(withKey(httptest.NewRequest(http.MethodPut, "/api/v1/setting/"+SettingSlskdSearchWaitSeconds, bytes.NewBufferString(`{"value":"5"}`)), SettingSlskdSearchWaitSeconds))
	rec := httptest.NewRecorder()
	gated.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT as non-admin = %d, want 403", rec.Code)
	}
	if got, _ := repo.Get(ctx, SettingSlskdSearchWaitSeconds); got == nil || got.Value != "60" {
		t.Fatalf("non-admin PUT changed the value: %+v", got)
	}
}
