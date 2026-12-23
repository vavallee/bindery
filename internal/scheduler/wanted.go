package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
)

func (s *Scheduler) searchWanted() {
	ctx := s.ctx()

	// Respect the global auto-grab kill-switch. When disabled, the
	// scheduled wanted-scan is skipped entirely — users manage grabs
	// manually from the Wanted page.
	//
	// Kept as a cheap early exit rather than removed in #2256: it skips
	// building the whole wanted queue and the paced fan-out over it, so a
	// sweep of thousands costs one settings read instead of one per book.
	// SearchAndGrabBook holds the authoritative check.
	if s.settings != nil {
		if setting, err := s.settings.Get(ctx, "autoGrab.enabled"); err != nil {
			slog.Warn("failed to load auto-grab setting", "error", err)
		} else if setting != nil && setting.Value == "false" {
			slog.Info("job: auto-grab disabled globally, skipping wanted search")
			return
		}
	}

	searchQueue := s.wantedSearchQueue(ctx)
	upgradeQueue := s.upgradeSearchQueue(ctx)
	if len(searchQueue) == 0 && len(upgradeQueue) == 0 {
		return
	}
	// Load the tables that cannot change during this sweep once, rather than
	// once per book (#2370).
	sweep := s.newSweepContext(ctx)
	concurrency.RunBoundedPaced(ctx, searchQueue, scheduledWantedSearchConcurrency, searchPaceInterval, func(ctx context.Context, w wantedSearch) {
		if s.searchAndGrabFormats(indexer.WithSearchOrigin(ctx, indexer.OriginScheduled), w.book, w.formats, sweep) {
			s.noteAutoSearched(ctx, w.book)
		}
	})
	// The upgrade branch runs after the wanted one, so a missing book always
	// gets its search before a book that already has a file is looked at
	// again, and both share the one pacing and concurrency budget.
	concurrency.RunBoundedPaced(ctx, upgradeQueue, scheduledWantedSearchConcurrency, searchPaceInterval, func(ctx context.Context, u upgradeSearch) {
		ctx = withUpgradeBaseline(indexer.WithSearchOrigin(ctx, indexer.OriginScheduled), u.baseline)
		s.searchAndGrabFormats(ctx, u.book, []string{models.MediaTypeEbook}, sweep)
		// Stamped after the search, and not when the sweep was cancelled
		// under it, so a search that never ran is not waited out.
		if ctx.Err() == nil {
			s.noteUpgradeSearched(u.book.ID, time.Now())
		}
	})
}

// wantedSearch is one unit of work for the sweep: a Wanted book plus the media
// types that still need searching for it. The formats are the book's needed
// formats minus those that already have a download in flight, so a dual-format
// book whose ebook is parked still gets its audiobook searched (#2365).
type wantedSearch struct {
	book    models.Book
	formats []string
}

// inFlightDownloadStates are the states in which a download is actively working
// toward a completed import. A Wanted book's FORMAT with a download in any of
// these must not be re-searched: nothing flips the book off Wanted when it's
// grabbed (that happens only once the file is imported and reconciled), so a
// re-search would grab a *second* release for the same format, and even a
// same-GUID hit burns indexer calls. Dead states (failed / import-failed /
// import-blocked) are intentionally excluded from this list — those are the
// recovery path where re-searching for a different release is correct.
//
// The filter is per (book, format), not per book: StateImportExternal and
// StateImportHeld have no automatic exit, so treating them as a whole-book
// block left a media_type='both' book with one format parked and the other
// never searched — which under pair gating is a deadlock, because the sibling
// the hold is waiting for can only arrive via the search the hold disabled
// (#2365).
var inFlightDownloadStates = []models.DownloadState{
	models.StateGrabbed,
	models.StateDownloading,
	models.StateCompleted,
	models.StateImportPending,
	models.StateImporting,
	models.StateImportExternal, // external hand-off outstanding (issue #706 finding 3)
	models.StateImportHeld,     // drop-folder format held awaiting its pair (#942)
}

// wantedSearchQueue returns this sweep's work: the Wanted books eligible for an
// auto-grab, each paired with the formats that still need searching. It
// excludes user-excluded books, formats that already have a grab in flight
// (see inFlightDownloadStates), and books left with nothing to search.
func (s *Scheduler) wantedSearchQueue(ctx context.Context) []wantedSearch {
	// Never searched first, then least recently searched, so a sweep
	// an indexer's daily query cap or a restart ended early carries on from
	// where it stopped. The skips below are applied after the ordering and
	// stamp nothing, so a book that is held or in flight keeps its place.
	wanted, err := s.books.ListByStatusLeastRecentlySearched(ctx, models.BookStatusWanted)
	if err != nil {
		slog.Error("failed to list wanted books", "error", err)
		return nil
	}
	if len(wanted) == 0 {
		return nil
	}

	inFlight := s.inFlightFormatsByBook(ctx)
	splitParts := s.coveredSplitEditionParts(ctx)
	upcoming := s.upcomingHolds(ctx)

	searchQueue := make([]wantedSearch, 0, len(wanted))
	for _, book := range wanted {
		if book.Excluded {
			continue
		}
		// Upcoming (#2523): a book with a known future release date has
		// nothing to find yet, so the scheduled sweep leaves it alone until
		// that date. Nothing changes state on the day, the hold simply stops
		// applying. A manual search is not affected.
		if until, ok := upcoming[book.ID]; ok {
			slog.Debug("skipping wanted search: the book is upcoming and not released yet",
				"book", book.Title, "bookID", book.ID, "releases", until)
			continue
		}
		// A split edition part of a book the library already has or is
		// already looking for is not a missing volume (#3048). Searching it
		// downloads text that is already on the shelf. The row stays as it
		// is; the series page offers to unmonitor it.
		if whole, ok := splitParts[book.ID]; ok {
			slog.Debug("skipping wanted search: the book is a split edition part of a book already in the library",
				"book", book.Title, "bookID", book.ID, "wholeBookID", whole)
			continue
		}
		formats, skip := formatsNotInFlight(&book, inFlight[book.ID])
		if len(formats) == 0 {
			slog.Debug("skipping wanted search: "+skip, "book", book.Title)
			continue
		}
		searchQueue = append(searchQueue, wantedSearch{book: book, formats: formats})
	}
	return searchQueue
}

// formatsNotInFlight returns the formats of book that still need a search once
// the ones that already have a download in flight are taken out. held is the
// book's entry in inFlightFormatsByBook. When nothing is left it also returns
// the reason, for the log. The wanted sweep and SearchAndGrabBook both use it,
// so the Search and Monitor buttons follow the same rule as the sweep (#4257).
func formatsNotInFlight(book *models.Book, held map[string]bool) (formats []string, skip string) {
	// A book monitored for a SINGLE format has only one slot a download can
	// be filling, whatever container tokens the release title happens to
	// carry, so the book's own media type settles it and inference is not
	// consulted at all. This is the precedence importer.downloadFormat
	// already applies to the same question (#1885). Without it an audiobook
	// release that names a PDF booklet but no audio container ("(Unabridged)
	// [64kbps] [PDF]") resolves to "ebook", the audiobook slot reads as
	// free, and the sweep grabs a second copy of the release that is
	// already downloading.
	if book.MediaType == models.MediaTypeEbook || book.MediaType == models.MediaTypeAudiobook {
		if len(held) > 0 {
			return nil, "a grab is already in flight for this single-format book"
		}
	}
	// An unresolvable format blocks the whole book: guessing wrong here
	// means grabbing a second release for a format that is already on its
	// way, which is the bug the in-flight filter exists to prevent.
	if held[""] {
		return nil, "a grab of an undetermined format is already in flight for this book"
	}
	formats = make([]string, 0, 2)
	for _, mediaType := range neededFormats(book) {
		if held[mediaType] {
			continue
		}
		formats = append(formats, mediaType)
	}
	if len(formats) == 0 {
		return nil, "every format this book needs already has a grab in flight"
	}
	return formats, ""
}

// upcomingHolds maps the id of every book held out of the search until a future
// release date (#2523) to that date. A lookup failure holds nothing, so a
// broken query can never stop the sweep.
func (s *Scheduler) upcomingHolds(ctx context.Context) map[int64]time.Time {
	holds, err := s.books.SearchHolds(ctx, time.Now())
	if err != nil {
		slog.Warn("failed to list upcoming holds; searching every wanted book", "error", err)
		return nil
	}
	return holds
}

// coveredSplitEditionParts maps the id of every book that is a split edition
// part of a whole already in the library to that whole's id (#3048). A lookup
// failure skips nothing, so a broken query can never stop the sweep.
func (s *Scheduler) coveredSplitEditionParts(ctx context.Context) map[int64]int64 {
	parts, err := s.books.ListCoveredSplitEditionParts(ctx, 0)
	if err != nil {
		slog.Warn("failed to list split edition parts; searching every wanted book", "error", err)
		return nil
	}
	covered := make(map[int64]int64, len(parts))
	for _, p := range parts {
		covered[p.BookID] = p.WholeBookID
	}
	return covered
}

// inFlightFormatsByBook maps a book id to the set of media types that already
// have a download working toward an import. The empty-string key is the
// catch-all for a download whose format could not be determined; the caller
// treats it as blocking every format of that book.
func (s *Scheduler) inFlightFormatsByBook(ctx context.Context) map[int64]map[string]bool {
	inFlight := make(map[int64]map[string]bool)
	if s.downloads == nil {
		return inFlight
	}
	// One query over all the in-flight states, not one per state (#2370).
	active, derr := s.downloads.ListByStatuses(ctx, inFlightDownloadStates...)
	if derr != nil {
		slog.Warn("failed to list in-flight downloads", "error", derr)
	}
	for i := range active {
		d := &active[i]
		if d.BookID == nil {
			continue
		}
		if inFlight[*d.BookID] == nil {
			inFlight[*d.BookID] = make(map[string]bool, 2)
		}
		inFlight[*d.BookID][downloadMediaType(d)] = true
	}
	return inFlight
}

// downloadMediaType resolves which format slot a download is working toward,
// or "" when the release names containers of both kinds or none at all.
//
// A download row carries no media type of its own, so this reads the same two
// sources importer.formatForRelease does: the container tokens in the release
// title, plus the Quality token the grab recorded. It is deliberately the more
// cautious of the two — where the importer breaks a both-kinds tie on an
// "unabridged"/"audiobook" marker in the title, this returns "" and lets the
// caller block the whole book. The importer is deciding where a file it already
// has should go; this is deciding whether to spend a grab, and a wrong guess
// here buys a duplicate release.
//
// It reads the download alone and can still be wrong: an audiobook naming only
// a PDF booklet, or a book whose own title contains a container token ("Lit"),
// reads as an ebook. wantedSearchQueue therefore consults it only for a
// media_type=both book, where the release is the sole per-download signal. For
// a single-format book the book's own media type settles the slot.
func downloadMediaType(dl *models.Download) string {
	if dl == nil {
		return ""
	}
	// The grab's own stamp (#1964) outranks anything read from the title. A
	// title with no format token would otherwise block both formats of a dual
	// format book.
	if dl.MediaType == models.MediaTypeEbook || dl.MediaType == models.MediaTypeAudiobook {
		return dl.MediaType
	}
	var audiobook, ebook bool
	mark := func(mediaType string) {
		switch mediaType {
		case models.MediaTypeAudiobook:
			audiobook = true
		case models.MediaTypeEbook:
			ebook = true
		}
	}
	for _, token := range indexer.ReleaseFormats(dl.Title) {
		mark(indexer.MediaTypeForFormat(token))
	}
	// Quality is normally one of the title's own tokens, but it is what the
	// grab actually recorded and a title can be edited or absent, so it counts.
	mark(indexer.MediaTypeForFormat(dl.Quality))
	switch {
	case audiobook && !ebook:
		return models.MediaTypeAudiobook
	case ebook && !audiobook:
		return models.MediaTypeEbook
	default:
		return ""
	}
}
