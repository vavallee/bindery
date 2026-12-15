package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/seriesmatch"
)

// seriesFillSearchConcurrency caps how many indexer searches a single
// Series.Fill action fans out at once. A 30-book series is a normal
// shape, so the prior `go SearchAndGrabBook` per book could burst dozens
// of simultaneous indexer calls. The bound is intentionally tighter than
// the bulk endpoint's because Fill is more often clicked on multiple
// series back-to-back.
const seriesFillSearchConcurrency = 4

type seriesFillRequest struct {
	ForeignBookID string `json:"foreignBookId"`
	ProviderID    string `json:"providerId"`
	Position      string `json:"position"`
	MediaType     string `json:"mediaType"`
}

func (r *seriesFillRequest) normalize() {
	r.ForeignBookID = strings.TrimSpace(r.ForeignBookID)
	r.ProviderID = strings.TrimSpace(r.ProviderID)
	r.Position = strings.TrimSpace(r.Position)
	r.MediaType = strings.TrimSpace(r.MediaType)
}

// mediaType resolves the requested media type, defaulting to ebook to preserve
// the historical behaviour when the caller omits it.
func (r seriesFillRequest) mediaType() string {
	if r.MediaType == "" {
		return models.MediaTypeEbook
	}
	return r.MediaType
}

// validMediaType reports whether the requested media type is one of the
// accepted values. Mirrors the PUT book handler validation in books.go.
func (r seriesFillRequest) validMediaType() bool {
	switch r.mediaType() {
	case models.MediaTypeEbook, models.MediaTypeAudiobook, models.MediaTypeBoth:
		return true
	default:
		return false
	}
}

// requestedFormat is the media type a fill creates its books with. pinned marks
// it as a deliberate caller choice, which is what stops Hardcover hydration
// widening an "ebook" book to "both" the moment the work has an audio edition.
type requestedFormat struct {
	mediaType string
	pinned    bool
}

// format bundles the requested media type with whether the caller actually
// named one. The two must travel together: hydration may only refuse to widen
// a single-format book when the media type is the caller's choice rather than
// the endpoint's default (#1802, same distinction as #1732).
func (r seriesFillRequest) format() requestedFormat {
	return requestedFormat{mediaType: r.mediaType(), pinned: r.MediaType != ""}
}

func (r seriesFillRequest) hasBookSelector() bool {
	return r.ForeignBookID != "" || r.ProviderID != "" || r.Position != ""
}

func (r seriesFillRequest) matchesDiffBook(book seriesHardcoverDiffBook) bool {
	matched := false
	if r.ForeignBookID != "" {
		if r.ForeignBookID != book.ForeignBookID {
			return false
		}
		matched = true
	}
	if r.ProviderID != "" {
		if r.ProviderID != book.ProviderID {
			return false
		}
		matched = true
	}
	if r.Position != "" {
		if !seriesmatch.SamePosition(r.Position, book.Position) {
			return false
		}
		matched = true
	}
	return matched
}

// Fill marks non-imported books in a series as wanted and kicks off searches.
func (h *SeriesHandler) Fill(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}

	var body seriesFillRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
	}
	body.normalize()

	if !body.validMediaType() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mediaType must be 'ebook', 'audiobook', or 'both'"})
		return
	}

	if body.hasBookSelector() {
		if !h.requireEnhancedHardcoverAPI(w, r) {
			return
		}
		// An explicit pick of one catalogue row is not screened by the
		// metadata profile, the same exemption a single work add from an
		// author page has (#1612): the user chose this book by name.
		book, err := h.createMissingHardcoverBook(r.Context(), id, body)
		if err != nil {
			if errors.Is(err, errSeriesNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
				return
			}
			if errors.Is(err, errSeriesCatalogBookNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "hardcover book not found in missing catalog"})
				return
			}
			if errors.Is(err, errSeriesMetadataProvider) {
				writeUpstreamError(w, err)
				return
			}
			writeServerError(w, r, err)
			return
		}

		queued := 0
		if book != nil {
			didQueue, queuedBook, err := h.queueSeriesBook(r.Context(), *book)
			if err != nil {
				writeServerError(w, r, err)
				return
			}
			if didQueue {
				queued = 1
				h.fanOutSeriesSearches(r.Context(), []models.Book{queuedBook})
			}
		}
		writeJSON(w, http.StatusOK, map[string]int{"queued": queued})
		return
	}

	skippedByProfile := 0
	var catalogPositions map[string][]string
	catalogFailed := false
	if h.enhancedHardcoverEnabled(r.Context()) {
		skipped, positions, err := h.createMissingHardcoverBooks(r.Context(), id, body.format())
		skippedByProfile += skipped
		catalogPositions = positions
		if err != nil {
			if !errors.Is(err, errSeriesMetadataProvider) {
				writeServerError(w, r, err)
				return
			}
			catalogFailed = true
			slog.Warn("series fill: failed to expand Hardcover catalog; continuing with local books", "seriesID", id, "error", err)
		}
	}

	books, err := h.series.ListBooksInSeries(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}

	// Split edition parts of a book the library already has are not gaps
	// (#3048). A fill made before #2524 created them as books, and this loop
	// put them back on Wanted on every later fill. They are left exactly as
	// they are; the series page offers to unmonitor them.
	splitParts := make(map[int64]struct{})
	if parts, err := h.books.ListCoveredSplitEditionParts(r.Context(), id); err != nil {
		slog.Warn("series fill: failed to list split edition parts; queueing every book", "seriesID", id, "error", err)
	} else {
		for _, p := range parts {
			splitParts[p.BookID] = struct{}{}
		}
	}
	// Only fileless books are eligible for the fractional position filter.
	// If a lookup fails, leave the positions unknown so the filter passes.
	var localPositions map[int64]db.SeriesFillPositions
	if h.profiles != nil && !catalogFailed {
		localPositions, err = h.series.ListFilelessSeriesPositions(r.Context(), id)
		if err != nil {
			slog.Warn("series fill: failed to list series positions; not filtering by series position", "seriesID", id, "error", err)
			localPositions = nil
		}
	}
	profiles := make(map[int64]*models.MetadataProfile)

	queued, skippedSplitParts := 0, 0
	searchTargets := make([]models.Book, 0, len(books))
	for _, b := range books {
		if b.Status != models.BookStatusImported {
			if _, ok := splitParts[b.ID]; ok {
				skippedSplitParts++
				slog.Debug("series fill: not queueing a split edition part of a book already in the library",
					"seriesID", id, "bookID", b.ID, "title", b.Title)
				continue
			}
			// The same filters an author sync applies, judged from the
			// stored row (#2208). Without this, a fill put the very box
			// sets the profile screens out back on Wanted and monitored,
			// including ones the user had unmonitored by hand. Only an
			// unmonitored row is screened: a monitored one is already
			// being sought, very possibly because the user added or
			// monitored it on purpose, and there is no stored signal that
			// tells the two apart. Leaving it queued changes nothing the
			// wanted sweep would not do anyway, and it is not reported as
			// skipped on every fill.
			if !b.Monitored {
				profile := h.profileForAuthor(r.Context(), profiles, b.AuthorID)
				var positions []string
				if local, ok := localPositions[b.ID]; ok && profile != nil && profile.SkipFractionalSeriesPositions {
					// The catalogue can know about series we never linked.
					positions = append(local.Positions, catalogPositions[b.ForeignID]...)
					for _, alias := range local.Aliases {
						positions = append(positions, catalogPositions[alias]...)
					}
				}
				if reason := storedBookProfileFilter(profile, &b, positions); reason != "" {
					skippedByProfile++
					slog.Debug("series fill: not queueing a book the metadata profile filters out",
						"seriesID", id, "bookID", b.ID, "title", b.Title, "filter", reason)
					continue
				}
			}
		}
		didQueue, queuedBook, err := h.queueSeriesBook(r.Context(), b)
		if err != nil {
			slog.Warn("series fill: failed to update book", "book", b.Title, "error", err)
			continue
		}
		if didQueue {
			queued++
			searchTargets = append(searchTargets, queuedBook)
		}
	}

	h.fanOutSeriesSearches(r.Context(), searchTargets)

	writeJSON(w, http.StatusOK, map[string]int{
		"queued":            queued,
		"skippedByProfile":  skippedByProfile,
		"skippedSplitParts": skippedSplitParts,
	})
}

// profileForAuthor resolves an author's effective metadata profile, caching
// it in cache for the length of one fill. Nil filters nothing.
func (h *SeriesHandler) profileForAuthor(ctx context.Context, cache map[int64]*models.MetadataProfile, authorID int64) *models.MetadataProfile {
	if h.profiles == nil {
		return nil
	}
	if p, ok := cache[authorID]; ok {
		return p
	}
	var author *models.Author
	if h.authors != nil {
		if a, err := h.authors.GetByID(ctx, authorID); err == nil {
			author = a
		}
	}
	p := effectiveMetadataProfile(ctx, h.profiles, author)
	cache[authorID] = p
	return p
}

// fanOutSeriesSearches dispatches per-book indexer searches for a Series.Fill
// under a bounded pool so a 30-book series can't burst one goroutine per
// book at the indexers. The pool runs on a detached context derived from
// ctx (via context.WithoutCancel) so the HTTP response is not held while
// the searches run, but credentials and per-user metadata on ctx still
// flow through to the indexer layer.
func (h *SeriesHandler) fanOutSeriesSearches(ctx context.Context, books []models.Book) {
	if h.searcher == nil || len(books) == 0 {
		return
	}
	// Honour the global autoGrab.enabled kill switch (#2242). Fill is the
	// single action most likely to grab a large batch at once, so it must
	// stop at the same switch the author catalogue sync and the scheduled
	// wanted sweep already read. The books stay wanted and monitored, which
	// is what the scheduler does too; only the grabbing stops.
	if !autoGrabEnabled(ctx, h.settings) {
		slog.Info("series fill: auto-grab is disabled, skipping search fan-out", "books", len(books))
		return
	}
	// Use the process-lifecycle context so the fan-out is cancelled cleanly
	// on Server.Shutdown. The original request ctx is intentionally dropped
	// here (it would cancel as soon as the HTTP response is written) and the
	// per-call indexer credentials are already baked into searcher state, so
	// there is nothing on the request ctx that the search needs.
	bgCtx := h.bgCtx()
	go concurrency.RunBoundedPaced(bgCtx, books, seriesFillSearchConcurrency, searchPaceInterval, func(ctx context.Context, b models.Book) {
		h.searcher.SearchAndGrabBook(indexer.WithSearchOrigin(ctx, indexer.OriginSeriesFill), b)
	})
}

// queueSeriesBook marks a series book wanted+monitored and returns the
// reloaded book (the second return value) so the caller can hand it to a
// bounded indexer fan-out. The boolean reports whether the book was newly
// queued (false for already-satisfied books, which are skipped without
// touching the DB and without scheduling a search).
func (h *SeriesHandler) queueSeriesBook(ctx context.Context, b models.Book) (bool, models.Book, error) {
	// Only act on books that are not already satisfied. A book with a grab
	// already in flight is not distinguishable here: it reads as 'wanted' like
	// any other unsatisfied book, because download progress lives in the
	// downloads table and never on books.status (#2374). This has always been
	// the real behaviour; the status test that claimed to catch in-flight books
	// could never match. SearchAndGrabBook drops the formats that already have
	// a download in flight, the same filter as the wanted sweep (#2365, #4257),
	// so a series fill on a book that is already downloading searches only the
	// formats still missing.
	if b.Status == models.BookStatusImported {
		// Say so. The handler answers queued:0 and the UI renders "Nothing to
		// fill", which is indistinguishable from a fill that resolved onto the
		// wrong book (#2538). Naming the book that satisfied the request is
		// what makes the two tellable apart from the logs.
		slog.Debug("series fill: nothing queued, the matched book is already imported",
			"bookID", b.ID, "title", b.Title, "foreignID", b.ForeignID)
		return false, models.Book{}, nil
	}
	if err := h.books.MarkWantedMonitored(ctx, b.ID); err != nil {
		return false, models.Book{}, err
	}
	if full, err := h.books.GetByID(ctx, b.ID); err != nil {
		slog.Warn("series fill: failed to reload queued book metadata", "bookID", b.ID, "error", err)
	} else if full != nil {
		b = *full
	}
	b.Status = models.BookStatusWanted
	b.Monitored = true
	return true, b, nil
}
