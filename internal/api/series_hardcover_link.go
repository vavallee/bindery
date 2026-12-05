package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/seriesmatch"
	"github.com/vavallee/bindery/internal/textutil"
)

type seriesHardcoverSearchResult struct {
	ForeignID  string `json:"foreignId"`
	ProviderID string `json:"providerId"`
	// Slug is Hardcover's public URL slug, the only identifier
	// hardcover.app/series/<...> routes on (#1708). Omitted when Hardcover
	// returned none, in which case the client renders no link.
	Slug         string   `json:"slug,omitempty"`
	Title        string   `json:"title"`
	AuthorName   string   `json:"authorName"`
	BookCount    int      `json:"bookCount"`
	ReadersCount int      `json:"readersCount"`
	Books        []string `json:"books"`
	Confidence   float64  `json:"confidence,omitempty"`
}

type seriesHardcoverLinkRequest struct {
	ForeignID  string  `json:"foreignId"`
	ProviderID string  `json:"providerId"`
	Slug       string  `json:"slug"`
	Title      string  `json:"title"`
	AuthorName string  `json:"authorName"`
	BookCount  int     `json:"bookCount"`
	Confidence float64 `json:"confidence"`
}

type seriesHardcoverAutoResponse struct {
	Linked     bool                          `json:"linked"`
	Link       *models.SeriesHardcoverLink   `json:"link,omitempty"`
	Candidates []seriesHardcoverSearchResult `json:"candidates"`
	Reason     string                        `json:"reason,omitempty"`
	// ExistingSeriesID names the series that already holds the top
	// candidate's Hardcover id, when that is why nothing was linked.
	ExistingSeriesID int64 `json:"existingSeriesId,omitempty"`
}

type seriesHardcoverDiffBook struct {
	ForeignBookID   string     `json:"foreignBookId"`
	ProviderID      string     `json:"providerId"`
	Title           string     `json:"title"`
	Subtitle        string     `json:"subtitle,omitempty"`
	Position        string     `json:"position"`
	ImageURL        string     `json:"imageUrl,omitempty"`
	AuthorName      string     `json:"authorName,omitempty"`
	ReleaseDate     *time.Time `json:"releaseDate,omitempty"`
	UsersCount      int        `json:"usersCount,omitempty"`
	LocalBookID     *int64     `json:"localBookId,omitempty"`
	LocalTitle      string     `json:"localTitle,omitempty"`
	LocalStatus     string     `json:"localStatus,omitempty"`
	MatchConfidence float64    `json:"matchConfidence,omitempty"`
}

type seriesHardcoverDiffResponse struct {
	SeriesID  int64                       `json:"seriesId"`
	Link      *models.SeriesHardcoverLink `json:"link"`
	Present   []seriesHardcoverDiffBook   `json:"present"`
	Missing   []seriesHardcoverDiffBook   `json:"missing"`
	LocalOnly []seriesHardcoverDiffBook   `json:"localOnly"`
	Uncertain []seriesHardcoverDiffBook   `json:"uncertain"`
	// Covered is a catalogue row that is not a missing volume but a split
	// edition (#2524) of a book already present: the row's own LocalBookID/
	// LocalTitle point at the whole work that covers it, not at a row of its
	// own. Never counted in MissingCount, never offered to Fill.
	Covered      []seriesHardcoverDiffBook `json:"covered"`
	PresentCount int                       `json:"presentCount"`
	MissingCount int                       `json:"missingCount"`
}

var (
	errSeriesMetadataProvider    = errors.New("series metadata provider")
	errSeriesNotFound            = errors.New("series not found")
	errSeriesCatalogBookNotFound = errors.New("series catalog book not found")
	// errSeriesBookFilteredByProfile marks a catalogue book a bulk fill did
	// not create because the author's metadata profile filters it out (#2208).
	errSeriesBookFilteredByProfile = errors.New("series catalog book filtered by metadata profile")
)

func (h *SeriesHandler) SearchHardcover(w http.ResponseWriter, r *http.Request) {
	if !h.requireEnhancedHardcoverAPI(w, r) {
		return
	}
	term := strings.TrimSpace(r.URL.Query().Get("term"))
	if term == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "term parameter required"})
		return
	}
	limit := 10
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid limit"})
			return
		}
		limit = parsed
	}
	if limit > 50 {
		limit = 50
	}

	results, err := h.searchHardcoverSeries(r.Context(), term, limit)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, results)
}

// requireVisibleSeries answers 404 and returns false when the caller cannot
// see the series (it links none of their books), the same answer a missing id
// gets. Admins and tenancy-off installs see every series.
func (h *SeriesHandler) requireVisibleSeries(w http.ResponseWriter, r *http.Request, id int64) bool {
	s, err := h.series.GetByIDForUser(r.Context(), id, auth.ListScopeUserID(r.Context()))
	if err != nil {
		writeServerError(w, r, err)
		return false
	}
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return false
	}
	return true
}

func (h *SeriesHandler) GetHardcoverLink(w http.ResponseWriter, r *http.Request) {
	if !h.requireEnhancedHardcoverAPI(w, r) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if !h.requireVisibleSeries(w, r, id) {
		return
	}
	link, err := h.series.GetHardcoverLink(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if link == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "hardcover link not found"})
		return
	}
	writeJSON(w, http.StatusOK, link)
}

func (h *SeriesHandler) AutoLinkHardcover(w http.ResponseWriter, r *http.Request) {
	if !h.requireEnhancedHardcoverAPI(w, r) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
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

	results, err := h.searchHardcoverSeries(r.Context(), series.Title, 10)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	candidates, err := h.scoreHardcoverCandidates(r.Context(), series, results)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if len(candidates) == 0 {
		writeJSON(w, http.StatusOK, seriesHardcoverAutoResponse{Candidates: []seriesHardcoverSearchResult{}, Reason: "no candidates"})
		return
	}
	top := candidates[0]
	ambiguous := len(candidates) > 1 && top.Confidence-candidates[1].Confidence < 0.05
	if top.Confidence < autoHardcoverLinkMinConfidence || ambiguous {
		reason := "low confidence"
		if ambiguous {
			reason = "ambiguous candidates"
		}
		writeJSON(w, http.StatusOK, seriesHardcoverAutoResponse{Candidates: candidates, Reason: reason})
		return
	}

	link := &models.SeriesHardcoverLink{
		SeriesID:            series.ID,
		HardcoverSeriesID:   top.ForeignID,
		HardcoverProviderID: top.ProviderID,
		HardcoverSlug:       top.Slug,
		HardcoverTitle:      top.Title,
		HardcoverAuthorName: top.AuthorName,
		HardcoverBookCount:  top.BookCount,
		Confidence:          top.Confidence,
		LinkedBy:            "auto",
	}
	if err := h.series.UpsertHardcoverLink(r.Context(), link); err != nil {
		var conflict *db.HardcoverLinkConflictError
		if errors.As(err, &conflict) {
			// Automatic linking never takes an id another series holds, and
			// never merges on its own (#3368).
			writeJSON(w, http.StatusOK, seriesHardcoverAutoResponse{
				Candidates:       candidates,
				Reason:           "already linked to another series",
				ExistingSeriesID: conflict.SeriesID,
			})
			return
		}
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, seriesHardcoverAutoResponse{Linked: true, Link: link, Candidates: candidates})
}

func (h *SeriesHandler) PutHardcoverLink(w http.ResponseWriter, r *http.Request) {
	if !h.requireEnhancedHardcoverAPI(w, r) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if series, err := h.series.GetByID(r.Context(), id); err != nil {
		writeServerError(w, r, err)
		return
	} else if series == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return
	}

	var body seriesHardcoverLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	body.ForeignID = strings.TrimSpace(body.ForeignID)
	if body.ForeignID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "foreignId is required"})
		return
	}

	link, err := h.linkFromRequest(r.Context(), id, body, "manual")
	if err != nil {
		if errors.Is(err, errSeriesMetadataProvider) {
			writeUpstreamError(w, err)
			return
		}
		writeServerError(w, r, err)
		return
	}
	if err := h.series.UpsertHardcoverLink(r.Context(), link); err != nil {
		writeHardcoverLinkConflictOr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, link)
}

func (h *SeriesHandler) DeleteHardcoverLink(w http.ResponseWriter, r *http.Request) {
	if !h.requireEnhancedHardcoverAPI(w, r) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	if err := h.series.DeleteHardcoverLink(r.Context(), id); err != nil {
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

func (h *SeriesHandler) HardcoverDiff(w http.ResponseWriter, r *http.Request) {
	if !h.requireEnhancedHardcoverAPI(w, r) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	// Scoped like Get: the diff lists the series' local books (titles and ids
	// in Present, LocalOnly and Uncertain), so it must only see the caller's.
	series, err := h.series.GetByIDForUser(r.Context(), id, auth.ListScopeUserID(r.Context()))
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if series == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "series not found"})
		return
	}
	link := series.HardcoverLink
	if link == nil {
		link, err = h.series.GetHardcoverLink(r.Context(), id)
		if err != nil {
			writeServerError(w, r, err)
			return
		}
	}
	if link == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "hardcover link not found"})
		return
	}
	catalog, err := h.hardcoverCatalog(r.Context(), link.HardcoverSeriesID)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	h.backfillHardcoverSlug(r.Context(), link, catalog)
	diff := buildHardcoverDiff(r.Context(), h.books, auth.ListScopeUserID(r.Context()), series, link, catalog)
	writeJSON(w, http.StatusOK, diff)
}

// backfillHardcoverSlug records the Hardcover slug on a link that predates
// migration 080, so the linked-series "View on Hardcover" link appears without
// asking the user to relink (#1708).
//
// Hung off the diff because that path already holds the catalog: no extra
// upstream call is made, and the series list fetches a diff whenever a linked
// series is expanded. Best effort: a failed write only means the link stays
// unlinkable until the next diff.
func (h *SeriesHandler) backfillHardcoverSlug(ctx context.Context, link *models.SeriesHardcoverLink, catalog *metadata.SeriesCatalog) {
	if link == nil || catalog == nil {
		return
	}
	slug := strings.TrimSpace(catalog.Slug)
	if slug == "" || slug == link.HardcoverSlug {
		return
	}
	link.HardcoverSlug = slug
	if err := h.series.UpsertHardcoverLink(ctx, link); err != nil {
		slog.Warn("could not record hardcover series slug",
			"seriesId", link.SeriesID, "slug", slug, "error", err)
	}
}

func (h *SeriesHandler) searchHardcoverSeries(ctx context.Context, term string, limit int) ([]seriesHardcoverSearchResult, error) {
	if h.meta == nil {
		return nil, errors.New("metadata aggregator is not configured")
	}
	results, err := h.meta.SearchSeries(ctx, term, limit)
	if err != nil {
		return nil, err
	}
	out := make([]seriesHardcoverSearchResult, 0, len(results))
	for _, result := range results {
		out = append(out, mapHardcoverSearchResult(result))
	}
	return out, nil
}

func mapHardcoverSearchResult(result metadata.SeriesSearchResult) seriesHardcoverSearchResult {
	books := result.Books
	if books == nil {
		books = []string{}
	}
	return seriesHardcoverSearchResult{
		ForeignID:    result.ForeignID,
		ProviderID:   result.ProviderID,
		Slug:         result.Slug,
		Title:        result.Title,
		AuthorName:   result.AuthorName,
		BookCount:    result.BookCount,
		ReadersCount: result.ReadersCount,
		Books:        books,
	}
}

func (h *SeriesHandler) scoreHardcoverCandidates(ctx context.Context, series *models.Series, results []seriesHardcoverSearchResult) ([]seriesHardcoverSearchResult, error) {
	candidates := make([]seriesHardcoverSearchResult, 0, len(results))
	for _, result := range results {
		catalog, err := h.meta.GetSeriesCatalog(ctx, result.ForeignID)
		if err != nil {
			return nil, err
		}
		if catalog != nil {
			if result.Slug == "" {
				result.Slug = strings.TrimSpace(catalog.Slug)
			}
			if result.Title == "" {
				result.Title = catalog.Title
			}
			if result.AuthorName == "" {
				result.AuthorName = catalog.AuthorName
			}
			if result.BookCount == 0 {
				result.BookCount = catalog.BookCount
			}
		}
		result.Confidence = scoreHardcoverCandidate(series, result, catalog)
		hasEvidence, err := h.hardcoverCandidateHasLocalEvidence(ctx, series, result, catalog)
		if err != nil {
			return nil, err
		}
		if !hasEvidence && result.Confidence >= autoHardcoverLinkMinConfidence {
			result.Confidence = hardcoverNoEvidenceScoreCap
		}
		candidates = append(candidates, result)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Confidence > candidates[j].Confidence
	})
	return candidates, nil
}

func (h *SeriesHandler) hardcoverCandidateHasLocalEvidence(ctx context.Context, series *models.Series, result seriesHardcoverSearchResult, catalog *metadata.SeriesCatalog) (bool, error) {
	if series == nil {
		return false, nil
	}
	if hardcoverCandidateHasBookOverlap(series, result, catalog) {
		return true, nil
	}
	candidateAuthor := result.AuthorName
	if catalog != nil && strings.TrimSpace(catalog.AuthorName) != "" {
		candidateAuthor = catalog.AuthorName
	}
	if strings.TrimSpace(candidateAuthor) == "" {
		return false, nil
	}
	return h.seriesHasAuthorAgreement(ctx, series, candidateAuthor)
}

func hardcoverCandidateHasBookOverlap(series *models.Series, result seriesHardcoverSearchResult, catalog *metadata.SeriesCatalog) bool {
	if series == nil {
		return false
	}
	for _, local := range series.Books {
		if local.Book == nil {
			continue
		}
		if catalog != nil && bestCatalogMatch(local, catalog.Books, nil).score >= 85 {
			return true
		}
		for _, title := range result.Books {
			if seriesmatch.TitleScore(local.Book.Title, title) >= 85 {
				return true
			}
		}
	}
	return false
}

func (h *SeriesHandler) seriesHasAuthorAgreement(ctx context.Context, series *models.Series, candidateAuthor string) (bool, error) {
	if series == nil {
		return false, nil
	}
	authorsByID := map[int64]string{}
	for _, local := range series.Books {
		if local.Book == nil {
			continue
		}
		localAuthor := ""
		if local.Book.Author != nil {
			localAuthor = local.Book.Author.Name
		}
		if strings.TrimSpace(localAuthor) == "" && local.Book.AuthorID > 0 && h.authors != nil {
			if cached, ok := authorsByID[local.Book.AuthorID]; ok {
				localAuthor = cached
			} else {
				author, err := h.authors.GetByID(ctx, local.Book.AuthorID)
				if err != nil {
					return false, err
				}
				if author != nil {
					localAuthor = author.Name
				}
				authorsByID[local.Book.AuthorID] = localAuthor
			}
		}
		// The series titles already agree, so a pairing that only drops
		// initials is enough here (#2881).
		if textutil.MatchAuthorName(localAuthor, candidateAuthor).ConfirmedByTitle() {
			return true, nil
		}
	}
	return false, nil
}

func scoreHardcoverCandidate(series *models.Series, result seriesHardcoverSearchResult, catalog *metadata.SeriesCatalog) float64 {
	if series == nil {
		return 0
	}
	candidateTitle := result.Title
	if catalog != nil && strings.TrimSpace(catalog.Title) != "" {
		candidateTitle = catalog.Title
	}
	seriesTitleScore := seriesmatch.TitleScore(series.Title, candidateTitle)
	if seriesmatch.NormalizeSeriesName(series.Title) == seriesmatch.NormalizeSeriesName(candidateTitle) {
		seriesTitleScore = 100
	}

	bookTitleScore := 0
	for _, title := range result.Books {
		bookTitleScore = max(bookTitleScore, seriesmatch.TitleScore(series.Title, title))
	}
	if catalog != nil {
		for _, book := range catalog.Books {
			bookTitleScore = max(bookTitleScore, seriesmatch.TitleScore(series.Title, firstNonEmpty(book.Title, book.Book.Title)))
		}
	}

	score := float64(seriesTitleScore)
	if seriesTitleScore < 92 && bookTitleScore >= 92 {
		score = 70
	} else if bookTitleScore > 0 {
		score = 0.75*float64(seriesTitleScore) + 0.25*float64(bookTitleScore)
	}

	if catalog != nil && len(series.Books) > 0 {
		matches := 0
		checked := 0
		for _, local := range series.Books {
			if local.Book == nil {
				continue
			}
			checked++
			if bestCatalogMatch(local, catalog.Books, nil).score >= 85 {
				matches++
			}
		}
		if checked > 0 {
			overlapScore := 65 + 30*(float64(matches)/float64(checked))
			score = maxFloat(score, overlapScore)
		}
	}

	if score > 100 {
		score = 100
	}
	return score / 100
}

func (h *SeriesHandler) linkFromRequest(ctx context.Context, seriesID int64, body seriesHardcoverLinkRequest, linkedBy string) (*models.SeriesHardcoverLink, error) {
	link, _, err := h.linkFromRequestCatalog(ctx, seriesID, body, linkedBy)
	return link, err
}

// linkFromRequestCatalog is linkFromRequest that also reports whether the
// provider's catalogue knew the series. When it did not, the link is only the
// client's own words; PutHardcoverLink accepts that, series creation does not.
func (h *SeriesHandler) linkFromRequestCatalog(ctx context.Context, seriesID int64, body seriesHardcoverLinkRequest, linkedBy string) (*models.SeriesHardcoverLink, bool, error) {
	confidence := body.Confidence
	if confidence <= 0 {
		confidence = 1
	}
	link := &models.SeriesHardcoverLink{
		SeriesID:            seriesID,
		HardcoverSeriesID:   body.ForeignID,
		HardcoverProviderID: firstNonEmpty(body.ProviderID, strings.TrimPrefix(body.ForeignID, "hc-series:")),
		HardcoverSlug:       strings.TrimSpace(body.Slug),
		HardcoverTitle:      body.Title,
		HardcoverAuthorName: body.AuthorName,
		HardcoverBookCount:  body.BookCount,
		Confidence:          confidence,
		LinkedBy:            linkedBy,
	}
	if h.meta == nil {
		return link, false, nil
	}
	catalog, err := h.meta.GetSeriesCatalog(ctx, body.ForeignID)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", errSeriesMetadataProvider, err)
	}
	if catalog == nil {
		return link, false, nil
	}
	link.HardcoverSeriesID = catalog.ForeignID
	link.HardcoverProviderID = catalog.ProviderID
	// The catalog is authoritative over whatever the client echoed back, but a
	// catalog without a slug must not wipe the one the search result carried.
	link.HardcoverSlug = firstNonEmpty(strings.TrimSpace(catalog.Slug), link.HardcoverSlug)
	link.HardcoverTitle = catalog.Title
	link.HardcoverAuthorName = catalog.AuthorName
	link.HardcoverBookCount = catalog.BookCount
	return link, true, nil
}

func (h *SeriesHandler) hardcoverCatalog(ctx context.Context, foreignID string) (*metadata.SeriesCatalog, error) {
	if h.meta == nil {
		return nil, errors.New("metadata aggregator is not configured")
	}
	catalog, err := h.meta.GetSeriesCatalog(ctx, foreignID)
	if err != nil {
		return nil, err
	}
	if catalog == nil {
		return nil, fmt.Errorf("hardcover series %q not found", foreignID)
	}
	return catalog, nil
}
