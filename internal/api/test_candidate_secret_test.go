package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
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

// Text with no token in it must neither test the saved token in its place nor
// wipe it when saved.
func TestHardcoverValueWithNoTokenIsRefused(t *testing.T) {
	h, settings, ctx := settingsFixture(t)
	if err := settings.Set(ctx, SettingHardcoverAPIToken, "saved-token"); err != nil {
		t.Fatal(err)
	}
	calls := 0
	h.hardcoverTransport = fakeHardcover(func(string) (int, string) {
		calls++
		return http.StatusOK, `{}`
	})
	for _, typed := range []string{`Bearer`, `Authorization:`, `\"\"`, `Authorization: Bearer `} {
		if rec := testHardcoverWith(h, `{"token":"`+typed+`"}`); rec.Code != http.StatusBadRequest {
			t.Errorf("test %q: status %d, want 400: %s", typed, rec.Code, rec.Body.String())
		}
		if code, body := putSettingWithHook(t, h, SettingHardcoverAPIToken, typed); code != http.StatusBadRequest {
			t.Errorf("put %q: status %d, want 400: %v", typed, code, body)
		}
		if got := GetHardcoverAPIToken(ctx, settings); got != "saved-token" {
			t.Fatalf("after %q the saved token is %q", typed, got)
		}
	}
	if calls != 0 {
		t.Errorf("Hardcover was asked %d times", calls)
	}
	if code, body := putSettingWithHook(t, h, SettingHardcoverAPIToken, ""); code != http.StatusOK {
		t.Fatalf("an empty value must still clear: %d %v", code, body)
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
		{`{"apiKey":" typed-key "}`, "Bearer typed-key"},
		{`{"apiKey":"   "}`, "Bearer saved-key"},
		{`{"pluginUrl":" ` + bridge.URL + `/ "}`, "Bearer saved-key"},
		{`{"url":"http://elsewhere.invalid"}`, "Bearer saved-key"},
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

// A typed plugin URL can be tried, but the saved key never follows it: only a
// key typed with it is sent there.
func TestCalibreTestNeverSendsTheSavedKeyToAnotherURL(t *testing.T) {
	record := func(into *[]string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*into = append(*into, r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, `{"status":"ok","plugin_version":"9.9.9","calibre_version":"7.0"}`)
		}))
	}
	var atSaved, atOther []string
	saved, other := record(&atSaved), record(&atOther)
	defer saved.Close()
	defer other.Close()
	h, settings, ctx := calibreFixture(t)
	for k, v := range map[string]string{SettingCalibreMode: "plugin", SettingCalibrePluginURL: saved.URL, SettingCalibrePluginAPIKey: "saved-key"} {
		if err := settings.Set(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	test := func(body string) *httptest.ResponseRecorder {
		atSaved, atOther = nil, nil
		rec := httptest.NewRecorder()
		h.Test(rec, httptest.NewRequest(http.MethodPost, "/api/v1/calibre/test", strings.NewReader(body)))
		return rec
	}

	for _, tc := range []struct {
		body, want string
		withheld   bool
	}{
		{`{"pluginUrl":"` + other.URL + `"}`, "", true},
		{`{"pluginUrl":"` + other.URL + `","apiKey":"  "}`, "", true},
		// The same host under a path is a different URL too.
		{`{"pluginUrl":"` + saved.URL + `/elsewhere"}`, "", true},
		{`{"pluginUrl":"` + other.URL + `","apiKey":"typed-key"}`, "typed-key", false},
	} {
		rec := test(tc.body)
		sent := append(append([]string{}, atSaved...), atOther...)
		if len(sent) == 0 {
			t.Fatalf("%s: the typed URL was not tried: %s", tc.body, rec.Body.String())
		}
		for _, auth := range sent {
			if got := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer")); got != tc.want {
				t.Errorf("%s: sent key %q, want %q", tc.body, got, tc.want)
			}
		}
		if got := strings.Contains(rec.Body.String(), `"savedKeyWithheld":"true"`); got != tc.withheld {
			t.Errorf("%s: savedKeyWithheld = %v: %s", tc.body, got, rec.Body.String())
		}
	}

	// The same rule as saving refuses these, and nothing is dialled.
	for _, bad := range []string{"http://127.0.0.1:9abc", "ftp://calibre", "http://169.254.169.254/latest"} {
		rec := test(`{"pluginUrl":"` + bad + `"}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "plugin_url") {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body.String())
		}
		if len(atSaved)+len(atOther) != 0 {
			t.Errorf("%s: a request was still sent", bad)
		}
	}
	if s, _ := settings.Get(ctx, SettingCalibrePluginURL); s == nil || s.Value != saved.URL {
		t.Fatalf("saved URL changed: %+v", s)
	}
}

// A typed host can answer with the key it was sent, and a typed URL can carry
// a password. Neither may come back or reach the log.
func TestCalibreTestRedactsTheTypedKeyAndURLUserinfo(t *testing.T) {
	var logs strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		_, _ = fmt.Fprintf(w, `{"status":"degraded","error":"bad token %s","plugin_version":"9.9.9"}`, key)
	}))
	defer echo.Close()
	h, settings, ctx := calibreFixture(t)
	if err := settings.Set(ctx, SettingCalibreMode, "plugin"); err != nil {
		t.Fatal(err)
	}
	withUserinfo := strings.Replace(echo.URL, "http://", "http://someone:url-password@", 1)

	rec := httptest.NewRecorder()
	h.Test(rec, httptest.NewRequest(http.MethodPost, "/api/v1/calibre/test",
		strings.NewReader(`{"pluginUrl":"`+withUserinfo+`","apiKey":"typed-secret-key"}`)))

	body := rec.Body.String()
	if !strings.Contains(body, "bad token") || strings.Contains(body, "typed-secret-key") {
		t.Errorf("response: %d %s", rec.Code, body)
	}
	if out := logs.String(); !strings.Contains(out, "plugin_url") || strings.Contains(out, "typed-secret-key") || strings.Contains(out, "url-password") {
		t.Errorf("log: %s", out)
	}
}

// A short key is part of ordinary words: it must not rewrite the fields the UI
// reads as values.
func TestCalibreTestShortKeyLeavesOkAndVersionAlone(t *testing.T) {
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok","plugin_version":"9.9.9","calibre_version":"7.0"}`)
	}))
	defer bridge.Close()
	h, settings, ctx := calibreFixture(t)
	if err := settings.Set(ctx, SettingCalibreMode, "plugin"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.Test(rec, httptest.NewRequest(http.MethodPost, "/api/v1/calibre/test",
		strings.NewReader(`{"pluginUrl":"`+bridge.URL+`","apiKey":"u"}`)))

	body := rec.Body.String()
	if !strings.Contains(body, `"ok":"true"`) || !strings.Contains(body, "plugin v9.9.9") {
		t.Errorf("response: %d %s", rec.Code, body)
	}
}

// A refused candidate pauses nothing, so its message must not say it did.
func TestHardcoverRefusedCandidateDoesNotClaimAPause(t *testing.T) {
	h, settings, ctx := settingsFixture(t)
	if err := settings.Set(ctx, SettingHardcoverAPIToken, "saved-token"); err != nil {
		t.Fatal(err)
	}
	h.hardcoverTransport = fakeHardcover(func(string) (int, string) {
		return http.StatusUnauthorized, `{"error":"Invalid or expired token"}`
	})

	candidate := testHardcoverWith(h, `{"token":"typed-bad-token"}`).Body.String()
	if !strings.Contains(candidate, "token rejected") || strings.Contains(candidate, "paused") {
		t.Errorf("candidate: %s", candidate)
	}
	if body := testHardcoverWith(h, ``).Body.String(); !strings.Contains(body, "paused") {
		t.Errorf("saved token: %s", body)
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
