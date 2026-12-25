package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/searchruns"
)

// errBulkNotOwned is the sentinel returned by the per-ID bulk helpers when the
// caller does not own the targeted resource under BINDERY_ENFORCE_TENANCY. It
// is surfaced in the per-ID result map with the same opaque "not found" message
// the single-resource handlers use (404 on mismatch), so a non-owner cannot
// distinguish "exists but yours" from "does not exist" and cannot probe for the
// existence of another user's authors/books (#947). When tenancy is off
// auth.CheckOwnership is a no-op, so this is never returned and behaviour is
// unchanged.
var (
	errBulkAuthorNotOwned = fmt.Errorf("author not found")
	errBulkBookNotOwned   = fmt.Errorf("book not found")
	// errBulkBookHasFiles is a skipped "exclude" with expectNoFiles: the
	// book gained a file after the caller decided it was an empty row (#2999).
	errBulkBookHasFiles = fmt.Errorf("book has files; not excluded")
)

// bookHasFilesCode is the bulkItemResult code for errBulkBookHasFiles, so the
// duplicate review can say which rows it skipped.
const bookHasFilesCode = "has_files"

// bulkSearchConcurrency caps how many indexer searches a single bulk
// action can fan out at once. Sized to a small fixed number rather than
// the configured indexer count so a 500-book author "search all" can't
// drown every indexer in one click. Tune in code if real-world indexer
// pools change shape — a setting for one number would be more noise than
// signal.
//
// One slot is not one indexer request: each book runs a multi-tier query
// cascade, a dual-format book runs it once per format, and the searcher
// queries every enabled indexer, so the real request rate is this number
// times a single-digit multiplier. At 8 the bulk fan-out was the outlier
// among the search fan-outs in this codebase — the per-author auto-search
// and series fill both run at 4 and the scheduled wanted loop at 2 — and it
// is the one a user triggers by hand, potentially while a catalogue refresh's
// auto-search is still running. #1814: a 26-book author saturated a single
// indexer and every search after the first minute died on the shared
// deadline. Aligned with its siblings at authorAutoSearchConcurrency.
const bulkSearchConcurrency = authorAutoSearchConcurrency

// searchPaceInterval is the minimum gap between successive indexer-search
// launches in every user- or catalogue-triggered fan-out in this package
// (bulk "search all", per-author auto-search, series fill). The concurrency
// caps bound parallelism; this bounds rate, so a large author or series can't
// burst a rate-limit-free Prowlarr into dropping requests (#1515). Fixed in
// code, like the concurrency caps — one tunable number is more noise than
// signal. The scheduled wanted loop paces itself with the same value
// (scheduler.searchPaceInterval, kept in sync).
//
// A var, not a const, only so tests that assert concurrency behaviour can set
// it to 0 and observe an unpaced fan-out; production never mutates it.
var searchPaceInterval = 3 * time.Second

// BulkHandler handles multi-ID mutation endpoints for authors, books, and
// wanted books. All three endpoints use a per-ID result map with 200 status
// so callers can distinguish partial failures without a second request.
// Rationale for per-ID rather than all-or-nothing: bulk operations routinely
// include stale IDs (page loaded, item deleted, user re-selects); aborting
// the whole batch on one bad ID is more disruptive than reporting it inline.
type BulkHandler struct {
	authors   *db.AuthorRepo
	books     *db.BookRepo
	series    *db.SeriesRepo
	blocklist *db.BlocklistRepo
	searcher  BookSearcher

	// settings is read only to answer one question: is the global
	// autoGrab.enabled switch off, in which case a user initiated "search"
	// action cannot dispatch anything and must say so instead of returning
	// ok:true (#2669). Nil is tolerated and reads as enabled, matching
	// autoGrabEnabled's fail open default everywhere else.
	settings *db.SettingsRepo

	// clients is read only to ask whether any download client is enabled; a
	// "search" with none is refused like one with auto grab off (#4656). Nil
	// reads as "a client exists". See download_client_gate.go.
	clients enabledClientLister

	// refreshAuthor re-reads a single author's metadata from the provider (and
	// resolves the default media type for any newly-discovered books).
	// Injected via WithRefreshFunc so the bulk "refresh" action reuses exactly
	// the same fetch the per-author Refresh handler runs — it fetches metadata
	// but never auto-grabs, and whether it may add books the library doesn't
	// have is the author's monitoring policy's call. Nil when not wired (e.g.
	// in tests that don't exercise refresh), in which case "refresh" is
	// rejected.
	refreshAuthor func(author *models.Author)

	// lifetimeCtx is the process-lifecycle context; cancelled on server
	// shutdown so a bulk-action POST that fans out indexer searches does
	// not leak goroutines (or worse, grab a torrent mid-shutdown) past
	// Server.Shutdown. Falls back to context.Background() when not set;
	// see #846 and the mirroring pattern in recommendations.go.
	lifetimeCtx context.Context

	// runs registers a pollable run for every search a bulk action queues
	// (#3133). Optional; nil queues the searches without ids.
	runs *searchruns.Store

	// refreshesRunning counts "refresh selected" fan-outs still in flight.
	refreshesRunning atomic.Int32
}

func NewBulkHandler(authors *db.AuthorRepo, books *db.BookRepo, blocklist *db.BlocklistRepo, searcher BookSearcher) *BulkHandler {
	return &BulkHandler{authors: authors, books: books, blocklist: blocklist, searcher: searcher}
}

// WithSettingsRepo attaches the settings repository the "search" actions
// consult for the global auto grab switch. Without it the handler assumes the
// switch is on, which is the pre-#2669 behaviour and is what the tests that do
// not care about the switch still get.
func (h *BulkHandler) WithSettingsRepo(settings *db.SettingsRepo) *BulkHandler {
	if settings != nil {
		h.settings = settings
	}
	return h
}

// WithSeriesRepo attaches series lookups used by monitor-mode application.
func (h *BulkHandler) WithSeriesRepo(series *db.SeriesRepo) *BulkHandler {
	if series != nil {
		h.series = series
	}
	return h
}

// WithRefreshFunc attaches the per-author catalogue-refresh callback used by
// the bulk "refresh" action. The callback must fetch metadata only (never
// auto-grab) — wire it to AuthorHandler.RefreshAuthorBooks(author, false,
// defaultMediaType), matching the single-author Refresh endpoint. Refresh, not
// Fetch: the refresh entry point is the one that leaves an author who isn't
// taking new books unchanged instead of inserting their back catalogue
// (#1815). A nil fn is tolerated and ignored; the "refresh" action then
// reports an error per ID.
func (h *BulkHandler) WithRefreshFunc(fn func(author *models.Author)) *BulkHandler {
	if fn != nil {
		h.refreshAuthor = fn
	}
	return h
}

// WithSearchRuns attaches the store that gives each queued book search a run id.
func (h *BulkHandler) WithSearchRuns(runs *searchruns.Store) *BulkHandler {
	h.runs = runs
	return h
}

// WithLifetimeCtx attaches the process-lifecycle context so the bulk-search
// fan-out goroutine is cancelled on shutdown rather than running against
// context.Background(). A nil ctx is tolerated and ignored (the handler then
// falls back to context.Background() at fan-out time). See #846.
func (h *BulkHandler) WithLifetimeCtx(ctx context.Context) *BulkHandler {
	if ctx != nil {
		h.lifetimeCtx = ctx
	}
	return h
}

// bgCtx returns the lifetime context if set, otherwise context.Background().
// Centralised so every spawn site uses the same fallback rule and tests that
// construct a handler without WithLifetimeCtx behave as they did before.
func (h *BulkHandler) bgCtx() context.Context {
	if h.lifetimeCtx != nil {
		return h.lifetimeCtx
	}
	return context.Background()
}

// bulkItemResult is the per-ID result entry in a bulk response.
type bulkItemResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Code is a stable machine readable reason for a non-OK entry, set only
	// where the client is expected to react to the specific cause rather than
	// just show the message. A refused search carries autoGrabDisabledCode
	// (#2669) or noDownloadClientCode (#4656), which the web UI turns into a
	// localised message that names the setting to change; a conditional
	// exclude carries bookHasFilesCode. Omitted for ordinary per-ID failures,
	// whose text is already the whole story.
	Code string `json:"code,omitempty"`
	// Queued is true when this ID handed at least one book to the search
	// pool AND that search will run: a searcher is wired, automatic grabbing
	// is on, and the book still needs a format. The pool runs after the
	// response is written, so ok:true on a search only ever meant
	// "accepted"; queued says a search is on its way. The outcome of each
	// search is in the "book search finished" log line, in History when
	// something was grabbed, and in GET /search/last-debug (#2154).
	//
	// The scheduler's other skip, an unmonitored author (#2742), applies only
	// to automatic origins, and the bulk fan out is tagged OriginBulk, which
	// is not one, so it cannot suppress a search queued here.
	Queued bool `json:"queued,omitempty"`
	// SearchSkipped is set on an ok entry whose action would have searched
	// but will not, naming why: one of the searchSkip* constants. Absent when
	// the action never searches (unmonitor, delete and so on).
	SearchSkipped string `json:"searchSkipped,omitempty"`
	// RunID is set on an entry whose search was queued (#3133). Poll
	// GET /search/runs/{id} for how it ended. Absent when nothing was queued.
	RunID string `json:"runId,omitempty"`
}

// Reasons a bulk action that searches did not queue a search for an ID
// (bulkItemResult.SearchSkipped).
const (
	// searchSkipNoFormatNeeded: every format the book wants is on disk, so
	// SearchAndGrabBook would return before asking any indexer.
	searchSkipNoFormatNeeded = "no_format_needed"
	// searchSkipNothingWanted: an author search found no monitored wanted
	// book that still needs a format.
	searchSkipNothingWanted = "nothing_wanted"
	// searchSkipAutoGrabDisabled: a monitor that made a book searchable while
	// automatic grabbing is off. The monitor itself succeeded, so this is a
	// skip on an ok entry, not the refusal a "search" action gets (#2669).
	searchSkipAutoGrabDisabled = "auto_grab_disabled"
	// searchSkipNoSearcher: no searcher is wired, so nothing can search.
	searchSkipNoSearcher = "no_searcher"
	// searchSkipNoDownloadClient (download_client_gate.go): a monitor that
	// made a book searchable while no download client is enabled (#4656).
)

// bookSearchSkip reports why a search of book would not run, or "" when it
// will. It mirrors the cheap checks scheduler.SearchAndGrabBook makes before
// asking an indexer: a needed format (neededFormats) and the auto grab switch,
// plus whether any download client is enabled to take a grab (#4656).
// It does not look at downloads, so a book whose needed formats all have a
// download in flight still reads as searchable here; SearchAndGrabBook then
// skips it and records the outcome "download in flight" (#4257).
// gate is the request's searchGate code, passed in because it is read once
// per request; callers that already refused on it pass "".
func (h *BulkHandler) bookSearchSkip(book *models.Book, gate string) string {
	switch {
	case h.searcher == nil:
		return searchSkipNoSearcher
	case gate == autoGrabDisabledCode:
		return searchSkipAutoGrabDisabled
	case gate == noDownloadClientCode:
		return searchSkipNoDownloadClient
	case !book.NeedsEbook() && !book.NeedsAudiobook():
		return searchSkipNoFormatNeeded
	}
	return ""
}

// bulkResponse is the envelope returned by all three bulk endpoints.
// Keys are stringified IDs; every requested ID has an entry.
type bulkResponse struct {
	Results map[string]bulkItemResult `json:"results"`
}

// AuthorsBulk handles POST /api/v1/author/bulk.
//
// Supported actions: "monitor", "unmonitor", "delete", "search", "refresh", "set_media_type", "set_monitor_mode".
// "search" fires an async indexer search for every wanted book belonging
// to each requested author and returns ok:true immediately once the work is
// queued (the search outcome is visible in History). It returns ok:false with
// code "auto_grab_disabled" instead when the global auto grab switch is off,
// because nothing would be searched in that case (#2669), and with code
// "no_download_client" when no download client is enabled, because nothing
// found could be grabbed (#4656).
// "refresh" re-reads each author's metadata from the provider (the same fetch
// the per-author Refresh endpoint runs) — it fetches metadata only and never
// auto-grabs, and only adds newly-discovered books for authors whose
// monitoring asks for them (#1815). Like "search" it dispatches under a bounded pool
// after the response and returns ok:true immediately. Used to recover authors
// imported with empty catalogues (e.g. plain-name CSV rows) without clicking
// per-author Refresh one at a time.
// "set_media_type" requires a "mediaType" field ("ebook"|"audiobook"|"both")
// and applies it to every book belonging to each author — the companion
// mass-migration action for the global default.media_type setting.
// "set_monitor_mode" requires a "monitorMode" field ("all"|"future"|"latest"|"none")
// and optionally applies that mode to existing books when
// "applyMonitorModeToExisting" is true. Series mode is intentionally excluded:
// it needs each author's own selected series list.
// "monitor" and "unmonitor" take the same "applyMonitorModeToExisting" flag,
// which rewrites each of the author's books to what the author's monitoring
// now implies. It defaults to false, so the action stays a pure author level
// write unless the caller asks otherwise (#2742).
func (h *BulkHandler) AuthorsBulk(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs                        []int64 `json:"ids"`
		Action                     string  `json:"action"`
		MediaType                  string  `json:"mediaType"`
		MonitorMode                string  `json:"monitorMode"`
		MonitorLatestCount         *int    `json:"monitorLatestCount"`
		ApplyMonitorModeToExisting bool    `json:"applyMonitorModeToExisting"`
		// Optional. Omitted leaves each author's existing value alone, so the
		// bulk action stays additive for callers that predate it (#2065).
		MonitorNewItems *string `json:"monitorNewItems"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(req.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ids required"})
		return
	}

	switch req.Action {
	case "monitor", "unmonitor", "delete", "search", "refresh", "set_media_type", "set_monitor_mode":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action: " + req.Action})
		return
	}
	if req.Action == "refresh" && h.refreshAuthor == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "refresh action not available"})
		return
	}
	if req.Action == "set_media_type" {
		switch req.MediaType {
		case models.MediaTypeEbook, models.MediaTypeAudiobook, models.MediaTypeBoth:
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mediaType must be 'ebook', 'audiobook', or 'both'"})
			return
		}
	}
	if req.Action == "set_monitor_mode" {
		req.MonitorMode = strings.TrimSpace(req.MonitorMode)
		switch req.MonitorMode {
		case models.AuthorMonitorModeAll, models.AuthorMonitorModeFuture, models.AuthorMonitorModeLatest, models.AuthorMonitorModeNone:
		case models.AuthorMonitorModeSeries:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "monitorMode 'series' cannot be set in bulk"})
			return
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "monitorMode must be one of: all, future, latest, none"})
			return
		}
		if req.MonitorMode == models.AuthorMonitorModeLatest && req.MonitorLatestCount == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "monitorLatestCount must be a positive integer"})
			return
		}
		if req.MonitorLatestCount != nil && *req.MonitorLatestCount <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "monitorLatestCount must be a positive integer"})
			return
		}
		if req.MonitorNewItems != nil {
			v := strings.TrimSpace(*req.MonitorNewItems)
			if !models.IsAuthorMonitorNewItemsValid(v) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "monitorNewItems must be 'all' or 'none'"})
				return
			}
			req.MonitorNewItems = &v
		}
	}

	resp := bulkResponse{Results: make(map[string]bulkItemResult, len(req.IDs))}

	// For the "search" action we collect wanted+monitored books across every
	// requested author and dispatch the indexer fan-out under a single bounded
	// pool after the handler returns. This caps a 500-book author (or 50
	// authors with 50 books each) at bulkSearchConcurrency in-flight searches
	// rather than the prior unbounded `go ... per book`.
	var searchTargets []models.Book

	// For the "refresh" action we load each author while the request context
	// is alive, then dispatch the metadata fetch under the same bounded pool
	// as "search" after the handler returns.
	var refreshTargets []*models.Author

	// A "search" that cannot dispatch is refused per ID rather than reported
	// as ok:true (#2669). Decided once for the whole request: the switch is
	// global, so it cannot differ between the authors in one batch.
	// The same holds for the download client check (#4656).
	gate := ""
	if req.Action == "search" {
		gate = h.searchGate(r.Context())
	}
	searchRefused := gate != ""
	// Counted, not the requested id count: only ids the caller actually owns
	// reach the refusal, so a stranger posting a list of ids cannot make the
	// log talk about other people's authors.
	searchesRefused := 0
	defer func() { logSearchRefusal("author bulk search", searchesRefused, gate) }()

	for _, id := range req.IDs {
		key := fmt.Sprintf("%d", id)
		queued := false
		skipped := ""
		switch req.Action {
		case "monitor":
			if err := h.setAuthorMonitored(r.Context(), id, true, req.ApplyMonitorModeToExisting); err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
		case "unmonitor":
			if err := h.setAuthorMonitored(r.Context(), id, false, req.ApplyMonitorModeToExisting); err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
		case "delete":
			// Ownership-gate the delete: load the author first so we can verify
			// the caller owns it before mutating (the repo deletes purely by id).
			author, err := h.authors.GetByID(r.Context(), id)
			if err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
			if author == nil || !auth.CheckWriteOwnership(r.Context(), author.OwnerUserID) {
				resp.Results[key] = bulkItemResult{Error: errBulkAuthorNotOwned.Error()}
				continue
			}
			if held, err := authorHoldsOthersBooks(r.Context(), h.authors, id); err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			} else if held {
				resp.Results[key] = bulkItemResult{Error: errAuthorHoldsOthersBooks.Error()}
				continue
			}
			if err := h.authors.Delete(r.Context(), id); err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
		case "search":
			// Verify ownership before fanning out searches for another user's
			// catalogue. Load the author to read OwnerUserID, then collect its
			// wanted books while the request context is still alive.
			author, err := h.authors.GetByID(r.Context(), id)
			if err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
			if author == nil || !auth.CheckOwnership(r.Context(), author.OwnerUserID) {
				resp.Results[key] = bulkItemResult{Error: errBulkAuthorNotOwned.Error()}
				continue
			}
			// Ownership first, so a non-owner still gets the opaque
			// "not found" and cannot learn the author exists from a
			// refusal that only an owner should be able to trigger.
			if searchRefused {
				resp.Results[key] = searchRefusalResult(gate)
				searchesRefused++
				continue
			}
			books, err := h.books.ListByAuthor(r.Context(), id)
			if err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
			// A shared author holds other accounts' books too; queue searches
			// only for the ones this caller may act on.
			books = writableBooks(r.Context(), books)
			// searchRefused already returned above, so the gate is open.
			for i := range books {
				b := books[i]
				if b.Status == models.BookStatusWanted && b.Monitored && h.bookSearchSkip(&b, "") == "" {
					searchTargets = append(searchTargets, b)
					queued = true
				}
			}
			if !queued {
				skipped = searchSkipNothingWanted
				if h.searcher == nil {
					skipped = searchSkipNoSearcher
				}
			}
		case "refresh":
			// Load the author now (request context alive); collect for the
			// bounded post-response metadata fetch.
			author, err := h.authors.GetByID(r.Context(), id)
			if err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
			if author == nil || !auth.CheckWriteOwnership(r.Context(), author.OwnerUserID) {
				resp.Results[key] = bulkItemResult{Error: errBulkAuthorNotOwned.Error()}
				continue
			}
			refreshTargets = append(refreshTargets, author)
		case "set_media_type":
			if err := h.setAuthorBooksMediaType(r.Context(), id, req.MediaType); err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
		case "set_monitor_mode":
			if err := h.setAuthorMonitorMode(r.Context(), id, req.MonitorMode, req.MonitorLatestCount, req.MonitorNewItems, req.ApplyMonitorModeToExisting); err != nil {
				resp.Results[key] = bulkItemResult{Error: err.Error()}
				continue
			}
		}
		resp.Results[key] = bulkItemResult{OK: true, Queued: queued, SearchSkipped: skipped}
	}

	if len(searchTargets) > 0 && h.searcher != nil {
		h.fanOutSearches(searchTargets, nil)
	}
	if len(refreshTargets) > 0 && h.refreshAuthor != nil {
		h.fanOutRefreshes(refreshTargets)
	}

	writeJSON(w, http.StatusOK, resp)
}

// fanOutRefreshes dispatches per-author catalogue refreshes under the same
// bounded pool as fanOutSearches so a bulk refresh of many authors can't spawn
// one goroutine per author. Each call fetches metadata only (never auto-grabs)
// via the injected refreshAuthor callback. Runs on the process-lifecycle
// context so the HTTP response isn't blocked on provider round-trips and a
// shutdown cancels in-flight fetches. Fire-and-forget by design.
func (h *BulkHandler) fanOutRefreshes(authors []*models.Author) {
	if h.refreshAuthor == nil || len(authors) == 0 {
		return
	}
	bgCtx := h.bgCtx()
	h.refreshesRunning.Add(1)
	go func() {
		defer h.refreshesRunning.Add(-1)
		concurrency.RunBounded(bgCtx, authors, bulkSearchConcurrency, func(_ context.Context, a *models.Author) {
			h.refreshAuthor(a)
		})
	}()
}

// RefreshRunning reports whether a "refresh selected" fan-out is still
// running. Scheduled discovery stops its pass while one is, since it runs
// the same sync (#2236).
func (h *BulkHandler) RefreshRunning() bool {
	return h.refreshesRunning.Load() > 0
}

// queueSearch adds book to the books a bulk request will search and registers
// its run, returning the run id ("" when no store is wired). A book named twice
// in one request is queued once: runIDs holds every book already queued, with
// its id, so the second mention returns that id and adds nothing, and two
// searches never record into one run (#3133).
//
// A book with no owner is open to every user under tenancy, so its run
// belongs to the user who asked for the search; otherwise nobody but an admin
// could read it back.
func (h *BulkHandler) queueSearch(ctx context.Context, targets *[]models.Book, runIDs map[int64]string, book models.Book) string {
	if id, queued := runIDs[book.ID]; queued {
		return id
	}
	owner := book.OwnerUserID
	if owner == 0 {
		owner = auth.UserIDFromContext(ctx)
	}
	id := h.runs.Start(owner, book.ID, string(indexer.OriginBulk))
	runIDs[book.ID] = id
	*targets = append(*targets, book)
	return id
}

// fanOutSearches dispatches per-book indexer searches under a bounded pool
// so a single bulk action can't spawn one goroutine per book. The pool
// runs on the process-lifecycle context (see WithLifetimeCtx, falling back
// to context.Background()), so the HTTP response is not blocked on
// indexer round-trips and a server shutdown cancels in-flight searches
// rather than letting them grab torrents mid-shutdown. The bulk endpoint
// is fire-and-forget for searches by design (results show up in History).
func (h *BulkHandler) fanOutSearches(books []models.Book, runIDs map[int64]string) {
	if h.searcher == nil || len(books) == 0 {
		return
	}
	bgCtx := h.bgCtx()
	go concurrency.RunBoundedPaced(bgCtx, books, bulkSearchConcurrency, searchPaceInterval, func(ctx context.Context, b models.Book) {
		h.searcher.SearchAndGrabBook(indexer.WithSearchOrigin(searchruns.WithRunID(ctx, runIDs[b.ID]), indexer.OriginBulk), b)
	})
}

// BooksBulk handles POST /api/v1/book/bulk.
//
// Supported actions: "monitor", "unmonitor", "delete", "search", "set_media_type", "exclude", "unexclude".
// For "set_media_type" the body must also include "mediaType":
// "ebook"|"audiobook"|"both".
// "exclude" sets the book's excluded flag to true so it disappears from author
// lists and is blocked from re-import on the next OL sync — mirrors the
// single-book PUT /book/:id/exclude path but skips the toggle semantics
// (bulk callers say which way they want it). "unexclude" clears the flag, so
// a selection from the Excluded view can be put back in one request (#3454).
//
// "expectNoFiles": true makes "exclude" conditional (#2999): a book that has
// any file by the time the request runs is skipped with code "has_files"
// instead of excluded. The duplicate review sends it with the empty rows it
// showed, so a row imported after the page loaded is never excluded on the
// strength of a stale "no files". The check and the write are one statement.
func (h *BulkHandler) BooksBulk(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs           []int64 `json:"ids"`
		Action        string  `json:"action"`
		MediaType     string  `json:"mediaType"`
		ExpectNoFiles bool    `json:"expectNoFiles"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(req.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ids required"})
		return
	}

	switch req.Action {
	case "monitor", "unmonitor", "delete", "search", "set_media_type", "exclude", "unexclude":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action: " + req.Action})
		return
	}
	// 'both' is accepted here for the same reason AuthorsBulk accepts it: a book
	// owned in both formats is a first-class media type, and rejecting it left
	// the Books bulk bar able to set either format but never the pair, so a
	// batch correction had to be done one book at a time (#2066).
	if req.Action == "set_media_type" {
		switch req.MediaType {
		case models.MediaTypeEbook, models.MediaTypeAudiobook, models.MediaTypeBoth:
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mediaType must be 'ebook', 'audiobook', or 'both'"})
			return
		}
	}

	resp := bulkResponse{Results: make(map[string]bulkItemResult, len(req.IDs))}

	var searchTargets []models.Book
	runIDs := map[int64]string{}

	// Same refusal as the author and wanted bulk paths: the multi-select
	// Search on the author page and the book page's Automatic search post here
	// (#2669, #4656). A monitor asks too, for the search it may start.
	gate := ""
	if req.Action == "search" || req.Action == "monitor" {
		gate = h.searchGate(r.Context())
	}
	searchRefused := req.Action == "search" && gate != ""
	searchesRefused := 0
	defer func() { logSearchRefusal("book bulk search", searchesRefused, gate) }()

	for _, id := range req.IDs {
		key := fmt.Sprintf("%d", id)
		queued := false
		runID := ""
		skipped := ""
		var opErr error
		switch req.Action {
		case "monitor":
			// Monitoring a book that was already wanted is the moment it
			// becomes eligible to grab, so it earns the same immediate search
			// the PATCH path fires (#2722).
			var book *models.Book
			var becameSearchable bool
			book, becameSearchable, opErr = h.setBookMonitored(r.Context(), id, true)
			if opErr == nil && becameSearchable && book != nil {
				if skipped = h.bookSearchSkip(book, gate); skipped == "" {
					runID = h.queueSearch(r.Context(), &searchTargets, runIDs, *book)
					queued = true
				}
			}
		case "unmonitor":
			_, _, opErr = h.setBookMonitored(r.Context(), id, false)
		case "delete":
			opErr = h.deleteBook(r.Context(), id)
		case "search":
			book, err := h.books.GetByID(r.Context(), id)
			// The write check, like every other action here: a search queues a
			// grab whose download inherits the book's owner, so a book the
			// caller may not change (another user's, or shared with no owner
			// under tenancy) is not theirs to search either.
			if err != nil || book == nil || !auth.CheckWriteOwnership(r.Context(), book.OwnerUserID) {
				resp.Results[key] = bulkItemResult{Error: errBulkBookNotOwned.Error()}
				continue
			}
			if searchRefused {
				resp.Results[key] = searchRefusalResult(gate)
				searchesRefused++
				continue
			}
			// searchRefused already returned above, so the gate is open.
			if skipped = h.bookSearchSkip(book, ""); skipped == "" {
				runID = h.queueSearch(r.Context(), &searchTargets, runIDs, *book)
				queued = true
			}
		case "set_media_type":
			opErr = h.setBookMediaType(r.Context(), id, req.MediaType)
		case "exclude":
			if req.ExpectNoFiles {
				opErr = h.excludeBookIfNoFiles(r.Context(), id)
			} else {
				opErr = h.setBookExcluded(r.Context(), id, true)
			}
		case "unexclude":
			opErr = h.setBookExcluded(r.Context(), id, false)
		}
		if errors.Is(opErr, errBulkBookHasFiles) {
			resp.Results[key] = bulkItemResult{Error: opErr.Error(), Code: bookHasFilesCode}
			continue
		}
		if opErr != nil {
			resp.Results[key] = bulkItemResult{Error: opErr.Error()}
			continue
		}
		resp.Results[key] = bulkItemResult{OK: true, Queued: queued, SearchSkipped: skipped, RunID: runID}
	}

	if len(searchTargets) > 0 && h.searcher != nil {
		h.fanOutSearches(searchTargets, runIDs)
	}

	writeJSON(w, http.StatusOK, resp)
}

// WantedBulk handles POST /api/v1/wanted/bulk.
//
// Supported actions: "search", "unmonitor", "blocklist".
// "blocklist" marks the book as unmonitored with status "skipped" so it
// disappears from the Wanted page and is not auto-searched again.
func (h *BulkHandler) WantedBulk(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []int64 `json:"ids"`
		Action string  `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(req.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ids required"})
		return
	}

	switch req.Action {
	case "search", "unmonitor", "blocklist":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action: " + req.Action})
		return
	}

	resp := bulkResponse{Results: make(map[string]bulkItemResult, len(req.IDs))}

	var searchTargets []models.Book
	runIDs := map[int64]string{}

	// The search action needs the full book for each id. Fetch them in one
	// query instead of a GetByID per id — GetByID runs the book CTE (which
	// aggregates the whole book_files table twice) for a single row, so a
	// 500-id bulk search was ~500 of those. A nil map (query error) makes every
	// lookup miss, which yields the same not-owned result the per-id path did.
	var booksByID map[int64]*models.Book
	gate := ""
	searchesRefused := 0
	defer func() { logSearchRefusal("wanted bulk search", searchesRefused, gate) }()
	if req.Action == "search" {
		booksByID, _ = h.books.GetByIDs(r.Context(), req.IDs)
		// Refuse rather than accept work that the auto grab switch, or the
		// lack of any download client, will throw away in a goroutine the
		// user never sees (#2669, #4656).
		gate = h.searchGate(r.Context())
	}
	searchRefused := gate != ""

	for _, id := range req.IDs {
		key := fmt.Sprintf("%d", id)
		queued := false
		runID := ""
		skipped := ""
		var opErr error
		switch req.Action {
		case "search":
			book := booksByID[id]
			// Same write check as the book bulk search and every other action.
			if book == nil || !auth.CheckWriteOwnership(r.Context(), book.OwnerUserID) {
				resp.Results[key] = bulkItemResult{Error: errBulkBookNotOwned.Error()}
				continue
			}
			if searchRefused {
				resp.Results[key] = searchRefusalResult(gate)
				searchesRefused++
				continue
			}
			// searchRefused already returned above, so the gate is open.
			if skipped = h.bookSearchSkip(book, ""); skipped == "" {
				runID = h.queueSearch(r.Context(), &searchTargets, runIDs, *book)
				queued = true
			}
		case "unmonitor":
			_, _, opErr = h.setBookMonitored(r.Context(), id, false)
		case "blocklist":
			opErr = h.skipBook(r.Context(), id)
		}
		if opErr != nil {
			resp.Results[key] = bulkItemResult{Error: opErr.Error()}
			continue
		}
		resp.Results[key] = bulkItemResult{OK: true, Queued: queued, SearchSkipped: skipped, RunID: runID}
	}

	if len(searchTargets) > 0 && h.searcher != nil {
		h.fanOutSearches(searchTargets, runIDs)
	}

	writeJSON(w, http.StatusOK, resp)
}

// --- helpers -----------------------------------------------------------------

func (h *BulkHandler) setAuthorMonitored(ctx context.Context, id int64, monitored, applyExisting bool) error {
	author, err := h.authors.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if author == nil || !auth.CheckWriteOwnership(ctx, author.OwnerUserID) {
		return errBulkAuthorNotOwned
	}
	author.Monitored = monitored
	if err := h.authors.Update(ctx, author); err != nil {
		return err
	}
	// Optional cascade, off by default (#2742). Until this existed the bulk
	// unmonitor had no cascade at all, so a user who turned off 200 authors on
	// the Authors page was left with every one of their books still monitored
	// and no bulk way to change that. The single author path already offers
	// the same choice behind the same unticked box, so this closes the gap
	// rather than changing what the action does by default.
	if !applyExisting {
		return nil
	}
	return applyMonitorModeToExistingBooks(ctx, h.books, h.authors, h.series, author)
}

// setAuthorMonitorMode writes the author's monitor mode and, when the caller
// supplied one, its monitor-new-items policy.
//
// The two are deliberately independent fields, not one derived from the other.
// MonitorMode decides which books get monitored; MonitorNewItems decides
// whether a refresh may create rows for books it has just discovered
// (authorAcceptsDiscoveredBooks). Mode "none" with new items allowed is the
// supported "list the whole catalogue, monitor none of it" setup that #1290's
// Hardcover-list authors rely on, so setting mode alone must not imply either
// value for the other field. Before #2065 the bulk path had no way to write
// MonitorNewItems at all, which is why a library-wide "None" still pulled in
// back-catalogues on the next refresh.
func (h *BulkHandler) setAuthorMonitorMode(ctx context.Context, id int64, mode string, latestCount *int, newItems *string, applyExisting bool) error {
	author, err := h.authors.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if author == nil || !auth.CheckWriteOwnership(ctx, author.OwnerUserID) {
		return errBulkAuthorNotOwned
	}

	author.MonitorMode = mode
	if mode == models.AuthorMonitorModeLatest {
		if latestCount == nil || *latestCount <= 0 {
			return fmt.Errorf("monitorLatestCount must be a positive integer")
		}
		author.MonitorLatestCount = *latestCount
	}
	if newItems != nil {
		// Already validated at the request boundary for the only current
		// caller; kept so a future one can't write an unvalidated value.
		if !models.IsAuthorMonitorNewItemsValid(*newItems) {
			return fmt.Errorf("monitorNewItems must be 'all' or 'none'")
		}
		author.MonitorNewItems = *newItems
	}
	if err := h.authors.Update(ctx, author); err != nil {
		return err
	}
	if applyExisting {
		if err := applyMonitorModeToExistingBooks(ctx, h.books, h.authors, h.series, author); err != nil {
			return err
		}
	}
	return nil
}

// deleteBook removes a book after a Tier-1 ownership check, mirroring the
// single-book BookHandler.Delete guard. Without this the bulk delete path
// deleted purely by id (BookRepo.Delete is `DELETE FROM books WHERE id=?`),
// letting a non-admin user cascade-delete another tenant's books under
// BINDERY_ENFORCE_TENANCY.
func (h *BulkHandler) deleteBook(ctx context.Context, id int64) error {
	book, err := h.books.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if book == nil || !auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
		return errBulkBookNotOwned
	}
	return h.books.Delete(ctx, id)
}

// setBookMonitored writes the monitored flag and reports whether that write
// moved the book into the wanted-and-monitored state, along with the updated
// book so the caller can queue the one immediate search the transition earns
// (#2722). The book is returned rather than re-read so the monitor action stays
// a single fetch.
func (h *BulkHandler) setBookMonitored(ctx context.Context, id int64, monitored bool) (*models.Book, bool, error) {
	book, err := h.books.GetByID(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if book == nil || !auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
		return nil, false, errBulkBookNotOwned
	}
	prevStatus, prevMonitored := book.Status, book.Monitored
	book.Monitored = monitored
	if err := h.books.Update(ctx, book); err != nil {
		return nil, false, err
	}
	return book, book.BecameSearchable(prevStatus, prevMonitored), nil
}

// setBookExcluded flags a book as excluded so it is hidden from author/book
// lists and skipped on subsequent OL refreshes. Unlike the toggle endpoint
// at PUT /book/:id/exclude, this sets the flag to the value asked for, so a
// bulk call is the same when repeated; the repo handles the timestamp update.
func (h *BulkHandler) setBookExcluded(ctx context.Context, id int64, excluded bool) error {
	book, err := h.books.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if book == nil || !auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
		return errBulkBookNotOwned
	}
	return h.books.SetExcluded(ctx, id, excluded)
}

// excludeBookIfNoFiles is the expectNoFiles form of setBookExcluded: the
// same ownership check, then an exclusion that only lands while the book has
// no file (db.BookRepo.ExcludeIfNoFiles).
func (h *BulkHandler) excludeBookIfNoFiles(ctx context.Context, id int64) error {
	book, err := h.books.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if book == nil || !auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
		return errBulkBookNotOwned
	}
	excluded, err := h.books.ExcludeIfNoFiles(ctx, id)
	if err != nil {
		return err
	}
	if !excluded {
		return errBulkBookHasFiles
	}
	return nil
}

func (h *BulkHandler) setBookMediaType(ctx context.Context, id int64, mediaType string) error {
	book, err := h.books.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if book == nil || !auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
		return errBulkBookNotOwned
	}
	book.MediaType = mediaType
	reevaluateBookStatus(book)
	return h.books.Update(ctx, book)
}

// reevaluateBookStatus recomputes the wanted/imported boundary after a
// media-type change so the book lands on the right list: switching a book
// from 'ebook' to 'audiobook' when only the ebook is on disk must flip it
// back to 'wanted' so it reappears on the Wanted page (and vice versa when
// a file already satisfies the new type). Only 'skipped' is left alone,
// because it encodes a user decision we don't want to override.
//
// A book with a grab already in flight is indistinguishable here: it is
// 'wanted' like any other unsatisfied book, since download progress is
// tracked in the downloads table and never on books.status (#2374). The
// media-type change is the reason to search again anyway, so flipping it
// back to 'wanted' is the right answer even mid-download.
//
// The rule itself now lives on models.Book so the callers that widen a book
// outside this package can apply it too (#1634).
func reevaluateBookStatus(b *models.Book) {
	b.ReevaluateStatus()
}

// setAuthorBooksMediaType applies the given media type to every book in an
// author's catalogue. Used by the Authors page bulk action so a user
// switching their whole library from ebook to audiobook (or vice versa)
// doesn't have to touch each book individually. The author must exist;
// books already carrying the target value are still rewritten (cheap no-op
// update rather than a dedicated WHERE clause so callers don't have to
// understand SQLite semantics).
func (h *BulkHandler) setAuthorBooksMediaType(ctx context.Context, authorID int64, mediaType string) error {
	author, err := h.authors.GetByID(ctx, authorID)
	if err != nil {
		return err
	}
	if author == nil || !auth.CheckWriteOwnership(ctx, author.OwnerUserID) {
		return errBulkAuthorNotOwned
	}
	books, err := h.books.ListByAuthor(ctx, authorID)
	if err != nil {
		return fmt.Errorf("list books: %w", err)
	}
	// Skip books the caller may not write (other accounts' and unowned ones
	// under tenancy) rather than failing the whole call.
	books = writableBooks(ctx, books)
	for i := range books {
		if books[i].MediaType == mediaType {
			continue
		}
		books[i].MediaType = mediaType
		reevaluateBookStatus(&books[i])
		if err := h.books.Update(ctx, &books[i]); err != nil {
			return fmt.Errorf("update book %d: %w", books[i].ID, err)
		}
	}
	return nil
}

// skipBook marks a wanted book as unmonitored and skipped so it is removed
// from the Wanted list and not auto-searched again. Equivalent to the
// per-book Sonarr "mark as unmonitored" workflow when the user has no
// interest in acquiring the title.
func (h *BulkHandler) skipBook(ctx context.Context, id int64) error {
	book, err := h.books.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if book == nil || !auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
		return errBulkBookNotOwned
	}
	book.Monitored = false
	book.Status = models.BookStatusSkipped
	return h.books.Update(ctx, book)
}
