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
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

const (
	reconcileReasonNotInCatalogue  = "not_in_current_catalogue"
	reconcileReasonLanguage        = "language_not_allowed"
	reconcileReasonPartBook        = "part_book"
	reconcileReasonMissingDate     = "missing_release_date"
	reconcileReasonFractional      = "fractional_series_position"
	reconcileReasonPages           = "below_minimum_pages"
	reconcileReasonISBN            = "missing_isbn"
	reconcileReasonCatalogueFilter = "catalogue_filter"
)

// CatalogueReconciliationIndeterminateReason identifies why a local row was
// kept because the available provider or profile evidence was not conclusive.
// These reasons are informational only and never make a row eligible for
// deletion.
type CatalogueReconciliationIndeterminateReason string

const (
	reconcileIndeterminateReasonLanguageUnknown        CatalogueReconciliationIndeterminateReason = "language_unknown"
	reconcileIndeterminateReasonLanguageLookupFailed   CatalogueReconciliationIndeterminateReason = "language_evidence_lookup_failed"
	reconcileIndeterminateReasonEditionUnavailable     CatalogueReconciliationIndeterminateReason = "edition_evidence_unavailable"
	reconcileIndeterminateReasonPartialCatalogue       CatalogueReconciliationIndeterminateReason = "partial_catalogue"
	reconcileIndeterminateReasonUnmatchedCrossProvider CatalogueReconciliationIndeterminateReason = "unmatched_cross_provider"
)

// CatalogueReconciliationCandidate is a local, metadata-only Wanted row that
// the current primary-provider catalogue and metadata profile no longer
// accept. It contains no file operation: reconciliation deletes database rows
// only, and only after an explicit apply request.
type CatalogueReconciliationCandidate struct {
	BookID           int64  `json:"bookId"`
	Title            string `json:"title"`
	MetadataProvider string `json:"metadataProvider"`
	Reason           string `json:"reason"`
}

// CatalogueReconciliationIndeterminateRow is a local row that reconciliation
// kept because provider or profile evidence was incomplete. It is deliberately
// separate from CatalogueReconciliationCandidate so it cannot be mistaken for
// a safe deletion target.
type CatalogueReconciliationIndeterminateRow struct {
	BookID           int64                                      `json:"bookId"`
	Title            string                                     `json:"title"`
	MetadataProvider string                                     `json:"metadataProvider"`
	Reason           CatalogueReconciliationIndeterminateReason `json:"reason"`
}

type CatalogueReconciliationSummary struct {
	Total             int            `json:"total"`
	Candidates        int            `json:"candidates"`
	Kept              int            `json:"kept"`
	Protected         int            `json:"protected"`
	ProtectedFiles    int            `json:"protectedFiles"`
	ProtectedImported int            `json:"protectedImported"`
	ProtectedStatus   int            `json:"protectedStatus"`
	ProtectedExcluded int            `json:"protectedExcluded"`
	Indeterminate     int            `json:"indeterminate"`
	Reasons           map[string]int `json:"reasons"`
}

type CatalogueReconciliationApplySummary struct {
	Requested int   `json:"requested"`
	Deleted   int64 `json:"deleted"`
	Skipped   int64 `json:"skipped"`
}

// CatalogueReconciliation is both the preview payload and, after apply, the
// deletion report. ProviderComplete is false when an upstream provider served
// only a partial author catalogue; in that case absence is never used as a
// deletion reason.
type CatalogueReconciliation struct {
	AuthorID          int64                                     `json:"authorId"`
	AuthorName        string                                    `json:"authorName"`
	Provider          string                                    `json:"provider"`
	ProviderComplete  bool                                      `json:"providerComplete"`
	ProfileName       string                                    `json:"profileName"`
	Warning           string                                    `json:"warning,omitempty"`
	Candidates        []CatalogueReconciliationCandidate        `json:"candidates"`
	IndeterminateRows []CatalogueReconciliationIndeterminateRow `json:"indeterminateRows"`
	Summary           CatalogueReconciliationSummary            `json:"summary"`
	Applied           *CatalogueReconciliationApplySummary      `json:"applied,omitempty"`
}

type applyCatalogueReconciliationRequest struct {
	BookIDs []int64 `json:"bookIds"`
}

// PreviewCatalogueReconciliation handles
// GET /api/v1/author/{id}/catalogue-reconciliation. It is read-only: the
// provider is queried afresh and every candidate is reported with a reason.
func (h *AuthorHandler) PreviewCatalogueReconciliation(w http.ResponseWriter, r *http.Request) {
	author, ok := h.ownedAuthorFromRequest(w, r)
	if !ok {
		return
	}
	preview, err := h.buildCatalogueReconciliation(r.Context(), author)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

// ApplyCatalogueReconciliation handles
// POST /api/v1/author/{id}/catalogue-reconciliation. It recomputes the preview
// and intersects it with the requested IDs before issuing one guarded DELETE;
// the client never gets to turn an arbitrary book ID into a deletion.
func (h *AuthorHandler) ApplyCatalogueReconciliation(w http.ResponseWriter, r *http.Request) {
	// Apply deletes rows, so it takes the write check: a user who is not an
	// admin may preview a shared author's catalogue but not prune it.
	author, ok := h.ownedAuthorFromRequestChecked(w, r, auth.CheckWriteOwnership)
	if !ok {
		return
	}
	var req applyCatalogueReconciliationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(req.BookIDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bookIds is required"})
		return
	}

	preview, err := h.buildCatalogueReconciliation(r.Context(), author)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	current := make(map[int64]struct{}, len(preview.Candidates))
	for _, candidate := range preview.Candidates {
		current[candidate.BookID] = struct{}{}
	}
	requested := make(map[int64]struct{}, len(req.BookIDs))
	eligible := make([]int64, 0, len(req.BookIDs))
	for _, id := range req.BookIDs {
		if id <= 0 {
			continue
		}
		if _, duplicate := requested[id]; duplicate {
			continue
		}
		requested[id] = struct{}{}
		if _, stillCandidate := current[id]; stillCandidate {
			eligible = append(eligible, id)
		}
	}
	deleted, err := h.books.DeleteMetadataOnlyWantedByIDs(r.Context(), author.ID, eligible)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	preview.Applied = &CatalogueReconciliationApplySummary{
		Requested: len(requested),
		Deleted:   deleted,
		Skipped:   int64(len(requested)) - deleted,
	}
	writeJSON(w, http.StatusOK, preview)
}

func (h *AuthorHandler) ownedAuthorFromRequest(w http.ResponseWriter, r *http.Request) (*models.Author, bool) {
	return h.ownedAuthorFromRequestChecked(w, r, auth.CheckOwnership)
}

func (h *AuthorHandler) ownedAuthorFromRequestChecked(w http.ResponseWriter, r *http.Request, allowed func(context.Context, int64) bool) (*models.Author, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return nil, false
	}
	author, err := h.authors.GetByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return nil, false
	}
	if author == nil || !allowed(r.Context(), author.OwnerUserID) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "author not found"})
		return nil, false
	}
	return author, true
}

type reconciliationProfile struct {
	name            string
	allowedLangs    []string
	unknownFail     bool
	skipPartBooks   bool
	skipMissingDate bool
	skipFractional  bool
	minPages        int
	skipMissingISBN bool
}

func (h *AuthorHandler) reconciliationProfile(ctx context.Context, author *models.Author) (reconciliationProfile, error) {
	if h.profiles == nil {
		return reconciliationProfile{}, errors.New("metadata profiles are not configured")
	}
	res, err := db.ResolveMetadataProfile(ctx, h.profiles, author)
	if err != nil {
		return reconciliationProfile{}, fmt.Errorf("load metadata profile: %w", err)
	}
	profile := res.Profile
	return reconciliationProfile{
		name:            profile.Name,
		allowedLangs:    models.ParseAllowedLanguages(profile.AllowedLanguages),
		unknownFail:     profile.UnknownLanguageBehavior == models.UnknownLanguageFail,
		skipPartBooks:   profile.SkipPartBooks,
		skipMissingDate: profile.SkipMissingDate,
		skipFractional:  profile.SkipFractionalSeriesPositions,
		minPages:        profile.MinPages,
		skipMissingISBN: profile.SkipMissingISBN,
	}, nil
}

type editionEvidence struct {
	editions []models.Edition
	known    bool
}

func (h *AuthorHandler) buildCatalogueReconciliation(ctx context.Context, author *models.Author) (CatalogueReconciliation, error) {
	if h.meta == nil {
		return CatalogueReconciliation{}, errors.New("metadata aggregator is not configured")
	}
	profile, err := h.reconciliationProfile(ctx, author)
	if err != nil {
		return CatalogueReconciliation{}, err
	}
	snapshot, err := h.meta.GetAuthorWorksSnapshotForAuthor(ctx, *author)
	if err != nil {
		return CatalogueReconciliation{}, fmt.Errorf("fetch current author catalogue: %w", err)
	}
	works := snapshot.Books
	languageEvidence, languageEvidenceErr := h.meta.GetAuthorWorkLanguageEvidence(ctx, works, profile.allowedLangs)
	languageEvidenceFailed := languageEvidenceErr != nil
	if languageEvidenceErr != nil {
		languageEvidence = nil
		slog.Warn("catalogue reconciliation language evidence lookup failed; works will be kept as indeterminate",
			"author", author.Name, "error", languageEvidenceErr)
	}
	if len(profile.allowedLangs) > 0 {
		// Best effort. A still-unknown language is always protected below, even
		// when the normal ingestion policy says unknown=fail: reconciliation
		// cannot distinguish missing metadata from a partial lookup failure.
		h.meta.FillMissingAuthorWorkLanguages(ctx, works)
	}

	editions := make(map[string]editionEvidence)
	if profile.minPages > 0 || profile.skipMissingISBN {
		var mu sync.Mutex
		concurrency.RunBounded(ctx, works, authorAutoSearchConcurrency, func(ctx context.Context, work models.Book) {
			if strings.TrimSpace(work.ForeignID) == "" {
				return
			}
			provider := bookProvider(&work)
			if provider == "dnb" {
				return
			}
			// NB, BnF and BNE works come from the author catalogue with every
			// edition already attached, and their per-work editions lookup
			// is a full GetBook, so the work's own editions are the
			// evidence. None attached is not evidence of no ISBN or too few
			// pages, and on a partial catalogue a work may be missing
			// editions, so then nothing is judged on them. BnF's catalogue
			// is always partial while its 2026 record migration runs, so its
			// works stay indeterminate here rather than costing a BnF
			// request each.
			if provider == "nb" || provider == "bnf" || provider == "bne" {
				if snapshot.Complete && len(work.Editions) > 0 {
					mu.Lock()
					editions[work.ForeignID] = editionEvidence{editions: work.Editions, known: true}
					mu.Unlock()
				}
				return
			}
			found, err := h.meta.GetEditionsFromProvider(ctx, provider, work.ForeignID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				editions[work.ForeignID] = editionEvidence{}
				return
			}
			editions[work.ForeignID] = editionEvidence{editions: found, known: true}
		})
	}

	acceptedIDs := make(map[string]struct{}, len(works))
	indeterminateIDs := make(map[string]CatalogueReconciliationIndeterminateReason)
	rejectedIDs := make(map[string]string, len(works))
	acceptedTitles := indexer.NewTitleIndex[struct{}]()
	indeterminateTitles := indexer.NewTitleIndex[CatalogueReconciliationIndeterminateReason]()
	rejectedTitles := make(map[string]string)
	normalizedAuthor := strings.ToLower(strings.TrimSpace(author.Name))
	for _, work := range works {
		reason, indeterminateReason := reconciliationRejectReason(work, normalizedAuthor, profile, editions[work.ForeignID], languageEvidence, languageEvidenceFailed)
		if reason == "" {
			if strings.TrimSpace(work.ForeignID) != "" {
				acceptedIDs[work.ForeignID] = struct{}{}
			}
			acceptedTitles.Add(work.Title, struct{}{})
			if indeterminateReason != "" {
				if strings.TrimSpace(work.ForeignID) != "" {
					indeterminateIDs[work.ForeignID] = indeterminateReason
				}
				indeterminateTitles.Add(work.Title, indeterminateReason)
			}
			continue
		}
		if strings.TrimSpace(work.ForeignID) != "" {
			rejectedIDs[work.ForeignID] = reason
		}
		if key := indexer.CanonicalDedupKey(work.Title); key != "" {
			rejectedTitles[key] = reason
		}
	}

	// Scoped to the caller: the summary counts every listed row, so listing
	// another account's books under a shared author would let a user learn
	// how many books other libraries hold there.
	localBooks, err := h.books.ListByAuthorIncludingExcludedAndUser(ctx, author.ID, auth.ListScopeUserID(ctx))
	if err != nil {
		return CatalogueReconciliation{}, fmt.Errorf("list local author catalogue: %w", err)
	}
	identifiersByBookID, err := h.books.ListBookIdentifiersByAuthor(ctx, author.ID)
	if err != nil {
		return CatalogueReconciliation{}, fmt.Errorf("list identifiers for author %d: %w", author.ID, err)
	}
	result := CatalogueReconciliation{
		AuthorID:          author.ID,
		AuthorName:        author.Name,
		Provider:          snapshot.Provider,
		ProviderComplete:  snapshot.Complete,
		ProfileName:       profile.name,
		Candidates:        []CatalogueReconciliationCandidate{},
		IndeterminateRows: []CatalogueReconciliationIndeterminateRow{},
		Summary: CatalogueReconciliationSummary{
			Total:   len(localBooks),
			Reasons: map[string]int{},
		},
	}
	if !snapshot.Complete {
		result.Warning = "The provider returned a partial catalogue. Missing works are protected; only explicit profile rejections can be removed."
	}

	for i := range localBooks {
		book := &localBooks[i]
		if !auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
			result.Summary.Protected++
			result.Summary.ProtectedStatus++
			continue
		}
		if book.FilePath != "" || book.EbookFilePath != "" || book.AudiobookFilePath != "" {
			result.Summary.Protected++
			result.Summary.ProtectedFiles++
			continue
		}
		if book.Status == models.BookStatusImported {
			result.Summary.Protected++
			result.Summary.ProtectedImported++
			continue
		}
		if book.Status != models.BookStatusWanted {
			result.Summary.Protected++
			result.Summary.ProtectedStatus++
			continue
		}
		if book.Excluded {
			result.Summary.Protected++
			result.Summary.ProtectedExcluded++
			continue
		}

		identifiers := identifiersByBookID[book.ID]
		ids := make([]string, 0, len(identifiers)+1)
		if strings.TrimSpace(book.ForeignID) != "" {
			ids = append(ids, book.ForeignID)
		}
		for _, identifier := range identifiers {
			if strings.TrimSpace(identifier.ForeignID) != "" {
				ids = append(ids, identifier.ForeignID)
			}
		}
		if anyReconciliationIDAccepted(ids, acceptedIDs) {
			result.Summary.Kept++
			if indeterminateReason := reconciliationIndeterminateReasonForIDs(ids, indeterminateIDs); indeterminateReason != "" {
				result.IndeterminateRows = append(result.IndeterminateRows, catalogueReconciliationIndeterminateRow(book, indeterminateReason))
			}
			continue
		}
		if _, accepted := acceptedTitles.Lookup(book.Title); accepted {
			result.Summary.Kept++
			if indeterminateReason, indeterminate := indeterminateTitles.Lookup(book.Title); indeterminate {
				result.IndeterminateRows = append(result.IndeterminateRows, catalogueReconciliationIndeterminateRow(book, indeterminateReason))
			}
			continue
		}

		reason := reconciliationReasonForIDs(ids, rejectedIDs)
		if reason == "" {
			if titleReason, rejected := rejectedTitles[indexer.CanonicalDedupKey(book.Title)]; rejected {
				reason = titleReason
			}
		}
		if reason == "" {
			if !snapshot.Complete {
				result.Summary.Kept++
				result.IndeterminateRows = append(result.IndeterminateRows, catalogueReconciliationIndeterminateRow(book, reconcileIndeterminateReasonPartialCatalogue))
				continue
			}
			if bookProvider(book) != snapshot.Provider {
				result.Summary.Kept++
				result.IndeterminateRows = append(result.IndeterminateRows, catalogueReconciliationIndeterminateRow(book, reconcileIndeterminateReasonUnmatchedCrossProvider))
				continue
			}
			reason = reconcileReasonNotInCatalogue
		}

		result.Candidates = append(result.Candidates, CatalogueReconciliationCandidate{
			BookID:           book.ID,
			Title:            book.Title,
			MetadataProvider: bookProvider(book),
			Reason:           reason,
		})
		result.Summary.Reasons[reason]++
	}

	sort.Slice(result.Candidates, func(i, j int) bool {
		return strings.ToLower(result.Candidates[i].Title) < strings.ToLower(result.Candidates[j].Title)
	})
	sort.Slice(result.IndeterminateRows, func(i, j int) bool {
		return strings.ToLower(result.IndeterminateRows[i].Title) < strings.ToLower(result.IndeterminateRows[j].Title)
	})
	result.Summary.Candidates = len(result.Candidates)
	result.Summary.Indeterminate = len(result.IndeterminateRows)
	return result, nil
}

func reconciliationRejectReason(work models.Book, normalizedAuthor string, profile reconciliationProfile, evidence editionEvidence, languageEvidence map[string]metadata.AuthorWorkLanguageEvidence, languageEvidenceFailed bool) (string, CatalogueReconciliationIndeterminateReason) {
	normalizedTitle := strings.ToLower(strings.TrimSpace(work.Title))
	if normalizedTitle == "" || normalizedTitle == normalizedAuthor || work.IsCompilation || metadata.IsUnambiguousBundleTitle(work.Title) {
		return reconcileReasonCatalogueFilter, ""
	}
	if len(profile.allowedLangs) > 0 {
		if languageEvidenceFailed {
			return "", reconcileIndeterminateReasonLanguageLookupFailed
		}
		languageAllowed, indeterminate := authorWorkPassesLanguageFilter(&work, profile.allowedLangs, profile.unknownFail, languageEvidence)
		if indeterminate {
			return "", reconcileIndeterminateReasonLanguageUnknown
		}
		if !languageAllowed {
			return reconcileReasonLanguage, ""
		}
	}
	if profile.skipPartBooks && isPartBookTitle(work.Title) {
		return reconcileReasonPartBook, ""
	}
	if profile.skipMissingDate && work.ReleaseDate == nil {
		return reconcileReasonMissingDate, ""
	}
	if profile.skipFractional && onlyFractionalSeriesPositions(&work) {
		return reconcileReasonFractional, ""
	}
	if profile.minPages > 0 || profile.skipMissingISBN {
		if !evidence.known {
			return "", reconcileIndeterminateReasonEditionUnavailable
		}
		if profile.skipMissingISBN && !anyEditionHasISBN(evidence.editions) {
			return reconcileReasonISBN, ""
		}
		if profile.minPages > 0 && !passesMinPagesFilter(evidence.editions, profile.minPages) {
			return reconcileReasonPages, ""
		}
	}
	return "", ""
}

func catalogueReconciliationIndeterminateRow(book *models.Book, reason CatalogueReconciliationIndeterminateReason) CatalogueReconciliationIndeterminateRow {
	return CatalogueReconciliationIndeterminateRow{
		BookID:           book.ID,
		Title:            book.Title,
		MetadataProvider: bookProvider(book),
		Reason:           reason,
	}
}

func anyReconciliationIDAccepted(ids []string, accepted map[string]struct{}) bool {
	for _, id := range ids {
		if _, ok := accepted[id]; ok {
			return true
		}
	}
	return false
}

func reconciliationIndeterminateReasonForIDs(ids []string, reasons map[string]CatalogueReconciliationIndeterminateReason) CatalogueReconciliationIndeterminateReason {
	for _, id := range ids {
		if reason := reasons[id]; reason != "" {
			return reason
		}
	}
	return ""
}

func reconciliationReasonForIDs(ids []string, rejected map[string]string) string {
	for _, id := range ids {
		if reason := rejected[id]; reason != "" {
			return reason
		}
	}
	return ""
}

func bookProvider(book *models.Book) string {
	if provider := strings.ToLower(strings.TrimSpace(book.MetadataProvider)); provider != "" {
		return provider
	}
	return models.BookProviderFromForeignID(book.ForeignID)
}
