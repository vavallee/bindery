package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth/oidc"
	"github.com/vavallee/bindery/internal/db"
)

// recoveryFixture is a handler whose one provider failed discovery at load.
// Storing true in up brings the fake identity provider back.
func recoveryFixture(t *testing.T, minInterval time.Duration) (*OIDCHandler, *oidc.Manager, *atomic.Bool) {
	t.Helper()
	up := &atomic.Bool{}
	var issuer atomic.Value
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		base, _ := issuer.Load().(string)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 base,
			"authorization_endpoint": base + "/authorize",
			"token_endpoint":         base + "/token",
			"jwks_uri":               base + "/jwks",
		})
	}))
	issuer.Store(idp.URL)
	t.Cleanup(idp.Close)

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	settings := db.NewSettingsRepo(database)
	cfgs := []oidc.ProviderConfig{{ID: "corp", Name: "Corp", Issuer: idp.URL, ClientID: "cid", ClientSecret: "sec"}}
	raw, err := json.Marshal(cfgs)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), SettingOIDCProviders, string(raw)); err != nil {
		t.Fatal(err)
	}
	mgr := oidc.NewManager()
	mgr.SetRetryTimings(minInterval, time.Hour, time.Hour)
	mgr.Reload(context.Background(), cfgs)
	h := NewOIDCHandler(mgr, nil, settings, nil, func(*http.Request) string { return "https://bindery.example.com" })
	return h, mgr, up
}

// Reading the provider list, which the login page does, is enough to recover.
func TestGetProviders_RetriesFailedProvider(t *testing.T) {
	h, mgr, up := recoveryFixture(t, 0)
	up.Store(true)

	rec := httptest.NewRecorder()
	h.GetProviders(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/providers", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "last_error") {
		t.Fatalf("signed out caller got error detail: %s", rec.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for mgr.Status("corp").State != oidc.StateOK {
		if time.Now().After(deadline) {
			t.Fatal("provider did not recover from a list read")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A browser following the button for a provider that is still down lands back
// on the login page, under whatever path prefix it came from.
func TestLogin_FailedProviderRedirectsToLoginPage(t *testing.T) {
	h, _, _ := recoveryFixture(t, time.Hour)
	r := chi.NewRouter()
	r.Get("/api/v1/auth/oidc/{provider}/login", h.Login)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/corp/login", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("want 302, got %d %s", rec.Code, rec.Body.String())
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("no flow cookie should be set for a failed provider")
	}
	for _, prefix := range []string{"", "/bindery"} {
		from, err := url.Parse("https://host.example" + prefix + "/api/v1/auth/oidc/corp/login")
		if err != nil {
			t.Fatal(err)
		}
		to, err := from.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		if want := "https://host.example" + prefix + "/login?sso=unavailable"; to.String() != want {
			t.Fatalf("redirect resolves to %s, want %s", to, want)
		}
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/nope/login", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown provider: want 400, got %d", rec.Code)
	}
}
