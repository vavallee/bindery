// Package newznab provides a client for Newznab- and Torznab-compatible
// indexers used for book search.
package newznab

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/textutil"
	"github.com/vavallee/bindery/internal/useragent"
)

// Client interacts with a single Newznab-compatible indexer.
type Client struct {
	baseURL  string
	baseHost string
	apiKey   string
	http     *http.Client
	// queries collapses identical search requests issued close together, so a
	// bulk sweep over an author's wanted books cannot ask one indexer the same
	// question dozens of times (#1814). nil disables the cache.
	queries *queryCache
}

// New creates a Newznab client for a specific indexer.
func New(baseURL, apiKey string) *Client {
	parsedURL := normalizeEndpointURL(baseURL)
	resolvedAPIKey := strings.TrimSpace(apiKey)
	var baseHost string
	if u, err := url.Parse(parsedURL); err == nil {
		q := u.Query()
		if resolvedAPIKey == "" {
			if qKey := strings.TrimSpace(q.Get("apikey")); qKey != "" {
				resolvedAPIKey = qKey
			}
		}
		q.Del("apikey")
		u.RawQuery = q.Encode()
		parsedURL = strings.TrimRight(u.String(), "/")
		baseHost = strings.ToLower(u.Host)
	}

	return &Client{
		baseURL:  parsedURL,
		baseHost: baseHost,
		apiKey:   resolvedAPIKey,
		http:     newHTTPClient(),
		queries:  newQueryCache(),
	}
}

// SetHTTPClient replaces the client's internal http.Client. Intended for tests
// that need to reach httptest servers on loopback without triggering the SSRF
// dialer that newHTTPClient installs by default.
func (c *Client) SetHTTPClient(h *http.Client) {
	c.http = h
}

// sharedTransport is the single *http.Transport used by every newznab client
// in the process. Hoisting it to a package-level singleton was finding 9 of
// the Wave 3 deep audit: previously newHTTPClient was called from New() on
// every search, so the connection pool, idle-conn cache, and TLS-session
// cache were thrown away on each call. With one shared transport every
// indexer search reuses keep-alive TCP connections (and resumed TLS sessions
// on https indexers), eliminating per-search handshake cost in hot paths
// like manual search and auto-grab cycles.
//
// The DialContext re-validates the resolved IP address on every new TCP
// connection so DNS-rebinding attacks are still blocked: ValidateOutboundURL
// runs at indexer create/update time, but an attacker who controls the
// indexer hostname can flip its DNS record to 169.254.169.254 (cloud
// metadata) or an RFC1918 address after the initial check passes. The
// per-connection re-validation catches a post-TTL rebind before connect(2).
// PolicyService is used because indexers legitimately run on LAN and loopback
// addresses. Link-local is refused unless the operator sets
// BINDERY_ALLOW_LINK_LOCAL_SERVICES (#2036); cloud metadata never is.
var (
	sharedTransportOnce sync.Once
	sharedTransport     *http.Transport
	// transportBuildCount counts how many times the shared transport
	// initialisation has run. Tests assert this stays at 1 across many
	// New() calls; production code never reads it.
	transportBuildCount atomic.Int64
)

// maxResponseBytes caps how much of an indexer response the client will read.
// A Torznab feed is the largest thing on this path and 32 MiB is generous for
// one; it was already the literal fetchXML used, and Probe's caps decode now
// shares it rather than reading off the socket uncapped (#2357). A var so
// tests can lower it instead of serving 32 MiB.
var maxResponseBytes int64 = 32 << 20

func sharedTransportInstance() *http.Transport {
	sharedTransportOnce.Do(func() {
		transportBuildCount.Add(1)
		sharedTransport = &http.Transport{
			Proxy:                 httpsec.ProxyFunc(),
			DialContext:           httpsec.NewDialContext(httpsec.PolicyService),
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	})
	return sharedTransport
}

// TransportBuildCount returns the number of times the shared transport has
// been constructed. Exposed for tests verifying the pooling invariant
// (should remain 1 for the life of the process). Production callers should
// not rely on this value.
func TransportBuildCount() int64 {
	return transportBuildCount.Load()
}

// newHTTPClient returns an *http.Client backed by the package-shared
// transport. Each client gets its own *http.Client wrapper so per-call
// timeouts can be tuned independently, but they all funnel into the same
// connection pool.
func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: sharedTransportInstance(),
		// An indexer is a remote party: its redirects never get the link-local
		// allowance and never reach cloud metadata (#2036).
		CheckRedirect: httpsec.RedirectGuard(httpsec.PolicyService),
	}
}

// signDownloadURL appends the indexer's apikey query parameter to a download
// URL when, and only when, the URL points at the indexer's own host. This
// fixes Prowlarr-proxy enclosure URLs (which omit the apikey and get rejected
// by NZBGet as empty content) without leaking the apikey to third-party
// direct-from-uploader links an indexer might return.
func (c *Client) signDownloadURL(raw string) string {
	return signDownloadURL(raw, c.baseHost, c.apiKey)
}

// signDownloadURL appends apiKey to raw when, and only when, raw targets
// baseHost and carries no apikey yet. Shared by the search path (via *Client)
// and the grab re-sign helper (SignDownloadURLFor).
func signDownloadURL(raw, baseHost, apiKey string) string {
	apiKey = strings.TrimSpace(apiKey)
	if raw == "" || apiKey == "" || baseHost == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if !strings.EqualFold(u.Host, baseHost) {
		return raw
	}
	q := u.Query()
	if q.Get("apikey") != "" {
		return raw
	}
	q.Set("apikey", apiKey)
	u.RawQuery = q.Encode()
	return u.String()
}

// SignDownloadURLFor re-appends an indexer's apikey to a download URL
// server-side, using the same host-match rule as the search path. It exists so
// search and queue responses can be returned to clients with the apikey
// stripped (RedactDownloadURL) — keeping the shared indexer credential off
// multi-user clients — while the grab handler restores it just before dialing
// the indexer. indexerURL is the configured indexer base URL; its host is
// derived exactly as New() derives baseHost, so a URL whose host does not match
// the indexer is returned untouched (never signed with a foreign host). Passing
// an already-signed URL is a no-op.
func SignDownloadURLFor(rawURL, indexerURL, apiKey string) string {
	baseHost := ""
	if u, err := url.Parse(normalizeEndpointURL(indexerURL)); err == nil {
		baseHost = strings.ToLower(u.Host)
	}
	return signDownloadURL(rawURL, baseHost, apiKey)
}

// DownloadHostMatchesIndexer reports whether a download URL is on the host the
// indexer is configured at, using the same normalisation SignDownloadURLFor
// uses. Unlike signing it needs no stored key and ignores whether the URL is
// already signed, so it answers "could this release have come from that
// indexer" for the cases signing cannot (#3080).
//
// The comparison is on the host name only: case is ignored, one trailing dot is
// dropped, and the port is ignored in every combination (explicit against none,
// the scheme's default against none, two different explicit ports). Ignoring a
// differing port is deliberate and errs the safe way for a pin: Prowlarr builds
// download links from its own application URL, which need not carry the port
// the indexer was recorded with, and a spurious match only refuses a grab the
// user can retry with an indexer id, whereas a spurious miss would put a
// private tracker's release on the public client. Signing keeps its own, exact
// comparison (signDownloadURL); this function does not change it. A host that
// differs by a "www." or any other subdomain is a different host, and punycode
// is not folded to Unicode, so those remain misses.
func DownloadHostMatchesIndexer(rawURL, indexerURL string) bool {
	base := pinHostName(normalizeEndpointURL(indexerURL))
	rel := pinHostName(rawURL)
	return base != "" && base == rel
}

// pinHostName returns the lower case host name of raw without its port or a
// single trailing dot, or "" when raw has none.
func pinHostName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

// HasAPIKey reports whether a download URL already carries an apikey.
//
// It exists so callers can tell "this URL is already signed" apart from "this
// URL could not be signed": signDownloadURL returns its input unchanged for
// both, and a caller that treats the second as the first ships an unsigned URL
// the indexer answers with 401 (#2505).
func HasAPIKey(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Query().Get("apikey") != ""
}

// RedactDownloadURL removes every credential from a download URL so it can be
// returned to API clients, which include non-admin users, without leaking it.
//
// Every parameter on httpsec's secret list is dropped (the indexer apikey, a
// Jackett key, a tracker passkey, a getnzb link's r=), and everything else is
// left byte for byte as it was. A grab of a search result takes the real URL
// from the server's own record (api.SearchResultRegistry); an admin grab of an
// unrecorded URL gets only the indexer apikey back, via SignDownloadURLFor. A
// URL with no credential is returned unchanged. The same applies to a GUID or
// detail link, which torznab feeds often build from the download URL.
func RedactDownloadURL(raw string) string {
	// A Soulseek result's address lists a peer's file paths. It is Bindery's
	// own and carries no credential, but it is long and not for a response.
	if strings.HasPrefix(raw, "slskd://") {
		return "slskd://result"
	}
	return httpsec.StripURLSecrets(raw)
}

// detailURL extracts the indexer's human-readable detail/release page URL for a
// feed item, if one is present. It prefers, in order: the <comments> element,
// then a <guid> carrying isPermaLink="true", then the <link> element — using the
// first that is an absolute http(s) URL distinct from the enclosure download URL.
//
// It deliberately never returns the enclosure/download URL: <link> is also used
// as a download fallback by some indexers, so any candidate matching the
// enclosure URL is skipped. The result is a user-facing browser target and is
// not signed with the apikey.
func detailURL(item rssItem) string {
	download := item.Enclosure.URL

	// link marks the <link> fallback, which torznab feeds also use as a
	// download link: with no enclosure it is the download URL, and next to a
	// proxy enclosure it can be the tracker's direct passkey link.
	type candidate struct {
		raw  string
		link bool
	}
	candidates := []candidate{{raw: item.Comments}}
	if strings.EqualFold(strings.TrimSpace(item.GUID.IsPermaLink), "true") {
		candidates = append(candidates, candidate{raw: item.GUID.Value})
	}
	candidates = append(candidates, candidate{raw: item.Link, link: true})

	for _, c := range candidates {
		raw := strings.TrimSpace(c.raw)
		if raw == "" || raw == download {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			continue
		}
		if u.Host == "" {
			continue
		}
		// <link> may be a download link (see candidate), and a torznab
		// permalink is often a details page carrying the passkey. This is shown
		// to every user, so it never carries a credential. A real detail page
		// (<comments>) keeps its path, which people click and which is often a
		// hex id; the <link> fallback, and a permalink that is also the GUID
		// (shown redacted with the path rule), get the download URL treatment,
		// path included.
		if c.link || raw == strings.TrimSpace(item.GUID.Value) {
			return RedactDownloadURL(raw)
		}
		return RedactInfoURL(raw)
	}
	return ""
}

// RedactInfoURL removes credentials from a detail page link before it is
// shown: secret parameters and user:pass@ come off, the path stays, since it
// is the indexer's id for the release and people click the link (see
// httpsec.StripDetailURLSecrets). Use RedactDownloadURL for an info link that
// is the download link itself.
func RedactInfoURL(raw string) string {
	return httpsec.StripDetailURLSecrets(raw)
}

// Caps fetches the indexer capabilities.
func (c *Client) Caps(ctx context.Context) (*capsResponse, error) {
	u, err := c.buildURL("caps", map[string]string{})
	if err != nil {
		return nil, fmt.Errorf("caps: %w", err)
	}
	var caps capsResponse
	if err := c.getXML(ctx, u, &caps); err != nil {
		return nil, fmt.Errorf("caps: %w", err)
	}
	return &caps, nil
}

// Search performs a general search with optional category filtering.
//
// An empty (or whitespace-only) query is never sent. `q=` with nothing after it
// is not a search: the indexer answers with whatever its category feed happens
// to hold, the relevance filter then discards all of it, and the call has cost
// the indexer a request for nothing. #1814 saw these fired in bulk during a
// "search all wanted" sweep.
func (c *Client) Search(ctx context.Context, query string, categories []int) ([]SearchResult, error) {
	if strings.TrimSpace(query) == "" {
		slog.Debug("indexer query skipped: empty search term")
		return nil, nil
	}
	cats := intSliceToCSV(categories)
	u, err := c.buildURL("search", map[string]string{
		"q":     query,
		"cat":   cats,
		"limit": "100",
	})
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}

	slog.Debug("indexer query", "url", redactAPIKey(u))

	var rss rssResponse
	if err := c.getXMLCached(ctx, u, &rss); err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}

	return c.parseResults(rss.Channel.Items), nil
}

// BookSearch tries a series of query variants against a Newznab/Torznab
// indexer and returns the first variant that yields results.
//
// The query is sent in the ASCII alphabet release names actually use (#1610):
// metadata titles carry German umlauts ("Phönix") but Usenet releases are
// transliterated ("Phoenix"), and indexers match query terms close to
// literally — the raw form returns (near-)zero results for every German title
// containing ä/ö/ü. The relevance filter downstream reduces both the metadata
// title and the release name through textutil.FoldForTitleMatch, which expands
// umlauts the same way, so a result found by the ASCII query still matches the
// original metadata title. Free-text SearchQuery is deliberately untouched —
// the user controls that string.
//
// A minority of releases keep the literal umlaut instead of transliterating,
// and those are invisible to the ASCII query. So when the transliterated
// cascade comes up empty AND transliteration actually changed the query, the
// whole cascade runs a second time with the original spelling. The retry is
// gated on inequality, so titles without umlauts (the common case, and every
// non-Latin script) never issue a second pass — the cost is one extra cascade
// only for German titles that the ASCII form failed to find.
//
// Some trackers store a release title decomposed (NFD: "a" + U+030A instead of
// "å") and match query bytes literally, so every composed query misses it while
// the author alone finds it. When nothing has been found yet and the
// decomposed spelling differs, the cascade runs once more with it. A title
// with no decomposable letter (ASCII, "ø", "æ", Chinese, most Cyrillic) never
// pays for that pass. Hangul, kana with dakuten or handakuten, and Cyrillic
// "й" all decompose, so titles in those scripts do pay for it when the first
// passes find nothing.
func (c *Client) BookSearch(ctx context.Context, title, author string, categories []int) ([]SearchResult, error) {
	results, _, err := c.BookSearchTraced(ctx, title, author, categories)
	return results, err
}

// SearchTrace says what BookSearchTraced did beyond the ordinary tier cascade,
// so SearchDebug can show it and the cost of the extra query stays measurable
// (#3455).
type SearchTrace struct {
	// NumberWordQuery is the digit form of the title ("... Book 1") when the
	// number word variant was sent, and empty when it was not. At most one
	// extra query is ever sent for it.
	NumberWordQuery string
	// NumberWordResults is how many results that one query returned.
	NumberWordResults int
	// NumberWordError is why that one query failed (a 429, a timeout, the daily
	// cap), empty when it succeeded or was not sent. Without it a failed
	// variant looks like an indexer with nothing to offer.
	NumberWordError string
	// BudgetExhausted is true when the variant was refused by the daily query
	// cap. The caller treats it as it treats the same refusal on any other
	// query (flush the count, no health strike).
	BudgetExhausted bool
	// ApostropheQueries are the apostrophe free title queries sent after the
	// cascade found nothing relevant (#3895), in the order sent. At most two.
	ApostropheQueries []string
	// ApostropheResults is how many results the kept spelling returned, zero
	// when neither spelling found anything relevant.
	ApostropheResults int
	// ApostropheError is why an apostrophe query failed, empty when none did
	// or none was sent. No further spelling is sent after a failure. A rate
	// limit or an auth rejection is also returned as the search's error.
	ApostropheError string
	// VolumeMarkerQuery is the title with its abbreviated volume marker spelled
	// out ("... Volume 1") when that one extra query was sent (#4176), empty
	// when it was not.
	VolumeMarkerQuery string
	// VolumeMarkerResults is how many results that query returned.
	VolumeMarkerResults int
	// VolumeMarkerError is why that query failed, empty when it succeeded or
	// was not sent. A rate limit or an auth rejection is also returned as the
	// search's error.
	VolumeMarkerError string
	// SubtitleQuery is the author's surname and the title's subtitle ("Arelius
	// Will of Mana") when that one extra query was sent (#4183), empty when it
	// was not.
	SubtitleQuery string
	// SubtitleResults is how many of that query's results named both the
	// subtitle and the author and were kept. The rest are not counted.
	SubtitleResults int
	// SubtitleError is why that query failed, empty when it succeeded or was
	// not sent. A rate limit or an auth rejection is also returned as the
	// search's error.
	SubtitleError string
}

// BookSearchTraced is BookSearch plus a SearchTrace.
//
// Number word variant (#3476). A title that spells a position out ("Book
// One", "Part Two") is often named with the digit by the release ("Book 1"),
// and indexers that require every query word to appear in the release name
// return nothing for the spelled form on every tier. When the whole cascade
// ends without a relevant result, ONE more query is sent: the title with those
// words as digits (FoldNumberWords), as a title only t=search like tier 4. It
// is sent only when the title contains such a number word, and only after the
// cascade has already failed, so a search that was finding its book pays
// nothing and a failing one pays a single query per indexer. Its results
// replace the failed ones only when they pass the same relevance gate.
func (c *Client) BookSearchTraced(ctx context.Context, title, author string, categories []int) ([]SearchResult, SearchTrace, error) {
	results, trace, relevant, err := c.bookSearchNumberWord(ctx, title, author, categories)
	if err != nil {
		return nil, trace, err
	}
	if relevant {
		return results, trace, nil
	}
	results, trace, err = c.apostropheVariants(ctx, title, results, categories, trace)
	if err != nil || trace.ApostropheResults > 0 {
		return results, trace, err
	}
	results, trace, err = c.volumeMarkerVariant(ctx, title, results, categories, trace)
	if err != nil {
		return results, trace, err
	}
	return c.subtitleOnlyVariant(ctx, title, author, results, categories, trace)
}

// volumeMarkerRe finds an abbreviated volume style marker directly followed by
// a number: "Vol. 1", "Vol 2", "Bk 3", "Pt. 4". The number is required, and so
// is the word boundary before the marker, so "Volcano 1", "Volk 2", "Chapter 2"
// and a bare "Pt" are left alone. "Pt" is also the Portuguese language tag,
// which is why the matching side does not treat it as "part" (see
// volumeMarkers); here it only becomes "Part" next to a digit.
var volumeMarkerRe = regexp.MustCompile(`(?i)\b(vol|bk|pt)\b\.?\s*(\d)`)

var volumeMarkerWords = map[string]string{"vol": "Volume", "bk": "Book", "pt": "Part"}

// spellOutVolumeMarkers writes an abbreviated marker out ("Vol. 1" as "Volume
// 1"). It returns "" when the title has nothing to spell out, so a title that
// already says "Volume" or carries no marker never earns a variant.
func spellOutVolumeMarkers(title string) string {
	out := volumeMarkerRe.ReplaceAllStringFunc(title, func(m string) string {
		sub := volumeMarkerRe.FindStringSubmatch(m)
		return volumeMarkerWords[strings.ToLower(sub[1])] + " " + sub[2]
	})
	if out == title {
		return ""
	}
	return out
}

// volumeMarkerVariant is the volume marker fallback (#4176). A metadata title
// that abbreviates its marker ("Under the Oak Tree (Novel), Vol. 1") never
// finds a release named "Volume 1" on an indexer that requires every query word
// in the release name, because every tier and every earlier fallback keeps
// "Vol.". Like the number word (#3476) and apostrophe (#3895) fallbacks it is
// sent only after all of them have ended without a relevant result, title only,
// one query per indexer, through the same query budget, so a search that was
// finding its book pays nothing. Nothing is sent after an earlier fallback
// failed or hit the daily cap, since that applies to this query too.
//
// Only the abbreviated to spelled out direction exists. The reverse ("Volume 1"
// to "Vol. 1") would add a query to every failing search of the much more common
// spelled out title, with no report of an indexer that needs it.
//
// Errors are handled as in apostropheVariants: a rate limit or an auth
// rejection is returned as the search's error, anything else is recorded on the
// trace and the search carries on with the results in hand.
func (c *Client) volumeMarkerVariant(ctx context.Context, title string, results []SearchResult, categories []int, trace SearchTrace) ([]SearchResult, SearchTrace, error) {
	origTitle := primaryTitleForQuery(title)
	spelled := spellOutVolumeMarkers(origTitle)
	if spelled == "" || trace.BudgetExhausted || trace.NumberWordError != "" || trace.ApostropheError != "" || ctx.Err() != nil {
		return results, trace, nil
	}
	if len(results) > 0 && titleHasRelevantResult(TransliterateQuery(origTitle), results) {
		return results, trace, nil
	}
	query := TransliterateQuery(spelled)
	slog.Debug("indexer query volume marker variant", "title", query)
	trace.VolumeMarkerQuery = query
	extra, err := c.Search(ctx, query, categories)
	if err != nil {
		slog.Debug("indexer query volume marker variant failed", "error", err)
		trace.VolumeMarkerError = err.Error()
		if errors.Is(err, ErrQueryBudgetExhausted) {
			trace.BudgetExhausted = true
		}
		if IsHardIndexerError(err) {
			return nil, trace, err
		}
		return results, trace, nil
	}
	trace.VolumeMarkerResults = len(extra)
	if len(extra) > 0 && titleHasRelevantResult(query, extra) {
		return extra, trace, nil
	}
	return results, trace, nil
}

// possessiveSRe matches the possessive "'s" ending a word. In the spaced
// spelling it is dropped rather than left as a stray "s" word, which a strict
// indexer would then require ("Carl Doomsday Scenario", not "Carl s ...").
//
// Both ends are spelled out with Unicode classes because \b only knows ASCII
// word characters: it saw a boundary between "s" and "é", and read "L'sé" as a
// possessive. A letter or digit must come before the apostrophe, so the Dutch
// "'s Nachts" keeps its "s".
var possessiveSRe = regexp.MustCompile(`([\p{L}\p{N}])'[sS]($|[^\p{L}\p{N}])`)

// foldApostrophes rewrites every apostrophe form textutil.IsApostrophe knows
// as the ASCII one. NormalizeQueryTitle folds only the two curly quotes, and
// is left alone on purpose: it feeds the persisted dedup key and the query
// every tier sends, and this fold is only about finding what to respell. So a
// title written with a backtick or U+02BC gets its variants too.
func foldApostrophes(s string) string {
	return strings.Map(func(r rune) rune {
		if textutil.IsApostrophe(r) {
			return '\''
		}
		return r
	}, s)
}

// worthSendingAsVariant reports whether an apostrophe free spelling carries
// enough to be a query of its own. Fewer than three letters or digits in all
// ("O" from "O'"), or one word of three or fewer ("Its" from "It's"), matches
// half the indexer and nothing about the book. The cascade's own floor
// (hasSearchableText) is lower because there the title is all there is to
// search for; a variant is an extra and can be skipped.
func worthSendingAsVariant(v string) bool {
	n := 0
	for _, r := range v {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	if n < 3 {
		return false
	}
	return n > 3 || len(strings.Fields(v)) > 1
}

// apostropheQueryVariants returns the apostrophe free spellings of a title's
// outgoing query: the apostrophe removed ("Carls Doomsday Scenario") and the
// apostrophe read as a space, with a possessive "s" dropped ("Carl Doomsday
// Scenario"). Nil when the title has no apostrophe. The two collapse to one
// when they come out equal ("Rock 'n' Roll" has a space either way once the
// spaces are collapsed), so a query is never sent twice, and a spelling too
// short to mean anything is left out (worthSendingAsVariant).
func apostropheQueryVariants(title string) []string {
	q := foldApostrophes(primaryTitleForQuery(title))
	if !strings.Contains(q, "'") {
		return nil
	}
	spelled := []string{
		strings.Join(strings.Fields(strings.ReplaceAll(q, "'", "")), " "),
		strings.Join(strings.Fields(strings.ReplaceAll(possessiveSRe.ReplaceAllString(q, "$1 $2"), "'", " ")), " "),
	}
	var out []string
	for _, v := range spelled {
		if v == q || !worthSendingAsVariant(v) || (len(out) > 0 && out[0] == v) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// apostropheVariants is the apostrophe fallback (#3895). Some indexers return
// nothing for any query containing an apostrophe ("Carl's Doomsday Scenario"
// finds nothing, "Carls Doomsday Scenario" finds the release), and every tier
// of the cascade keeps it. Like the number word variant (#3476) it is sent
// only after the whole cascade has ended without a relevant result, so a
// search that was finding its book pays nothing (daily query caps and rate
// limits make an always on variant a doubling of every apostrophe title's
// traffic). BookSearchTraced does not call it at all when the number word
// variant's results were kept: those are relevant by the digit spelling and
// would fail the gate here, which reads the spelled title. It is title only,
// one query per spelling, at most two, and the first spelling whose results
// pass the relevance gate wins. The gate and filterRelevant already read both
// spellings of a possessive (SigWords and SigWordsElided), so what these
// queries return is accepted downstream.
//
// Errors. Nothing is sent when the number word variant before it failed: a
// rate limit, a timeout or the daily cap there applies to this query too. The
// first failure here ends the step. A rate limit or an auth rejection is
// returned as the search's error, exactly as bookSearchTiers returns one, so
// the caller's cooldown and health tracking see it; the results in hand had
// already failed the gate. Any other failure is recorded on the trace and the
// search carries on with what it had.
func (c *Client) apostropheVariants(ctx context.Context, title string, results []SearchResult, categories []int, trace SearchTrace) ([]SearchResult, SearchTrace, error) {
	variants := apostropheQueryVariants(title)
	if len(variants) == 0 || trace.BudgetExhausted || trace.NumberWordError != "" || ctx.Err() != nil {
		return results, trace, nil
	}
	origQuery := TransliterateQuery(primaryTitleForQuery(title))
	if len(results) > 0 && titleHasRelevantResult(origQuery, results) {
		return results, trace, nil
	}
	for _, v := range variants {
		query := TransliterateQuery(v)
		slog.Debug("indexer query apostrophe variant", "title", query)
		trace.ApostropheQueries = append(trace.ApostropheQueries, query)
		extra, err := c.Search(ctx, query, categories)
		if err != nil {
			slog.Debug("indexer query apostrophe variant failed", "error", err)
			trace.ApostropheError = err.Error()
			if errors.Is(err, ErrQueryBudgetExhausted) {
				trace.BudgetExhausted = true
			}
			if IsHardIndexerError(err) {
				return nil, trace, err
			}
			break
		}
		if len(extra) > 0 && titleHasRelevantResult(query, extra) {
			trace.ApostropheResults = len(extra)
			return extra, trace, nil
		}
	}
	return results, trace, nil
}

// bookSearchNumberWord is the tier cascade plus the number word variant. The
// bool is true when the results it returns are known to be relevant: the
// cascade's passed the gate, or the variant's did and replaced them. False
// means not checked or not relevant, and the caller checks for itself.
func (c *Client) bookSearchNumberWord(ctx context.Context, title, author string, categories []int) ([]SearchResult, SearchTrace, bool, error) {
	var trace SearchTrace
	results, err := c.bookSearchSpellings(ctx, title, author, categories)
	if err != nil {
		return nil, trace, false, err
	}
	origTitle := primaryTitleForQuery(title)
	digitTitle := FoldNumberWords(origTitle)
	if digitTitle == origTitle || !hasSearchableText(digitTitle) {
		return results, trace, false, nil
	}
	if len(results) > 0 && titleHasRelevantResult(TransliterateQuery(origTitle), results) {
		return results, trace, true, nil
	}
	digitQuery := TransliterateQuery(digitTitle)
	slog.Debug("indexer query number word variant", "title", digitQuery)
	trace.NumberWordQuery = digitQuery
	extra, err := c.Search(ctx, digitQuery, categories)
	if err != nil {
		// The variant is an extra chance, not the search. A failure of it must
		// not turn a "no results" into an indexer error or a health strike.
		slog.Debug("indexer query number word variant failed", "error", err)
		trace.NumberWordError = err.Error()
		trace.BudgetExhausted = errors.Is(err, ErrQueryBudgetExhausted)
		return results, trace, false, nil
	}
	trace.NumberWordResults = len(extra)
	if len(extra) > 0 && titleHasRelevantResult(digitQuery, extra) {
		return extra, trace, true, nil
	}
	return results, trace, false, nil
}

// bookSearchSpellings is the tier cascade over the transliterated, original and
// decomposed spellings of the title; BookSearch's body before #3476.
func (c *Client) bookSearchSpellings(ctx context.Context, title, author string, categories []int) ([]SearchResult, error) {
	origTitle := primaryTitleForQuery(title)
	origAuthor := norm.NFC.String(author)

	// Decided once, before transliteration: a title with nothing searchable in
	// it would otherwise run the cascade, come back empty, and then run it a
	// second time for the original-spelling retry (#1814).
	if !hasSearchableText(origTitle) {
		slog.Debug("book search skipped: title has no searchable text", "title", title, "author", author)
		return nil, nil
	}

	queryTitle := TransliterateQuery(origTitle)
	queryAuthor := TransliterateQuery(origAuthor)

	results, err := c.bookSearchTiers(ctx, queryTitle, queryAuthor, categories)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 && (queryTitle != origTitle || queryAuthor != origAuthor) {
		slog.Debug("indexer book search retry with original umlaut spelling",
			"title", origTitle, "author", origAuthor)
		if results, err = c.bookSearchTiers(ctx, origTitle, origAuthor, categories); err != nil {
			return nil, err
		}
	}
	nfdTitle, nfdAuthor := norm.NFD.String(origTitle), norm.NFD.String(origAuthor)
	if len(results) == 0 && (nfdTitle != origTitle || nfdAuthor != origAuthor) {
		slog.Debug("indexer book search retry with decomposed (NFD) spelling",
			"title", origTitle, "author", origAuthor)
		return c.bookSearchTiers(ctx, nfdTitle, nfdAuthor, categories)
	}
	return results, nil
}

// bookSearchTiers runs the four-tier query cascade for one spelling of the
// title/author and returns the first tier that yields results plausibly about
// the requested book (empty if none do). BookSearch calls it with the
// ASCII-transliterated spelling first and, on a miss, with the original umlaut
// spelling. Query order:
//
//  1. Structured t=book with title+author (primary title only — subtitles
//     are dropped for the query; filterRelevant still matches on the full).
//  2. t=search "Lastname Title" — most disambiguating freeform tier for
//     short titles (e.g. "Russell The Sparrow" beats "The Sparrow" alone).
//  3. t=search "Author Title" — full author name + title.
//  4. t=search "Title" — last-resort fallback.
//
// A book whose title normalises to nothing searchable (blank title, a title
// that is only a parenthesised qualifier such as "(German Edition)", or bare
// punctuation) has nothing to search for: every tier would degenerate into an
// empty term or a bare author name, which returns that author's whole shelf for
// the relevance filter to throw away. BookSearch skips the cascade outright in
// that case (#1814); the guard is repeated here because bookSearchTiers is also
// reached directly by the original-spelling retry.
func (c *Client) bookSearchTiers(ctx context.Context, queryTitle, author string, categories []int) ([]SearchResult, error) {
	surname := authorSurname(author)
	cats := intSliceToCSV(categories)

	if !hasSearchableText(queryTitle) {
		slog.Debug("book search skipped: title has no searchable text", "title", queryTitle, "author", author)
		return nil, nil
	}

	// Tier 1: structured t=book
	if author != "" {
		u, err := c.buildURL("book", map[string]string{
			"title":  queryTitle,
			"author": author,
			"cat":    cats,
			"limit":  "100",
		})
		if err == nil {
			slog.Debug("indexer query", "tier", 1, "url", redactAPIKey(u))
			var rss rssResponse
			if err := c.getXMLCached(ctx, u, &rss); err != nil {
				// Hard errors (auth failure, rate limit) mean the indexer has
				// explicitly rejected this session. Firing tiers 2-4 at the same
				// indexer would repeat the same rejection — abort immediately so
				// the caller can surface the real error rather than logging "0
				// results". Network timeouts and context cancellations are also
				// treated as hard stops: the indexer is unreachable for the
				// duration of this search. So is an exhausted daily query
				// budget (#2312) — the lower tiers would be refused too, and
				// walking them just to be told no three more times is waste.
				if IsHardIndexerError(err) || errors.Is(err, ErrQueryBudgetExhausted) || ctx.Err() != nil {
					return nil, err
				}
				slog.Debug("indexer query tier fallthrough", "tier", 1, "error", err)
			} else if len(rss.Channel.Items) > 0 && rss.Channel.Response.Total < 1000 {
				parsed := c.parseResults(rss.Channel.Items)
				if titleHasRelevantResult(queryTitle, parsed) {
					slog.Debug("indexer query tier matched", "tier", 1, "count", len(parsed))
					return parsed, nil
				}
				// Indexer returned a fixed category feed that ignored title/author
				// (Jackett/AudioBookBay pattern). Fall through to text-search tiers.
				slog.Debug("indexer query tier 1 canned feed, falling through",
					"count", len(parsed),
					"words_checked", SigWords(queryTitle))
			} else {
				slog.Debug("indexer query tier fallthrough", "tier", 1, "items", len(rss.Channel.Items))
			}
		}
	}

	// fallback holds the earliest text tier that returned results the relevance
	// gate rejected, and is returned only if no tier passes the gate — see
	// textTier.
	var fallback []SearchResult

	// textTier runs one freeform t=search tier and reports whether it produced
	// anything relevant. The gate is the same titleHasRelevantResult tier 1
	// uses: tiers 2-4 used to short-circuit on len(results) > 0 alone, so a tier
	// answering with junk stopped the ladder, filterRelevant discarded all of it
	// downstream, and the search ended with nothing — having never run the
	// remaining, more specific tiers that would have found the book. Broad
	// parent categories (#1571) make an early text tier much likelier to return
	// something irrelevant, which is exactly that condition (#1891).
	//
	// A rejected tier's results are remembered rather than dropped. If no tier
	// is relevant the earliest non-empty one is returned, which is precisely
	// what this cascade returned before, so the gate can only promote a later
	// tier over an earlier one — it can never lose results.
	// titleHasRelevantResult is a coarse canned-feed detector, not a
	// re-implementation of filterRelevant, and on the titles where it is the
	// stricter of the two (a possessive in the title, #409) the fallback is what
	// keeps the old behaviour.
	//
	// The extra queries only fire on a tier that previously ended the cascade
	// with junk, and at most two per cascade, so the request budget #1814 cares
	// about is unchanged in the common case: a tier that matches still stops the
	// ladder where it always did.
	textTier := func(tier int, term string) ([]SearchResult, bool, error) {
		results, err := c.Search(ctx, term, categories)
		if err != nil {
			return nil, false, err
		}
		if len(results) == 0 {
			return nil, false, nil
		}
		if titleHasRelevantResult(queryTitle, results) {
			slog.Debug("indexer query tier matched", "tier", tier, "count", len(results))
			return results, true, nil
		}
		slog.Debug("indexer query tier returned nothing relevant, falling through",
			"tier", tier, "count", len(results), "words_checked", SigWords(queryTitle))
		if fallback == nil {
			fallback = results
		}
		return results, false, nil
	}

	// Tier 2: surname + title (short, disambiguating)
	if surname != "" && !strings.EqualFold(surname, author) {
		results, ok, err := textTier(2, surname+" "+queryTitle)
		if err != nil {
			if IsHardIndexerError(err) || errors.Is(err, ErrQueryBudgetExhausted) || ctx.Err() != nil {
				return nil, err
			}
		} else if ok {
			return results, nil
		}
	}

	// Tier 3: full author + title
	if author != "" {
		results, ok, err := textTier(3, author+" "+queryTitle)
		if err != nil {
			if IsHardIndexerError(err) || errors.Is(err, ErrQueryBudgetExhausted) || ctx.Err() != nil {
				return nil, err
			}
		} else if ok {
			return results, nil
		}
	}

	// Tier 4 is skipped once an earlier tier has already answered with something,
	// even something the gate rejected. It is the broadest query in the ladder —
	// title with no author at all — so after two more specific tiers have failed
	// the gate it is the least likely to return anything better, and its results
	// would lose to the fallback below anyway.
	//
	// This is what bounds the cost of the fix. Without it a cascade that used to
	// stop at tier 2 with junk would run tiers 3 AND 4, two extra queries per
	// spelling and BookSearch runs two spellings. With it the ceiling is one
	// extra query, paid only on a search that was previously returning results
	// filterRelevant would discard — a search that was already failing (#1814).
	if len(fallback) > 0 {
		slog.Debug("indexer query skipping tier 4; an earlier tier already returned results",
			"count", len(fallback))
		return fallback, nil
	}

	// Tier 4: title only. Nothing follows it, so its results stand even when the
	// gate rejects them.
	slog.Debug("indexer query tier 4 (title only)", "title", queryTitle)
	results, ok, err := textTier(4, queryTitle)
	if err != nil {
		// A soft error on the last tier is not fatal when an earlier tier
		// already returned something; hard errors and an otherwise empty
		// cascade still surface the error to the caller.
		if len(fallback) > 0 && !IsHardIndexerError(err) && ctx.Err() == nil {
			return fallback, nil
		}
		return nil, err
	}
	if !ok && len(fallback) > 0 {
		slog.Debug("indexer query no tier relevant, returning earliest results",
			"count", len(fallback))
		return fallback, nil
	}
	return results, nil
}

// redactAPIKey replaces the value of every secret query parameter (the apikey
// and the rest of httpsec's list) with REDACTED so URLs can be logged, and used
// as a query-cache key, without carrying credentials.
func redactAPIKey(rawURL string) string {
	return httpsec.RedactSecrets(rawURL)
}

// primaryTitleForQuery returns the portion of a book title before a colon,
// so "Dune: Messiah" queries as "Dune". Indexers rarely have the subtitle
// in the release name and including it can cause all-keyword-match failures.
//
// The title is also normalized so two book rows that differ only in
// incidental metadata (leading/trailing whitespace, collapsed interior
// whitespace, smart-quote variants, parenthesised language suffixes like
// "(German Edition)") produce identical queries. Without this, ingesting
// the same work from multiple metadata providers yields two rows that
// search differently — see issue #250.
func primaryTitleForQuery(title string) string {
	if i := strings.Index(title, ":"); i > 0 {
		title = title[:i]
	}
	return strings.Join(strings.Fields(wildcardToSpace(StripFormatQualifiers(NormalizeQueryTitle(title)))), " ")
}

// wildcardToSpace turns the asterisk into a word break in an outgoing query.
// Titles that censor a word ("The Subtle Art of Not Giving a F*ck") keep the
// asterisk in the catalogue, but Prowlarr's shared term sanitiser deletes it,
// so the indexer was asked for "Fck" and found nothing (#1637). Sent as two
// words the same indexer finds the release. The relevance gates already read
// the asterisk as a separator, so only the query changes.
func wildcardToSpace(s string) string {
	return strings.ReplaceAll(s, "*", " ")
}

// formatQualifierRe matches a parenthesised FORMAT qualifier anywhere in a
// title: "(Light Novel)", "(Novel)", "(Manga)", "(Graphic Novel)", "(Comic)".
// Metadata providers put these mid title for series volumes ("The Rising of
// the Shield Hero (Light Novel) Vol. 17"), where parenSuffixRe, being anchored
// at the end, never reaches them. Release names do not carry them, so they
// zeroed the query and became relevance keywords no release could satisfy.
//
// The list is closed on purpose. Arbitrary parentheses mid title are often
// real title content ("The (Mis)Adventures of ..."), so only these known
// qualifiers, filling the whole parenthesis, are removed.
var formatQualifierRe = regexp.MustCompile(`(?i)\(\s*(?:light\s+novels?|graphic\s+novels?|novels?|manga|comics?)\s*\)`)

// StripFormatQualifiers removes the known format qualifiers in parentheses
// (see formatQualifierRe) from anywhere in title and collapses the whitespace
// left behind. It is applied to the outgoing query (primaryTitleForQuery) and
// to the title both indexer relevance filters tokenise, so the three agree.
//
// It is NOT part of NormalizeQueryTitle on purpose: that function feeds
// indexer.CanonicalDedupKey, which is persisted as books.dedup_key, and
// changing it would need a key revision bump and a backfill for a change that
// is only about searching.
func StripFormatQualifiers(title string) string {
	if !strings.Contains(title, "(") {
		return title
	}
	out := strings.Join(strings.Fields(formatQualifierRe.ReplaceAllString(title, " ")), " ")
	// Removing "(Novel)" from "Tree (Novel), Vol. 1" left "Tree , Vol. 1", a
	// stray space that went out in every query (#4176).
	return spaceBeforeCommaRe.ReplaceAllString(out, ",")
}

// spaceBeforeCommaRe is the gap a removed qualifier leaves before a comma.
var spaceBeforeCommaRe = regexp.MustCompile(`\s+,`)

// parenSuffixRe matches a trailing parenthesised qualifier used by metadata
// providers to distinguish editions of the same work, e.g. "(German Edition)",
// "(Unabridged)", "(2nd ed.)". Indexers almost never carry these qualifiers
// in the release name, so including them reliably zeros out the result set.
var parenSuffixRe = regexp.MustCompile(`\s*\([^)]*\)\s*$`)

// NormalizeQueryTitle strips incidental differences that would cause two
// metadata-provider rows for the same work to generate different indexer
// queries: Unicode smart quotes are folded to ASCII, whitespace is trimmed
// and collapsed, and a single trailing parenthesised qualifier is removed.
// Called by primaryTitleForQuery and exported so ingestion paths can use
// the same normalization for title-based deduplication.
//
// Unicode form is composed first, which is the same class of "incidental
// difference" this function already exists to strip: macOS-sourced titles
// arrive decomposed while providers return composed, so the two spellings of
// one accented title produced two different indexer queries and two different
// dedup keys. Found by the drift test in internal/normdrift (#1648).
func NormalizeQueryTitle(title string) string {
	title = norm.NFC.String(title)
	title = strings.NewReplacer(
		"\u2018", "'", "\u2019", "'",
		"\u201C", `"`, "\u201D", `"`,
		"\u2013", "-", "\u2014", "-",
	).Replace(title)
	title = parenSuffixRe.ReplaceAllString(title, "")
	return strings.Join(strings.Fields(title), " ")
}

// hasSearchableText reports whether s carries at least one letter or digit.
// Deliberately weaker than SigWords, which also discards stop words and short
// tokens: "It" and "Us" are real book titles and must stay searchable. This
// only rejects a term an indexer could never match on — empty, whitespace, or
// pure punctuation.
func hasSearchableText(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func authorSurname(author string) string {
	fields := strings.Fields(author)
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}

// titleHasRelevantResult returns true when *every* significant word of
// queryTitle (as determined by SigWords) appears in at least one result —
// the words may be spread across different results, not all in one. A false
// return means the indexer likely returned a fixed category feed that ignored
// the search params (Jackett/AudioBookBay pattern), so callers should fall
// through to text-search tiers.
//
// The earlier "any sig-word in any result" check was too weak: for a query
// like "Life Ascending", the common word "life" coincidentally matches an
// unrelated title in AudioBookBay's canned feed, so the whole canned feed was
// accepted as a tier-1 hit. The downstream relevance filter then rejected all
// of it, leaving the user with zero results instead of falling through (#699).
// A genuine t=book response covers every query word; a canned feed only
// matches words by coincidence and rarely covers all of them. The failure
// mode of this stricter check is a benign false negative — fall through to
// text-search tiers — which beats a false positive that empties the results.
//
// Single-sig-word titles (e.g. "Dune") remain inherently ambiguous: there is
// no second word to disambiguate a coincidental canned-feed match.
// titleHasRelevantResult is the query-side gate: it decides whether an
// indexer's response is worth keeping at all, before the cascade advances.
// See wordsPresentInAll for the empty-word-list contract.
func titleHasRelevantResult(queryTitle string, results []SearchResult) bool {
	combined := make([]string, len(results))
	for i, r := range results {
		combined[i] = foldForSigWordMatch(r.Title + " " + r.BookTitle)
	}
	if wordsPresentInAll(SigWords(queryTitle), combined) {
		return true
	}
	// Elision fallback, the same second pass as the indexer filters. An elided
	// title folds to the single token "loutsider", which foldForSigWordMatch
	// never produces from "L.Outsider.2018": note that this fold deliberately
	// does NOT split on punctuation, so the release's separators survive and
	// the token is absent. The whole response was judged irrelevant on that
	// basis and discarded before any result could reach filterRelevant.
	//
	// Gated on a non-empty word list: SigWordsElided returns nil for a title
	// with no apostrophe, and an empty list means "nothing checkable" (true)
	// upstream; letting it through here would accept junk for every title.
	if elided := SigWordsElided(queryTitle); len(elided) > 0 && wordsPresentInAll(elided, combined) {
		return true
	}
	// A "Series N: Title" name is judged on the book's own title as well,
	// since release names carry the title without the series position. Same
	// two word floor as the relevance filter's fallback reading.
	if series := SigWords(SeriesPositionTitle(queryTitle)); len(series) >= 2 && wordsPresentInAll(series, combined) {
		return true
	}
	return false
}

// wordsPresentInAll reports whether every word appears in at least one of the
// haystacks. An empty word list carries no evidence either way and is treated
// as satisfied, matching titleHasRelevantResult's original contract.
func wordsPresentInAll(words, combined []string) bool {
	if len(words) == 0 {
		return true
	}
	for _, w := range words {
		// A volume marker is satisfied by any of its spellings. Every
		// spelling contains "vol", and this is a substring test, so that is
		// the whole check (see IsVolumeMarker).
		if IsVolumeMarker(w) {
			w = "vol"
		}
		// The haystacks are in the release alphabet, where an umlaut is
		// already its digraph. SigWords keeps the umlaut on the keyword (see
		// SigWords), so expand it here or "müller" is never found in
		// "mueller". Plain Contains, so no compact-spelling flex, as before.
		w = textutil.TransliterateUmlauts(w)
		found := false
		for _, c := range combined {
			if strings.Contains(c, w) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Test verifies the indexer is reachable and the API key is valid.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.Caps(ctx)
	return err
}

// ProbeResult summarizes a connectivity and search check against the indexer.
type ProbeResult struct {
	Status        int    `json:"status"`
	Categories    int    `json:"categories"`
	BookSearch    bool   `json:"bookSearch"`
	GeneralSearch bool   `json:"generalSearch"`
	LatencyMs     int64  `json:"latencyMs"`
	SearchResults int    `json:"searchResults"` // results from the test search query
	SearchError   string `json:"searchError,omitempty"`
	Error         string `json:"error,omitempty"`
}

// Probe performs a capabilities fetch followed by a lightweight test search,
// returning a structured summary without writing anything to the database.
//
// The two-step approach catches a class of misconfiguration that caps-only
// probes miss: an indexer can report HTTP 200 and valid capabilities while
// still returning zero results for every query (wrong API key permissions,
// no books indexed, category mismatch). The test search uses "t=search&q=book"
// against the configured book categories and records how many results came
// back so the UI can warn when connectivity succeeds but searches return nothing.
func (c *Client) Probe(ctx context.Context) ProbeResult {
	u, err := c.buildURL("caps", map[string]string{})
	if err != nil {
		return ProbeResult{Error: err.Error()}
	}

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ProbeResult{Error: httpsec.RedactSecrets(err.Error())}
	}
	req.Header.Set("User-Agent", useragent.Get())

	resp, err := c.http.Do(req)
	if err != nil {
		return ProbeResult{LatencyMs: time.Since(start).Milliseconds(), Error: httpsec.RedactSecrets(err.Error())}
	}
	defer resp.Body.Close()

	result := ProbeResult{Status: resp.StatusCode, LatencyMs: time.Since(start).Milliseconds()}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		result.Error = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		return result
	}

	var caps capsResponse
	// Capped like fetchXML below: a caps document is a few KiB in practice, so
	// the same 32 MiB ceiling the feed path uses is generous here, and without
	// it only the client timeout bounded what a hostile host could stream into
	// the decoder (#2357).
	if err := xml.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&caps); err != nil {
		result.Error = fmt.Sprintf("parse caps: %v", err)
		return result
	}

	result.Categories = len(caps.Categories.Categories)
	result.BookSearch = strings.EqualFold(caps.Searching.BookSearch.Available, "yes")
	result.GeneralSearch = strings.EqualFold(caps.Searching.Search.Available, "yes")

	// Run a real test search against the book categories to catch the case
	// where caps succeeds but actual queries return nothing.
	hits, err := c.Search(ctx, "book", bookCategoriesFromCaps(caps))
	if err != nil {
		result.SearchError = err.Error()
	} else {
		result.SearchResults = len(hits)
	}

	return result
}

// bookCategoriesFromCaps extracts 7xxx (ebook) category IDs from a caps
// response. Falls back to [7020] when none are advertised so the test
// search always targets book content.
func bookCategoriesFromCaps(caps capsResponse) []int {
	var out []int
	for _, cat := range caps.Categories.Categories {
		id, err := strconv.Atoi(cat.ID)
		if err != nil {
			continue
		}
		if id/1000 == 7 {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return []int{7020}
	}
	return out
}

func (c *Client) parseResults(items []rssItem) []SearchResult {
	results := make([]SearchResult, 0, len(items))
	for _, item := range items {
		r := SearchResult{
			GUID:    item.GUID.Value,
			Title:   item.Title,
			Size:    item.Enclosure.Length,
			NZBURL:  c.signDownloadURL(item.Enclosure.URL),
			PubDate: item.PubDate,
		}

		// Parse newznab attributes. Matched case-insensitively: the torznab
		// spec is lowercase but trackers/proxies vary, and the sibling caps
		// parser below already lowercases attribute names.
		for _, attr := range item.Attrs {
			switch strings.ToLower(attr.Name) {
			case "size":
				if s, err := strconv.ParseInt(attr.Value, 10, 64); err == nil {
					r.Size = s
				}
			case "grabs":
				if g, err := strconv.Atoi(attr.Value); err == nil {
					r.Grabs = g
				}
			case "category":
				r.Category = attr.Value
				r.Categories = append(r.Categories, attr.Value)
			case "author":
				r.Author = attr.Value
			case "title":
				r.BookTitle = attr.Value
			case "language":
				r.Language = joinLanguage(r.Language, attr.Value)
			case "downloadvolumefactor":
				// Ratio cost of this release (0 = freeleech). Parsed so the
				// per-indexer freeleech-only policy can hold ratio-costing
				// releases for manual approval instead of auto-grabbing them.
				// A malformed value leaves the field nil ("unreported"), which
				// the policy treats as unsafe rather than assuming freeleech.
				if f, err := strconv.ParseFloat(strings.TrimSpace(attr.Value), 64); err == nil {
					r.DownloadVolumeFactor = &f
				}
			case "seeders":
				r.Seeders = parseSwarmCount(attr.Value)
			case "peers":
				r.Peers = parseSwarmCount(attr.Value)
			}
		}

		if r.NZBURL == "" {
			r.NZBURL = c.signDownloadURL(item.Link)
		}

		r.InfoURL = detailURL(item)

		results = append(results, r)
	}
	return results
}

// parseSwarmCount reads a torznab seeders or peers value. A malformed or
// negative value leaves the count unreported (nil) rather than showing it as
// 0, which would read as a dead torrent.
func parseSwarmCount(v string) *int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

// redactedErr flattens err to a string with secrets redacted (the apikey query
// param in particular). Network errors are *url.Error values whose message
// embeds the full request URL — including &apikey=<secret> — so returning them
// raw leaked the indexer key into WARN logs and the (non-admin) search-debug
// response. Flattening also prevents a downstream %w wrap from re-exposing it.
func redactedErr(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(httpsec.RedactSecrets(err.Error()))
}

func (c *Client) getXML(ctx context.Context, rawURL string, target interface{}) error {
	body, err := c.fetchXML(ctx, rawURL)
	if err != nil {
		return err
	}
	return xml.Unmarshal(body, target)
}

// getXMLCached is getXML with the per-indexer query cache in front of the HTTP
// request, so an identical query issued again during the same search sweep
// reuses the first response instead of hitting the indexer a second time
// (#1814). Only search commands use it — see the queryCache doc comment.
func (c *Client) getXMLCached(ctx context.Context, rawURL string, target interface{}) error {
	body, err := c.queries.do(ctx, redactAPIKey(rawURL), func() ([]byte, error) {
		return c.fetchXML(ctx, rawURL)
	})
	if err != nil {
		return err
	}
	return xml.Unmarshal(body, target)
}

// fetchXML performs the request and returns the validated response body,
// translating an indexer-reported <error> document or a non-200 status into an
// error. The caller unmarshals.
func (c *Client) fetchXML(ctx context.Context, rawURL string) ([]byte, error) {
	// The daily query cap is enforced here rather than at the top of the
	// searcher's fan-out because one BookSearch can issue up to twelve requests
	// as it falls through the tier cascade, the transliteration retry and the
	// decomposed (NFD) retry. A check made once per search could therefore
	// overshoot the cap by eleven;
	// checked here it cannot overshoot at all. Requests served from the query
	// cache never reach this function and correctly cost nothing (#2312).
	if b := budgetFrom(ctx); b != nil && !b.Take() {
		return nil, ErrQueryBudgetExhausted
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, redactedErr(err)
	}
	req.Header.Set("User-Agent", useragent.Get())

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, redactedErr(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read indexer response: %w", err)
	}

	// Newznab/Torznab indexers report failures (bad API key, rate limit, site
	// disabled, …) as a top-level <error code="N" description="..."/> element
	// instead of an <rss> feed — on either a 2xx or an error status. Surface
	// the indexer's own code and description rather than leaking the XML
	// decoder's unhelpful "expected element type <rss> but have <error>".
	if nzErr := parseNewznabError(body); nzErr != nil {
		return nil, nzErr
	}

	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 512 {
			snippet = snippet[:512]
		}
		// Typed rather than fmt.Errorf so a rate limit applied at the HTTP
		// layer (Cloudflare 429, error code 1015) reaches IsRateLimitError
		// and the searcher's cooldown the same way a Newznab <error
		// code="500"> does (#2635).
		return nil, &HTTPStatusError{
			Status:     resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
			Snippet:    snippet,
		}
	}

	return body, nil
}

// parseNewznabError returns a non-nil *IndexerError when body is a
// Newznab/Torznab <error> response. It returns nil for any other document —
// including a normal <rss> feed or non-XML content — so callers proceed with
// their usual decoding.
//
// The returned error is a *IndexerError so callers can use IsAuthError /
// IsRateLimitError / IsHardIndexerError to classify the failure and decide
// whether to abort tier fall-through or log differently.
func parseNewznabError(body []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil // not XML, or no start element — let the caller decide
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue // skip the prolog, comments, and whitespace
		}
		if !strings.EqualFold(start.Name.Local, "error") {
			return nil // root is <rss> or something else; not an error response
		}
		var codeStr, desc string
		for _, attr := range start.Attr {
			switch strings.ToLower(attr.Name.Local) {
			case "code":
				codeStr = strings.TrimSpace(attr.Value)
			case "description":
				desc = strings.TrimSpace(attr.Value)
			}
		}
		if codeStr == "" && desc == "" {
			return nil // a bare <error/> tells us nothing actionable
		}
		code, _ := strconv.Atoi(codeStr)
		return &IndexerError{Code: code, Description: desc}
	}
}

func (c *Client) buildURL(command string, params map[string]string) (string, error) {
	u, err := url.Parse(c.baseURL)
	if err != nil {
		return "", fmt.Errorf("invalid indexer URL: %w", err)
	}

	q := u.Query()
	q.Del("t")
	q.Del("q")
	q.Del("cat")
	q.Del("limit")
	q.Del("title")
	q.Del("author")
	q.Del("apikey")

	q.Set("t", command)
	for k, v := range params {
		q.Set(k, v)
	}
	if c.apiKey != "" {
		q.Set("apikey", c.apiKey)
	}

	u.RawQuery = q.Encode()
	return u.String(), nil
}

func normalizeEndpointURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return strings.TrimRight(trimmed, "/")
	}

	p := strings.TrimSpace(u.Path)
	if p == "" || p == "/" {
		u.Path = "/api"
		u.RawPath = ""
		return strings.TrimRight(u.String(), "/")
	}

	normalized := strings.TrimRight(path.Clean(p), "/")
	if normalized == "" || normalized == "." {
		normalized = "/api"
	}
	if !strings.HasPrefix(normalized, "/") {
		normalized = "/" + normalized
	}
	if !strings.Contains(strings.ToLower(normalized), "torznab") && !strings.HasSuffix(strings.ToLower(normalized), "/api") {
		normalized = strings.TrimRight(normalized, "/") + "/api"
	}

	u.Path = normalized
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/")
}

func intSliceToCSV(ints []int) string {
	if len(ints) == 0 {
		return "7020"
	}
	parts := make([]string, len(ints))
	for i, v := range ints {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ",")
}

// joinLanguage collects repeated language attributes (Prowlarr and Jackett
// send one per language) into one comma separated value, without repeats.
func joinLanguage(have, add string) string {
	add = strings.TrimSpace(add)
	switch {
	case add == "":
		return have
	case have == "":
		return add
	}
	for _, v := range strings.Split(have, ", ") {
		if strings.EqualFold(v, add) {
			return have
		}
	}
	return have + ", " + add
}
