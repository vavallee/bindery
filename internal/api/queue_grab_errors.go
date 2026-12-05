package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader/nethint"
	"github.com/vavallee/bindery/internal/models"
)

var errAlreadyGrabbed = errors.New("already grabbed")

// errSoulseekGrabInvalid marks a Soulseek grab whose address names nothing
// Bindery will ask slskd for: damaged, too many files, too large, or a path
// that climbs out of its folder. Refused before any download row exists.
var errSoulseekGrabInvalid = errors.New("invalid Soulseek download")

// errNoDownloadClient marks a grab or retry that no enabled download client
// can take. It is a setup problem the user can fix, so the handlers answer 400
// with the actionable text and a code the web app keys on, never a 502.
var errNoDownloadClient = errors.New("no enabled download client configured")

// noClientError is the actionable "no enabled download client" message
// (see noProtocolClientError). Its text names the protocol and the clients the
// user does have, and it matches errNoDownloadClient through errors.Is.
type noClientError struct{ msg string }

func (e *noClientError) Error() string { return e.msg }
func (e *noClientError) Unwrap() error { return errNoDownloadClient }

// errSendFailed marks a release the download client refused or could not be
// reached for. The text of the underlying failure comes from the client, so it
// stays in the log, the download row and the history; the API answers with
// sendFailedMessage.
var errSendFailed = errors.New("failed to send to downloader")

// sendFailedMessage is what a client is told when errSendFailed happens.
const sendFailedMessage = "failed to send the release to the download client"

// sendError carries the download client's own failure for the logs and the
// download row. Error() keeps the full text; only errSendFailed is matched by
// errors.Is, so callers branch on the kind without relaying the cause.
type sendError struct {
	cause error
	// pin is set when the client was the indexer's pinned one (#3080), so the
	// failure can say no other client was tried.
	pin *pinTarget
}

// pinTarget names the indexer and the client of a pinned grab.
type pinTarget struct{ indexer, client string }

func (e *sendError) Error() string   { return errSendFailed.Error() + ": " + e.cause.Error() }
func (e *sendError) Unwrap() []error { return []error{errSendFailed, e.cause} }

// sendFailedText is sendFailedMessage plus Bindery's own hint when the cause is
// a network failure (refused, timed out, unknown container name). The hint is
// fixed text chosen by the class of failure, so it names no host and no URL,
// and it is what tells a user the client is down, not that the release is bad.
func sendFailedText(ctx context.Context, err error) string {
	text := sendFailedMessage + nethint.ForErr(err)
	var se *sendError
	if errors.As(err, &se) && se.pin != nil {
		if isAdminCtx(ctx) {
			text += fmt.Sprintf(". Indexer %q is pinned to download client %q, so no other client was tried", se.pin.indexer, se.pin.client)
		} else {
			text += fmt.Sprintf(". Indexer %q is pinned to one download client, so no other client was tried", se.pin.indexer)
		}
	}
	return text
}

// isAdminCtx reports whether the request is an admin's. Auth disabled and API
// key callers are stamped admin by the auth middleware.
func isAdminCtx(ctx context.Context) bool {
	return auth.UserRoleFromContext(ctx) == "admin"
}

// codeIndexerClientUnavailable is the code on the 400 for a grab whose
// indexer's pinned download client cannot take it (#3080). It is not
// codeNoDownloadClient on purpose: that code drives a "go add a client" setup
// nudge, which would be wrong when clients exist and the pin is the problem.
const codeIndexerClientUnavailable = "indexer_client_unavailable"

// pinnedMessage renders a pin failure for the caller's role.
func pinnedMessage(ctx context.Context, perr *db.PinnedClientError) string {
	return perr.Message(isAdminCtx(ctx))
}

func isNoEligibleMediaTypeError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "no enabled ") && strings.Contains(message, " download client is eligible for")
}

// writeGrabError answers an error from grab or resendRelease. A missing client
// is a setup problem the user can fix (400, with a code the web app keys on);
// a refused or unreachable client is a generic 502, since the text comes from
// the client; anything else is a storage fault and a generic 500.
func writeGrabError(w http.ResponseWriter, r *http.Request, err error) {
	var perr *db.PinnedClientError
	var aerr *ambiguousPinError
	switch {
	case errors.As(err, &aerr):
		slog.Warn("grab: the release could not be tied to one indexer and a matching indexer is pinned", "method", r.Method, "path", r.URL.Path, "error", aerr.Error())
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": aerr.Message(isAdminCtx(r.Context())), "code": codeIndexerClientUnavailable})
	case errors.As(err, &perr):
		slog.Warn("grab: the indexer's pinned download client cannot take the release", "method", r.Method, "path", r.URL.Path, "error", perr.Error())
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": pinnedMessage(r.Context(), perr), "code": codeIndexerClientUnavailable})
	case errors.Is(err, errNoDownloadClient):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": codeNoDownloadClient})
	case isNoEligibleMediaTypeError(err):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, errSendFailed):
		slog.Warn("grab: download client did not take the release", "method", r.Method, "path", r.URL.Path, "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": sendFailedText(r.Context(), err)})
	default:
		writeServerError(w, r, err)
	}
}

// codeNoDownloadClient is the machine readable code on a "no download client"
// 400, matched by isNoDownloadClientError in web/src/api/core.ts.
const codeNoDownloadClient = "no_download_client"

// queueItemMessage is the per row message of a bulk queue response, which the
// page shows verbatim. It follows the single-item routes: the messages the
// handlers already treat as safe (a conflict, a missing book, no client) pass
// through, a send failure is generic, and a storage fault is logged and
// replaced.
func queueItemMessage(ctx context.Context, err error) string {
	var perr *db.PinnedClientError
	var aerr *ambiguousPinError
	switch {
	case errors.As(err, &aerr):
		return aerr.Message(isAdminCtx(ctx))
	case errors.As(err, &perr):
		return pinnedMessage(ctx, perr)
	case errors.Is(err, errNoDownloadClient), errors.Is(err, errAlreadyGrabbed),
		errors.Is(err, errSoulseekGrabInvalid), errors.Is(err, errRetryNotResendable), errors.Is(err, errGrabBookNotFound),
		isNoEligibleMediaTypeError(err):
		return err.Error()
	case errors.Is(err, errSendFailed):
		slog.Warn("bulk queue item: download client did not take the release", "error", err)
		return sendFailedText(ctx, err)
	default:
		slog.Error("bulk queue item failed", "error", err)
		return "internal server error"
	}
}

// errRegrabForceable marks an "already grabbed" refusal the caller may
// override by sending the grab again with force set (#2289). It is only ever
// joined to errAlreadyGrabbed, never returned alone, and only for the caller's
// own imported row: see forceRegrabbable.
var errRegrabForceable = errors.New("grab it anyway to download it again")

// forceRegrabbable reports whether a grab that sets force may reuse d even
// though regrabbable refuses it (#2289).
//
// Only an imported row qualifies. Its download finished and its import ran,
// so nothing is in flight that a re-grab could race or duplicate, and what
// the refusal protects is the user fetching a book twice by accident. That is
// the user's call to make, and before this the only ways to make it were to
// delete the book or to delete the torrent in the download client, which on
// a ratio tracked private tracker throws away the seeding history. The
// reporter's release had been marked imported with no usable files, and
// every Grab answered "already imported".
//
// Every other blocking state is live work (grabbed, downloading, completed,
// importing) or work the scanner or an external tool still owns
// (importFailed, importExternal, importHeld), and force does not open those.
//
// The row is reused in place, exactly as a dead row is. Nothing is removed
// from the download client and no file is touched: the earlier import's
// files stay with the book, and the history table keeps its record.
func forceRegrabbable(d *models.Download) bool {
	return d != nil && d.Status == models.StateImported
}

// foreignRowGrabbedDetail is the reason given when the release's download row
// belongs to another user under tenancy. It says no more than that: the row's
// state, book and history are that user's.
const foreignRowGrabbedDetail = "another user already has this release in their queue"

// errGrabBookNotFound is returned when the book a grab names does not exist or
// belongs to another user or is shared with no owner (for a caller who may not
// change it). The handlers answer 404 for both, as the book
// handlers do, so a caller cannot tell the two apart.
var errGrabBookNotFound = errors.New("book not found")

// grabBookSharedError is returned instead of errGrabBookNotFound when the book
// is visible to the caller and only the write check fails: a shared book with
// no owner. The status stays 404, but hiding why helps nobody, since the
// caller can already see the book. It matches errGrabBookNotFound with
// errors.Is so every handler that maps that sentinel still maps this one.
type grabBookSharedError struct{}

func (grabBookSharedError) Error() string {
	return "That book is shared, so only an admin can grab for it."
}
func (grabBookSharedError) Is(target error) bool { return target == errGrabBookNotFound }

// errReleaseNotSearched refuses a grab of a release no recent search returned,
// from any caller but an API key. See SearchResultRegistry.
var errReleaseNotSearched = errors.New("this search result has expired, search again")

// regrabbableState reports whether an existing download row for the same GUID
// may be reused by a fresh grab of that release.
//
// Only DEAD rows qualify. A download that is grabbed, downloading, importing or
// already imported is live work, and re-grabbing it would either duplicate the
// torrent or throw away a successful import — that is what the "already
// grabbed" 409 exists to prevent.
//
// StateImportBlocked qualifies alongside StateFailed (#1955). Blocked is
// terminal to every automatic path: the retry budget is spent, the poller will
// never revisit the row, and the release stays on the book forever. Refusing
// the re-grab left the reporter with a search result they could not act on —
// they had deleted the audiobook from the UI, so the files the blocked download
// pointed at were gone, and every Grab click answered "already grabbed" with no
// way forward from that screen. The queue's Retry import remains the way to
// re-run the ORIGINAL files; this is the way to fetch them again.
//
// StateImportFailed deliberately does NOT qualify: the scanner is still working
// through its retry budget on that row, and a re-grab would race it.
//
// The state alone never makes an imported row re-grabbable. The one imported
// row that is, an import whose book has since been deleted, depends on more
// than the state and is decided by orphanedImport (#2289).
//
// The predicate itself is models.DownloadState.IsDeadForRegrab, shared with
// the scheduler's auto grab since #2710.
func regrabbableState(s models.DownloadState) bool {
	return s.IsDeadForRegrab()
}

// regrabbable is the gate grab applies to an existing download row for the
// same GUID: the row may be reused when its state is dead (regrabbableState)
// or when it is an orphaned import (orphanedImport).
//
// It is models.Download.BlocksRegrab negated, which is what the scheduler's
// auto grab gates on; the two are spelled out separately here only because
// each half carries the reasoning for its own case.
func regrabbable(d *models.Download) bool {
	return regrabbableState(d.Status) || orphanedImport(d)
}

// orphanedImport reports whether d finished importing into a book that has
// since been deleted (#2289).
//
// downloads.book_id is ON DELETE SET NULL (migration 007), so deleting a book
// detaches its download rows and leaves them in place. An imported row then
// outlives the book it imported into, still holding the GUID and still
// reporting imported, and every later grab of that release answered "already
// imported" for a book that no longer existed. Nothing automatic ever moves it
// on: the pollers skip imported rows whether or not the torrent is still in
// the client, which is why removing the torrent from qBittorrent did not
// release it either.
//
// What the imported state normally guards is "you already have this book", and
// with the book gone it guards nothing. Deciding at the check, rather than
// rewriting the row when a book is deleted, covers every way a book goes away
// (the book page, an author deletion cascading through the books FK, bulk
// delete, import rollbacks) and the rows already orphaned on existing installs,
// with no migration. The row is left exactly as it was until a grab actually
// claims it through RetryFailed, and nothing is sent to the download client
// until then.
//
// A NULL book_id alone is not enough. An in-flight row can legitimately have no
// book, since the free-text search grabs without one and the importer matches
// it later, and that is still live work.
//
// The predicate itself is models.Download.IsOrphanedImport, shared with the
// scheduler's auto grab. Keep it in sync with the SQL guards in
// db.DownloadRepo.RetryFailed and RetryDeadForAutoGrab.
func orphanedImport(d *models.Download) bool {
	return d.IsOrphanedImport()
}

// alreadyGrabbedDetail explains why a re-grab was refused and what to do
// instead. It is appended to the bare "already grabbed" sentinel and reaches
// the user verbatim — the search page renders the API error string.
//
// The bare sentinel was the entire message the reporter of #1955 got back, on a
// screen that shows no queue state, so "already grabbed" read as a bug rather
// than as a pointer at a queue row they could act on.
func alreadyGrabbedDetail(status models.DownloadState) string {
	switch status {
	case models.StateImported:
		return "this release has already been imported"
	case models.StateImportFailed:
		// Deliberately does not say "wait": the scanner does keep retrying, but
		// the user gets an action either way. A download whose files never turn
		// up is blocked (and so re-grabbable) within importSkipLimit poll
		// cycles rather than sitting here indefinitely.
		return "its import failed and the scanner is still retrying it — use Retry import on the Queue page, or remove the queue entry to grab it again"
	case models.StateImportExternal, models.StateImportHeld:
		return "it is waiting to be picked up by your external import tool — see the Queue page"
	default:
		return fmt.Sprintf("it is already in the queue (%s) — see the Queue page", status)
	}
}
