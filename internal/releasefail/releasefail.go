// Package releasefail decides what a failed torrent grab says about the
// release (#4111).
//
// A failed download row is re-sent after models.DeadRegrabCooldown, and the
// only automatic blocklist writers used to be the stall path and the usenet
// content failures (#3024). A torrent that failed at grab time or never
// reached the client was retried every cooldown for ever. This package
// separates the failures that are a property of the release from the ones that
// are a property of the indexer or of Bindery's side of the wire, counts the
// first kind per release, and blocklists a release once it has failed
// EscalateAfter times in a row.
//
// There is no counter column. A failure is written to history as a
// downloadFailed event carrying the release GUID and a class, and the count is
// the run of those events since the release last imported, inside Window, at
// least MinSpacing apart (see HistoryRepo.ReleaseFailureRun), and, when a 5xx
// is among them, spanning at least MinSpan.
// Deleting history only resets a counter, which errs towards retrying.
package releasefail

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// Class says whose fault a failure looks like.
type Class string

const (
	// ClassLocal is a fault on Bindery's side of the wire or one the message
	// cannot attribute: the client is unreachable, a timeout, a rejected
	// credential. It says nothing about the release and is never counted.
	ClassLocal Class = "local"
	// ClassIndexer is the indexer refusing the fetch of the release's link
	// with HTTP 429 or a "disabled till" ban. A quota and a dead link look the
	// same from here, so it is never counted: it only makes Bindery leave that
	// indexer alone for a while.
	ClassIndexer Class = "indexer"
	// ClassServerError is the indexer answering the release's link with an
	// origin failure (500, 502, 503, 504, 520 to 527) and no ban notice or
	// Retry-After. Prowlarr answers a rate limit or a ban with 429
	// and a failed fetch of the release from the tracker with 500, so a lone
	// release that keeps answering 5xx while its indexer serves others is
	// evidence about the release. It pauses the indexer like ClassIndexer on
	// every occurrence, so the first one only backs off, and it counts under
	// the same conditions as ClassRelease (see Assess).
	ClassServerError Class = "serverError"
	// ClassRelease is the link being gone: the indexer answered 404 or 410.
	// It counts only while the indexer is otherwise serving (see Assess).
	ClassRelease Class = "release"
	// ClassNeverArrived is a grab reported as sent that the client has no
	// record of, repeatedly.
	ClassNeverArrived Class = "neverArrived"
	// ClassClientError is the client reporting the torrent as errored. For
	// qBittorrent that state is usually a disk fault (an unwritable save path
	// or a full disk), which is the host and not the release, and a full disk
	// would blocklist every release in turn. It is recorded in history and
	// never counted.
	ClassClientError Class = "clientError"
	// ClassClientRemoved is a download the client had listed and later no
	// longer had: a person cancelled it in the client, the client dropped it,
	// or it was wiped. It says nothing about the release and is never counted.
	ClassClientRemoved Class = "clientRemoved"
	// ClassIndexerWide is a failure that was not counted because it is not
	// evidence about this release: the indexer has no id, other releases from
	// it failed too, or it served nothing else.
	ClassIndexerWide Class = "indexerWide"
)

// Counts reports whether failures of this class count towards a blocklist.
func (c Class) Counts() bool {
	switch c {
	case ClassRelease, ClassServerError, ClassNeverArrived:
		return true
	}
	return false
}

// CountedClasses is every class that counts, for the history query.
var CountedClasses = []string{
	string(ClassRelease), string(ClassServerError), string(ClassNeverArrived),
}

// failureClasses are the classes whose events on an indexer say the indexer
// had a bad moment, which is what makes another release's failure there
// indexer wide evidence.
var failureClasses = []string{
	string(ClassIndexer), string(ClassIndexerWide), string(ClassRelease), string(ClassServerError),
	string(ClassNeverArrived),
}

const (
	// EscalateAfter is how many consecutive counted failures of one release
	// blocklist it. One failure is a blip, two can be a bad hour, three
	// spaced a cooldown apart is the release. A run with a 5xx in it also has
	// to span MinSpan.
	EscalateAfter = 3
	// Window bounds how far back failures count, so a release that failed
	// twice last month is not one failure from a ban.
	Window = 7 * 24 * time.Hour
	// DefaultIndexerBackoff is how long an indexer is left alone after a
	// transient failure that carried no time of its own.
	DefaultIndexerBackoff = time.Hour
	// MinSpacing is the least time between two counted failures of one
	// release. A burst of manual searches or sweeps cannot reach the threshold.
	MinSpacing = time.Hour
	// MinSpan is the least time between the first and the last of the counted
	// failures that blocklist a release when any of them is a 5xx. A flapping
	// tracker can fail one release three times in a day while a retry runs
	// every 6 hours, and a blocklist entry has no expiry and applies to every
	// owner, so a 5xx run must cover a full day. A run of only 404, 410 or
	// never-arrived failures is not held to it.
	MinSpan = 24 * time.Hour
	// IndexerWideWindow is how far back another release's failure from the
	// same indexer counts as evidence that the indexer, not this release, is
	// at fault.
	IndexerWideWindow = 24 * time.Hour
	// MaxIndexerBackoff caps a time the indexer asked for.
	MaxIndexerBackoff = 24 * time.Hour
	// MinIndexerBackoff floors a time the indexer asked for.
	MinIndexerBackoff = 5 * time.Minute
)

// SendFailure is what a failed SendDownload says.
type SendFailure struct {
	Class Class
	// Detail is a short phrase naming the class and the HTTP status. It is
	// built here, never copied from the error, which can carry a URL with an
	// API key or the client's address.
	Detail string
	// RetryAt is when the indexer said it would take requests again, zero if
	// it did not say.
	RetryAt time.Time
}

var (
	// indexerStatusRe reads the status, and the Retry-After header value when
	// torrentfetch put it in the prefix ("indexer returned HTTP 503
	// (Retry-After: 3600): body"). The leftmost match is the prefix, which
	// precedes any body text, so a body cannot supply or hide the marker.
	indexerStatusRe = regexp.MustCompile(`indexer returned HTTP (\d{3})(?: \(Retry-After: ([^)]{0,64})\))?`)
	disabledTillRe  = regexp.MustCompile(`(?i)disabled till (\d{1,2}/\d{1,2}/\d{4} \d{1,2}:\d{2}:\d{2})`)
)

// ClassifySend reads the error text of a failed SendDownload. Only the
// indexer fetch the torrent adapters make ("indexer returned HTTP N") is
// attributed away from Bindery: an HTTP error from the download client itself
// has the same digits and means something else.
func ClassifySend(msg string, now time.Time) SendFailure {
	status := 0
	hasRetryAfter, retryAfter := false, ""
	if m := indexerStatusRe.FindStringSubmatch(msg); m != nil {
		status, _ = strconv.Atoi(m[1])
		hasRetryAfter = strings.Contains(m[0], "(Retry-After:")
		retryAfter = m[2]
	}
	disabled := disabledTillRe.FindStringSubmatch(msg)
	switch {
	case status == 429 || (status != 0 && disabled != nil):
		// An indexer failure, below.
	case status >= 500 && originFailure(status) && !hasRetryAfter:
		return SendFailure{
			Class:  ClassServerError,
			Detail: fmt.Sprintf("indexer HTTP %d fetching the release", status),
		}
	case status >= 500:
		// A 5xx that says when to come back (Retry-After) is the tracker rate
		// limiting or in maintenance, the same evidence as a 429, and a 5xx
		// that does not point at the origin failing (501, 505, 511, ...) says
		// nothing about this release. Both only pause the indexer.
	case status == 404 || status == 410:
		return SendFailure{
			Class:  ClassRelease,
			Detail: fmt.Sprintf("the indexer no longer serves the release (HTTP %d)", status),
		}
	case status == 0 && disabled != nil && strings.Contains(strings.ToLower(msg), "fetch torrent"):
		// The ban notice without a status code.
	default:
		return SendFailure{Class: ClassLocal, Detail: "the download client could not take the release"}
	}
	f := SendFailure{Class: ClassIndexer, Detail: "indexer disabled after recent failures"}
	if status != 0 {
		f.Detail = fmt.Sprintf("indexer HTTP %d", status)
	}
	f.RetryAt = parseRetryAt(retryAfter, disabled, now)
	return f
}

// originFailure reports whether a 5xx status says the origin behind the
// indexer failed to serve the release: 500, 502, 503, 504 and Cloudflare's
// 520 to 527. 501, 505 and 511 describe the request or the network in
// between, not the release, so they are never counted.
func originFailure(status int) bool {
	switch status {
	case 500, 502, 503, 504:
		return true
	}
	return status >= 520 && status <= 527
}

// parseRetryAt reads when an indexer failure says to come back, defensively:
// anything unparsable or in the past yields the zero time and the caller's
// default. retryAfter is the Retry-After header value torrentfetch carried in
// the error prefix (seconds or an HTTP date); body text is never read for it.
// "disabled till" is read as UTC because the indexer does not name a zone; if
// the real zone is ahead the time is early, and MinIndexerBackoff keeps
// Bindery from retrying right away.
func parseRetryAt(retryAfter string, disabled []string, now time.Time) time.Time {
	if disabled != nil {
		if t, err := time.Parse("1/2/2006 15:04:05", disabled[1]); err == nil && t.After(now) {
			return t
		}
	}
	retryAfter = strings.TrimSpace(retryAfter)
	if secs, err := strconv.Atoi(retryAfter); err == nil {
		if secs > 0 && secs <= 10000000 {
			return now.Add(time.Duration(secs) * time.Second)
		}
		return time.Time{}
	}
	if t, err := http.ParseTime(retryAfter); err == nil && t.After(now) {
		return t
	}
	return time.Time{}
}

// IndexerBackoffUntil is when Bindery may use the indexer again after f, or
// the zero time when f is not an indexer failure. A time the indexer gave is
// honoured between MinIndexerBackoff and MaxIndexerBackoff.
func IndexerBackoffUntil(f SendFailure, now time.Time) time.Time {
	if f.Class != ClassIndexer && f.Class != ClassServerError {
		return time.Time{}
	}
	until := now.Add(DefaultIndexerBackoff)
	if !f.RetryAt.IsZero() {
		until = f.RetryAt
		if floor := now.Add(MinIndexerBackoff); until.Before(floor) {
			until = floor
		}
		if ceil := now.Add(MaxIndexerBackoff); until.After(ceil) {
			until = ceil
		}
	}
	return until
}

// Verdict is the escalation decision for one failure.
type Verdict struct {
	// Count is how many counted failures the release has, this one included
	// when it counts.
	Count int
	// Block is true when the release should now be blocklisted.
	Block bool
	// Class is the class to store on the history event: the one asked for,
	// or ClassIndexerWide when the failure is not evidence about the release.
	Class Class
	// OtherReleasesFailing is true when other releases from the same indexer
	// failed in the last IndexerWideWindow: the burst the caller answers by
	// pausing the indexer.
	OtherReleasesFailing bool
}

// Assess decides what the failure about to be recorded for dl means. Call it
// before writing the history event, store Verdict.Class on it, and say on it
// whether the release was blocklisted.
//
// Only a 404 or 410, a 5xx without a ban notice and a torrent that never
// reached the client can count, and only as evidence about the release. When
// in doubt it does not count, because a blocklist entry has no expiry and
// applies to every owner:
//   - a download with no indexer id never counts;
//   - it does not count when another release from the same indexer failed in
//     the last IndexerWideWindow (the indexer is misrouted, moved or down);
//   - it does not count unless the indexer sent another release to a client
//     since this release last failed (or in the last IndexerWideWindow for the
//     first failure): an indexer that serves nothing else proves nothing;
//   - one inside MinSpacing of the last counted failure is recorded but adds
//     nothing (see HistoryRepo.ReleaseFailureRun);
//   - when any counted failure of the run is a 5xx, the first and the last
//     must be at least MinSpan apart, whatever the count.
//
// A history error counts as no failure: it fails towards a retry.
func Assess(ctx context.Context, history *db.HistoryRepo, dl *models.Download, class Class, now time.Time) Verdict {
	v := Verdict{Class: class}
	if !class.Counts() || history == nil || strings.TrimSpace(dl.GUID) == "" {
		return v
	}
	wide := Verdict{Class: ClassIndexerWide}
	if dl.IndexerID == nil || *dl.IndexerID == 0 {
		return wide
	}
	n, err := history.IndexerFailuresElsewhere(ctx, *dl.IndexerID, dl.GUID, failureClasses, now.Add(-IndexerWideWindow))
	if err != nil {
		slog.Warn("could not look for indexer wide failures", "guid", dl.GUID, "error", err)
		return wide
	}
	if n > 0 {
		wide.OtherReleasesFailing = true
		return wide
	}
	run, err := history.ReleaseFailureRun(ctx, dl.GUID, dl.Title, dl.BookID, now.Add(-Window),
		CountedClasses, string(ClassNeverArrived), string(ClassServerError), MinSpacing)
	prior, last, first, pending, hasServerError := run.Count, run.Last, run.First, run.Pending, run.MarkSeen
	if err != nil {
		slog.Warn("could not count prior failures of a release", "guid", dl.GUID, "error", err)
		return wide
	}
	if pending && class != ClassNeverArrived {
		prior, last, first, hasServerError = 0, time.Time{}, time.Time{}, false
	}
	servedSince := now.Add(-IndexerWideWindow)
	if !last.IsZero() {
		servedSince = last
	}
	served, err := history.IndexerServedElsewhere(ctx, *dl.IndexerID, dl.GUID, servedSince)
	if err != nil {
		slog.Warn("could not check that the indexer is serving", "guid", dl.GUID, "error", err)
	}
	if !served {
		v.Class = ClassIndexerWide
		v.Count = prior
		return v
	}
	v.Count = prior
	if last.IsZero() || now.Sub(last) >= MinSpacing {
		v.Count = prior + 1
	}
	v.Block = v.Count >= EscalateAfter
	if v.Block && (hasServerError || class == ClassServerError) {
		// A run with a 5xx in it must span MinSpan, so a flapping tracker
		// cannot blocklist a good release inside a day. A run of only 404,
		// 410 and never-arrived failures is not held to it.
		if first.IsZero() || now.Sub(first) < MinSpan {
			v.Block = false
		}
	}
	return v
}

// Reason is the blocklist reason for a verdict. It names the class and the
// count, and holds nothing taken from an error.
func Reason(detail string, count int) string {
	return fmt.Sprintf("downloadFailed: %s, failed %d times in a row", detail, count)
}

// blocklistMu makes the check and the insert in Blocklist one step. Both
// writers (the scheduler and the importer's poller) live in this process, so a
// mutex is enough to keep two failures of one release from adding two rows.
var blocklistMu sync.Mutex

// Blocklist adds dl's release to the blocklist for every book, unless a
// release scoped entry already blocks it. Blocklist matching is global by
// design (migration 049), as for the usenet content failures (#3024), so an
// entry written for one owner's download blocks the release for every owner.
func Blocklist(ctx context.Context, blocklist *db.BlocklistRepo, dl *models.Download, reason string) {
	if blocklist == nil || strings.TrimSpace(dl.GUID) == "" {
		return
	}
	blocklistMu.Lock()
	defer blocklistMu.Unlock()
	if blocked, err := blocklist.BlocksBook(ctx, dl.GUID, nil); err == nil && blocked {
		return
	}
	entry := &models.BlocklistEntry{
		BookID:    dl.BookID,
		GUID:      dl.GUID,
		Title:     dl.Title,
		IndexerID: dl.IndexerID,
		Reason:    reason,
		Scope:     models.BlocklistScopeRelease,
	}
	if err := blocklist.Create(ctx, entry); err != nil {
		slog.Warn("could not blocklist a repeatedly failing release; it may be grabbed again",
			"guid", dl.GUID, "title", dl.Title, "error", err)
		return
	}
	slog.Warn("blocklisted a release that keeps failing", "guid", dl.GUID, "title", dl.Title, "reason", reason)
}
