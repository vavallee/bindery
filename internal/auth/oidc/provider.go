// Package oidc implements OIDC Authorization Code + PKCE for Bindery.
// Providers are configured via the settings table (key "auth.oidc.providers")
// as a JSON array. Each provider gets its own go-oidc verifier with a shared
// JWKS cache so we never hit the IdP on every request.
package oidc

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Discovery retry timings. They are package vars, copied onto each Manager by
// NewManager, so tests can override them without sleeping.
var (
	// retryMinInterval is the minimum gap between request triggered
	// re-discovery attempts (a login click, a provider list read) for a single
	// provider. Both routes are unauthenticated, so this, together with single
	// flight, is what stops a caller making Bindery hammer the IdP.
	retryMinInterval = 10 * time.Second
	// retryInitialDelay and retryMaxDelay bound the background retry: the delay
	// starts at the first and doubles after every failure up to the second.
	retryInitialDelay = 5 * time.Second
	retryMaxDelay     = 2 * time.Minute
	// discoveryTimeout bounds one discovery roundtrip. go-oidc uses the default
	// HTTP client, which has no timeout of its own, and a hung attempt would
	// otherwise hold the single flight slot (and startup) forever.
	discoveryTimeout = 15 * time.Second
)

// ProviderConfig is the internal representation persisted to the settings
// table. It includes the client secret and must never be marshalled directly
// to an API response — use ProviderPublicConfig for that.
type ProviderConfig struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Issuer        string   `json:"issuer"`
	ClientID      string   `json:"client_id"`
	ClientSecret  string   `json:"client_secret"` // write-only: never returned to callers
	Scopes        []string `json:"scopes"`
	AllowedGroups []string `json:"allowed_groups,omitempty"`
}

// ProviderPublicConfig is the API-safe view of a provider — no secret fields.
// Used in GET /auth/oidc/providers responses.
type ProviderPublicConfig struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Issuer        string   `json:"issuer"`
	ClientID      string   `json:"client_id"`
	Scopes        []string `json:"scopes"`
	AllowedGroups []string `json:"allowed_groups,omitempty"`
}

// Public returns the API-safe view of the config with the secret stripped.
func (c ProviderConfig) Public() ProviderPublicConfig {
	return ProviderPublicConfig{
		ID:            c.ID,
		Name:          c.Name,
		Issuer:        c.Issuer,
		ClientID:      c.ClientID,
		Scopes:        c.Scopes,
		AllowedGroups: c.AllowedGroups,
	}
}

// ParseProviders deserialises the stored JSON array.
func ParseProviders(raw string) ([]ProviderConfig, error) {
	if raw == "" {
		return nil, nil
	}
	var ps []ProviderConfig
	if err := json.Unmarshal([]byte(raw), &ps); err != nil {
		return nil, fmt.Errorf("parse oidc providers: %w", err)
	}
	return ps, nil
}

// Claims extracted from a validated ID token.
//
// EmailVerified reflects the IdP's `email_verified` claim. It is only
// meaningful when Email is non-empty; an IdP that omits the claim entirely
// leaves it false. Callers MUST NOT treat Email as a trusted identifier for
// account linking unless EmailVerified is true — an attacker who can set an
// arbitrary unverified `email` at a trusted IdP could otherwise take over an
// existing Bindery account.
type Claims struct {
	Sub               string
	Issuer            string
	Email             string
	EmailVerified     bool
	PreferredUsername string
	Name              string
	Groups            []string
	// Raw is the full decoded ID-token claim set. It lets callers read
	// non-standard claims (e.g. a group claim under a configurable path) that
	// are not modelled as typed fields above. nil if decoding the raw map fails.
	Raw map[string]any
}

// Values of Status.State.
const (
	StateOK     = "ok"
	StateFailed = "failed"
)

// Status is the runtime state of a configured provider as far as the manager
// knows. "ok" means the provider's verifier and oauth2 config are loaded and
// ready; "failed" means OIDC discovery did not succeed and the provider is
// not currently usable for login.
type Status struct {
	State       string    `json:"state"`                  // "ok" | "failed"
	LastError   string    `json:"last_error,omitempty"`   // populated when state=="failed"
	LastAttempt time.Time `json:"last_attempt,omitempty"` // last time discovery was tried
}

// Manager holds per-provider OIDC verifiers and oauth2 endpoint metadata,
// keyed by provider ID. It is rebuilt when the settings change. Providers
// whose initial discovery fails are kept in `failed` so admins can see them.
// They are retried in the background with a bounded backoff (see Start), and a
// login click or a provider list read can bring the next attempt forward.
//
// The OAuth2 redirect URL is resolved per-request rather than stored on the
// entry so that Bindery behind a reverse proxy doesn't strictly require
// BINDERY_OIDC_REDIRECT_BASE_URL — when that env var is unset the API layer
// derives the base URL from the request's forwarded headers.
type Manager struct {
	mu        sync.RWMutex
	providers map[string]*entry
	failed    map[string]*failedEntry

	// baseCtx bounds every retry attempt. It is the process lifetime context
	// once Start has run. Guarded by mu, as is stopped.
	baseCtx context.Context
	stopped bool
	// attempts counts retry goroutines so Start's done channel only closes
	// once they have all returned.
	attempts sync.WaitGroup
	// wake tells the retry loop that the failed set changed.
	wake chan struct{}

	// Timings, fixed after construction (see SetRetryTimings).
	minInterval  time.Duration
	initialDelay time.Duration
	maxDelay     time.Duration
	timeout      time.Duration
}

type entry struct {
	cfg      ProviderConfig
	verifier *gooidc.IDTokenVerifier
	endpoint oauth2.Endpoint
	// provider is retained past discovery so Exchange can reach the IdP's
	// userinfo endpoint. Several IdPs (Authelia, Okta and Auth0 among them)
	// keep `groups` and `preferred_username` out of the ID token by default
	// and serve them only from userinfo, so an ID-token-only reader sees no
	// groups at all (#2097).
	provider *gooidc.Provider
}

type failedEntry struct {
	cfg         ProviderConfig
	lastErr     error
	lastAttempt time.Time
	// failures and nextAttempt drive the background backoff.
	failures    int
	nextAttempt time.Time
	// inflight is non nil while a retry is running and is closed when it ends.
	inflight chan struct{}
}

func NewManager() *Manager {
	return &Manager{
		providers:    make(map[string]*entry),
		failed:       make(map[string]*failedEntry),
		baseCtx:      context.Background(),
		wake:         make(chan struct{}, 1),
		minInterval:  retryMinInterval,
		initialDelay: retryInitialDelay,
		maxDelay:     retryMaxDelay,
		timeout:      discoveryTimeout,
	}
}

// SetRetryTimings overrides the retry timings. It exists for tests in other
// packages and must be called before the manager is used.
func (m *Manager) SetRetryTimings(minInterval, initialDelay, maxDelay time.Duration) {
	m.minInterval, m.initialDelay, m.maxDelay = minInterval, initialDelay, maxDelay
}

// CallbackPath returns the URL path appended to the redirect base URL for a
// given provider id. Exposed so the API handler can render the same path
// the manager uses when constructing the IdP redirect_uri parameter.
func CallbackPath(id string) string {
	return "/api/v1/auth/oidc/" + id + "/callback"
}

func (e *entry) oauth2Config(redirectBase string) oauth2.Config {
	scopes := e.cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{gooidc.ScopeOpenID, "profile", "email"}
	}
	return oauth2.Config{
		ClientID:     e.cfg.ClientID,
		ClientSecret: EffectiveClientSecret(e.cfg.ID, e.cfg.Issuer, e.cfg.ClientSecret),
		Endpoint:     e.endpoint,
		RedirectURL:  redirectBase + CallbackPath(e.cfg.ID),
		Scopes:       scopes,
	}
}

// Reload replaces the provider set from a fresh config slice. Providers that
// haven't changed keep their verifier (and therefore JWKS cache). Providers
// whose discovery fails are recorded in the failed map (instead of silently
// dropped) so the admin UI can surface them and they can be retried.
//
// The discovery roundtrip for each new/changed provider is a network call to
// the IdP and can take hundreds of milliseconds (more over WAN). To avoid
// stalling concurrent OIDC operations (login, callback, providers-list) we
// release the manager lock between snapshotting the current state and doing
// discovery, and only re-acquire the write lock to install the resolved set.
// Concurrent Reload calls are last-write-wins; that matches the contract that
// Reload mirrors the persisted settings, which is itself a serial source.
func (m *Manager) Reload(ctx context.Context, cfgs []ProviderConfig) {
	// Step 1: snapshot the existing loaded providers under RLock so we can
	// reuse entries whose config is unchanged (preserving the JWKS cache).
	m.mu.RLock()
	existing := make(map[string]*entry, len(m.providers))
	for id, e := range m.providers {
		existing[id] = e
	}
	m.mu.RUnlock()

	// Step 2: resolve the new state without holding the manager lock. This
	// is the slow path: every cache miss triggers an OIDC discovery HTTP
	// roundtrip to the IdP.
	next := make(map[string]*entry, len(cfgs))
	nextFailed := make(map[string]*failedEntry)
	for _, cfg := range cfgs {
		if e, ok := existing[cfg.ID]; ok && configEqual(e.cfg, cfg) {
			next[cfg.ID] = e
			continue
		}
		e, err := m.buildEntry(ctx, cfg)
		if err != nil {
			slog.Error("oidc: failed to initialise provider", "id", cfg.ID, "error", err)
			now := time.Now()
			nextFailed[cfg.ID] = &failedEntry{
				cfg: cfg, lastErr: err, lastAttempt: now,
				failures: 1, nextAttempt: now.Add(m.backoff(1)),
			}
			continue
		}
		next[cfg.ID] = e
	}

	// Step 3: install the resolved state under the write lock. The lock is
	// only held for the assignment, never across the network roundtrip.
	m.mu.Lock()
	m.providers = next
	m.failed = nextFailed
	m.mu.Unlock()
	m.wakeRetryLoop()
}

func (m *Manager) buildEntry(ctx context.Context, cfg ProviderConfig) (*entry, error) {
	// go-oidc does not keep this context (the key set is built on a background
	// one), so cancelling it after discovery is safe.
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	p, err := gooidc.NewProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery for %q: %w", cfg.Issuer, err)
	}
	verifier := p.Verifier(&gooidc.Config{ClientID: cfg.ClientID})
	return &entry{cfg: cfg, verifier: verifier, endpoint: p.Endpoint(), provider: p}, nil
}

// Start runs the background retry of failed providers until ctx is cancelled.
// Call it once, with the process lifetime context. The returned channel closes
// when the loop and every retry it or a request started have returned.
func (m *Manager) Start(ctx context.Context) <-chan struct{} {
	m.mu.Lock()
	m.baseCtx = ctx
	m.mu.Unlock()
	done := make(chan struct{})
	go m.retryLoop(ctx, done)
	return done
}

func (m *Manager) retryLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	for ctx.Err() == nil {
		var due <-chan time.Time
		var timer *time.Timer
		if next := m.startDueRetries(); !next.IsZero() {
			timer = time.NewTimer(time.Until(next))
			due = timer.C
		}
		select {
		case <-ctx.Done():
		case <-m.wake:
		case <-due:
		}
		if timer != nil {
			timer.Stop()
		}
	}
	// No attempt can be added once stopped is set, so Wait is safe.
	m.mu.Lock()
	m.stopped = true
	m.mu.Unlock()
	m.attempts.Wait()
}

// startDueRetries starts a retry for every failed provider whose backoff has
// elapsed and returns when the earliest of the others falls due (zero when
// there is nothing to wait for; a finishing attempt wakes the loop itself).
func (m *Manager) startDueRetries() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var next time.Time
	for id, f := range m.failed {
		switch {
		case f.inflight != nil:
		case !f.nextAttempt.After(now):
			m.startAttemptLocked(id, f)
		case next.IsZero() || f.nextAttempt.Before(next):
			next = f.nextAttempt
		}
	}
	return next
}

func (m *Manager) wakeRetryLoop() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// backoff is the delay before the next background retry after the given number
// of consecutive failures.
func (m *Manager) backoff(failures int) time.Duration {
	d := m.initialDelay
	for i := 1; i < failures && d < m.maxDelay; i++ {
		d *= 2
	}
	return min(d, m.maxDelay)
}

// startAttemptLocked starts one re-discovery of a failed provider, or joins the
// one already running, and returns the channel closed when it ends. It returns
// nil once the manager is shutting down. m.mu must be held for writing.
func (m *Manager) startAttemptLocked(id string, f *failedEntry) <-chan struct{} {
	if f.inflight != nil {
		return f.inflight
	}
	if m.stopped || m.baseCtx.Err() != nil {
		return nil
	}
	done := make(chan struct{})
	f.inflight = done
	f.lastAttempt = time.Now()
	m.attempts.Add(1)
	go m.attempt(m.baseCtx, id, f, f.cfg, done)
	return done
}

// attempt runs discovery without the manager lock, so other OIDC operations
// (login on a healthy provider, callback, providers list) are not blocked while
// we wait on the IdP. It deliberately does not use a request context: a caller
// who gives up must not abort the attempt everyone else is waiting on.
func (m *Manager) attempt(ctx context.Context, id string, f *failedEntry, cfg ProviderConfig, done chan struct{}) {
	defer m.attempts.Done()
	e, err := m.buildEntry(ctx, cfg)

	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		close(done)
		m.wakeRetryLoop()
	}()
	f.inflight = nil
	// A concurrent Reload may have removed or reconfigured the provider while
	// the lock was released. Its state is authoritative, so a result for the
	// old entry is dropped.
	if m.failed[id] != f {
		return
	}
	if err != nil {
		f.lastErr = err
		f.failures++
		f.nextAttempt = time.Now().Add(m.backoff(f.failures))
		slog.Warn("oidc: re-discovery failed", "id", id, "error", err)
		return
	}
	m.providers[id] = e
	delete(m.failed, id)
	slog.Info("oidc: provider recovered via re-discovery", "id", id)
}

// retryAllowedLocked returns the channel to wait on for a request triggered
// retry of f: the running attempt, or a new one when the rate limit allows.
// m.mu must be held for writing.
func (m *Manager) retryAllowedLocked(id string, f *failedEntry) <-chan struct{} {
	if f.inflight == nil && time.Since(f.lastAttempt) < m.minInterval {
		return nil
	}
	return m.startAttemptLocked(id, f)
}

// EnsureLoaded brings a failed provider's next re-discovery forward and waits
// for it, or for ctx. Attempts are single flight and rate limited per provider
// to protect the IdP from a hammered login button. No-op if the provider is
// already loaded or unknown. Errors are recorded on the failed entry; this
// function never returns one.
func (m *Manager) EnsureLoaded(ctx context.Context, id string) {
	var wait <-chan struct{}
	m.mu.Lock()
	if f, ok := m.failed[id]; ok {
		wait = m.retryAllowedLocked(id, f)
	}
	m.mu.Unlock()
	if wait == nil {
		return
	}
	select {
	case <-wait:
	case <-ctx.Done():
	}
}

// RetryFailed starts a re-discovery of every failed provider, under the same
// single flight and rate limit as EnsureLoaded, and returns without waiting.
func (m *Manager) RetryFailed() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, f := range m.failed {
		m.retryAllowedLocked(id, f)
	}
}

// Status returns the runtime status of a configured provider. For providers
// that aren't configured at all, returns nil.
func (m *Manager) Status(id string) *Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.providers[id]; ok {
		return &Status{State: StateOK}
	}
	if f, ok := m.failed[id]; ok {
		s := &Status{State: StateFailed, LastAttempt: f.lastAttempt}
		if f.lastErr != nil {
			s.LastError = f.lastErr.Error()
		}
		return s
	}
	return nil
}

// Get returns the entry for a provider ID, or nil if not found.
func (m *Manager) Get(id string) *entry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.providers[id]
}

// ProviderConfig returns the loaded config for a provider ID, or false if the
// provider is not currently loaded. Used by the callback handler to read
// policy fields (e.g. AllowedGroups) after a successful token exchange.
func (m *Manager) ProviderConfig(id string) (ProviderConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.providers[id]
	if !ok {
		return ProviderConfig{}, false
	}
	return e.cfg, true
}

// List returns all configured provider configs (for the login page). Includes
// only providers that successfully loaded.
func (m *Manager) List() []ProviderConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ProviderConfig, 0, len(m.providers))
	for _, e := range m.providers {
		out = append(out, e.cfg)
	}
	return out
}

// AuthURL returns the Authorization Code + PKCE redirect URL for the provider.
// state and codeVerifier are caller-generated; nonce is embedded in the URL.
// redirectBase is the public-facing scheme://host prefix that Bindery is
// reachable at — the OAuth2 redirect_uri is constructed by appending the
// per-provider callback path. If the provider is in the failed map, AuthURL
// first triggers an on-demand re-discovery attempt (rate-limited) before
// checking again.
func (m *Manager) AuthURL(ctx context.Context, redirectBase, id, state, nonce, codeVerifier string) (string, error) {
	m.EnsureLoaded(ctx, id)
	e := m.Get(id)
	if e == nil {
		return "", fmt.Errorf("unknown oidc provider %q", id)
	}
	oc := e.oauth2Config(redirectBase)
	challenge := pkceChallenge(codeVerifier)
	return oc.AuthCodeURL(state,
		oauth2.SetAuthURLParam("nonce", nonce),
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	), nil
}

// Exchange completes the code exchange and validates the ID token.
// Returns the verified Claims on success. redirectBase must match the value
// passed to AuthURL during the original authorize request — the IdP echoes
// the redirect_uri back during the token request and rejects mismatches.
func (m *Manager) Exchange(ctx context.Context, redirectBase, id, code, nonce, codeVerifier string) (*Claims, error) {
	m.EnsureLoaded(ctx, id)
	e := m.Get(id)
	if e == nil {
		return nil, fmt.Errorf("unknown oidc provider %q", id)
	}
	oc := e.oauth2Config(redirectBase)
	token, err := oc.Exchange(ctx, code,
		oauth2.SetAuthURLParam("code_verifier", codeVerifier),
	)
	if err != nil {
		return nil, fmt.Errorf("oidc token exchange: %w", err)
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok {
		return nil, fmt.Errorf("oidc: no id_token in response")
	}
	idToken, err := e.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("oidc: id_token verification failed: %w", err)
	}
	if idToken.Nonce != nonce {
		return nil, fmt.Errorf("oidc: nonce mismatch")
	}
	// `groups` is decoded as json.RawMessage rather than []string: IdPs vary in
	// shape (array vs delimited string) and a strict []string field makes the
	// whole token-exchange fail for a string-shaped claim. GroupClaimValues
	// normalises the shape after the fact.
	var claims struct {
		Sub               string          `json:"sub"`
		Email             string          `json:"email"`
		EmailVerified     json.RawMessage `json:"email_verified"`
		PreferredUsername string          `json:"preferred_username"`
		Name              string          `json:"name"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("oidc: parse claims: %w", err)
	}
	// Also decode the full claim set as a generic map so callers can read
	// non-standard claims (e.g. a configurable group-claim path) and so the
	// `groups` claim can be normalised tolerantly. A failure here is non-fatal
	// — the typed fields above are still usable.
	var raw map[string]any
	if err := idToken.Claims(&raw); err != nil {
		raw = nil
	}

	// Merge the userinfo claim set underneath the ID token's. The ID token is
	// signed and nonce-bound, so where both carry a claim the ID token wins;
	// userinfo only fills gaps. This is what makes group mapping work against
	// an IdP that does not put `groups` in the ID token (#2097).
	raw = mergeUserinfo(ctx, e, token, idToken.Subject, raw)
	if claims.PreferredUsername == "" {
		claims.PreferredUsername, _ = raw["preferred_username"].(string)
	}
	if claims.Email == "" {
		claims.Email, _ = raw["email"].(string)
	}
	if claims.Name == "" {
		claims.Name, _ = raw["name"].(string)
	}

	return &Claims{
		Sub:               claims.Sub,
		Issuer:            idToken.Issuer,
		Email:             claims.Email,
		EmailVerified:     parseEmailVerified(claims.EmailVerified),
		PreferredUsername: claims.PreferredUsername,
		Name:              claims.Name,
		Groups:            GroupClaimValues(raw, "groups"),
		Raw:               raw,
	}, nil
}

// mergeUserinfo fetches the provider's userinfo document and returns idClaims
// with any claim it did not already carry filled in from userinfo. Returns
// idClaims untouched on any failure: userinfo is an enrichment, and an IdP
// that does not serve it (or serves it as a signed JWT this client cannot
// read) must not break a login whose ID token already verified.
//
// The userinfo `sub` is checked against the ID token's before anything is
// merged, per OIDC Core 1.0 section 5.3.2. Without that check a provider that
// mixed up sessions could hand back another user's groups, and Bindery would
// treat them as this user's.
func mergeUserinfo(ctx context.Context, e *entry, token *oauth2.Token, idSub string, idClaims map[string]any) map[string]any {
	if e == nil || e.provider == nil || token == nil {
		return idClaims
	}
	info, err := e.provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		// Debug, not warn: an IdP with no userinfo endpoint is a supported
		// configuration and this path runs on every single login.
		slog.Debug("oidc: userinfo fetch failed, using id_token claims only",
			"provider", e.cfg.ID, "error", err)
		return idClaims
	}
	if info.Subject != idSub {
		slog.Warn("oidc: userinfo subject does not match the id_token subject, ignoring userinfo",
			"provider", e.cfg.ID)
		return idClaims
	}
	var extra map[string]any
	if err := info.Claims(&extra); err != nil || extra == nil {
		return idClaims
	}
	if idClaims == nil {
		idClaims = make(map[string]any, len(extra))
	}
	for k, v := range extra {
		if _, ok := idClaims[k]; !ok {
			idClaims[k] = v
		}
	}
	return idClaims
}

// GroupClaimPresent reports whether the named claim exists in the claim set at
// all, independently of whether it names any group.
//
// The distinction matters because absent and empty are not the same evidence.
// A claim that is present and does not list the admin group is the IdP saying
// "not an admin"; a claim that is missing entirely usually means the IdP was
// never configured to send it, and acting on that as though it were a denial
// is how an operator loses their own admin rights (#2097).
func GroupClaimPresent(raw map[string]any, claimName string) bool {
	if raw == nil || claimName == "" {
		return false
	}
	v, ok := raw[claimName]
	return ok && v != nil
}

// GroupClaimValues extracts a group list from the named claim in a decoded
// ID-token claim set, normalising the well-known shape variance between IdPs.
// The claim value may be:
//
//   - a JSON array of strings (Authentik, Keycloak with a groups mapper)  →
//     used as-is;
//   - a single string holding several groups separated by spaces and/or
//     commas (some Keycloak/Authelia role-string configs)  → split;
//   - a single bare string (one group)  → one-element list.
//
// Returns nil when the claim is absent, empty, or of an unsupported type.
func GroupClaimValues(raw map[string]any, claimName string) []string {
	if raw == nil || claimName == "" {
		return nil
	}
	v, ok := raw[claimName]
	if !ok || v == nil {
		return nil
	}
	switch val := v.(type) {
	case []string:
		return trimNonEmpty(val)
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return trimNonEmpty(out)
	case string:
		// Space- and/or comma-delimited single string.
		fields := strings.FieldsFunc(val, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
		})
		return trimNonEmpty(fields)
	default:
		return nil
	}
}

// trimNonEmpty trims whitespace from each element and drops empties.
func trimNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ContainsGroup reports whether group is present in groups (exact, case-sensitive).
func ContainsGroup(groups []string, group string) bool {
	for _, g := range groups {
		if g == group {
			return true
		}
	}
	return false
}

// parseEmailVerified interprets the `email_verified` claim. The OIDC spec
// defines it as a boolean, but some IdPs (and JWT libraries) serialise it as
// the string "true"/"false". Anything that is not an explicit truthy value —
// including an absent claim — is treated as not verified (fail-closed).
func parseEmailVerified(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.EqualFold(strings.TrimSpace(s), "true")
	}
	return false
}

// GroupsAllowed reports whether a login carrying the given group claims is
// permitted by the provider's AllowedGroups policy. When AllowedGroups is
// empty the policy is "allow all" and this always returns true. Otherwise the
// login is permitted only if userGroups intersects AllowedGroups. Matching is
// exact and case-sensitive — group names from an IdP are opaque identifiers.
func GroupsAllowed(allowedGroups, userGroups []string) bool {
	if len(allowedGroups) == 0 {
		return true
	}
	allowed := make(map[string]struct{}, len(allowedGroups))
	for _, g := range allowedGroups {
		allowed[g] = struct{}{}
	}
	for _, g := range userGroups {
		if _, ok := allowed[g]; ok {
			return true
		}
	}
	return false
}

// --- PKCE helpers ------------------------------------------------------------

func pkceChallenge(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// NewVerifier generates a cryptographically random PKCE code verifier.
func NewVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// NewState generates a random state string for CSRF protection in the OAuth flow.
func NewState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// NewNonce generates a random nonce for replay protection.
func NewNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// --- State cookie value (state + nonce + codeVerifier packed as JSON) --------

// flowState is the signed blob the browser carries between the /login and
// /callback hops. RedirectBase is included so the token-exchange in /callback
// uses the exact redirect_uri the IdP saw at /login — a requirement of the
// OAuth2 spec. ProviderID pins the flow to the provider it was started for.
type flowState struct {
	State        string    `json:"s"`
	Nonce        string    `json:"n"`
	CodeVerifier string    `json:"cv"`
	RedirectBase string    `json:"rb,omitempty"`
	ProviderID   string    `json:"p,omitempty"`
	Expiry       time.Time `json:"exp"`
}

// FlowState exposes the decoded flow-cookie fields callers care about. The
// internal struct stays unexported so wire-format changes don't leak.
type FlowState struct {
	State        string
	Nonce        string
	CodeVerifier string
	RedirectBase string
}

// Flow-cookie wire format (#2362):
//
//	<base64url(json payload)>.<base64url(hmac-sha256 over the payload)>
//
// The signature is keyed by the install's session secret, the same key the
// session cookie and the CSRF token are derived from, under its own
// domain-separation label so a flow blob can never be replayed as either.
//
// Before this the value was bare base64 JSON. Everything the callback trusts
// comes out of it — the state it compares ?state against, the PKCE verifier,
// the expiry — so anyone able to write a cookie on the origin could hand a
// victim a flow they had started themselves and sign them in as the attacker's
// IdP identity.
//
// An unsigned cookie minted before the upgrade fails verification. That costs a
// login already in flight one retry, which is what a restart costs today.
const (
	flowStateSigLabel = "bindery-oidc-flow.v1."

	// minFlowSecretLen mirrors the session package's own minimum. A secret
	// shorter than this cannot sign a session cookie either, so refusing to
	// sign a flow with it fails the login at /login rather than at /callback.
	minFlowSecretLen = 32
)

// ErrFlowStateUnsigned reports a flow cookie carrying no signature, which is
// what a cookie minted before #2362 looks like. Distinguished from a bad
// signature so the "in flight across an upgrade" case is legible in a log.
var ErrFlowStateUnsigned = errors.New("flow state is not signed")

// EncodeFlowState packs the flow into a cookie value signed with secret and
// bound to providerID. secret must be the install's current session secret;
// a missing or too-short one is refused rather than silently producing an
// unauthenticated cookie.
func EncodeFlowState(secret []byte, providerID, state, nonce, codeVerifier, redirectBase string) (string, error) {
	fs := flowState{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: codeVerifier,
		RedirectBase: redirectBase,
		ProviderID:   providerID,
		Expiry:       time.Now().Add(10 * time.Minute),
	}
	return encodeFlowStateRaw(secret, fs)
}

// flowStateSignature returns the base64url MAC over an encoded payload.
func flowStateSignature(secret []byte, payload string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(flowStateSigLabel + payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func configEqual(a, b ProviderConfig) bool {
	aj, _ := json.Marshal(a) // #nosec G117 -- persisted server-side only, never returned via API (see ProviderPublicConfig split)
	bj, _ := json.Marshal(b) // #nosec G117 -- persisted server-side only, never returned via API (see ProviderPublicConfig split)
	return string(aj) == string(bj)
}

func encodeFlowStateRaw(secret []byte, fs flowState) (string, error) {
	if len(secret) < minFlowSecretLen {
		return "", fmt.Errorf("sign flow state: session secret is missing or shorter than %d bytes", minFlowSecretLen)
	}
	b, err := json.Marshal(fs)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(b)
	return payload + "." + flowStateSignature(secret, payload), nil
}

// DecodeFlowState verifies and unpacks a flow cookie.
//
// secrets is the ordered candidate set {current, previous} the rest of the auth
// stack already uses, so a flow started just before a session-secret rotation
// still completes. Verification is never weakened: the cookie is accepted only
// if some candidate reproduces its MAC in constant time.
//
// providerID is the provider the callback is running for. It must match the one
// baked in at /login, or a flow started against one IdP could be completed
// against another.
//
// The signature is checked before the payload is parsed, so a forged Expiry no
// longer removes the ten-minute replay window and no attacker-supplied bytes
// reach the JSON decoder.
func DecodeFlowState(secrets [][]byte, providerID, encoded string) (*FlowState, error) {
	payload, sig, ok := strings.Cut(encoded, ".")
	if !ok {
		return nil, ErrFlowStateUnsigned
	}

	var usable [][]byte
	for _, s := range secrets {
		if len(s) >= minFlowSecretLen {
			usable = append(usable, s)
		}
	}
	if len(usable) == 0 {
		return nil, errors.New("verify flow state: no usable session secret")
	}
	verified := false
	for _, secret := range usable {
		if hmac.Equal([]byte(sig), []byte(flowStateSignature(secret, payload))) {
			verified = true
			break
		}
	}
	if !verified {
		return nil, errors.New("flow state signature mismatch")
	}

	b, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, fmt.Errorf("decode flow state: %w", err)
	}
	var fs flowState
	if err := json.Unmarshal(b, &fs); err != nil {
		return nil, fmt.Errorf("parse flow state: %w", err)
	}
	if time.Now().After(fs.Expiry) {
		return nil, fmt.Errorf("flow state expired")
	}
	if fs.ProviderID != providerID {
		return nil, fmt.Errorf("flow state was started for a different provider")
	}
	return &FlowState{
		State:        fs.State,
		Nonce:        fs.Nonce,
		CodeVerifier: fs.CodeVerifier,
		RedirectBase: fs.RedirectBase,
	}, nil
}
