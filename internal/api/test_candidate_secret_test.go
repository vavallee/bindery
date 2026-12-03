package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/metadata/hardcover"
)

type fakeHardcover func(token string) (int, string)

func (f fakeHardcover) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := f(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func testHardcoverWith(h *SettingsHandler, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.TestHardcover(rec, httptest.NewRequest(http.MethodPost, "/api/v1/hardcover/test", strings.NewReader(body)))
	return rec
}

// A typed token is tried as it is, and a refusal leaves the saved one in place
// and records no pause against anything.
func TestHardcoverCandidateTokenIsNotStoredEchoedOrHeld(t *testing.T) {
	h, settings, ctx := settingsFixture(t)
	if err := settings.Set(ctx, SettingHardcoverAPIToken, "saved-token"); err != nil {
		t.Fatal(err)
	}
	quota := hardcover.NewDailyQuota(settings)
	h.WithDailyQuota(quota)
	var sent []string
	h.hardcoverTransport = fakeHardcover(func(token string) (int, string) {
		sent = append(sent, token)
		return http.StatusUnauthorized, `{"error":"Unable to verify token typed-bad-token"}`
	})

	rec := testHardcoverWith(h, `{"token":"Bearer typed-bad-token"}`)

	if len(sent) == 0 || sent[0] != "typed-bad-token" {
		t.Fatalf("tokens sent = %q, want the typed one", sent)
	}
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "token rejected") || strings.Contains(body, "typed-bad-token") {
		t.Fatalf("response %d: %s", rec.Code, body)
	}
	if got := GetHardcoverAPIToken(ctx, settings); got != "saved-token" {
		t.Fatalf("saved token changed to %q", got)
	}
	for _, token := range []string{"saved-token", "typed-bad-token"} {
		if err := hardcover.New().WithDailyQuota(quota).WithToken(token).CheckQuota(ctx); err != nil {
			t.Fatalf("%s is paused after testing a typed token: %v", token, err)
		}
	}
	if row, _ := settings.Get(ctx, "auth.hardcover_rejected_holds"); row != nil && row.Value != "{}" {
		t.Fatalf("a rejected hold was stored: %s", row.Value)
	}
}

// A token Hardcover now accepts must not stay paused from an earlier refusal.
func TestHardcoverAcceptedCandidateForgetsItsOldPause(t *testing.T) {
	h, settings, ctx := settingsFixture(t)
	rejectedHoldRow(t, settings, "fixed-token")
	quota := hardcover.NewDailyQuota(settings)
	h.WithDailyQuota(quota)
	h.hardcoverTransport = fakeHardcover(func(string) (int, string) {
		return http.StatusOK, `{"data":{"search":{"results":{"hits":[{"document":{"id":"1","name":"Dune","slug":"dune","books_count":1,"author_name":"A"}}]}},"series":[{"id":1,"name":"Dune","slug":"dune","books_count":1,"book_series":[]}],"series_by_pk":{"id":1,"name":"Dune","slug":"dune","books_count":1,"book_series":[]}}}`
	})

	rec := testHardcoverWith(h, `{"token":"fixed-token"}`)

	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("response: %s", rec.Body.String())
	}
	if err := hardcover.New().WithDailyQuota(quota).WithToken("fixed-token").CheckQuota(context.Background()); err != nil {
		t.Fatalf("still paused: %v", err)
	}
	if got := GetHardcoverAPIToken(ctx, settings); got != "" {
		t.Fatalf("test stored the token: %q", got)
	}
}

func TestHardcoverCandidateRejectsBadInput(t *testing.T) {
	h, _, _ := settingsFixture(t)
	for _, body := range []string{`{`, `{"token":"a\u0001b"}`} {
		if rec := testHardcoverWith(h, body); rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status %d, want 400", body, rec.Code)
		}
	}
}

// The typed plugin key goes to the saved plugin URL and is not stored.
func TestCalibreTestUsesTypedKeyWithoutStoringIt(t *testing.T) {
	var auth []string
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer bridge.Close()
	h, settings, ctx := calibreFixture(t)
	for k, v := range map[string]string{SettingCalibreMode: "plugin", SettingCalibrePluginURL: bridge.URL, SettingCalibrePluginAPIKey: "saved-key"} {
		if err := settings.Set(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct{ body, want string }{
		{`{"apiKey":"typed-key"}`, "Bearer typed-key"},
		{``, "Bearer saved-key"},
	} {
		auth = nil
		rec := httptest.NewRecorder()
		h.Test(rec, httptest.NewRequest(http.MethodPost, "/api/v1/calibre/test", strings.NewReader(tc.body)))
		if len(auth) == 0 || auth[0] != tc.want {
			t.Errorf("body %q: Authorization = %q, want %q", tc.body, auth, tc.want)
		}
		if strings.Contains(rec.Body.String(), "typed-key") {
			t.Errorf("response echoes the key: %s", rec.Body.String())
		}
	}
	if s, _ := settings.Get(ctx, SettingCalibrePluginAPIKey); s == nil || s.Value != "saved-key" {
		t.Fatalf("saved key changed: %+v", s)
	}
}

func TestClearingGoogleBooksKeyRemovesTheLegacyRow(t *testing.T) {
	h, settings, ctx := settingsFixture(t)
	if err := settings.Set(ctx, LegacySettingGoogleBooksAPIKey, "AIza-old"); err != nil {
		t.Fatal(err)
	}

	if code, body := putSettingWithHook(t, h, SettingGoogleBooksAPIKey, ""); code != http.StatusOK {
		t.Fatalf("status %d: %v", code, body)
	}

	if s, _ := settings.Get(ctx, LegacySettingGoogleBooksAPIKey); s != nil {
		t.Fatalf("legacy key still stored")
	}
}
