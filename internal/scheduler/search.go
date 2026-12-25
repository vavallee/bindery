package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/searchruns"
)

// searchBookWithOutcomes runs the search, reporting per-indexer outcomes when
// the searcher can supply them, and the full audit trail when there is a
// debug log to record it in.
func (s *Scheduler) searchBookWithOutcomes(ctx context.Context, idxs []models.Indexer, crit indexer.MatchCriteria) ([]newznab.SearchResult, []indexer.IndexerDebug, *indexer.SearchDebug) {
	if ds, ok := s.searcher.(debugSearcher); ok && s.debugLog != nil {
		results, dbg := ds.SearchBookWithDebug(ctx, idxs, crit)
		if dbg == nil {
			return results, nil, nil
		}
		// Dropped releases are for the interactive search's "filtered"
		// section (#2334); an automatic search never acts on them, and the
		// debug log should not hold their raw URLs.
		dbg.Dropped = nil
		return results, dbg.Indexers, dbg
	}
	if os, ok := s.searcher.(outcomeSearcher); ok {
		results, outcomes := os.SearchBookWithOutcomes(ctx, idxs, crit)
		return results, outcomes, nil
	}
	return s.searcher.SearchBook(ctx, idxs, crit), nil, nil
}

// SearchAndGrabBook performs an immediate indexer search for a wanted book and
// auto-grabs the top result. For dual-format books (media_type='both') it fires
// independent searches for whichever formats still lack a file on disk.
// It is the same logic the 12-hour wanted-scan uses, promoted so on-add and
// status-transition hooks can trigger a search without waiting for the next run.
//
// When ctx carries a run id (searchruns.WithRunID), the run is marked running
// here and finished on the way out, whatever path the search takes. A caller
// with no run id registers nothing: nobody holds an id to poll it by, and a
// background sweep would push the runs people are polling out of the bounded
// store.
//
// A search that reached an indexer stamps the book as searched, the same stamp
// the wanted sweep writes, so the sweep does not open its next run by repeating
// a search an add or a Search button just made (see noteAutoSearched).
func (s *Scheduler) SearchAndGrabBook(ctx context.Context, book models.Book) {
	if runID := searchruns.RunIDFrom(ctx); runID != "" {
		s.searchRuns.Running(runID)
		defer s.searchRuns.Finish(runID)
	}
	// A format that already has a download in flight (including one handed to
	// an external importer that no scan has reconciled yet) is not searched
	// again, the same filter the wanted sweep applies. Without it a second
	// click on Search or Monitor grabbed a different release for the format
	// (#4257). An explicit grab from the release list does not come through
	// here and still overrides.
	formats, skip := formatsNotInFlight(&book, s.inFlightFormatsByBook(ctx)[book.ID])
	if len(formats) == 0 && len(neededFormats(&book)) > 0 {
		slog.Info("search skipped: "+skip, "book_id", book.ID, "title", book.Title)
		s.searchRuns.Record(searchruns.RunIDFrom(ctx), searchruns.Result{Outcome: OutcomeInFlight})
		return
	}
	if s.searchAndGrabFormats(ctx, book, formats, nil) {
		s.noteAutoSearched(ctx, book)
	}
}

// noteAutoSearched stamps the book with the time an automatic search for it
// last reached an indexer (books.last_auto_search_at, migration 139). The
// wanted sweep orders its queue by that stamp, never searched first and then
// least recently searched, which is what lets a sweep that an indexer's daily
// query cap or a restart ended early carry on from where it stopped. Before the
// stamp existed every sweep started from the head of the title order, so a
// capped sweep searched the same head every run and never reached the rest.
//
// What stamps: the sweep, and every other search and grab through
// SearchAndGrabBook (a book being added, the Search buttons, series fill, the
// stalled download re-search), because each runs the search the sweep would.
// What does not: the interactive release list, which grabs nothing; the
// upgrade branch, whose books are not on the wanted list and which keeps its
// own cooldown; and any search no indexer was asked for (see
// searchAndGrabFormats). A failed write costs the book one early repeat and
// is only logged.
func (s *Scheduler) noteAutoSearched(ctx context.Context, book models.Book) {
	if s.books == nil || book.ID == 0 {
		return
	}
	if err := s.books.MarkAutoSearched(ctx, book.ID, time.Now()); err != nil {
		slog.Warn("failed to record the automatic search time; the book keeps its place in the wanted queue",
			"book_id", book.ID, "error", err)
	}
}

// OutcomeInFlight is the search run outcome for a book skipped because every
// format it needs already has a download in flight, such as a hand-off to an
// external importer that no library scan has reconciled yet.
const OutcomeInFlight = "download in flight"

// OutcomeNoClientForProtocol is the search run outcome when the indexers
// returned releases but no enabled download client takes their protocol, for
// example usenet releases with only a torrent client enabled. The book page
// reads it back from the run to say why nothing was grabbed (#4656).
const OutcomeNoClientForProtocol = "no download client for protocol"

// OutcomeNoClientForMediaType is the search run outcome when a client takes
// the releases' protocol but none is enabled for the book's format (Enabled
// for books or Enabled for audiobooks off). Read back like the one above.
const OutcomeNoClientForMediaType = "no eligible download client for media type"

// neededFormats returns the media types a book still wants and does not have
// on disk, ebook first. It is the whole-book answer; the wanted sweep narrows
// it further by removing formats that already have a grab in flight (#2365).
func neededFormats(book *models.Book) []string {
	formats := make([]string, 0, 2)
	if book.NeedsEbook() {
		formats = append(formats, models.MediaTypeEbook)
	}
	if book.NeedsAudiobook() {
		formats = append(formats, models.MediaTypeAudiobook)
	}
	return formats
}

// searchAndGrabFormats runs the search for an explicit list of media types.
// SearchAndGrabBook passes everything the book needs; the wanted sweep passes
// only the formats that are not already being downloaded.
// The sweep snapshot is threaded through as well: sweep is nil for every
// one-off caller, which makes each invariant load happen lazily exactly as it
// used to (#2370).
//
// It reports whether the book was searched: true when the search for at least
// one of the formats reached at least one indexer. False means the book is
// owed a search and keeps its place at the front of the wanted queue: nothing
// was dispatched (no formats, auto-grab off, an unmonitored author), every
// indexer was skipped for every format (disabled, cooling down, or at its
// daily query cap, including a cap that ran out part way through a search),
// or the context ended under the search. A search that reached an indexer and
// found nothing, or got an error back, counts as searched.
//
// One format is enough, not all of them: a book left at the front after one of
// its formats was searched has that search repeated at the start of the next
// sweep. The cost is at the edge of a cap, where a book wanted in both formats
// whose second search was refused waits a full rotation for it.
func (s *Scheduler) searchAndGrabFormats(ctx context.Context, book models.Book, formats []string, sweep *sweepContext) bool {
	runID := searchruns.RunIDFrom(ctx)
	if len(formats) == 0 {
		s.searchRuns.Record(runID, searchruns.Result{Outcome: searchruns.OutcomeNotSearched})
		return false
	}
	// The global auto-grab kill switch is enforced here, at the single point
	// where a grab is actually dispatched, rather than at each caller (#2256).
	// Every caller reaches a download through this function, so a new dispatch
	// site inherits the switch instead of having to know the rule exists.
	// Callers keep marking books wanted and monitored; only the grab stops.
	if !s.autoGrabEnabled(ctx) {
		slog.Info("auto-grab disabled globally, skipping search",
			"book_id", book.ID, "title", book.Title)
		s.searchRuns.Record(runID, searchruns.Result{Outcome: "auto-grab disabled"})
		return false
	}
	// An unmonitored author's books are never grabbed automatically (#2742).
	// Enforced here for the same reason the switch above is: this is the one
	// place a grab is dispatched from, so a new automatic caller inherits the
	// rule rather than having to know it exists.
	if s.skipUnmonitoredAuthor(ctx, book, sweep) {
		s.searchRuns.Record(runID, searchruns.Result{Outcome: "unmonitored author"})
		return false
	}
	searched := false
	for _, mediaType := range formats {
		if s.searchAndGrabFormat(ctx, book, mediaType, sweep) {
			searched = true
		}
	}
	return searched
}

// autoGrabEnabled reports whether the global autoGrab.enabled kill switch is
// on. It fails open: an unattached settings repo, a missing row or a read
// error all read as enabled, matching what every existing call site already
// did (internal/api/authors.go autoGrabEnabled, books.go, searchWanted).
//
// This is read once per SearchAndGrabBook call rather than cached, because
// searchAndGrabFormat already performs a settings read of its own per format
// ("search.preferredLanguage"), so the check costs at most one extra
// single-row primary-key lookup against a book that is about to pay for
// several indexer HTTP round trips. A TTL cache would make the switch take
// effect late, which is the exact failure #2242 reported.
func (s *Scheduler) autoGrabEnabled(ctx context.Context) bool {
	if s.settings == nil {
		return true
	}
	setting, err := s.settings.Get(ctx, "autoGrab.enabled")
	if err != nil {
		slog.Warn("failed to load auto-grab setting", "error", err)
		return true
	}
	return setting == nil || setting.Value != "false"
}
