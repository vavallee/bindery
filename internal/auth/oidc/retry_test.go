package oidc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// gatedIDP is a discovery endpoint that counts hits, can be told to fail, and
// can hold a request open until released.
type gatedIDP struct {
	*httptest.Server
	hits    atomic.Int32
	failing atomic.Bool
	gate    atomic.Pointer[chan struct{}]
}

func newGatedIDP(t *testing.T) *gatedIDP {
	t.Helper()
	g := &gatedIDP{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.hits.Add(1)
		if gate := g.gate.Load(); gate != nil {
			select {
			case <-*gate:
			case <-r.Context().Done():
				return
			}
		}
		if g.failing.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 g.URL,
			"authorization_endpoint": g.URL + "/authorize",
			"token_endpoint":         g.URL + "/token",
			"jwks_uri":               g.URL + "/jwks",
		})
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *gatedIDP) hold() (release func()) {
	ch := make(chan struct{})
	g.gate.Store(&ch)
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

func (g *gatedIDP) cfg(id string) ProviderConfig {
	return ProviderConfig{ID: id, Name: id, Issuer: g.URL, ClientID: "cid", ClientSecret: "sec"}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func waitClosed(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("retry loop did not stop")
	}
}

// The incident: discovery fails once at boot and nobody ever requests a login.
func TestStart_RecoversFailedProviderWithoutAnyRequest(t *testing.T) {
	idp := newGatedIDP(t)
	idp.failing.Store(true)

	mgr := NewManager()
	mgr.SetRetryTimings(time.Hour, 5*time.Millisecond, 20*time.Millisecond)
	mgr.Reload(context.Background(), []ProviderConfig{idp.cfg("corp")})
	ctx, cancel := context.WithCancel(context.Background())
	done := mgr.Start(ctx)
	defer func() { cancel(); waitClosed(t, done) }()

	eventually(t, "a few failed retries", func() bool { return idp.hits.Load() >= 4 })
	if mgr.Get("corp") != nil {
		t.Fatal("provider loaded while the IdP was down")
	}
	idp.failing.Store(false)
	eventually(t, "recovery", func() bool { return mgr.Get("corp") != nil })

	after := idp.hits.Load()
	time.Sleep(80 * time.Millisecond)
	if got := idp.hits.Load(); got != after {
		t.Fatalf("retries continued after success: %d -> %d", after, got)
	}
}

// A provider that first fails through a Reload after Start is picked up too.
func TestStart_PicksUpProvidersFailedByALaterReload(t *testing.T) {
	idp := newGatedIDP(t)
	idp.failing.Store(true)

	mgr := NewManager()
	mgr.SetRetryTimings(time.Hour, 5*time.Millisecond, 20*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	done := mgr.Start(ctx)
	defer func() { cancel(); waitClosed(t, done) }()

	mgr.Reload(context.Background(), []ProviderConfig{idp.cfg("corp")})
	idp.failing.Store(false)
	eventually(t, "recovery", func() bool { return mgr.Get("corp") != nil })
}

func TestBackoffIsCapped(t *testing.T) {
	mgr := NewManager()
	want := []time.Duration{5, 10, 20, 40, 80, 120, 120}
	for i, w := range want {
		if got := mgr.backoff(i + 1); got != w*time.Second {
			t.Fatalf("backoff(%d) = %s, want %s", i+1, got, w*time.Second)
		}
	}
	if got := mgr.backoff(10_000); got != 2*time.Minute {
		t.Fatalf("backoff must not overflow: %s", got)
	}
}

func TestStart_CancelStopsRetriesAndAbortsInFlight(t *testing.T) {
	idp := newGatedIDP(t)
	idp.failing.Store(true)

	mgr := NewManager()
	mgr.SetRetryTimings(0, 5*time.Millisecond, 5*time.Millisecond)
	mgr.Reload(context.Background(), []ProviderConfig{idp.cfg("corp")})
	release := idp.hold()
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	done := mgr.Start(ctx)
	eventually(t, "an in flight retry", func() bool { return idp.hits.Load() == 2 })

	cancel()
	waitClosed(t, done)
	mgr.RetryFailed()
	mgr.EnsureLoaded(context.Background(), "corp")
	time.Sleep(30 * time.Millisecond)
	if got := idp.hits.Load(); got != 2 {
		t.Fatalf("discovery ran after shutdown: %d hits", got)
	}
}

func TestRequestRetries_SingleFlight(t *testing.T) {
	idp := newGatedIDP(t)
	idp.failing.Store(true)

	mgr := NewManager()
	mgr.SetRetryTimings(0, time.Hour, time.Hour)
	mgr.Reload(context.Background(), []ProviderConfig{idp.cfg("corp")})
	release := idp.hold()
	defer release()

	// RetryFailed must return while discovery hangs.
	start := time.Now()
	for range 20 {
		mgr.RetryFailed()
	}
	if time.Since(start) > time.Second {
		t.Fatal("RetryFailed blocked on discovery")
	}
	eventually(t, "the one attempt", func() bool { return idp.hits.Load() == 2 })

	// A caller who gives up does not abort the shared attempt.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	mgr.EnsureLoaded(gone, "corp")

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mgr.EnsureLoaded(context.Background(), "corp")
		}()
	}
	idp.failing.Store(false)
	release()
	wg.Wait()
	mgr.attempts.Wait()
	if got := idp.hits.Load(); got != 2 {
		t.Fatalf("want boot plus one shared attempt, got %d hits", got)
	}
	if mgr.Get("corp") == nil {
		t.Fatal("the shared attempt should have recovered the provider")
	}
}

func TestRequestRetries_RateLimited(t *testing.T) {
	idp := newGatedIDP(t)
	idp.failing.Store(true)

	mgr := NewManager()
	mgr.SetRetryTimings(time.Hour, time.Hour, time.Hour)
	mgr.Reload(context.Background(), []ProviderConfig{idp.cfg("corp")})
	for range 20 {
		mgr.RetryFailed()
		mgr.EnsureLoaded(context.Background(), "corp")
	}
	mgr.attempts.Wait()
	if got := idp.hits.Load(); got != 1 {
		t.Fatalf("rate limit ignored: %d hits", got)
	}
}

// A result for a config that Reload has since replaced must be dropped.
func TestRetry_ResultForReplacedConfigIsDropped(t *testing.T) {
	old := newGatedIDP(t)
	old.failing.Store(true)
	replacement := newGatedIDP(t)
	replacement.failing.Store(true)

	mgr := NewManager()
	mgr.SetRetryTimings(0, time.Hour, time.Hour)
	mgr.Reload(context.Background(), []ProviderConfig{old.cfg("corp")})
	release := old.hold()
	defer release()
	old.failing.Store(false)
	mgr.RetryFailed()
	eventually(t, "the in flight attempt", func() bool { return old.hits.Load() == 2 })

	mgr.Reload(context.Background(), []ProviderConfig{replacement.cfg("corp")})
	release()
	mgr.attempts.Wait()
	if mgr.Get("corp") != nil {
		t.Fatal("the replaced config was installed")
	}
	if st := mgr.Status("corp"); st == nil || st.State != StateFailed {
		t.Fatalf("want the new config still failed, got %+v", st)
	}
}

func TestDiscoveryAttemptTimesOut(t *testing.T) {
	idp := newGatedIDP(t)
	release := idp.hold()
	defer release()

	mgr := NewManager()
	mgr.timeout = 20 * time.Millisecond
	mgr.Reload(context.Background(), []ProviderConfig{idp.cfg("corp")})
	if st := mgr.Status("corp"); st == nil || st.State != StateFailed {
		t.Fatalf("want failed after timeout, got %+v", st)
	}
}
