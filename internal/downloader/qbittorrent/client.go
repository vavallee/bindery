// Package qbittorrent provides a client for the qBittorrent WebUI API v2,
// used to submit magnet/torrent URLs and poll status for torrent downloads.
package qbittorrent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/downloader/clienthost"
	"github.com/vavallee/bindery/internal/downloader/nethint"
	"github.com/vavallee/bindery/internal/downloader/torrentfetch"
	"github.com/vavallee/bindery/internal/downloader/urlbase"
	"github.com/vavallee/bindery/internal/httpsec"
)

// AuthError signals that qBittorrent responded but rejected the login.
// Test() inspects this type via errors.As so it can avoid wrapping auth
// failures with the misleading "could not reach + use container name"
// hint that only applies to actual transport failures.
type AuthError struct {
	Status int
	Body   string
}

func (e *AuthError) Error() string {
	switch {
	case e.Status == http.StatusForbidden && e.Body == "":
		return "qBittorrent auth failed (HTTP 403, empty body): your IP is most likely banned after repeated failed logins. " +
			"Clear it in qBit (Tools → Options → Web UI → IP filtering, or the banlist in qBittorrent.conf — restart of qBit may not clear it because the banlist is persisted)."
	case e.Status == http.StatusOK && e.Body == "Fails.":
		return "qBittorrent auth failed: credentials rejected (check the WebUI username/password matches what's saved in bindery)."
	case e.Status == http.StatusUnauthorized:
		// qBittorrent answers wrong credentials with 200 "Fails.", so a 401
		// means the request was turned away before the login was checked:
		// by a proxy that wants its own login (#3693), or by qBittorrent's
		// Host header validation.
		return fmt.Sprintf("qBittorrent auth failed (HTTP 401): %s. The request was refused before the username and password were checked. "+
			"If a reverse proxy in front of qBittorrent asks for its own login, fill in Proxy login on the client form; "+
			"otherwise qBittorrent's Host header validation may be rejecting the host name bindery uses (Tools → Options → Web UI).", e.Body)
	case e.Status == http.StatusForbidden:
		return fmt.Sprintf("qBittorrent auth failed (HTTP 403): %s — host-header validation may be rejecting bindery; disable it in Tools → Options → Web UI, or whitelist the bindery container's hostname.", e.Body)
	case e.Status != http.StatusOK:
		return fmt.Sprintf("qBittorrent auth failed (HTTP %d): %s", e.Status, e.Body)
	default:
		return fmt.Sprintf("qBittorrent auth failed: %s", e.Body)
	}
}

// hashPollTimeout is the maximum time to wait for a newly-added torrent's hash
// to appear in the unfiltered torrent list.
var hashPollTimeout = 30 * time.Second

// tagGrace is how long AddTorrent waits for its marker tag to show up before it
// concludes the client ignores tags and falls back to diffing the list.
// qBittorrent applies the tag with the add, so a tag-aware client shows it on
// the first poll or two.
var tagGrace = 2 * time.Second

// maxTorrentFileBytes caps the torrent payload Bindery will fetch before
// uploading it to qBittorrent.
var maxTorrentFileBytes int64 = 50 << 20

// torrentFetchTimeout overrides torrentfetch.Timeout when non zero. Tests that
// aim a fetch at an unroutable address set it so they do not wait a minute.
var torrentFetchTimeout time.Duration

// maxAPIResponseBytes caps a qBittorrent WebUI API reply. /api/v2/torrents/info
// returns every torrent in one document, the same shape that made a 1 MiB cap
// on Transmission's torrent-get too small for a 5000 torrent session (#1524),
// so this matches the 64 MiB the Transmission and rTorrent clients settled on
// afterwards. Before this the success path read the body with no cap at all
// (#2357). readLimited turns an over-limit reply into a clear error rather
// than a truncated document that fails to parse. A var, like
// maxTorrentFileBytes, so tests can lower it instead of allocating 64 MiB.
var maxAPIResponseBytes int64 = 64 << 20

// Client interacts with the qBittorrent WebUI API v2.
// Authentication is cookie-based: Login() obtains a SID cookie which is
// stored in the embedded http.Client's cookie jar and sent automatically on
// subsequent requests.
//
// Field mapping for DownloadClient storage:
//   - APIKey  → password  (qBittorrent uses username/password, not an API key)
//   - URLBase → reverse-proxy subpath, appended to baseURL (#369)
type Client struct {
	baseURL            string
	username           string
	password           string
	http               *http.Client
	fetchTransport     http.RoundTripper // SSRF-guarded transport for indexer torrent fetches
	validateTorrentURL func(string) error
	mu                 sync.Mutex // guards loggedIn
	addMu              sync.Mutex // serialises AddTorrent: keeps before/after hash diff atomic
	loggedIn           bool
}

// New creates a qBittorrent client. urlBase is the optional reverse-proxy
// subpath (e.g. "/qbit") that will be appended between the host:port and
// the standard /api/v2 endpoints; leave it empty for a direct connection.
func New(host string, port int, username, password, urlBase string, useSSL bool) *Client {
	scheme := "http"
	if useSSL {
		scheme = "https"
	}

	jar, _ := cookiejar.New(nil)
	return &Client{
		baseURL:  fmt.Sprintf("%s://%s%s", scheme, authority(host, port, useSSL), urlbase.Normalize(urlBase)),
		username: username,
		password: password,
		// Control client: dialled directly (never via BINDERY_OUTBOUND_PROXY),
		// with the dial and every redirect hop checked so a redirect or a
		// rebound hostname cannot reach a link-local or metadata address. The
		// cookie jar keeps the SID session.
		http: &http.Client{
			Timeout:       15 * time.Second,
			Jar:           jar,
			Transport:     httpsec.DirectGuardedTransport(httpsec.PolicyService),
			CheckRedirect: httpsec.RedirectGuard(httpsec.PolicyService),
		},
		fetchTransport: httpsec.GuardedTransport(httpsec.DownloadFetchPolicy()),
		validateTorrentURL: func(raw string) error {
			return httpsec.ValidateOutboundURL(raw, httpsec.DownloadFetchPolicy())
		},
	}
}

// authority renders the host[:port] part of baseURL. The port is left out when
// it is the scheme's default (443 for https, 80 for http), so Go sends a Host
// header without it. A reverse proxy passes that header on, and qBittorrent's
// Host header validation refuses "host:443" where it accepts "host" (#3668).
func authority(host string, port int, useSSL bool) string {
	if (useSSL && port == 443) || (!useSSL && port == 80) {
		h := clienthost.Unbracket(strings.TrimSpace(host))
		if strings.Contains(h, ":") {
			return "[" + h + "]"
		}
		return h
	}
	return clienthost.Authority(host, port)
}

// SetBasicAuth makes every control request (login, polling, add, delete) carry
// an HTTP basic Authorization header, for a qBittorrent that sits behind a
// reverse proxy demanding credentials before the request reaches it (#3693).
// It is independent of the WebUI login form. An empty username turns it off.
//
// The header is added by a transport wrapper, so no request site can forget
// it, but only for the configured scheme and host: a redirect to anywhere
// else, or from https down to http on the same host:port, goes out without it,
// so the credentials never cross the wire in cleartext when https was asked
// for. The indexer torrent fetch uses its own client and never sees it.
func (c *Client) SetBasicAuth(username, password string) {
	inner := c.http.Transport
	if b, ok := inner.(*basicAuthTransport); ok {
		inner = b.inner
	}
	if username == "" {
		c.http.Transport = inner
		return
	}
	scheme, host := "", ""
	if u, err := url.Parse(c.baseURL); err == nil {
		scheme, host = u.Scheme, u.Host
	}
	c.http.Transport = &basicAuthTransport{inner: inner, scheme: scheme, host: host, username: username, password: password}
}

// basicAuthTransport adds an Authorization: Basic header to requests bound for
// scheme://host.
type basicAuthTransport struct {
	inner    http.RoundTripper
	scheme   string
	host     string
	username string
	password string
}

func (t *basicAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != t.scheme || req.URL.Host != t.host {
		return t.inner.RoundTrip(req)
	}
	// RoundTrippers must not modify the caller's request.
	clone := req.Clone(req.Context())
	clone.SetBasicAuth(t.username, t.password)
	return t.inner.RoundTrip(clone)
}

// Login authenticates with qBittorrent and stores the SID cookie.
func (c *Client) Login(ctx context.Context) error {
	form := url.Values{
		"username": {c.username},
		"password": {c.password},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/v2/auth/login",
		strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// No Origin or Referer, as with the *arr clients. qBittorrent's CSRF check
	// lets a request carrying neither through (API clients don't send them),
	// and compares either one against the Host it receives. Behind a reverse
	// proxy that Host is the proxy's upstream, or the public name without the
	// port, so a header built from baseURL never matches and qBittorrent
	// answers 401 Unauthorized before it looks at the credentials (#3668).

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("login request: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	text := strings.TrimSpace(string(body))

	// qBittorrent v4.x returns `200 OK` + body "Ok." on a successful login;
	// v5.x returns `204 No Content` with an empty body. Accept both.
	if resp.StatusCode == http.StatusNoContent {
		c.mu.Lock()
		c.loggedIn = true
		c.mu.Unlock()
		return nil
	}

	if resp.StatusCode != http.StatusOK || text == "Fails." {
		return &AuthError{Status: resp.StatusCode, Body: text}
	}

	c.mu.Lock()
	c.loggedIn = true
	c.mu.Unlock()
	return nil
}

// Test verifies connectivity by fetching the application version. The error
// wording adapts to the failure mode: auth/config issues (the server
// responded but rejected us) get a targeted hint; transport failures (the
// server didn't respond at all) get a hint based on the error class.
func (c *Client) Test(ctx context.Context) error {
	body, err := c.get(ctx, "/api/v2/app/version")
	if err != nil {
		var authErr *AuthError
		if errors.As(err, &authErr) {
			// Server responded — this is an auth/config issue, not unreachable.
			return fmt.Errorf("connected to qBittorrent at %s but %w", c.baseURL, err)
		}
		return fmt.Errorf("could not reach qBittorrent at %s — %w%s", c.baseURL, err, nethint.ForErr(err))
	}
	// Something answered, but not necessarily the API. See checkVersionBody.
	if err := checkVersionBody(body); err != nil {
		return fmt.Errorf("connected to %s but %w", c.baseURL, err)
	}
	return nil
}

// ShareLimits is the set of per-torrent overrides SetShareLimitsDetailed
// applies. A nil field is sent as -2, qBittorrent's "use the global rule", so
// only the limits that carry a value change anything.
type ShareLimits struct {
	// Ratio follows qBittorrent's convention: a positive ratio, or -1 for no
	// limit.
	Ratio *float64
	// SeedingTimeMinutes is the total seeding time limit (seedingTimeLimit),
	// in minutes, which is the unit qBittorrent's API and its torrent logic
	// both use.
	SeedingTimeMinutes *int
	// InactiveSeedingTimeMinutes is the inactive seeding time limit
	// (inactiveSeedingTimeLimit, qBittorrent 4.6 and later), in minutes. An
	// older qBittorrent ignores the field and keeps its global behaviour.
	InactiveSeedingTimeMinutes *int
}

// IsZero reports whether no limit is set, in which case callers skip the
// call so the torrent keeps every global rule untouched.
func (l ShareLimits) IsZero() bool {
	return l.Ratio == nil && l.SeedingTimeMinutes == nil && l.InactiveSeedingTimeMinutes == nil
}

// SetShareLimitsDetailed applies per-torrent share limits via
// POST /api/v2/torrents/setShareLimits (#2206). Values follow qBittorrent's
// own convention: a positive value is the limit, -1 means "no limit" and -2
// means "use the global limit"; a nil field in limits is sent as -2.
//
// qBittorrent 5.2.0 made shareLimitAction a required parameter of this
// endpoint; without it the whole call is rejected with HTTP 400 and the
// torrent silently keeps the global limit (#2205). The value is the
// enumerator NAME, parsed server side by QMetaEnum::keyToValue. The enum
// (src/base/bittorrent/sharelimits.h) is Default = -1, Stop = 0, Remove = 1,
// EnableSuperSeeding = 2, RemoveWithContent = 3; "Default" means "apply the
// client's configured default action when the limit is reached".
// shareLimitsMode (Default = -1, MatchAny = 0, MatchAll = 1) is not yet
// required by any release but is by qBittorrent master; sending "Default" now
// avoids repeating this bug when that ships. Releases that do not know a field
// ignore it: requireParams (webui/api/apicontroller.cpp) only checks that the
// listed keys are present, never that extras are absent, so both fields are
// safe to send unconditionally to 5.1.x and older.
func (c *Client) SetShareLimitsDetailed(ctx context.Context, hash string, limits ShareLimits) error {
	if err := c.ensureLoggedIn(ctx); err != nil {
		return err
	}
	ratio, seeding, inactive := "-2", "-2", "-2"
	if limits.Ratio != nil {
		ratio = strconv.FormatFloat(*limits.Ratio, 'f', -1, 64)
	}
	if limits.SeedingTimeMinutes != nil {
		seeding = strconv.Itoa(*limits.SeedingTimeMinutes)
	}
	if limits.InactiveSeedingTimeMinutes != nil {
		inactive = strconv.Itoa(*limits.InactiveSeedingTimeMinutes)
	}
	form := url.Values{
		"hashes":                   {hash},
		"ratioLimit":               {ratio},
		"seedingTimeLimit":         {seeding},
		"inactiveSeedingTimeLimit": {inactive},
		"shareLimitAction":         {"Default"},
		"shareLimitsMode":          {"Default"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/v2/torrents/setShareLimits",
		strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build setShareLimits request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("setShareLimits: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("setShareLimits HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// addTorrentFields resolves the category / autoTMM / savepath fields for a
// POST /torrents/add request, gating on whether a category is set.
//
// When a category is set it is the source of truth for placement: Bindery's
// health checks validate that the category's configured save path maps to
// Bindery's download dir, so we enable qBittorrent's automatic torrent
// management (autoTMM=true) and DO NOT send an explicit savepath. With
// auto_tmm off and an explicit savepath, qBittorrent ignores the category's
// save path and dumps files in the download root (cleb's report: files land
// in /data/downloads instead of /data/downloads/torrents/audiobooks).
//
// When no category is set we keep the legacy behaviour: send the explicit
// savepath (if any) and leave autoTMM off.
func addTorrentFields(category, savePath string) map[string]string {
	if category != "" {
		return map[string]string{
			"category": category,
			"autoTMM":  "true",
		}
	}
	if savePath != "" {
		return map[string]string{"savepath": savePath}
	}
	return nil
}

// setAddTorrentFields writes the gated add fields onto a url.Values form
// (magnet / url-encoded add branches).
func setAddTorrentFields(form url.Values, category, savePath string) {
	for k, v := range addTorrentFields(category, savePath) {
		form.Set(k, v)
	}
}

// writeAddTorrentFields writes the gated add fields onto a multipart writer
// (torrent-file upload branch). Mirrors setAddTorrentFields so the three add
// branches can't drift.
func writeAddTorrentFields(mw *multipart.Writer, category, savePath string) error {
	for k, v := range addTorrentFields(category, savePath) {
		if err := mw.WriteField(k, v); err != nil {
			return fmt.Errorf("write torrent %s: %w", k, err)
		}
	}
	return nil
}

type linkKind int

const (
	linkHTTP linkKind = iota + 1
	linkMagnet
)

// classifyLink reports how a release link is handled. The scheme is compared
// case-insensitively, as URL schemes are. http and https links are fetched by
// Bindery, magnet links are passed through, and anything else (including an
// empty or unparsable value) is refused.
func classifyLink(raw string) (linkKind, error) {
	if len(raw) >= len("magnet:") && strings.EqualFold(raw[:len("magnet:")], "magnet:") {
		if !validMagnet(raw) {
			return 0, errors.New("unsupported download link: magnet link contains a line break or NUL")
		}
		return linkMagnet, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return 0, errors.New("unsupported download link: not a valid URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return linkHTTP, nil
	default:
		return 0, fmt.Errorf("unsupported download link scheme %q: only http, https and magnet links are accepted", u.Scheme)
	}
}

// validMagnet reports whether a magnet link is a single line. qBittorrent
// reads the urls field one link per line, so a magnet carrying CR, LF or NUL
// is not one link. Other characters, spaces included, are passed through.
func validMagnet(s string) bool {
	return !strings.ContainsAny(s, "\r\n\x00")
}

// AddTorrent submits a magnet link or torrent URL to qBittorrent for download
// and returns the torrent hash when it can be determined.
func (c *Client) AddTorrent(ctx context.Context, magnetOrURL, category, savePath string) (string, error) {
	// Decide what kind of link this is before anything else. Only http(s)
	// links (fetched by Bindery) and magnet links are handed over; every
	// other value is refused here and never reaches qBittorrent.
	magnetOrURL = strings.TrimSpace(magnetOrURL)
	kind, err := classifyLink(magnetOrURL)
	if err != nil {
		return "", err
	}

	// Serialise concurrent AddTorrent calls so that each goroutine's
	// before-snapshot → submit → poll sequence is atomic. Without this, two
	// concurrent calls both snapshot an identical beforeSet, both submit their
	// torrents, and then both resolve to the same "newest" torrent hash — the
	// root cause of Bug 2.
	c.addMu.Lock()
	defer c.addMu.Unlock()

	// Snapshot all existing hashes (unfiltered) so we can detect newly-added
	// items regardless of which category qBittorrent assigns them initially.
	// For indirect URLs (e.g. Prowlarr Torznab redirects), qBittorrent must
	// follow the redirect and fetch the remote .torrent file before it assigns
	// metadata and category. Polling with a category filter during this window
	// returns nothing; the detection deadline expires and the hash is lost
	// (#418). The before/after hash-set diff already uniquely identifies the
	// new torrent, so the category filter is omitted from both polling calls.
	beforeSet := map[string]struct{}{}
	beforeOK := false
	if before, err := c.GetTorrents(ctx, ""); err != nil {
		// Without a snapshot every torrent in the client would look new, so the
		// diff below is switched off. The tag and the infohash derived from
		// the payload do not need a snapshot.
		slog.Warn("add torrent: could not snapshot the torrent list before the add", "error", err)
	} else {
		beforeOK = true
		for _, t := range before {
			beforeSet[strings.ToLower(t.Hash)] = struct{}{}
		}
	}

	// Tag this add with a unique marker so the torrent is recognised by what it
	// carries rather than by when it appeared. addMu only serialises AddTorrent
	// calls inside this process; cross-seed runs, RSS/watch folders, manual
	// adds and a second Bindery instance all write to the same client and are
	// invisible to it, and AddedOn has one second resolution, so "the newest
	// new torrent" can be somebody else's (#3536). qBittorrent applies the tag
	// together with the add and no other writer can carry ours.
	// A magnet with a btih already yields its hash without any lookup, so it
	// is not tagged.
	tag := ""
	if infoHashFromMagnet(magnetOrURL) == "" {
		tag = newAddTag()
	}

	if err := c.ensureLoggedIn(ctx); err != nil {
		return "", err
	}

	var req *http.Request
	submitted := magnetOrURL
	// torrentFile holds the raw .torrent bytes when the add is a file upload,
	// so a 409 duplicate response can still recover the infohash.
	var torrentFile []byte
	if kind == linkHTTP {
		// Fetch the .torrent content in Bindery so qBittorrent never needs to
		// reach the indexer URL directly (which may be a Docker-only hostname
		// like prowlarr:9696 that qBittorrent can't resolve from its network).
		fetched, err := c.fetchTorrentContent(ctx, magnetOrURL)
		if err != nil {
			return "", fmt.Errorf("fetch torrent content: %w", err)
		}

		if fetched.magnetURL != "" {
			if !validMagnet(fetched.magnetURL) {
				return "", errors.New("fetch torrent content: redirect magnet link contains a line break or NUL")
			}
			submitted = fetched.magnetURL
			form := url.Values{"urls": {fetched.magnetURL}}
			setAddTorrentFields(form, category, savePath)
			setAddTag(form, tag)
			req, err = http.NewRequestWithContext(ctx, http.MethodPost,
				c.baseURL+"/api/v2/torrents/add",
				strings.NewReader(form.Encode()))
			if err != nil {
				return "", fmt.Errorf("build add request: %w", err)
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			torrentFile = fetched.data
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			fw, err := mw.CreateFormFile("torrents", "upload.torrent")
			if err != nil {
				return "", fmt.Errorf("build multipart: %w", err)
			}
			if _, err := fw.Write(fetched.data); err != nil {
				return "", fmt.Errorf("write torrent content: %w", err)
			}
			if err := writeAddTorrentFields(mw, category, savePath); err != nil {
				return "", err
			}
			if tag != "" {
				if err := mw.WriteField("tags", tag); err != nil {
					return "", fmt.Errorf("write torrent tags: %w", err)
				}
			}
			if err := mw.Close(); err != nil {
				return "", fmt.Errorf("close multipart: %w", err)
			}

			req, err = http.NewRequestWithContext(ctx, http.MethodPost,
				c.baseURL+"/api/v2/torrents/add", &buf)
			if err != nil {
				return "", fmt.Errorf("build add request: %w", err)
			}
			req.Header.Set("Content-Type", mw.FormDataContentType())
		}
	} else {
		form := url.Values{"urls": {magnetOrURL}}
		setAddTorrentFields(form, category, savePath)
		setAddTag(form, tag)
		var err error
		req, err = http.NewRequestWithContext(ctx, http.MethodPost,
			c.baseURL+"/api/v2/torrents/add",
			strings.NewReader(form.Encode()))
		if err != nil {
			return "", fmt.Errorf("build add request: %w", err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	// The tag is only a marker for this call. Drop it from the client on every
	// way out, best effort, so Bindery does not leave tags behind.
	if tag != "" {
		defer c.deleteTag(ctx, tag)
	}
	addedAt := time.Now()

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("add torrent: %w", err)
	}
	defer resp.Body.Close()

	// The read error matters here in a way it does not at the other call sites
	// in this file. Below, an empty body on a 200 is an ACCEPT (the emulator
	// case, #2304), so a truncated read would be promoted to success: a
	// connection reset after the headers but before qBittorrent's "Fails."
	// arrives would report a grab that never happened, against a hash the
	// client will never hold. The other readers treat empty as a non-match and
	// fail closed, which is why they can keep discarding it.
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if readErr != nil {
		return "", fmt.Errorf("add torrent: read response: %w", readErr)
	}
	text := strings.TrimSpace(string(body))

	// qBittorrent answers POST /torrents/add with 409 Conflict when it already
	// holds the torrent. The content is effectively available, so recover the
	// existing torrent's hash and proceed instead of failing the grab.
	if resp.StatusCode == http.StatusConflict {
		hash := infoHashFromMagnet(submitted)
		if hash == "" {
			hash = infoHashFromTorrentFile(torrentFile)
		}
		if hash == "" {
			return "", fmt.Errorf("add torrent: qBittorrent reports the torrent is already present but its hash could not be determined")
		}
		if category != "" {
			if err := c.setCategory(ctx, hash, category); err != nil {
				// Best-effort (the grab still succeeds — the poller's unfiltered
				// listing recovers category-missed torrents), but this is the root
				// cause of the #969 cross-seed wedge, so surface it.
				slog.Warn("add torrent: failed to set category on existing torrent",
					"hash", hash, "category", category, "error", err)
			}
			// Enable automatic torrent management so the (possibly externally-added)
			// torrent relocates to the category's configured save path rather than
			// staying wherever it was manually placed. Best-effort: a failure here
			// must not fail the grab.
			if err := c.setAutoManagement(ctx, hash, true); err != nil {
				slog.Warn("add torrent: failed to enable auto-management on existing torrent",
					"hash", hash, "category", category, "error", err)
			}
		}
		slog.Info("add torrent: already present in qBittorrent, reusing existing torrent", "hash", hash)
		return hash, nil
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("add torrent HTTP %d: %s", resp.StatusCode, text)
	}

	// Three accepted success shapes on a 200:
	//   qBittorrent v4.x: plaintext body "Ok."
	//   qBittorrent v5.x: JSON {"added_torrent_ids":[...],"success_count":N,...}
	//   API emulators:    no body at all
	// On v5 prefer added_torrent_ids[0] as the infohash so we can skip the
	// hash-poll fallback when the API already returned the hash.
	//
	// The empty case is rdt-client and friends, which accept the torrent and
	// write nothing where qBittorrent writes "Ok." (#2304). Treating that as a
	// failure marked every grab failed while the download completed and sat
	// there unimported. qBittorrent signals a rejection with a NON-empty body
	// ("Fails."), so an empty body carries no rejection signal to lose, which
	// is why Sonarr and Radarr read it the same way.
	v5Hash := ""
	if text != "" && text != "Ok." {
		var v5 struct {
			AddedTorrentIDs []string `json:"added_torrent_ids"`
			SuccessCount    int      `json:"success_count"`
			FailureCount    int      `json:"failure_count"`
		}
		if err := json.Unmarshal(body, &v5); err != nil || (v5.SuccessCount == 0 && len(v5.AddedTorrentIDs) == 0) {
			return "", fmt.Errorf("add torrent failed: %s", text)
		}
		if len(v5.AddedTorrentIDs) > 0 {
			v5Hash = strings.ToLower(strings.TrimSpace(v5.AddedTorrentIDs[0]))
		}
	}

	if v5Hash != "" {
		return v5Hash, nil
	}
	if infoHash := infoHashFromMagnet(submitted); infoHash != "" {
		return infoHash, nil
	}

	// Poll the unfiltered torrent list until the new torrent appears — qBittorrent
	// must fetch and parse the .torrent file before the hash is visible, which can
	// take a few seconds for remote URLs (e.g. Prowlarr Torznab redirects).
	// We poll unfiltered so we find the torrent regardless of which category
	// qBittorrent has assigned at the moment it first appears.
	//
	// Who counts as ours, strongest evidence first:
	//  1. the infohash of the .torrent we uploaded, when derivable. This is the
	//     v1 SHA-1 only, so it is a preferred match and not an exclusive one: a
	//     v2 only torrent (or a hybrid whose v1 hash the client does not
	//     report) never shows it, and must still resolve through the tag;
	//  2. the unique tag we sent. It is checked client side on the full list
	//     rather than through the info endpoint's tag filter, because a client
	//     that predates or emulates tags would ignore an unknown filter and
	//     return everything;
	//  3. only when no tag shows up within tagGrace (a client that ignores
	//     tags) and the before-snapshot succeeded, a torrent absent from the
	//     snapshot. If that leaves several candidates there is no honest way
	//     to choose, so the call fails instead of guessing.
	//
	// Residual: step 3 cannot tell a client that ignores tags from one that is
	// tag aware but slow to list the new torrent. If such a client lists
	// exactly one stranger and nothing else within tagGrace, that stranger is
	// adopted. Nothing in this repo says how long qBittorrent takes to list a
	// tagged add, so the window is a named variable rather than a guess.
	expectedHash := infoHashFromTorrentFile(torrentFile)
	if !beforeOK && expectedHash == "" && tag == "" {
		return "", fmt.Errorf("add torrent accepted but the torrent list could not be read before the add and nothing identifies the added torrent")
	}
	deadline := time.Now().Add(hashPollTimeout)
	var lastAfter []Torrent
	for {
		after, err := c.GetTorrents(ctx, "")
		if err != nil {
			return "", fmt.Errorf("add torrent accepted but hash lookup failed: %w", err)
		}
		lastAfter = after
		var newest, tagged *Torrent
		var fresh []*Torrent
		for i := range after {
			t := &after[i]
			h := strings.ToLower(t.Hash)
			if expectedHash != "" && h == expectedHash {
				newest = t
				break
			}
			if tagged == nil && tag != "" && hasTag(t.Tags, tag) {
				tagged = t
			}
			if _, seen := beforeSet[h]; !seen && beforeOK {
				fresh = append(fresh, t)
			}
		}
		if newest == nil {
			newest = tagged
		}
		if newest == nil && len(fresh) > 0 {
			// With a tag in play the tag decides: the diff is only trusted
			// once the grace period says no tag is coming, so a stranger that
			// lists first is never adopted while ours is still arriving.
			if tag == "" || time.Since(addedAt) >= tagGrace || time.Now().After(deadline) {
				if len(fresh) != 1 {
					slog.Warn("add torrent: several new torrents appeared and none can be tied to this add, refusing to pick one",
						"category", category, "candidates", len(fresh))
					return "", fmt.Errorf("add torrent accepted but %d new torrents appeared and none can be tied to this add", len(fresh))
				}
				newest = fresh[0]
			}
		}
		if newest != nil {
			hash := strings.ToLower(newest.Hash)
			if category != "" {
				if err := c.setCategory(ctx, hash, category); err != nil {
					// Best-effort, but a torrent left outside Bindery's category
					// is invisible to the category-filtered poll (#969/#939).
					slog.Warn("add torrent: failed to set category on recovered torrent",
						"hash", hash, "category", category, "error", err)
				}
				// Enable automatic torrent management so the torrent relocates to
				// the category's configured save path. Best-effort: a failure here
				// must not fail the grab.
				if err := c.setAutoManagement(ctx, hash, true); err != nil {
					slog.Warn("add torrent: failed to enable auto-management on recovered torrent",
						"hash", hash, "category", category, "error", err)
				}
			}
			return hash, nil
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	beforeKeys := make([]string, 0, len(beforeSet))
	for h := range beforeSet {
		beforeKeys = append(beforeKeys, h)
	}
	afterKeys := make([]string, 0, len(lastAfter))
	for i := range lastAfter {
		afterKeys = append(afterKeys, strings.ToLower(lastAfter[i].Hash))
	}
	slog.Error("add torrent hash lookup timed out",
		"category", category,
		"expected_hash", expectedHash,
		"before_hashes", beforeKeys,
		"after_hashes", afterKeys,
	)
	return "", fmt.Errorf("add torrent accepted but hash could not be determined")
}

// newAddTag returns a unique marker tag for one AddTorrent call.
func newAddTag() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("bindery-add-%d", time.Now().UnixNano())
	}
	return "bindery-add-" + hex.EncodeToString(b[:])
}

func setAddTag(form url.Values, tag string) {
	if tag != "" {
		form.Set("tags", tag)
	}
}

// hasTag reports whether the comma separated tags field of a torrent holds tag.
func hasTag(tags, tag string) bool {
	for _, t := range strings.Split(tags, ",") {
		if strings.TrimSpace(t) == tag {
			return true
		}
	}
	return false
}

// deleteTag removes a marker tag from the client and from every torrent that
// carries it. Best effort: a failure only leaves a harmless tag behind.
func (c *Client) deleteTag(ctx context.Context, tag string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := c.ensureLoggedIn(ctx); err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/v2/torrents/deleteTags",
		strings.NewReader(url.Values{"tags": {tag}}.Encode()))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		slog.Debug("add torrent: could not delete the marker tag", "tag", tag, "error", err)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

type fetchedTorrentContent struct {
	data      []byte
	magnetURL string
}

// fetchTorrentContent resolves an indexer http(s) download link into either the
// .torrent bytes or, when the link redirects to a magnet: URI, the magnet
// itself (#1006). The fetch, its SSRF checks on every hop, the size cap and the
// timeout live in torrentfetch, shared by all four torrent clients (#1470).
func (c *Client) fetchTorrentContent(ctx context.Context, rawURL string) (*fetchedTorrentContent, error) {
	res, err := torrentfetch.Fetch(ctx, rawURL, torrentfetch.Options{
		Transport: c.fetchTransport,
		Validate:  c.validateTorrentFetchURL,
		MaxBytes:  maxTorrentFileBytes,
		Timeout:   torrentFetchTimeout,
	})
	if err != nil {
		return nil, err
	}
	return &fetchedTorrentContent{data: res.Data, magnetURL: res.MagnetURL}, nil
}

func (c *Client) validateTorrentFetchURL(raw string) error {
	if c.validateTorrentURL == nil {
		return httpsec.ValidateOutboundURL(raw, httpsec.DownloadFetchPolicy())
	}
	return c.validateTorrentURL(raw)
}

// readLimited reads at most maxBytes from r. Unlike a bare io.LimitReader it
// reports an over-limit body as an explicit error instead of handing back a
// truncated document that fails to parse further down (the failure mode of
// #1524). what names the thing being read so the error says which read blew
// the cap.
func readLimited(r io.Reader, maxBytes int64, what string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", what, maxBytes)
	}
	return data, nil
}

// GetTorrents returns all torrents in the given category (empty = all).
func (c *Client) GetTorrents(ctx context.Context, category string) ([]Torrent, error) {
	endpoint := "/api/v2/torrents/info"
	if category != "" {
		endpoint += "?category=" + url.QueryEscape(category)
	}

	data, err := c.get(ctx, endpoint)
	if err != nil {
		return nil, err
	}

	var torrents []Torrent
	if err := decodeJSON("torrents", data, &torrents); err != nil {
		return nil, err
	}
	// Windows-qBit reports paths with backslashes; downstream Linux path code
	// (filepath.Walk, PathRemap.Apply, pathIsAtOrUnder) can't process them.
	// Normalize at the API boundary so every consumer sees forward-slash form.
	for i := range torrents {
		torrents[i].SavePath = normalizePath(torrents[i].SavePath)
		torrents[i].ContentPath = normalizePath(torrents[i].ContentPath)
		torrents[i].Name = normalizePath(torrents[i].Name)
	}
	return torrents, nil
}

// GetCategories returns all configured qBittorrent categories keyed by name.
func (c *Client) GetCategories(ctx context.Context) (map[string]Category, error) {
	data, err := c.get(ctx, "/api/v2/torrents/categories")
	if err != nil {
		return nil, err
	}
	var categories map[string]Category
	if err := decodeJSON("categories", data, &categories); err != nil {
		return nil, err
	}
	for name, category := range categories {
		if category.Name == "" {
			category.Name = name
			categories[name] = category
		}
	}
	return categories, nil
}

// GetDefaultSavePath returns qBittorrent's default save path.
func (c *Client) GetDefaultSavePath(ctx context.Context) (string, error) {
	data, err := c.get(ctx, "/api/v2/app/defaultSavePath")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// Files returns the per-torrent file list for hash. Names are paths
// relative to the torrent's save path (forward-slash normalised even when
// qBittorrent runs on Windows); for a single-file torrent dropped directly
// at the save root the entry's Name is just the file's basename.
//
// This is the authoritative list of files that belong to this torrent, used
// by the importer (issue #903) to avoid walking the shared download root
// and picking up unrelated siblings.
//
// An empty list with a nil error means qBittorrent reported no files for
// the torrent (typical for a torrent still resolving metadata). An unknown
// hash returns HTTP 404 from the API, which is surfaced as an error.
func (c *Client) Files(ctx context.Context, hash string) ([]File, error) {
	endpoint := "/api/v2/torrents/files?hash=" + url.QueryEscape(hash)
	data, err := c.get(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	var files []rpcFile
	if err := decodeJSON("torrent files", data, &files); err != nil {
		return nil, err
	}
	out := make([]File, 0, len(files))
	for _, f := range files {
		name := normalizePath(f.Name)
		if name == "" {
			continue
		}
		out = append(out, File{Name: name, Size: f.Size, Skipped: f.Priority != nil && *f.Priority == 0})
	}
	return out, nil
}

// DeleteTorrent removes a torrent by hash, optionally deleting its files.
func (c *Client) DeleteTorrent(ctx context.Context, hash string, deleteFiles bool) error {
	deleteFilesStr := "false"
	if deleteFiles {
		deleteFilesStr = "true"
	}

	form := url.Values{
		"hashes":      {hash},
		"deleteFiles": {deleteFilesStr},
	}

	if err := c.ensureLoggedIn(ctx); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/v2/torrents/delete",
		strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build delete request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("delete torrent: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("delete torrent HTTP %d", resp.StatusCode)
	}
	return nil
}

// AddTag adds a validated tag to the torrent identified by its v1 or v2 hash.
// Callers must supply one nonempty name without commas. Invalid hashes,
// cancellation and request failures return an error without a retry.
func (c *Client) AddTag(ctx context.Context, hash, tag string) error {
	// Never let a stored torrent ID select "all" or a pipe-separated list.
	const (
		v1HashBytes = 20
		v2HashBytes = 32
	)
	decoded, err := hex.DecodeString(hash)
	validHash := err == nil && (len(decoded) == v1HashBytes || len(decoded) == v2HashBytes)
	if !validHash {
		return errors.New("expected a single torrent hash")
	}

	// Keep the reverse proxy prefix and send tag data only in the request body.
	if strings.ContainsAny(c.baseURL, "?#") {
		return errors.New("qBittorrent base URL cannot contain a query or fragment")
	}
	form := url.Values{"hashes": {hash}, "tags": {tag}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build tag request: %w", err)
	}
	req.URL = req.URL.JoinPath("/api/v2/torrents/addTags")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	// Never replay the tag request at a redirect destination. Keep the shared
	// client's cookie jar and transport without changing its redirect policy.
	if err := c.ensureLoggedIn(ctx); err != nil {
		return err
	}
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("tag torrent: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tag torrent HTTP %d", resp.StatusCode)
	}
	return nil
}

// setCategory assigns a category to a torrent by hash.
func (c *Client) setCategory(ctx context.Context, hash, category string) error {
	form := url.Values{
		"hashes":   {hash},
		"category": {category},
	}
	if err := c.ensureLoggedIn(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/v2/torrents/setCategory",
		strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build setCategory request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("setCategory: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("setCategory HTTP %d", resp.StatusCode)
	}
	return nil
}

// setAutoManagement toggles qBittorrent's automatic torrent management for a
// torrent by hash via POST /api/v2/torrents/setAutoManagement. With it enabled
// the torrent is relocated to its category's configured save path, which is the
// behaviour Bindery relies on when re-categorising an existing/duplicate
// torrent that may have been added with a manual savepath and auto_tmm off.
func (c *Client) setAutoManagement(ctx context.Context, hash string, enable bool) error {
	if err := c.ensureLoggedIn(ctx); err != nil {
		return err
	}
	form := url.Values{
		"hashes": {hash},
		"enable": {strconv.FormatBool(enable)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/v2/torrents/setAutoManagement",
		strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build setAutoManagement request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("setAutoManagement: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("setAutoManagement HTTP %d", resp.StatusCode)
	}
	return nil
}

// ensureLoggedIn logs in if not already authenticated.
func (c *Client) ensureLoggedIn(ctx context.Context) error {
	c.mu.Lock()
	loggedIn := c.loggedIn
	c.mu.Unlock()
	if loggedIn {
		return nil
	}
	return c.Login(ctx)
}

// get performs an authenticated GET request and returns the response body.
func (c *Client) get(ctx context.Context, path string) ([]byte, error) {
	if err := c.ensureLoggedIn(ctx); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		// Session expired — re-login once and retry.
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		if err := c.Login(ctx); err != nil {
			return nil, err
		}
		req2, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
		if err != nil {
			return nil, fmt.Errorf("build retry request for %s: %w", path, err)
		}
		resp2, err := c.http.Do(req2)
		if err != nil {
			return nil, fmt.Errorf("GET %s (retry): %w", path, err)
		}
		defer resp2.Body.Close()
		if resp2.StatusCode != http.StatusOK {
			body2, _ := io.ReadAll(io.LimitReader(resp2.Body, 512))
			return nil, fmt.Errorf("HTTP %d: %s", resp2.StatusCode, string(body2))
		}
		return readLimited(resp2.Body, maxAPIResponseBytes, "qBittorrent API response")
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	return readLimited(resp.Body, maxAPIResponseBytes, "qBittorrent API response")
}

// WrapTransport replaces the client's API transport with wrap applied to it.
// The client cache uses it to count and time requests (#3851). Any separate
// transport for fetching .torrent files from indexers is left alone.
func (c *Client) WrapTransport(wrap func(http.RoundTripper) http.RoundTripper) {
	c.http.Transport = wrap(c.http.Transport)
}
