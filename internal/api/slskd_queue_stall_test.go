package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/importer"
)

// #4607: the queued download limit is a registered setting. The registry range
// is the range the importer enforces when it reads the value.
func TestSlskdQueueStallSetting(t *testing.T) {
	d, ok := LookupSettingDescriptor(importer.SettingSlskdQueueStallMinutes)
	if !ok || d.Default != "30" || d.Description == "" || d.Type != SettingTypeInt {
		t.Fatalf("descriptor = %+v, %v", d, ok)
	}
	if d.Min != strconv.Itoa(importer.MinSlskdQueueStallMinutes) || d.Max != strconv.Itoa(importer.MaxSlskdQueueStallMinutes) {
		t.Errorf("registry range %s to %s differs from the importer's %d to %d", d.Min, d.Max, importer.MinSlskdQueueStallMinutes, importer.MaxSlskdQueueStallMinutes)
	}
	for v, wantErr := range map[string]bool{"5": false, "30": false, "1440": false, "4": true, "1441": true, "0": true, "-5": true, "abc": true, "": false, "30.5": true, " 30": true, "1e2": true, "99999999999999999999": true} {
		if err := validateSettingValue(importer.SettingSlskdQueueStallMinutes, v); (err != nil) != wantErr {
			t.Errorf("validate %q: err=%v, wantErr=%v", v, err, wantErr)
		}
	}
}

// An operator setting: non admin accounts neither read it nor write it.
func TestSlskdQueueStallSettingIsAdminOnly(t *testing.T) {
	key := importer.SettingSlskdQueueStallMinutes
	if !isAdminOnlySetting(key) {
		t.Fatal("the queue limit is readable by non admin accounts")
	}
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, key, "90"); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{auth.RoleUser, auth.RoleRequester, ""} {
		if rec := getAs(h, role, key); rec.Code != http.StatusNotFound {
			t.Errorf("role %q: Get = %d, want 404", role, rec.Code)
		}
		if got := listAs(t, h, role); got[key] != "" {
			t.Errorf("role %q: List leaked the limit", role)
		}
	}
	gated := auth.RequireAdmin(http.HandlerFunc(h.Set))
	req := userReq(withKey(httptest.NewRequest(http.MethodPut, "/api/v1/setting/"+key, bytes.NewBufferString(`{"value":"5"}`)), key))
	rec := httptest.NewRecorder()
	gated.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT as non-admin = %d, want 403", rec.Code)
	}
	if got, _ := repo.Get(ctx, key); got == nil || got.Value != "90" {
		t.Fatalf("non-admin PUT changed the value: %+v", got)
	}
}
