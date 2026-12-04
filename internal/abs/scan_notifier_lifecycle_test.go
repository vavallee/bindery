package abs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// --- ScanNotifier ---------------------------------------------------------------

// One in-memory DB for the whole lifecycle: running every migration costs
// about a second, so the stages share it and end by closing it.
func TestScanNotifier_Lifecycle(t *testing.T) {
	ctx := context.Background()
	var hits atomic.Int32
	var method, path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		method, path, auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	settings := db.NewSettingsRepo(database)
	n := NewScanNotifier(settings)

	// Nothing configured: a silent no-op.
	if err := n.ScanLibrary(ctx, "lib"); err != nil {
		t.Fatalf("unconfigured ScanLibrary = %v, want nil", err)
	}
	// Base URL without a key is still unconfigured.
	if err := settings.Set(ctx, "abs.base_url", srv.URL); err != nil {
		t.Fatal(err)
	}
	if err := n.ScanLibrary(ctx, "lib"); err != nil {
		t.Fatalf("half-configured ScanLibrary = %v, want nil", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("unconfigured notifier reached the server %d times", hits.Load())
	}

	// Fully configured: credentials are read at call time and the scan is
	// posted to the right library.
	if err := settings.Set(ctx, "abs.api_key", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := n.ScanLibrary(ctx, "lib-1"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/api/libraries/lib-1/scan" || auth != "Bearer secret" {
		t.Errorf("request = %s %s auth=%q", method, path, auth)
	}

	// An invalid stored base URL surfaces as an error, not a silent skip.
	if err := settings.Set(ctx, "abs.base_url", "ftp://abs.lan"); err != nil {
		t.Fatal(err)
	}
	if err := n.ScanLibrary(ctx, "lib-1"); err == nil {
		t.Error("invalid base URL should surface an error")
	}

	// A settings read failure is treated as unconfigured.
	_ = database.Close()
	if err := n.ScanLibrary(ctx, "lib-1"); err != nil {
		t.Errorf("settings read failure should act unconfigured, got %v", err)
	}
	if hits.Load() != 1 {
		t.Errorf("server hits = %d, want 1", hits.Load())
	}
}
