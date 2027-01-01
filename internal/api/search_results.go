package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// SearchResultRegistry remembers the releases the interactive search endpoints
// returned, keyed by GUID, with the download URL exactly as the indexer gave
// it: before any redaction, credentials included.
//
// It does two jobs. First, a grab from an account that is not an admin is held
// to a release Bindery itself found. POST /queue/grab used to send whatever
// download URL the request carried; Bindery fetches that URL itself for the
// usenet clients, signNZBURL attaches the stored indexer key to any URL on a
// configured indexer's host, and the first bytes of a body that is not an NZB
// come back in the error. Together that let any user role account read an
// indexer's or Prowlarr's own API with the admin's key, or read any HTTP
// service on the LAN. A user account grabs from the search results the server
// handed it, so that is all it may grab.
//
// Second, a grab of a recorded release never depends on the URL the client
// posts back, whoever the caller is. The recorded URL, indexer, protocol,
// title and size replace the posted ones for admins and API key callers too,
// so search responses can drop every secret from the URL (an indexer apikey, a
// Jackett key, a tracker passkey) and the grab still sends the real values.
// Only an API key grab of a GUID the registry does not hold (a restart, an
// eviction, a result older than the TTL, or a release found elsewhere) falls
// back to the posted URL; anyone else is told to search again. See
// callerMayPostDownloadURL.
//
// Entries are keyed by the GUID as the search response shows it (registryKey):
// the raw GUID with every credential stripped and, when that changed it, a
// digest of the raw GUID so releases that differ only in a credential stay
// apart (#4827). A torznab GUID is often the download URL itself, so the
// response redacts it, and the grab posts that shown form back. The entry keeps the raw GUID, and apply puts
// it back on the request so the download row, its de-duplication and the
// blocklist see the same GUID a scheduler grab would store.
//
// Entries are keyed by GUID alone. The searcher already de-duplicates results
// by GUID, and whichever search recorded an entry last, the URL in it is one an
// indexer returned, which is the property that matters. The registry is in
// memory and never leaves the process: lookup is only read by the grab
// handler, and grab() redacts the record it returns. A restart empties it and
// a user re-runs the search, which is the same thing they would do after the
// results page went stale.
type SearchResultRegistry struct {
	mu      sync.Mutex
	entries map[string]searchRelease
	// marks holds, per owner, the stage that dropped a release in that
	// owner's latest search. See filteredStage.
	marks map[filteredMarkKey]filteredMark
	// order lists insertions oldest first so the cap evicts the oldest entry.
	// Re-recording a GUID appends a new record and leaves the old one behind;
	// a record whose seq no longer matches its entry is skipped and dropped.
	order []searchReleaseRecord
	seq   uint64
	ttl   time.Duration
	max   int
	now   func() time.Time
}

// searchRelease is what a non-admin grab takes from the server rather than
// from the request.
type searchRelease struct {
	GUID      string // raw, as the indexer returned it: may carry credentials
	NZBURL    string // raw, as the indexer returned it: may carry credentials
	Title     string
	Size      int64
	IndexerID int64
	Protocol  string

	seq uint64
	at  time.Time
}

type searchReleaseRecord struct {
	guid string
	seq  uint64
}

const (
	// searchResultTTL is how long a returned result stays grabbable. A results
	// page can sit open for a long time before someone clicks Grab, and an
	// expired entry costs the user a re-search, so this is generous.
	searchResultTTL = 24 * time.Hour
	// searchResultMax caps the registry. An entry is a few hundred bytes, so
	// the cap holds it to a few megabytes on a busy multi-user install, and it
	// is far above what one person's open result pages hold.
	searchResultMax = 20000
)

// NewSearchResultRegistry returns an empty registry. main.go hands the same
// one to the IndexerHandler, which records results, and the QueueHandler,
// which checks grabs against them.
func NewSearchResultRegistry() *SearchResultRegistry {
	return &SearchResultRegistry{
		entries: make(map[string]searchRelease),
		ttl:     searchResultTTL,
		max:     searchResultMax,
		now:     time.Now,
	}
}

// remember records results with their raw download URLs, so callers pass the
// results before redacting them for the response. Results with no GUID are
// skipped: a grab needs one. A nil registry records nothing. owner is the user
// who ran the search; recording a release as kept clears that owner's
// Filtered mark for it and nobody else's.
func (r *SearchResultRegistry) remember(owner int64, results []newznab.SearchResult) {
	r.record(owner, results, nil)
}

// rememberFiltered is remember for the releases a search dropped. Each carries
// the stage that dropped it as a mark kept per owner, so that owner's grab of
// it counts as a manual grab from Filtered
// (bindery_grabs_from_filtered_total) and no other user's search can change
// what it sees.
func (r *SearchResultRegistry) rememberFiltered(owner int64, dropped []indexer.DroppedRelease) {
	if len(dropped) == 0 {
		return
	}
	results := make([]newznab.SearchResult, len(dropped))
	stages := make([]string, len(dropped))
	for i, d := range dropped {
		results[i], stages[i] = d.Result, d.Stage
	}
	r.record(owner, results, stages)
}

// filteredMarkKey names one owner's view of one release.
type filteredMarkKey struct {
	owner int64
	guid  string
}

type filteredMark struct {
	stage string
	at    time.Time
}

// filteredStage returns the stage that dropped guid in owner's latest search
// that returned it, or "" when that search kept it, owner never searched it,
// or the mark expired. The release data (URL, title) stays one entry per GUID,
// because it is whatever an indexer returned; only the verdict is per owner.
// It is per owner, not per search: two tabs of one user searching the same
// release still share a mark, and the later search wins. A forced regrab of
// a release grabbed before from Filtered counts again.
func (r *SearchResultRegistry) filteredStage(owner int64, guid string) string {
	if r == nil || guid == "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.marks[filteredMarkKey{owner, registryKey(guid)}]
	if !ok || r.now().Sub(m.at) > r.ttl {
		return ""
	}
	return m.stage
}

// record stores results; stages, when not nil, holds the dropping stage of
// each result at the same index.
func (r *SearchResultRegistry) record(owner int64, results []newznab.SearchResult, stages []string) {
	if r == nil || len(results) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for i, res := range results {
		if res.GUID == "" {
			continue
		}
		var indexerID int64 // 0 for a result no indexer produced (Soulseek); apply maps it back to nil
		if res.IndexerID != nil {
			indexerID = *res.IndexerID
		}
		key := registryKey(res.GUID)
		r.seq++
		r.entries[key] = searchRelease{
			GUID:      res.GUID,
			NZBURL:    res.NZBURL,
			Title:     res.Title,
			Size:      res.Size,
			IndexerID: indexerID,
			Protocol:  res.Protocol,
			seq:       r.seq,
			at:        now,
		}
		r.order = append(r.order, searchReleaseRecord{guid: key, seq: r.seq})
		if stages != nil {
			if r.marks == nil {
				r.marks = make(map[filteredMarkKey]filteredMark)
			}
			r.marks[filteredMarkKey{owner, key}] = filteredMark{stage: stages[i], at: now}
		} else {
			delete(r.marks, filteredMarkKey{owner, key})
		}
	}
	r.trimLocked(now)
	r.trimMarksLocked(now)
}

// trimMarksLocked bounds the Filtered marks: expired ones go first and, if the
// map is still over the cap, all of them. Losing marks can only miss a count,
// never add one, and a search adds at most maxFilteredReleases, so the reset is
// rare.
func (r *SearchResultRegistry) trimMarksLocked(now time.Time) {
	if len(r.marks) <= r.max {
		return
	}
	for k, m := range r.marks {
		if now.Sub(m.at) > r.ttl {
			delete(r.marks, k)
		}
	}
	if len(r.marks) > r.max {
		r.marks = make(map[filteredMarkKey]filteredMark)
	}
}

// trimLocked drops expired entries and, past the cap, the oldest ones. Both
// leave from the front of order, which is oldest first. Stale records left by
// re-recorded GUIDs are compacted away once they outnumber the live ones.
func (r *SearchResultRegistry) trimLocked(now time.Time) {
	for len(r.order) > 0 {
		front := r.order[0]
		e, ok := r.entries[front.guid]
		switch {
		case !ok || e.seq != front.seq:
			// Stale record: the GUID was re-recorded or already removed.
		case len(r.entries) > r.max || now.Sub(e.at) > r.ttl:
			delete(r.entries, front.guid)
		default:
			// The oldest live entry is fresh and within the cap.
			if len(r.order) > 2*len(r.entries)+64 {
				r.compactLocked()
			}
			return
		}
		r.order = r.order[1:]
	}
}

// compactLocked rebuilds order from the records that still name their entry.
func (r *SearchResultRegistry) compactLocked() {
	kept := make([]searchReleaseRecord, 0, len(r.entries))
	for _, rec := range r.order {
		if e, ok := r.entries[rec.guid]; ok && e.seq == rec.seq {
			kept = append(kept, rec)
		}
	}
	r.order = kept
}

// lookup returns the release recorded for guid, if one was recorded within the
// TTL. A nil registry knows no releases, so a QueueHandler with none attached
// refuses every non-admin grab rather than trusting the posted URL, and admin
// grabs use the posted URL as they always did.
func (r *SearchResultRegistry) lookup(guid string) (searchRelease, bool) {
	if r == nil || guid == "" {
		return searchRelease{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[registryKey(guid)]
	if !ok || r.now().Sub(e.at) > r.ttl {
		return searchRelease{}, false
	}
	return e, true
}

// apply replaces the release fields of req with the recorded ones. BookID and
// MediaType stay the caller's: they say where the release goes, not what it
// is, and grab() checks the book's ownership.
func (e searchRelease) apply(req *grabRequest) {
	req.GUID = e.GUID
	req.NZBURL = e.NZBURL
	req.Title = e.Title
	req.Size = e.Size
	req.Protocol = e.Protocol

	req.IndexerID = nil
	if e.IndexerID != 0 {
		id := e.IndexerID
		req.IndexerID = &id
	}
}

// callerMayPostDownloadURL reports whether a grab of a GUID the registry does
// not hold may use the download URL the request carries. True only for a
// verified API key, which external tools use with the raw URLs they hold, and
// for a context with no identity at all, which only code outside the auth
// middleware builds (CheckOwnership treats that the same way).
//
// Everyone else, admin sessions included, grabs only what a search returned.
// A user account must not make Bindery fetch a URL of its choosing, and a
// browser admin posts back what a search response showed: with its
// credentials stripped, so the grab would go out without its Jackett key or
// passkey and store a redacted GUID.
func callerMayPostDownloadURL(ctx context.Context) bool {
	if auth.AuthedViaAPIKey(ctx) {
		return true
	}
	return auth.UserRoleFromContext(ctx) == "" && auth.UserIDFromContext(ctx) == 0
}

// WithSearchResults attaches the registry non-admin grabs are checked against.
func (h *QueueHandler) WithSearchResults(reg *SearchResultRegistry) *QueueHandler {
	h.searchResults = reg
	return h
}

// WithSearchResults attaches the registry the interactive search endpoints
// record their results in.
func (h *IndexerHandler) WithSearchResults(reg *SearchResultRegistry) *IndexerHandler {
	h.searchResults = reg
	return h
}

// releaseKeyMarker separates a redacted GUID from the digest registryKey adds
// to it. A fragment is never sent to a server, so the shown GUID stays a valid
// URL, and it contains no character an indexer GUID is likely to end with.
const releaseKeyMarker = "#bindery-"

// releaseKeySecret keys the digest registryKey appends. The raw GUID holds
// credentials, so an unkeyed hash of it would let anyone who sees the digest
// test guesses for a weak secret offline. The key is random per process and
// never leaves it. Restarting invalidates the shown digests, which costs
// nothing: the registry and its Filtered marks are in memory with a TTL and
// die with the process, so a digest from before a restart has no entry anyway.
var releaseKeySecret = func() []byte {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic("search results: crypto/rand failed: " + err.Error())
	}
	return k
}()

// releaseDigest is the first 16 hex digits of HMAC-SHA256 of guid.
func releaseDigest(guid string) string {
	m := hmac.New(sha256.New, releaseKeySecret)
	m.Write([]byte(guid))
	return hex.EncodeToString(m.Sum(nil)[:8])
}

// registryKey is the GUID as a search response shows it. A GUID with no
// credential in it is shown as it is. A GUID that redaction changes is shown
// redacted plus a keyed digest of the raw GUID, because redaction can leave two
// releases with one string: a torznab feed whose GUIDs differ only by a
// `token` parameter (#4827) collapses to one redacted URL, and a grab keyed on
// that URL downloaded a different release than the one picked.
//
// The function is idempotent on its own output: a grab posting the shown GUID
// gets the key it was shown, and one posting the raw GUID (an API client that
// read it from the indexer) gets the same key. Input already ending in the
// marker and a digest is taken as shown output only when the part before the
// marker has nothing left to redact; otherwise a feed could put the marker in
// a GUID and have its credentials returned as they are. The bare redacted URL
// of a credential bearing GUID is no longer a key; a client that strips the
// digest is told to search again.
func registryKey(guid string) string {
	if i := strings.LastIndex(guid, releaseKeyMarker); i >= 0 && isReleaseDigest(guid[i+len(releaseKeyMarker):]) {
		if prefix := guid[:i]; newznab.RedactDownloadURL(prefix) == prefix {
			return guid
		}
	}
	redacted := newznab.RedactDownloadURL(guid)
	if redacted == guid {
		return guid
	}
	return redacted + releaseKeyMarker + releaseDigest(guid)
}

// isReleaseDigest reports whether s is the 16 lower case hex digit digest
// registryKey appends.
func isReleaseDigest(s string) bool {
	if len(s) != 16 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// redactSearchResult strips every credential from the URL-shaped fields of a
// search result before it goes into a response: the download URL, the GUID
// (torznab feeds often use the download URL as the GUID) and the detail link.
// The registry must record the result first; see SearchResultRegistry.
func redactSearchResult(res *newznab.SearchResult) {
	res.NZBURL = newznab.RedactDownloadURL(res.NZBURL)
	redactedGUID := newznab.RedactDownloadURL(res.GUID)
	res.InfoURL = redactInfoURL(res.InfoURL, res.NZBURL, redactedGUID)
	// The GUID the client sees carries the digest that keeps it distinct from
	// another release whose redacted form is the same. See registryKey.
	res.GUID = registryKey(res.GUID)
}

// redactInfoURL strips credentials from a detail link for a response. The
// link is clicked, so its path is kept (newznab.RedactInfoURL), unless it is
// the download link itself (a torznab item with no enclosure) or the GUID (a
// permalink GUID, often the download link too). Those are shown redacted with
// the path rule elsewhere in the same response, so the info link gets the
// same treatment rather than showing what they hide. redacted holds the
// download URL and GUID already run through newznab.RedactDownloadURL; the
// comparison is on redacted forms, so a download URL the client signed with
// an apikey still matches.
func redactInfoURL(info string, redacted ...string) string {
	if info == "" {
		return info
	}
	full := newznab.RedactDownloadURL(info)
	for _, r := range redacted {
		if r != "" && full == r {
			return full
		}
	}
	return newznab.RedactInfoURL(info)
}
