package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

func settingsFixture(t *testing.T) (*SettingsHandler, *db.SettingsRepo, context.Context) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	repo := db.NewSettingsRepo(database)
	return NewSettingsHandler(repo), repo, context.Background()
}

func withKey(req *http.Request, key string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("key", key)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

// TestSettings_ListFiltersSecrets is the critical test: auth.* values live
// in the same settings table but must never surface via the generic
// /settings endpoint. A regression here leaks the HMAC session secret and
// the API key to any authenticated browser tab.
func TestSettings_ListFiltersSecrets(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	for k, v := range map[string]string{
		"auth.api_key":        "supersecret-apikey",
		"auth.session_secret": "supersecret-hmac",
		"auth.mode":           "enabled",
		"abs.api_key":         "supersecret-abs",
		"hardcover.api_token": "supersecret-hardcover",
		"ui.theme":            "dark",
		"importer.library":    "/books",
	} {
		if err := repo.Set(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}

	// As an admin: secrets are hidden from admins too, and only an admin gets
	// the non secret keys below since #2361 inverted the non admin default.
	rec := httptest.NewRecorder()
	h.List(rec, adminReq(httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var got []models.Setting
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, s := range got {
		if s.Key == "auth.api_key" || s.Key == "auth.session_secret" || s.Key == "auth.mode" || s.Key == "abs.api_key" || s.Key == "hardcover.api_token" {
			t.Errorf("secret leaked through List: %s", s.Key)
		}
	}
	// Non-secrets must still come through.
	body := rec.Body.String()
	if !bytes.Contains([]byte(body), []byte("ui.theme")) || !bytes.Contains([]byte(body), []byte("importer.library")) {
		t.Errorf("non-secret keys missing from List output: %s", body)
	}
}

// TestSettings_GetSecretReturns404 — callers must see "not found" rather
// than a 403, to match the List contract (secrets are invisible, not guarded).
func TestSettings_GetSecretReturns404(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, "auth.api_key", "supersecret"); err != nil {
		t.Fatal(err)
	}
	req := withKey(httptest.NewRequest(http.MethodGet, "/api/v1/settings/auth.api_key", nil), "auth.api_key")
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for secret Get, got %d", rec.Code)
	}
}

// TestSettings_SetSecretReturns403 — explicit 403 because we want callers
// to know the endpoint exists but is disallowed; use /auth/* instead.
func TestSettings_SetSecretReturns403(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, "auth.api_key", "original"); err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"value":"overwritten"}`)
	req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/auth.api_key", body), "auth.api_key")
	rec := httptest.NewRecorder()
	h.Set(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d", rec.Code)
	}
	// Underlying value must not have changed.
	got, _ := repo.Get(ctx, "auth.api_key")
	if got == nil || got.Value != "original" {
		t.Errorf("secret should be unchanged, got %v", got)
	}
}

func TestSettings_DeleteSecretReturns403(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, "auth.session_secret", "keep-me"); err != nil {
		t.Fatal(err)
	}
	req := withKey(httptest.NewRequest(http.MethodDelete, "/api/v1/settings/auth.session_secret", nil), "auth.session_secret")
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d", rec.Code)
	}
	got, _ := repo.Get(ctx, "auth.session_secret")
	if got == nil {
		t.Error("secret should survive forbidden delete")
	}
}

// TestSettings_SetRoundTrip confirms the happy-path CRUD works for a
// non-secret key.
// TestSettings_SetRoundTrip uses a real registered key. It used to write
// "ui.theme", which is not a setting Bindery has ever read, and that stopped
// being writable once unknown keys started being refused.
func TestSettings_SetRoundTrip(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	body := bytes.NewBufferString(`{"value":"de"}`)
	req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/search.preferredLanguage", body), "search.preferredLanguage")
	rec := httptest.NewRecorder()
	h.Set(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, _ := repo.Get(ctx, "search.preferredLanguage")
	if got == nil || got.Value != "de" {
		t.Errorf("value not persisted, got %v", got)
	}
}

func TestSettings_GetUnknown404(t *testing.T) {
	h, _, _ := settingsFixture(t)
	req := withKey(httptest.NewRequest(http.MethodGet, "/api/v1/settings/nope", nil), "nope")
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

// TestSettings_DeleteNonSecret — the underlying repo is idempotent, so
// deleting a missing key still 204s.
func TestSettings_DeleteNonSecret(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, "ui.theme", "dark"); err != nil {
		t.Fatal(err)
	}
	req := withKey(httptest.NewRequest(http.MethodDelete, "/api/v1/settings/ui.theme", nil), "ui.theme")
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("expected 204, got %d", rec.Code)
	}
	got, _ := repo.Get(ctx, "ui.theme")
	if got != nil {
		t.Errorf("expected key removed, got %v", got)
	}
}

// TestSettings_SetBadBody catches the JSON-parse error path.
func TestSettings_SetBadBody(t *testing.T) {
	h, _, _ := settingsFixture(t)
	req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/ui.theme", bytes.NewBufferString("not-json")), "ui.theme")
	rec := httptest.NewRecorder()
	h.Set(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestSettings_AuthorMonitorDefaultsValidation(t *testing.T) {
	h, repo, ctx := settingsFixture(t)

	validReq := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingAuthorDefaultMonitorMode, bytes.NewBufferString(`{"value":"future"}`)), SettingAuthorDefaultMonitorMode)
	validRec := httptest.NewRecorder()
	h.Set(validRec, validReq)
	if validRec.Code != http.StatusOK {
		t.Fatalf("expected valid mode 200, got %d: %s", validRec.Code, validRec.Body.String())
	}
	got, _ := repo.Get(ctx, SettingAuthorDefaultMonitorMode)
	if got == nil || got.Value != models.AuthorMonitorModeFuture {
		t.Fatalf("expected future setting persisted, got %+v", got)
	}

	badModeReq := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingAuthorDefaultMonitorMode, bytes.NewBufferString(`{"value":"yesterday"}`)), SettingAuthorDefaultMonitorMode)
	badModeRec := httptest.NewRecorder()
	h.Set(badModeRec, badModeReq)
	if badModeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid mode 400, got %d", badModeRec.Code)
	}

	validCountReq := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingAuthorDefaultMonitorLatestCount, bytes.NewBufferString(`{"value":"5"}`)), SettingAuthorDefaultMonitorLatestCount)
	validCountRec := httptest.NewRecorder()
	h.Set(validCountRec, validCountReq)
	if validCountRec.Code != http.StatusOK {
		t.Fatalf("expected valid count 200, got %d: %s", validCountRec.Code, validCountRec.Body.String())
	}
	got, _ = repo.Get(ctx, SettingAuthorDefaultMonitorLatestCount)
	if got == nil || got.Value != "5" {
		t.Fatalf("expected latest count persisted, got %+v", got)
	}

	badCountReq := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingAuthorDefaultMonitorLatestCount, bytes.NewBufferString(`{"value":"0"}`)), SettingAuthorDefaultMonitorLatestCount)
	badCountRec := httptest.NewRecorder()
	h.Set(badCountRec, badCountReq)
	if badCountRec.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid count 400, got %d", badCountRec.Code)
	}

	// "series" is a per-author mode only — rejecting it as a global default
	// prevents an install from booting every new author into a mode that has
	// no global selection (#810).
	seriesReq := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingAuthorDefaultMonitorMode, bytes.NewBufferString(`{"value":"series"}`)), SettingAuthorDefaultMonitorMode)
	seriesRec := httptest.NewRecorder()
	h.Set(seriesRec, seriesReq)
	if seriesRec.Code != http.StatusBadRequest {
		t.Fatalf("expected series-as-default 400, got %d: %s", seriesRec.Code, seriesRec.Body.String())
	}
}

// TestSettings_SecretLeakRegression pins down the keys that the deep-audit
// pass discovered were missing from isSecretSetting. Any of them surfacing
// through the generic settings endpoint leaks credentials to every
// authenticated user.
//
// `auth.oidc.providers` is the worst of these: the value is a JSON blob with
// one entry per configured IdP, each containing the `client_secret`. Leaking
// it lets any logged-in user mint tokens against the IdP from outside Bindery.
func TestSettings_SecretLeakRegression(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	leaky := map[string]string{
		"auth.hardcover_daily_holds":       `{"example-fingerprint":"2026-09-19T01:00:00Z"}`,
		"auth.hardcover_daily_hold_secret": "example-only-hold-secret",
		SettingOIDCProviders:               `[{"id":"okta","clientSecret":"S3CRET"}]`,
		SettingAuthSessionSecretPrevious:   "previous-hmac-key",
		SettingGrimmoryAPIKey:              "grimmory-api-key",
		SettingCalibrePluginAPIKey:         "calibre-plugin-key",
		// Generic pattern coverage: keys that aren't enumerated but follow
		// the suffix/prefix conventions must still be filtered.
		"some_new_provider.api_key":   "secret-by-pattern",
		"some_new_provider.api_token": "secret-by-pattern-token",
		"some_section.client_secret":  "secret-by-suffix",
		"foo.bar_secret":              "secret-by-suffix",
		"db.password":                 "secret-by-password-suffix",
		"auth.oidc.future_field":      "secret-by-oidc-prefix",
	}
	for k, v := range leaky {
		if err := repo.Set(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	// And a key that LOOKS adjacent but is safe — must still be readable.
	if err := repo.Set(ctx, "grimmory.enabled", "true"); err != nil {
		t.Fatal(err)
	}

	// As an admin, for the same reason as TestSettings_ListFiltersSecrets: the
	// secrets must be gone even for the most privileged reader.
	rec := httptest.NewRecorder()
	h.List(rec, adminReq(httptest.NewRequest(http.MethodGet, "/api/v1/setting", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("List status = %d", rec.Code)
	}
	body := rec.Body.String()
	for k, v := range leaky {
		if bytes.Contains([]byte(body), []byte(v)) {
			t.Errorf("List leaked secret value for %q: %q present in response", k, v)
		}
		if bytes.Contains([]byte(body), []byte(`"key":"`+k+`"`)) {
			t.Errorf("List leaked secret key %q via key field", k)
		}
	}
	if !bytes.Contains([]byte(body), []byte("grimmory.enabled")) {
		t.Errorf("non-secret grimmory.enabled missing from List output: %s", body)
	}

	// Direct GET on each leaky key must 404, for an admin too.
	for k := range leaky {
		req := adminReq(withKey(httptest.NewRequest(http.MethodGet, "/api/v1/setting/"+k, nil), k))
		rec := httptest.NewRecorder()
		h.Get(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("Get %q expected 404 (secret), got %d body=%s", k, rec.Code, rec.Body.String())
		}
	}
}

// TestIsSecretSetting_GoogleBooksKey pins #2351. Both spellings of the Google
// Books API key missed every rule isSecretSetting had: `googlebooks.apiKey` is
// camelCase so it never matched the `.api_key` suffix, and
// `google_books_api_key` has no dot before api_key so it missed that too.
// Neither was in the explicit switch, so GET /setting handed the key to every
// authenticated caller including OPDS-only reader accounts.
func TestIsSecretSetting_GoogleBooksKey(t *testing.T) {
	secret := []string{
		SettingGoogleBooksAPIKey,       // googlebooks.apiKey
		LegacySettingGoogleBooksAPIKey, // google_books_api_key
		// The case-insensitive suffix rule added alongside them: the next key
		// named this way must be denied without anyone remembering the switch.
		"someprovider.apiKey",
		"someprovider.APIToken",
		"some_provider_api_key",
	}
	for _, key := range secret {
		if !isSecretSetting(key) {
			t.Errorf("isSecretSetting(%q) = false; want true", key)
		}
	}
	// Adjacent keys that are not credentials must stay readable.
	for _, key := range []string{"googlebooks.enabled", "metadata.primary_provider", "import.mode"} {
		if isSecretSetting(key) {
			t.Errorf("isSecretSetting(%q) = true; want false", key)
		}
	}
}

// TestSettings_GoogleBooksKeyIsWriteOnly is the other half of #2351: the API
// Keys tab saves this key through the generic PUT, so classifying it as a
// secret must hide it from reads without breaking the write.
func TestSettings_GoogleBooksKeyIsWriteOnly(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, SettingGoogleBooksAPIKey, "AIza-existing"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/setting", nil))
	if bytes.Contains(rec.Body.Bytes(), []byte("AIza-existing")) {
		t.Errorf("List leaked the Google Books key: %s", rec.Body.String())
	}

	getReq := withKey(httptest.NewRequest(http.MethodGet, "/api/v1/setting/"+SettingGoogleBooksAPIKey, nil), SettingGoogleBooksAPIKey)
	getRec := httptest.NewRecorder()
	h.Get(getRec, getReq)
	if getRec.Code != http.StatusNotFound {
		t.Errorf("Get on the Google Books key = %d; want 404", getRec.Code)
	}

	setReq := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/setting/"+SettingGoogleBooksAPIKey, bytes.NewBufferString(`{"value":"AIza-rotated"}`)), SettingGoogleBooksAPIKey)
	setRec := httptest.NewRecorder()
	h.Set(setRec, setReq)
	if setRec.Code != http.StatusOK {
		t.Fatalf("Set on the Google Books key = %d; want 200 (still writable): %s", setRec.Code, setRec.Body.String())
	}
	if bytes.Contains(setRec.Body.Bytes(), []byte("AIza-rotated")) {
		t.Errorf("Set echoed the Google Books key back: %s", setRec.Body.String())
	}
	stored, _ := repo.Get(ctx, SettingGoogleBooksAPIKey)
	if stored == nil || stored.Value != "AIza-rotated" {
		t.Fatalf("expected the rotated key persisted, got %+v", stored)
	}
}

func TestSettings_GetABSSecretReturns404(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, SettingABSAPIKey, "supersecret"); err != nil {
		t.Fatal(err)
	}
	req := withKey(httptest.NewRequest(http.MethodGet, "/api/v1/settings/"+SettingABSAPIKey, nil), SettingABSAPIKey)
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for ABS secret Get, got %d", rec.Code)
	}
}

func TestSettings_SetHardcoverTokenIsWriteOnly(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingHardcoverAPIToken, bytes.NewBufferString(`{"value":"  Authorization: Bearer Bearer hc-secret  "}`)), SettingHardcoverAPIToken)
	rec := httptest.NewRecorder()
	h.Set(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("hc-secret")) {
		t.Fatalf("hardcover token leaked through Set response: %s", rec.Body.String())
	}
	got, _ := repo.Get(ctx, SettingHardcoverAPIToken)
	if got == nil || got.Value != "hc-secret" {
		t.Fatalf("expected normalized token persisted, got %+v", got)
	}

	getReq := withKey(httptest.NewRequest(http.MethodGet, "/api/v1/settings/"+SettingHardcoverAPIToken, nil), SettingHardcoverAPIToken)
	getRec := httptest.NewRecorder()
	h.Get(getRec, getReq)
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for Hardcover token Get, got %d", getRec.Code)
	}
}

// TestSettings_SetCalibrePluginKeyIsWriteOnly is the regression for #1036:
// the Calibre Bridge plugin API key is a secret, but it's set through the
// generic settings endpoint (no dedicated handler), so it must be writable
// there while staying hidden from reads. Before the fix, Set returned 403
// "use /auth/* endpoints for auth settings" and the key was unsettable.
func TestSettings_SetCalibrePluginKeyIsWriteOnly(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingCalibrePluginAPIKey, bytes.NewBufferString(`{"value":"plugin-secret"}`)), SettingCalibrePluginAPIKey)
	rec := httptest.NewRecorder()
	h.Set(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("plugin-secret")) {
		t.Fatalf("plugin key leaked through Set response: %s", rec.Body.String())
	}
	got, _ := repo.Get(ctx, SettingCalibrePluginAPIKey)
	if got == nil || got.Value != "plugin-secret" {
		t.Fatalf("expected plugin key persisted, got %+v", got)
	}
	// Still hidden from reads.
	getReq := withKey(httptest.NewRequest(http.MethodGet, "/api/v1/settings/"+SettingCalibrePluginAPIKey, nil), SettingCalibrePluginAPIKey)
	getRec := httptest.NewRecorder()
	h.Get(getRec, getReq)
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for plugin key Get, got %d", getRec.Code)
	}
}

func TestGetHardcoverAPITokenNormalizesLegacyStoredValue(t *testing.T) {
	_, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, SettingHardcoverAPIToken, "Authorization: Bearer hc-secret"); err != nil {
		t.Fatal(err)
	}
	if got := GetHardcoverAPIToken(ctx, repo); got != "hc-secret" {
		t.Fatalf("GetHardcoverAPIToken = %q, want hc-secret", got)
	}
}

func TestSettings_TestHardcoverReportsMissingToken(t *testing.T) {
	h, _, _ := settingsFixture(t)
	rec := httptest.NewRecorder()
	h.TestHardcover(rec, httptest.NewRequest(http.MethodPost, "/api/v1/hardcover/test", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var got HardcoverTestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.OK || got.TokenConfigured || got.Error == "" {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestHardcoverFeatureState(t *testing.T) {
	_, repo, ctx := settingsFixture(t)

	state := HardcoverFeatureStateFor(ctx, repo, false)
	if state.EnhancedHardcoverAPI || state.EnhancedHardcoverDisabledReason != HardcoverDisabledReasonEnvDisabled {
		t.Fatalf("env disabled state = %+v", state)
	}

	state = HardcoverFeatureStateFor(ctx, repo, true)
	if state.EnhancedHardcoverAPI || state.EnhancedHardcoverDisabledReason != HardcoverDisabledReasonMissingToken {
		t.Fatalf("missing token state = %+v", state)
	}

	if err := repo.Set(ctx, SettingHardcoverAPIToken, "hc-secret"); err != nil {
		t.Fatal(err)
	}
	state = HardcoverFeatureStateFor(ctx, repo, true)
	if state.EnhancedHardcoverAPI || !state.HardcoverTokenConfigured || state.EnhancedHardcoverDisabledReason != HardcoverDisabledReasonAdminDisabled {
		t.Fatalf("admin disabled state = %+v", state)
	}

	if err := repo.Set(ctx, SettingHardcoverEnhancedSeriesEnabled, "true"); err != nil {
		t.Fatal(err)
	}
	state = HardcoverFeatureStateFor(ctx, repo, true)
	if !state.EnhancedHardcoverAPI || !state.HardcoverTokenConfigured || state.EnhancedHardcoverDisabledReason != "" {
		t.Fatalf("enabled state = %+v", state)
	}
}

// TestSettings_DefaultAudiobookRootFolderID is the audiobook twin (#2166). The
// key is spelled out rather than taken from the constant so the test also pins
// the wire name the web UI writes.
func TestSettings_DefaultAudiobookRootFolderID(t *testing.T) {
	const key = "library.defaultAudiobookRootFolderId"
	cases := []struct {
		value  string
		wantOK bool
	}{
		{"", true},
		{"1", true},
		{"42", true},
		{"0", false},
		{"-1", false},
		{"abc", false},
		{"1.5", false},
	}
	for _, tc := range cases {
		h, _, _ := settingsFixture(t)
		body := bytes.NewBufferString(`{"value":"` + tc.value + `"}`)
		req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+key, body), key)
		rec := httptest.NewRecorder()
		h.Set(rec, req)
		if tc.wantOK && rec.Code != http.StatusOK {
			t.Errorf("value %q: expected 200, got %d: %s", tc.value, rec.Code, rec.Body.String())
		}
		if !tc.wantOK && rec.Code != http.StatusBadRequest {
			t.Errorf("value %q: expected 400, got %d", tc.value, rec.Code)
		}
	}
}

func TestSettings_DefaultLibraryRootFolderID(t *testing.T) {
	cases := []struct {
		value  string
		wantOK bool
	}{
		{"", true},
		{"1", true},
		{"42", true},
		{"0", false},
		{"-1", false},
		{"abc", false},
		{"1.5", false},
	}
	for _, tc := range cases {
		h, _, _ := settingsFixture(t)
		body := bytes.NewBufferString(`{"value":"` + tc.value + `"}`)
		req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingDefaultLibraryRootFolderID, body), SettingDefaultLibraryRootFolderID)
		rec := httptest.NewRecorder()
		h.Set(rec, req)
		if tc.wantOK && rec.Code != http.StatusOK {
			t.Errorf("value %q: expected 200, got %d: %s", tc.value, rec.Code, rec.Body.String())
		}
		if !tc.wantOK && rec.Code != http.StatusBadRequest {
			t.Errorf("value %q: expected 400, got %d", tc.value, rec.Code)
		}
	}
}

// TestSettings_MetadataPrimaryProvider validates that only "openlibrary",
// "dnb", "hardcover", and "" (empty = default) are accepted, and that unknown
// values are rejected. "hardcover" additionally needs a stored API token — see
// TestSettings_MetadataPrimaryProviderHardcoverRequiresToken.
func TestSettings_MetadataPrimaryProvider(t *testing.T) {
	cases := []struct {
		value  string
		wantOK bool
	}{
		{"", true},
		{"openlibrary", true},
		{"dnb", true},
		{"nb", true},
		{"bnf", true},
		{"bne", true},
		{"BNF", false},
		{"hardcover", true},
		{"googlebooks", false},
		{"unknown", false},
	}
	for _, tc := range cases {
		h, repo, ctx := settingsFixture(t)
		// A token is a precondition for hardcover, not the subject of this
		// table; the missing-token path has its own test.
		if err := repo.Set(ctx, SettingHardcoverAPIToken, "hc-test-token"); err != nil {
			t.Fatal(err)
		}
		body := bytes.NewBufferString(`{"value":"` + tc.value + `"}`)
		req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+SettingMetadataPrimaryProvider, body), SettingMetadataPrimaryProvider)
		rec := httptest.NewRecorder()
		h.Set(rec, req)
		if tc.wantOK && rec.Code != http.StatusOK {
			t.Errorf("value %q: expected 200, got %d: %s", tc.value, rec.Code, rec.Body.String())
		}
		if !tc.wantOK && rec.Code != http.StatusBadRequest {
			t.Errorf("value %q: expected 400, got %d", tc.value, rec.Code)
		}
	}
}

// TestSettings_MetadataPrimaryProviderDefaultsToOpenLibrary pins the opt-in
// contract: a fresh install has no stored value, and everything downstream
// treats that as OpenLibrary. Selecting a provider must never be implicit.
func TestSettings_MetadataPrimaryProviderDefaultsToOpenLibrary(t *testing.T) {
	_, repo, ctx := settingsFixture(t)
	s, err := repo.Get(ctx, SettingMetadataPrimaryProvider)
	if err != nil {
		t.Fatal(err)
	}
	if s != nil && s.Value != "" {
		t.Fatalf("fresh install has metadata.primary_provider = %q, want unset", s.Value)
	}
	if !IsMetadataPrimaryProviderValid("") {
		t.Fatal("empty metadata.primary_provider must stay valid (it means openlibrary)")
	}
	if MetadataPrimaryProviders[0] != "openlibrary" {
		t.Fatalf("MetadataPrimaryProviders[0] = %q, want openlibrary as the default", MetadataPrimaryProviders[0])
	}
}

// TestSettings_MetadataPrimaryProviderHardcoverRequiresToken covers the guard
// that keeps a tokenless instance from selecting Hardcover as primary: every
// Hardcover GraphQL query is authenticated, so the setting would break all
// metadata lookups rather than degrade.
func TestSettings_MetadataPrimaryProviderHardcoverRequiresToken(t *testing.T) {
	put := func(t *testing.T, h *SettingsHandler, key, value string) *httptest.ResponseRecorder {
		t.Helper()
		body := bytes.NewBufferString(`{"value":` + mustJSON(value) + `}`)
		req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+key, body), key)
		rec := httptest.NewRecorder()
		h.Set(rec, req)
		return rec
	}

	t.Run("rejected without a token", func(t *testing.T) {
		h, repo, ctx := settingsFixture(t)
		rec := put(t, h, SettingMetadataPrimaryProvider, "hardcover")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 without a Hardcover token, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Hardcover API token") {
			t.Errorf("error should name the missing token, got %s", rec.Body.String())
		}
		// The rejected value must not have been stored.
		if s, _ := repo.Get(ctx, SettingMetadataPrimaryProvider); s != nil && s.Value == "hardcover" {
			t.Error("rejected value was persisted anyway")
		}
	})

	t.Run("accepted once a token exists", func(t *testing.T) {
		h, repo, ctx := settingsFixture(t)
		if rec := put(t, h, SettingHardcoverAPIToken, "hc-test-token"); rec.Code != http.StatusOK {
			t.Fatalf("storing the token: got %d: %s", rec.Code, rec.Body.String())
		}
		if rec := put(t, h, SettingMetadataPrimaryProvider, "hardcover"); rec.Code != http.StatusOK {
			t.Fatalf("expected 200 with a token stored, got %d: %s", rec.Code, rec.Body.String())
		}
		s, _ := repo.Get(ctx, SettingMetadataPrimaryProvider)
		if s == nil || s.Value != "hardcover" {
			t.Fatalf("stored value = %+v, want hardcover", s)
		}
	})

	t.Run("token cannot be cleared while hardcover is primary", func(t *testing.T) {
		h, repo, ctx := settingsFixture(t)
		if err := repo.Set(ctx, SettingHardcoverAPIToken, "hc-test-token"); err != nil {
			t.Fatal(err)
		}
		if err := repo.Set(ctx, SettingMetadataPrimaryProvider, "hardcover"); err != nil {
			t.Fatal(err)
		}
		if rec := put(t, h, SettingHardcoverAPIToken, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 clearing the token while hardcover is primary, got %d: %s", rec.Code, rec.Body.String())
		}
		// Switching away first must unblock it.
		if rec := put(t, h, SettingMetadataPrimaryProvider, "openlibrary"); rec.Code != http.StatusOK {
			t.Fatalf("switching provider: got %d: %s", rec.Code, rec.Body.String())
		}
		if rec := put(t, h, SettingHardcoverAPIToken, ""); rec.Code != http.StatusOK {
			t.Fatalf("expected 200 clearing the token after switching away, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}

// TestSettings_AudiobookImportRoutingValidation covers the per format import
// keys (#1632) through the real PUT handler. The audiobook mode takes exactly
// the values import.mode takes, plus empty for "same as import.mode", and the
// audiobook drop folder gets the same existence check as import.drop_folder,
// so neither can be saved in a state the importer would misread.
func TestSettings_AudiobookImportRoutingValidation(t *testing.T) {
	h, repo, ctx := settingsFixture(t)

	put := func(key, value string) int {
		body := bytes.NewBufferString(`{"value":` + mustJSON(value) + `}`)
		req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+key, body), key)
		rec := httptest.NewRecorder()
		h.Set(rec, req)
		return rec.Code
	}

	for _, v := range []string{"", "auto", "move", "copy", "hardlink", "external"} {
		if code := put(SettingImportAudiobookMode, v); code != http.StatusOK {
			t.Errorf("audiobook mode %q: got %d, want 200", v, code)
		}
	}
	if code := put(SettingImportAudiobookMode, "symlink"); code != http.StatusBadRequest {
		t.Errorf("audiobook mode symlink: got %d, want 400", code)
	}

	dir := t.TempDir()
	notADir := filepath.Join(dir, "afile")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := put(SettingImportAudiobookDropFolder, ""); code != http.StatusOK {
		t.Errorf("empty audiobook drop folder: got %d, want 200", code)
	}
	if code := put(SettingImportAudiobookDropFolder, dir); code != http.StatusOK {
		t.Errorf("valid audiobook drop folder: got %d, want 200", code)
	}
	got, _ := repo.Get(ctx, SettingImportAudiobookDropFolder)
	if got == nil || got.Value != dir {
		t.Errorf("audiobook drop folder not persisted: %+v", got)
	}
	if code := put(SettingImportAudiobookDropFolder, filepath.Join(dir, "does-not-exist")); code != http.StatusBadRequest {
		t.Errorf("missing audiobook drop folder: got %d, want 400", code)
	}
	if code := put(SettingImportAudiobookDropFolder, notADir); code != http.StatusBadRequest {
		t.Errorf("audiobook drop folder pointing at a file: got %d, want 400", code)
	}
}

// TestSettings_ImportDropValidation covers the three drop-folder handoff keys
// (#941): the folder must be an existing directory (empty disables), and the
// layout / link-mode enums reject typos.
func TestSettings_ImportDropValidation(t *testing.T) {
	h, repo, ctx := settingsFixture(t)

	put := func(key, value string) int {
		body := bytes.NewBufferString(`{"value":` + mustJSON(value) + `}`)
		req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/"+key, body), key)
		rec := httptest.NewRecorder()
		h.Set(rec, req)
		return rec.Code
	}

	dir := t.TempDir()
	notADir := filepath.Join(dir, "afile")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	// drop_folder: empty ok (disabled), existing dir ok, missing/file rejected.
	if code := put(SettingImportDropFolder, ""); code != http.StatusOK {
		t.Errorf("empty drop_folder: got %d, want 200", code)
	}
	if code := put(SettingImportDropFolder, dir); code != http.StatusOK {
		t.Errorf("valid drop_folder dir: got %d, want 200", code)
	}
	got, _ := repo.Get(ctx, SettingImportDropFolder)
	if got == nil || got.Value != dir {
		t.Errorf("drop_folder not persisted: %+v", got)
	}
	if code := put(SettingImportDropFolder, filepath.Join(dir, "does-not-exist")); code != http.StatusBadRequest {
		t.Errorf("missing drop_folder: got %d, want 400", code)
	}
	if code := put(SettingImportDropFolder, notADir); code != http.StatusBadRequest {
		t.Errorf("drop_folder pointing at a file: got %d, want 400", code)
	}

	// layout enum.
	if code := put(SettingImportDropLayout, "templated"); code != http.StatusOK {
		t.Errorf("valid layout: got %d, want 200", code)
	}
	if code := put(SettingImportDropLayout, "sideways"); code != http.StatusBadRequest {
		t.Errorf("bad layout: got %d, want 400", code)
	}

	// link-mode enum (move is intentionally rejected — source must keep seeding).
	if code := put(SettingImportDropLinkMode, "hardlink"); code != http.StatusOK {
		t.Errorf("valid link mode: got %d, want 200", code)
	}
	if code := put(SettingImportDropLinkMode, "move"); code != http.StatusBadRequest {
		t.Errorf("link mode 'move': got %d, want 400", code)
	}
}

// TestValidateSettingValue_SearchInterval exercises the search.interval bounds
// the validator enforces: empty is allowed (scheduler falls back to default),
// any duration in [1h, 168h] is accepted, and values below 1h, above 168h, or
// that don't parse as a Go duration are rejected. These bounds are mirrored in
// the scheduler (resolveSearchInterval) so an out-of-band DB value can't slip
// through; keep the two in sync.
func TestValidateSettingValue_SearchInterval(t *testing.T) {
	// Empty = unset, accepted.
	if err := validateSettingValue(SettingSearchInterval, ""); err != nil {
		t.Errorf("empty should be accepted: %v", err)
	}
	// Valid in-range values, including the inclusive bounds.
	for _, v := range []string{"1h", "12h", "24h", "168h"} {
		if err := validateSettingValue(SettingSearchInterval, v); err != nil {
			t.Errorf("%q should be accepted: %v", v, err)
		}
	}
	// Below the 1h minimum: rejected.
	if err := validateSettingValue(SettingSearchInterval, "30m"); err == nil {
		t.Error("30m should be rejected (below 1h minimum)")
	}
	// Above the 168h maximum: rejected.
	if err := validateSettingValue(SettingSearchInterval, "200h"); err == nil {
		t.Error("200h should be rejected (above 168h maximum)")
	}
	// Unparseable duration string: rejected.
	if err := validateSettingValue(SettingSearchInterval, "soon"); err == nil {
		t.Error("'soon' should be rejected (not a valid duration)")
	}
}

// TestValidateSettingValue_HardcoverSyncInterval mirrors the search.interval
// bounds test for the Hardcover import-list cadence (#1848): empty is allowed
// (scheduler falls back to its 24h default), [1h, 168h] is accepted inclusive,
// and short/long/unparseable values are rejected. The scheduler re-checks the
// same bounds in resolveHardcoverSyncInterval; keep the two in sync.
func TestValidateSettingValue_HardcoverSyncInterval(t *testing.T) {
	if err := validateSettingValue(SettingHardcoverSyncInterval, ""); err != nil {
		t.Errorf("empty should be accepted: %v", err)
	}
	for _, v := range []string{"1h", "6h", "24h", "168h"} {
		if err := validateSettingValue(SettingHardcoverSyncInterval, v); err != nil {
			t.Errorf("%q should be accepted: %v", v, err)
		}
	}
	for _, v := range []string{"59m", "169h", "nightly"} {
		if err := validateSettingValue(SettingHardcoverSyncInterval, v); err == nil {
			t.Errorf("%q should be rejected", v)
		}
	}
}

// TestValidateSettingValue_LibraryScanInterval covers the library scan cadence
// (#3692): empty is allowed (scheduler falls back to 6h), [15m, 168h] is
// accepted inclusive, and short, long and unparseable values are rejected. The
// scheduler re-checks the same bounds in resolveLibraryScanInterval.
func TestValidateSettingValue_LibraryScanInterval(t *testing.T) {
	if err := validateSettingValue(SettingLibraryScanInterval, ""); err != nil {
		t.Errorf("empty should be accepted: %v", err)
	}
	for _, v := range []string{"15m", "1h", "6h", "168h"} {
		if err := validateSettingValue(SettingLibraryScanInterval, v); err != nil {
			t.Errorf("%q should be accepted: %v", v, err)
		}
	}
	for _, v := range []string{"14m", "169h", "nightly"} {
		if err := validateSettingValue(SettingLibraryScanInterval, v); err == nil {
			t.Errorf("%q should be rejected", v)
		}
	}
}

func TestValidateSettingValue_ImportMode(t *testing.T) {
	// Empty = auto (same as the explicit "auto"), accepted.
	if err := validateSettingValue(SettingImportMode, ""); err != nil {
		t.Errorf("empty should be accepted (auto): %v", err)
	}
	// All recognised modes, including the explicit "auto" the UI now writes for
	// the default (#1444).
	for _, v := range []string{"auto", "move", "copy", "hardlink", "external"} {
		if err := validateSettingValue(SettingImportMode, v); err != nil {
			t.Errorf("%q should be accepted: %v", v, err)
		}
	}
	// A typo must fail loudly rather than silently fall through to auto at
	// import time, where the operator would think Move/External was in effect.
	if err := validateSettingValue(SettingImportMode, "moove"); err == nil {
		t.Error("'moove' should be rejected (not a valid import mode)")
	}
}

// TestValidateSettingValue_AudiobookFileTemplate covers the #1126 per-file
// audiobook naming template. Empty disables the feature; a non-empty template
// MUST carry a {Part} token, otherwise every track would flatten to the same
// filename and all but the last would be dropped.
func TestValidateSettingValue_AudiobookFileTemplate(t *testing.T) {
	// Empty = feature off, accepted.
	if err := validateSettingValue(SettingNamingAudiobookFileTemplate, ""); err != nil {
		t.Errorf("empty should be accepted (feature off): %v", err)
	}
	// Templates carrying a {Part} token, with and without a zero-pad width.
	for _, v := range []string{
		"{Title} - Part {Part:3}.{ext}",
		"{Part}.{ext}",
		"{Author} - {Title} - {Part:2}.{ext}",
		// A conditional group, which a single-file audiobook drops (#2900).
		"{Title}{ - Pt. Part:3}.{ext}",
		"{Title}{ - Part:3}.{ext}",
	} {
		if err := validateSettingValue(SettingNamingAudiobookFileTemplate, v); err != nil {
			t.Errorf("%q should be accepted: %v", v, err)
		}
	}
	// No {Part} token: must be rejected at save time rather than collapsing
	// every track onto one name at import time.
	for _, v := range []string{"{Title}.{ext}", "track.{ext}", "{Author}/{Title}"} {
		if err := validateSettingValue(SettingNamingAudiobookFileTemplate, v); err == nil {
			t.Errorf("%q should be rejected (no {Part} token)", v)
		}
	}
}

// TestSettings_AudiobookFolderTemplateRejectsExt covers #3217: audiobook
// folders render {ext} empty, so a template carrying it is refused at save time
// and nothing is stored. The same template is fine for ebooks.
func TestSettings_AudiobookFolderTemplateRejectsExt(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	for _, v := range []string{"{Author} - {Title}.{ext}", "{Title}{ext}", "{Title}{.ext}"} {
		body := bytes.NewBufferString(`{"value":"` + v + `"}`)
		req := withKey(httptest.NewRequest(http.MethodPut, "/api/v1/settings/naming_template_audiobook", body), "naming_template_audiobook")
		rec := httptest.NewRecorder()
		h.Set(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%q: status = %d, want 400", v, rec.Code)
		}
	}
	if got, _ := repo.Get(ctx, "naming_template_audiobook"); got != nil && got.Value != "" {
		t.Errorf("rejected template was stored: %q", got.Value)
	}
	for _, v := range []string{"{Author}/{Title} ({Year})", ""} {
		if err := validateSettingValue("naming_template_audiobook", v); err != nil {
			t.Errorf("%q should be accepted: %v", v, err)
		}
	}
	if err := validateSettingValue("naming.bookTemplate", "{Author}/{Title}.{ext}"); err != nil {
		t.Errorf("ebook template with {ext} must stay valid: %v", err)
	}
}

// TestValidateSettingValue_DropPairGating covers the #942 pair-gating keys:
// the boolean opt-in and the positive-integer-hours escape-hatch timeout.
func TestValidateSettingValue_DropPairGating(t *testing.T) {
	for _, v := range []string{"", "true", "false"} {
		if err := validateSettingValue(SettingImportDropPairGating, v); err != nil {
			t.Errorf("gating %q should be accepted: %v", v, err)
		}
	}
	if err := validateSettingValue(SettingImportDropPairGating, "yes"); err == nil {
		t.Error("'yes' should be rejected (not a canonical boolean)")
	}

	for _, v := range []string{"", "1", "72", "168"} {
		if err := validateSettingValue(SettingImportDropPairGatingTimeoutHours, v); err != nil {
			t.Errorf("timeout %q should be accepted: %v", v, err)
		}
	}
	// Non-positive / non-numeric must not silently wedge a held format forever.
	for _, v := range []string{"0", "-5", "soon"} {
		if err := validateSettingValue(SettingImportDropPairGatingTimeoutHours, v); err == nil {
			t.Errorf("timeout %q should be rejected", v)
		}
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestValidateSettingValue_CalibrePushPathRemap covers the #1346 save-time
// grammar check: valid from:to pairs (and empty) pass, malformed pairs are
// rejected instead of being silently skipped at push time.
func TestValidateSettingValue_CalibrePushPathRemap(t *testing.T) {
	for _, v := range []string{"", "/books:/mnt/user/media/books", "/a:/b,/c:/d"} {
		if err := validateSettingValue(SettingCalibrePushPathRemap, v); err != nil {
			t.Errorf("value %q should validate, got %v", v, err)
		}
	}
	for _, v := range []string{"/books", "/books:", ":/books", "/a:/b,broken"} {
		if err := validateSettingValue(SettingCalibrePushPathRemap, v); err == nil {
			t.Errorf("value %q should be rejected", v)
		}
	}
}

// adminReq / userReq stamp the role the auth middleware would have attached.
// auth.RequireAdmin reads the same context value, so these are the two sides
// of the gate that already guards PUT /setting/{key}.
func adminReq(req *http.Request) *http.Request {
	return req.WithContext(auth.WithUserRole(req.Context(), "admin"))
}

func userReq(req *http.Request) *http.Request {
	return req.WithContext(auth.WithUserRole(req.Context(), "user"))
}

// adminOnlyPathFixture stores every filesystem-path setting the admin-only
// classifier covers, keyed by setting name, with values distinctive enough
// that a substring search over a response body proves nothing leaked.
func adminOnlyPathFixture(t *testing.T, repo *db.SettingsRepo, ctx context.Context) map[string]string {
	t.Helper()
	paths := map[string]string{
		SettingCalibreLibraryPath:   "/srv/hidden-calibre-library",
		SettingCalibreBinaryPath:    "/opt/hidden-calibre/bin",
		SettingImportDropFolder:     "/srv/hidden-drop-folder",
		SettingCWAIngestPath:        "/srv/hidden-cwa-ingest",
		SettingCalibrePushPathRemap: "/books:/mnt/hidden-remap",
		SettingABSPathRemap:         "/abs:/mnt/hidden-abs-remap",
		SettingLibraryLastScan:      `{"library_dir":"/srv/hidden-library-dir","unmatched_files":[{"path":"/srv/hidden-library-dir/x.epub"}]}`,
	}
	for k, v := range paths {
		if err := repo.Set(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

// TestSettings_AdminOnlyPathsHiddenFromNonAdmin pins #2361. GET /setting and
// GET /setting/{key} are open to every authenticated role while
// GET /system/storage is admin gated, so before this change an OPDS-only
// reader account could ask a stock install where its Calibre library lives on
// disk. The hiding reuses the shapes secrets already use, omitted from List
// and 404 from Get, so no third response shape enters the API.
func TestSettings_AdminOnlyPathsHiddenFromNonAdmin(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	paths := adminOnlyPathFixture(t, repo, ctx)
	// A key a non admin screen does read must stay readable, or the fix has
	// quietly broken the add author dialog for no security gain.
	if err := repo.Set(ctx, SettingDefaultMediaType, "both"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.List(rec, userReq(httptest.NewRequest(http.MethodGet, "/api/v1/setting", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("List status = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "hidden-") {
		t.Errorf("List leaked a path value to a non-admin; body=%s", body)
	}
	for key := range paths {
		if strings.Contains(body, `"key":"`+key+`"`) {
			t.Errorf("List leaked admin-only key %q to a non-admin", key)
		}
	}
	if !strings.Contains(body, SettingDefaultMediaType) {
		t.Errorf("non-admin lost the allowlisted key %q: %s", SettingDefaultMediaType, body)
	}

	for key := range paths {
		req := userReq(withKey(httptest.NewRequest(http.MethodGet, "/api/v1/setting/"+key, nil), key))
		rec := httptest.NewRecorder()
		h.Get(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("Get %q as non-admin = %d, want 404; body=%s", key, rec.Code, rec.Body.String())
		}
	}
}

// TestSettings_AdminSeesPathSettings is the other half: hiding the paths is
// only correct if Settings still works for the operator who has to edit them.
// The Calibre and General tabs render the stored value into an input, so an
// admin must get the real string back from both List and Get.
func TestSettings_AdminSeesPathSettings(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	paths := adminOnlyPathFixture(t, repo, ctx)

	rec := httptest.NewRecorder()
	h.List(rec, adminReq(httptest.NewRequest(http.MethodGet, "/api/v1/setting", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("List status = %d", rec.Code)
	}
	var listed []models.Setting
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]string, len(listed))
	for _, s := range listed {
		seen[s.Key] = s.Value
	}
	for key, value := range paths {
		if seen[key] != value {
			t.Errorf("List gave an admin %q = %q, want %q", key, seen[key], value)
		}
	}

	for key, value := range paths {
		req := adminReq(withKey(httptest.NewRequest(http.MethodGet, "/api/v1/setting/"+key, nil), key))
		rec := httptest.NewRecorder()
		h.Get(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Get %q as admin = %d, want 200; body=%s", key, rec.Code, rec.Body.String())
		}
		var got models.Setting
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Value != value {
			t.Errorf("Get %q as admin = %q, want %q", key, got.Value, value)
		}
	}

	// Secrets stay hidden from admins too: the read gate got stricter for
	// non-admins, it did not get looser for anybody.
	if err := repo.Set(ctx, SettingHardcoverAPIToken, "hc-token-value"); err != nil {
		t.Fatal(err)
	}
	secretRec := httptest.NewRecorder()
	h.Get(secretRec, adminReq(withKey(httptest.NewRequest(http.MethodGet, "/api/v1/setting/"+SettingHardcoverAPIToken, nil), SettingHardcoverAPIToken)))
	if secretRec.Code != http.StatusNotFound {
		t.Errorf("Get secret as admin = %d, want 404", secretRec.Code)
	}
}

// TestSettings_AdminOnlyWriteStillRefusedForNonAdmin checks the gate this
// change aligns the reads with is still doing its job. PUT and DELETE sit
// behind auth.RequireAdmin in cmd/bindery, so a non-admin who can no longer
// read a path cannot write one either.
func TestSettings_AdminOnlyWriteStillRefusedForNonAdmin(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	if err := repo.Set(ctx, SettingImportDropFolder, "/srv/original-drop"); err != nil {
		t.Fatal(err)
	}
	gated := auth.RequireAdmin(http.HandlerFunc(h.Set))

	req := userReq(withKey(httptest.NewRequest(http.MethodPut, "/api/v1/setting/"+SettingImportDropFolder, bytes.NewBufferString(`{"value":"/srv/attacker-drop"}`)), SettingImportDropFolder))
	rec := httptest.NewRecorder()
	gated.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT as non-admin = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	got, _ := repo.Get(ctx, SettingImportDropFolder)
	if got == nil || got.Value != "/srv/original-drop" {
		t.Fatalf("non-admin PUT changed the stored value: %+v", got)
	}
}

// TestIsAdminOnlySetting_AgreesWithIsSecretSetting pins the two classifiers
// against each other, which is the drift #2361 warns about: a key must not be
// treated as a credential by one and as freely readable by the other. The
// invariant is a strict superset, every secret is admin only, and
// isAdminOnlySetting states it by delegating rather than by re-listing keys,
// so this test is what fails if somebody ever removes that delegation.
func TestIsAdminOnlySetting_AgreesWithIsSecretSetting(t *testing.T) {
	secrets := []string{
		SettingAuthAPIKey,
		SettingAuthSessionSecret,
		SettingAuthSessionSecretPrevious,
		SettingAuthMode,
		SettingOIDCProviders,
		SettingABSAPIKey,
		SettingHardcoverAPIToken,
		SettingCalibrePluginAPIKey,
		SettingGrimmoryAPIKey,
		SettingGoogleBooksAPIKey,
		LegacySettingGoogleBooksAPIKey,
		// Pattern-matched rather than enumerated, so the delegation has to
		// carry these too.
		"some_new_provider.api_key",
		"someprovider.apiKey",
		"auth.oidc.future_field",
		"db.password",
	}
	for _, key := range secrets {
		if !isSecretSetting(key) {
			t.Fatalf("fixture wrong: isSecretSetting(%q) = false", key)
		}
		if !isAdminOnlySetting(key) {
			t.Errorf("isAdminOnlySetting(%q) = false but the key is a secret; the classifiers disagree", key)
		}
	}

	// The filesystem paths are admin only without being secrets: an admin has
	// to read them back to edit them, so they must not be swept into the
	// stricter classifier by mistake.
	for _, key := range []string{
		SettingCalibreLibraryPath,
		SettingCalibreBinaryPath,
		SettingImportDropFolder,
		SettingImportAudiobookDropFolder,
		SettingCWAIngestPath,
		SettingCalibrePushPathRemap,
		SettingABSPathRemap,
		SettingLibraryLastScan,
	} {
		if isSecretSetting(key) {
			t.Errorf("isSecretSetting(%q) = true; a path is admin-only, not write-only", key)
		}
		if !isAdminOnlySetting(key) {
			t.Errorf("isAdminOnlySetting(%q) = false; want true", key)
		}
	}

	// Since the allowlist inversion only the keys a non admin screen reads
	// stay readable by everyone. Everything else is admin only, including
	// keys nobody has registered yet, which is the fail closed half of #2361.
	for key := range nonAdminReadableSettings {
		if isAdminOnlySetting(key) {
			t.Errorf("isAdminOnlySetting(%q) = true; it is on the non admin allowlist", key)
		}
	}
	for _, key := range []string{
		SettingCalibreEnabled,
		SettingImportMode,
		SettingABSBaseURL,
		SettingGrimmoryBaseURL,
		SettingGrimmoryUsername,
		SettingCalibrePluginURL,
		"telemetry.install_id",
		"some.key_added_next_release",
	} {
		if !isAdminOnlySetting(key) {
			t.Errorf("isAdminOnlySetting(%q) = false; want true (not on the allowlist)", key)
		}
	}
}

// TestNonAdminReadableSettings_AreKnownAndNotSecret keeps the allowlist
// honest: a typo in it would silently hide a key the UI needs, and a secret on
// it would be a leak if isAdminOnlySetting ever lost its delegation.
func TestNonAdminReadableSettings_AreKnownAndNotSecret(t *testing.T) {
	known := make(map[string]bool)
	for _, d := range SettingDescriptors() {
		known[d.Key] = true
	}
	for key := range nonAdminReadableSettings {
		if !known[key] {
			t.Errorf("allowlisted key %q has no descriptor; typo?", key)
		}
		if isSecretSetting(key) {
			t.Errorf("allowlisted key %q is a secret", key)
		}
	}
	// The allowlist is the contract the non admin tests pin; keep them equal
	// so neither can grow without the other.
	if len(nonAdminReadableSettings) != len(nonAdminUIKeys) {
		t.Errorf("allowlist has %d keys, the non admin UI contract has %d", len(nonAdminReadableSettings), len(nonAdminUIKeys))
	}
	for key := range nonAdminUIKeys {
		if !nonAdminReadableSettings[key] {
			t.Errorf("%q is in the UI contract but not on the allowlist", key)
		}
	}
}

// nonAdminUIKeys is the set of settings a non admin screen in web/src reads,
// with the value each test stores. It is written out here rather than read
// from the handler's allowlist so the test states the contract on its own: if
// somebody widens the allowlist, the exact-set check below fails and makes
// them say why.
//
//   - recommendations.enabled: DiscoverPage
//   - metadata.primary_provider: AddToLibraryModal
//   - the two default root folder ids, default.media_type and the two author
//     monitor defaults: authorAddDefaults, used by AddToLibraryModal
var nonAdminUIKeys = map[string]string{
	"recommendations.enabled":              "true",
	SettingMetadataPrimaryProvider:         "dnb",
	SettingDefaultLibraryRootFolderID:      "3",
	SettingDefaultAudiobookRootFolderID:    "4",
	SettingDefaultMediaType:                "both",
	SettingAuthorDefaultMonitorMode:        "latest",
	SettingAuthorDefaultMonitorLatestCount: "2",
	SettingAuthorDefaultMonitorNewItems:    "none",
	SettingAuthorDefaultQualityProfileID:   "5",
	SettingAuthorDefaultMetadataProfileID:  "2",
}

// operatorDetailKeys are settings no non admin screen reads. The first five
// are what the v1.40.0 scan flagged as readable by any account: integration
// URLs, an integration username and the telemetry install id. The rest are
// ordinary operator knobs that sit next to them, plus one path key so the
// earlier #2361 fix stays covered by the inverted default.
var operatorDetailKeys = map[string]string{
	SettingABSBaseURL:         "http://hidden-abs.internal:13378",
	SettingGrimmoryBaseURL:    "http://hidden-grimmory.internal:6060",
	SettingGrimmoryUsername:   "hidden-grimmory-user",
	SettingCalibrePluginURL:   "http://hidden-calibre-plugin.internal:8099",
	"telemetry.install_id":    "hidden-install-id-0f3c",
	SettingCalibreEnabled:     "hidden-true",
	SettingSearchInterval:     "hidden-12h",
	SettingImportMode:         "hidden-copy",
	SettingCalibreLibraryPath: "/srv/hidden-calibre-library",
}

func seedAllowlistFixture(t *testing.T, repo *db.SettingsRepo, ctx context.Context) {
	t.Helper()
	for _, m := range []map[string]string{nonAdminUIKeys, operatorDetailKeys} {
		for k, v := range m {
			if err := repo.Set(ctx, k, v); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func listAs(t *testing.T, h *SettingsHandler, role string) map[string]string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/setting", nil)
	req = req.WithContext(auth.WithUserRole(req.Context(), role))
	rec := httptest.NewRecorder()
	h.List(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("List as %q = %d", role, rec.Code)
	}
	var listed []models.Setting
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string, len(listed))
	for _, s := range listed {
		out[s.Key] = s.Value
	}
	return out
}

func getAs(h *SettingsHandler, role, key string) *httptest.ResponseRecorder {
	req := withKey(httptest.NewRequest(http.MethodGet, "/api/v1/setting/"+key, nil), key)
	req = req.WithContext(auth.WithUserRole(req.Context(), role))
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	return rec
}

// TestSettings_NonAdminReadsOnlyTheAllowlist pins the allowlist inversion of
// #2361. Before it, a non admin got every stored setting that was not a secret
// or a known path, which included integration base URLs, the Grimmory
// username and the telemetry install id. Now a non admin gets exactly the keys
// a non admin screen reads and nothing else, whichever role it holds. The
// empty role is the fail closed case: a request whose role was never stamped
// is treated as a non admin, not as an admin.
func TestSettings_NonAdminReadsOnlyTheAllowlist(t *testing.T) {
	for _, role := range []string{auth.RoleUser, auth.RoleRequester, ""} {
		t.Run("role="+role, func(t *testing.T) {
			h, repo, ctx := settingsFixture(t)
			seedAllowlistFixture(t, repo, ctx)

			got := listAs(t, h, role)
			for k, v := range got {
				if strings.Contains(v, "hidden") {
					t.Errorf("List leaked operator detail %q = %q", k, v)
				}
				if _, ok := nonAdminUIKeys[k]; !ok {
					t.Errorf("List returned %q, which no non admin screen reads", k)
				}
			}
			for k, want := range nonAdminUIKeys {
				if got[k] != want {
					t.Errorf("List %q = %q, want %q (a non admin screen reads it)", k, got[k], want)
				}
			}

			for k := range operatorDetailKeys {
				if rec := getAs(h, role, k); rec.Code != http.StatusNotFound {
					t.Errorf("Get %q = %d, want 404; body=%s", k, rec.Code, rec.Body.String())
				}
			}
			for k, want := range nonAdminUIKeys {
				rec := getAs(h, role, k)
				if rec.Code != http.StatusOK {
					t.Errorf("Get %q = %d, want 200", k, rec.Code)
					continue
				}
				var s models.Setting
				if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
					t.Fatal(err)
				}
				if s.Value != want {
					t.Errorf("Get %q = %q, want %q", k, s.Value, want)
				}
			}
		})
	}
}

// TestSettings_AdminReadsEverythingAsBefore is the other half of the
// inversion: the admin Settings screens render every stored non secret value,
// so an admin must still get all of them back from List and Get.
func TestSettings_AdminReadsEverythingAsBefore(t *testing.T) {
	h, repo, ctx := settingsFixture(t)
	seedAllowlistFixture(t, repo, ctx)
	if err := repo.Set(ctx, SettingGrimmoryAPIKey, "grimmory-secret-value"); err != nil {
		t.Fatal(err)
	}

	got := listAs(t, h, auth.RoleAdmin)
	for _, m := range []map[string]string{nonAdminUIKeys, operatorDetailKeys} {
		for k, want := range m {
			if got[k] != want {
				t.Errorf("admin List %q = %q, want %q", k, got[k], want)
			}
			rec := getAs(h, auth.RoleAdmin, k)
			if rec.Code != http.StatusOK {
				t.Errorf("admin Get %q = %d, want 200", k, rec.Code)
			}
		}
	}
	if _, ok := got[SettingGrimmoryAPIKey]; ok {
		t.Errorf("admin List returned a secret")
	}
}
