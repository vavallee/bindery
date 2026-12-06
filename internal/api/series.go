package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/bookhydrate"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

type SeriesHandler struct {
	series                      *db.SeriesRepo
	books                       *db.BookRepo
	authors                     *db.AuthorRepo
	meta                        *metadata.Aggregator
	searcher                    BookSearcher
	settings                    *db.SettingsRepo
	finder                      LibraryFinder
	enhancedHardcoverEnvEnabled bool
	editions                    *db.EditionRepo
	profiles                    *db.MetadataProfileRepo

	editionFetcher bookhydrate.EditionFetcher

	// seriesTitleFn replaces series.SeriesTitle in the duplicate merge's
	// group check; tests use it to fail one group's lookup.
	seriesTitleFn func(ctx context.Context, id int64) (string, bool, error)

	// checking holds the ids of series a scheduled check is running for, and
	// checkMediaType resolves the media type of books it adds (#2523).
	checking       sync.Map
	checkMediaType func(ctx context.Context) string

	// lifetimeCtx is the process-lifecycle context, cancelled on server
	// shutdown so the Fill/series-search fan-out goroutine does not leak
	// past Server.Shutdown. Falls back to context.Background(); see #846.
	lifetimeCtx context.Context
}

// WithLifetimeCtx attaches the process-lifecycle context so fanOutSeriesSearches
// honours shutdown rather than running until upstream indexer timeouts fire.
func (h *SeriesHandler) WithLifetimeCtx(ctx context.Context) *SeriesHandler {
	if ctx != nil {
		h.lifetimeCtx = ctx
	}
	return h
}

// bgCtx returns the lifetime context if set, otherwise context.Background().
func (h *SeriesHandler) bgCtx() context.Context {
	if h.lifetimeCtx != nil {
		return h.lifetimeCtx
	}
	return context.Background()
}

const (
	autoHardcoverLinkMinConfidence = 0.70
	hardcoverNoEvidenceScoreCap    = autoHardcoverLinkMinConfidence - 0.01
	seriesTitleMaxLength           = 500
)

func NewSeriesHandler(series *db.SeriesRepo, books *db.BookRepo, authors *db.AuthorRepo, meta *metadata.Aggregator, searcher BookSearcher) *SeriesHandler {
	return &SeriesHandler{series: series, books: books, authors: authors, meta: meta, searcher: searcher}
}

func (h *SeriesHandler) WithHardcoverFeatureSettings(settings *db.SettingsRepo, envEnabled bool) *SeriesHandler {
	h.settings = settings
	h.enhancedHardcoverEnvEnabled = envEnabled
	return h
}

// WithFinder attaches a LibraryFinder so that ensureHardcoverCatalogBook can
// check whether a newly-created wanted book already exists on disk.
func (h *SeriesHandler) WithFinder(f LibraryFinder) *SeriesHandler {
	h.finder = f
	return h
}

// WithEditionHydration wires edition persistence for Hardcover catalog books.
func (h *SeriesHandler) WithEditionHydration(editions *db.EditionRepo) *SeriesHandler {
	h.editions = editions
	return h
}

// WithMetadataProfiles attaches the metadata profile repo, so a series fill
// screens the books it creates and re-queues through the same profile filters
// an author sync applies (#2208). Without it nothing is filtered.
func (h *SeriesHandler) WithMetadataProfiles(profiles *db.MetadataProfileRepo) *SeriesHandler {
	h.profiles = profiles
	return h
}

// WithEditionFetcher overrides the edition fetcher used by tests.
func (h *SeriesHandler) WithEditionFetcher(fetcher bookhydrate.EditionFetcher) *SeriesHandler {
	h.editionFetcher = fetcher
	return h
}

// hydrateHardcoverEditions fills the book's editions from Hardcover.
// mediaTypePinned forwards the caller's "this format was chosen, not guessed"
// signal so hydration leaves the media type alone (#1802).
func (h *SeriesHandler) hydrateHardcoverEditions(ctx context.Context, book *models.Book, mediaTypePinned bool) {
	if book == nil || h.editions == nil {
		return
	}
	fetcher := h.editionFetcher
	if fetcher == nil && h.meta != nil {
		fetcher = func(ctx context.Context, foreignID string) ([]models.Edition, error) {
			return h.meta.GetEditionsFromProvider(ctx, "hardcover", foreignID)
		}
	}
	bookhydrate.HydrateHardcoverEditions(ctx, bookhydrate.Options{
		Book:          book,
		Provider:      "hardcover",
		Editions:      h.editions,
		Books:         h.books,
		FetchEditions: fetcher,
		Enricher:      h.meta,
		// The series fill sets MediaType from the format dropdown, so an
		// audio edition on Hardcover must not widen an "ebook" book to
		// "both" — that queued a grab for both formats when the user had
		// asked for one (#1802).
		MediaTypePinned: mediaTypePinned,
	})
}

func (h *SeriesHandler) hardcoverFeatureState(ctx context.Context) HardcoverFeatureState {
	if h.settings == nil {
		return HardcoverFeatureState{EnhancedHardcoverAPI: true, HardcoverTokenConfigured: true}
	}
	return HardcoverFeatureStateFor(ctx, h.settings, h.enhancedHardcoverEnvEnabled)
}

func (h *SeriesHandler) enhancedHardcoverEnabled(ctx context.Context) bool {
	return h.hardcoverFeatureState(ctx).EnhancedHardcoverAPI
}

func (h *SeriesHandler) requireEnhancedHardcoverAPI(w http.ResponseWriter, r *http.Request) bool {
	state := h.hardcoverFeatureState(r.Context())
	if state.EnhancedHardcoverAPI {
		return true
	}
	writeJSON(w, http.StatusNotFound, map[string]string{
		"error":  "enhanced hardcover api disabled",
		"reason": state.EnhancedHardcoverDisabledReason,
	})
	return false
}

func validateSeriesTitle(title string) (string, string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", "title is required"
	}
	if len(title) > seriesTitleMaxLength {
		return "", "title is too long"
	}
	return title, ""
}

const (
	seriesListDefaultLimit = 100
	seriesListMaxLimit     = 500
)

// seriesListResponse is the paginated wrapper GET /series returns when the
// caller asks for a page. Same shape as authorListResponse.
type seriesListResponse struct {
	Items  []models.Series `json:"items"`
	Total  int             `json:"total"`
	Limit  int             `json:"limit"`
	Offset int             `json:"offset"`
}

// List returns the series collection with each series' linked books attached.
//
// Pagination is opt-in (#2345): pass limit and/or offset and the response is a
// seriesListResponse envelope; pass neither and it stays the bare array it has
// always been. Authors and books got the envelope unconditionally and that was
// a breaking change for every client; there is no reason to repeat it here
// when the only in-tree consumer (web/src/pages/SeriesPage.tsx) still wants
// the whole collection. Switching that page to paged loads, and then making
// the envelope the default, is the follow-up.
func (h *SeriesHandler) List(w http.ResponseWriter, r *http.Request) {
	// Owner-scoped books (#1457): a non-admin must not enumerate other
	// users' titles through the series view, and a series linked only to
	// other users' books is left out of the list and its total.
	userID := auth.ListScopeUserID(r.Context())

	q := r.URL.Query()
	paged := strings.TrimSpace(q.Get("limit")) != "" || strings.TrimSpace(q.Get("offset")) != ""
	if !paged {
		series, err := h.series.ListWithBooksForUser(r.Context(), userID)
		if err != nil {
			writeServerError(w, r, err)
			return
		}
		if series == nil {
			series = []models.Series{}
		}
		h.annotateSplitEditionParts(r.Context(), 0, series)
		proxySeriesImages(series)
		writeJSON(w, http.StatusOK, series)
		return
	}

	limit, offset := parseLimitOffset(r, seriesListDefaultLimit, seriesListMaxLimit)
	series, total, err := h.series.ListPageWithBooksForUser(r.Context(), userID, limit, offset)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if series == nil {
		series = []models.Series{}
	}
	h.annotateSplitEditionParts(r.Context(), 0, series)
	proxySeriesImages(series)
	writeJSON(w, http.StatusOK, seriesListResponse{
		Items:  series,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	})
}

func (h *SeriesHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}

	s, err := h.series.GetByIDForUser(r.Context(), id, auth.ListScopeUserID(r.Context()))
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return
	}
	if s.Books == nil {
		s.Books = []models.SeriesBook{}
	}
	one := []models.Series{*s}
	h.annotateSplitEditionParts(r.Context(), s.ID, one)
	proxySeriesImages(one)
	writeJSON(w, http.StatusOK, one[0])
}

// annotateSplitEditionParts fills SplitEditionPartBookIDs on each series
// (#3048), so the series page can mark those rows and offer to unmonitor them.
// Only books the series already lists are reported, which keeps the caller's
// book scoping intact. seriesID 0 looks at every series in one query.
func (h *SeriesHandler) annotateSplitEditionParts(ctx context.Context, seriesID int64, series []models.Series) {
	if h.books == nil || len(series) == 0 {
		return
	}
	parts, err := h.books.ListCoveredSplitEditionParts(ctx, seriesID)
	if err != nil {
		slog.Warn("series: failed to list split edition parts", "seriesID", seriesID, "error", err)
		return
	}
	if len(parts) == 0 {
		return
	}
	bySeries := make(map[int64]map[int64]struct{}, len(parts))
	for _, p := range parts {
		if bySeries[p.SeriesID] == nil {
			bySeries[p.SeriesID] = make(map[int64]struct{})
		}
		bySeries[p.SeriesID][p.BookID] = struct{}{}
	}
	for i := range series {
		s := &series[i]
		covered := bySeries[s.ID]
		if len(covered) == 0 {
			continue
		}
		for _, member := range s.Books {
			if _, ok := covered[member.BookID]; ok {
				s.SplitEditionPartBookIDs = append(s.SplitEditionPartBookIDs, member.BookID)
			}
		}
	}
}

// UnmonitorSplitEditionParts unmonitors the split edition parts of books the
// library already has in this series (#3048): the "Part 1" and "Part 2" rows
// a fill created before the series diff learned to recognise them (#2524). It
// never deletes a row and never touches an imported book; a part can be
// monitored again from its book page.
func (h *SeriesHandler) UnmonitorSplitEditionParts(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	series, err := h.series.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if series == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return
	}
	parts, err := h.books.ListCoveredSplitEditionParts(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	ids := make([]int64, 0, len(parts))
	for _, p := range parts {
		if p.Monitored {
			ids = append(ids, p.BookID)
		}
	}
	n, err := h.books.UnmonitorNotImported(r.Context(), ids)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	slog.Info("series: unmonitored split edition parts of books already in the library",
		"seriesID", id, "unmonitored", n)
	writeJSON(w, http.StatusOK, map[string]int64{"unmonitored": n})
}

// Create makes a series. With a "hardcover" object it creates the series from
// a Hardcover search result and links it in one step (#1706); without one it
// is the manual, title only path it always was.
func (h *SeriesHandler) Create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title     string                      `json:"title"`
		Hardcover *seriesHardcoverLinkRequest `json:"hardcover"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if body.Hardcover != nil {
		h.createFromHardcover(w, r, body.Title, *body.Hardcover)
		return
	}
	title, validationErr := validateSeriesTitle(body.Title)
	if validationErr != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": validationErr})
		return
	}
	series, err := h.series.CreateManual(r.Context(), title)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, series)
}

func (h *SeriesHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	title, validationErr := validateSeriesTitle(body.Title)
	if validationErr != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": validationErr})
		return
	}
	existing, err := h.series.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return
	}
	if err := h.series.UpdateTitle(r.Context(), id, title); err != nil {
		writeServerError(w, r, err)
		return
	}
	updated, err := h.series.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	writeSeries(w, http.StatusOK, updated)
}

func (h *SeriesHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	existing, err := h.series.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return
	}
	if err := h.series.Delete(r.Context(), id); err != nil {
		writeServerError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SeriesHandler) AddBook(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var body struct {
		BookID           int64  `json:"bookId"`
		PositionInSeries string `json:"positionInSeries"`
		PrimarySeries    *bool  `json:"primarySeries"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if body.BookID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bookId is required"})
		return
	}
	series, err := h.series.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if series == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return
	}
	book, err := h.books.GetByID(r.Context(), body.BookID)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if book == nil || book.Excluded {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "book not found"})
		return
	}
	primary := true
	if body.PrimarySeries != nil {
		primary = *body.PrimarySeries
	}
	if err := h.series.UpsertBookLink(r.Context(), id, body.BookID, body.PositionInSeries, primary); err != nil {
		writeServerError(w, r, err)
		return
	}
	updated, err := h.series.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	writeSeries(w, http.StatusOK, updated)
}

// RemoveBook drops a single book's membership of a series, leaving every other
// membership and the book itself alone (#2525). Before this existed the only
// way to correct a book filed under the wrong series was Re-bind metadata,
// which wipes every membership and rebuilds them from the provider, re-adding
// exactly the one the user was trying to remove.
func (h *SeriesHandler) RemoveBook(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	bookID, err := strconv.ParseInt(chi.URLParam(r, "bookId"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid book id"})
		return
	}
	series, err := h.series.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if series == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return
	}
	// The user is taking the book out of this series, so it is recorded: a
	// refresh that still reports the book in it leaves it out (#2554).
	if _, err := h.series.RemoveBookFromSeries(r.Context(), id, bookID); err != nil {
		writeServerError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SetPrimaryBook makes this series the one the renamer uses for the given
// book, demoting the book's other memberships (#2525).
func (h *SeriesHandler) SetPrimaryBook(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	bookID, err := strconv.ParseInt(chi.URLParam(r, "bookId"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid book id"})
		return
	}
	if err := h.series.SetPrimarySeries(r.Context(), id, bookID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "book is not in this series"})
			return
		}
		writeServerError(w, r, err)
		return
	}
	updated, err := h.series.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	writeSeries(w, http.StatusOK, updated)
}

// Monitor toggles the monitored flag on a series and, when turning it on,
// picks what the scheduled check adds (#2523). mode is "upcoming" (the
// default) or "all"; with it omitted a series already monitored keeps its mode.
// The check itself runs only while series.monitoring.interval is set.
func (h *SeriesHandler) Monitor(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}

	var body struct {
		Monitored bool   `json:"monitored"`
		Mode      string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	mode := strings.TrimSpace(body.Mode)
	if mode != "" && mode != models.SeriesMonitorUpcoming && mode != models.SeriesMonitorAll {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mode must be 'upcoming' or 'all'"})
		return
	}
	scope := auth.ListScopeUserID(r.Context())
	if scope != 0 {
		// A non-admin account monitors only a series it can see.
		visible, err := h.series.GetByIDForUser(r.Context(), id, scope)
		if err != nil {
			writeServerError(w, r, err)
			return
		}
		if visible == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
			return
		}
	}
	if mode == "" {
		mode = models.SeriesMonitorUpcoming
		if cur, err := h.series.GetMonitoring(r.Context(), id); err == nil && cur != nil && cur.Mode != "" {
			mode = cur.Mode
		}
	}
	if err := h.series.SetMonitoring(r.Context(), id, body.Monitored, mode, scope); err != nil {
		if errors.Is(err, db.ErrSeriesNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
			return
		}
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"monitored": body.Monitored})
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
