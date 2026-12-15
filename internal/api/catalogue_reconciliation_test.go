package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

type partialSnapshotProvider struct {
	stubMetaProvider
	complete bool
}

type failingSnapshotProvider struct {
	stubMetaProvider
	err error
}

func (p *failingSnapshotProvider) GetAuthorWorksSnapshot(_ context.Context, _ string) ([]models.Book, bool, error) {
	return nil, false, p.err
}

type editionResultsProvider struct {
	partialSnapshotProvider
	editions map[string][]models.Edition
	errors   map[string]error
}

func (p *editionResultsProvider) GetEditions(_ context.Context, foreignID string) ([]models.Edition, error) {
	if err := p.errors[foreignID]; err != nil {
		return nil, err
	}
	return p.editions[foreignID], nil
}

func (p *partialSnapshotProvider) GetAuthorWorksSnapshot(_ context.Context, _ string) ([]models.Book, bool, error) {
	return p.works, p.complete, nil
}

type reconciliationFixture struct {
	handler  *AuthorHandler
	author   *models.Author
	books    *db.BookRepo
	profiles *db.MetadataProfileRepo
	database *sql.DB
}

func newReconciliationFixture(t *testing.T, provider metadata.Provider) reconciliationFixture {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	profiles := db.NewMetadataProfileRepo(database)
	profile, err := profiles.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("load default metadata profile: profile=%+v err=%v", profile, err)
	}
	profile.AllowedLanguages = "eng"
	profile.UnknownLanguageBehavior = models.UnknownLanguageFail
	if err := profiles.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}
	author := &models.Author{
		ForeignID: "hc:test-author", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "hardcover", Monitored: true,
	}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	return reconciliationFixture{
		handler:  NewAuthorHandler(authors, nil, books, nil, metadata.NewAggregator(provider), nil, profiles, nil),
		author:   author,
		books:    books,
		profiles: profiles,
		database: database,
	}
}

func (f reconciliationFixture) createBook(t *testing.T, foreignID, title, provider, status string) *models.Book {
	t.Helper()
	book := &models.Book{
		ForeignID: foreignID, AuthorID: f.author.ID, Title: title, SortTitle: title,
		MetadataProvider: provider, Monitored: true, Status: status, MediaType: models.MediaTypeEbook,
	}
	if err := f.books.Create(context.Background(), book); err != nil {
		t.Fatal(err)
	}
	return book
}

func reconciliationRequest(method, target string, authorID int64, body []byte) *http.Request {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(authorID, 10))
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

func assertIndeterminateRow(t *testing.T, got CatalogueReconciliation, book *models.Book, reason CatalogueReconciliationIndeterminateReason) {
	t.Helper()
	if got.Summary.Indeterminate != len(got.IndeterminateRows) {
		t.Fatalf("summary indeterminate = %d, rows = %d", got.Summary.Indeterminate, len(got.IndeterminateRows))
	}
	for _, row := range got.IndeterminateRows {
		if row.BookID == book.ID {
			if row.Title != book.Title || row.MetadataProvider != bookProvider(book) || row.Reason != reason {
				t.Fatalf("indeterminate row = %+v, want book=%+v reason=%q", row, book, reason)
			}
			return
		}
	}
	t.Fatalf("indeterminate rows = %+v, want book %d with reason %q", got.IndeterminateRows, book.ID, reason)
}

func TestPreviewCatalogueReconciliation_ReportsOnlySafeCandidates(t *testing.T) {
	provider := &stubMetaProvider{name: "hardcover", works: []models.Book{
		{ForeignID: "hc:keep", Title: "Keep", Language: "eng", MetadataProvider: "hardcover"},
		{ForeignID: "hc:spanish", Title: "Spanish", Language: "spa", MetadataProvider: "hardcover"},
		{ForeignID: "hc:unknown", Title: "Unknown", Language: "", MetadataProvider: "hardcover"},
	}}
	f := newReconciliationFixture(t, provider)
	keep := f.createBook(t, "hc:keep", "Keep", "hardcover", models.BookStatusWanted)
	spanish := f.createBook(t, "hc:spanish", "Spanish", "hardcover", models.BookStatusWanted)
	previousProvider := f.createBook(t, "OL-stale", "Old OpenLibrary Work", "openlibrary", models.BookStatusWanted)
	missing := f.createBook(t, "hc:missing", "Removed Upstream", "hardcover", models.BookStatusWanted)
	unknown := f.createBook(t, "hc:unknown", "Unknown", "hardcover", models.BookStatusWanted)
	imported := f.createBook(t, "hc:owned", "Owned", "hardcover", models.BookStatusImported)
	withFile := f.createBook(t, "hc:partial-owned", "Partially Owned", "hardcover", models.BookStatusWanted)
	withFile.MediaType = models.MediaTypeBoth
	if err := f.books.Update(context.Background(), withFile); err != nil {
		t.Fatal(err)
	}
	if err := f.books.AddBookFile(context.Background(), withFile.ID, models.MediaTypeEbook, "/library/owned.epub"); err != nil {
		t.Fatal(err)
	}
	excluded := f.createBook(t, "hc:excluded", "Excluded", "hardcover", models.BookStatusWanted)
	if err := f.books.SetExcluded(context.Background(), excluded.ID, true); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	f.handler.PreviewCatalogueReconciliation(rec, reconciliationRequest(http.MethodGet, "/api/v1/author/1/catalogue-reconciliation", f.author.ID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got CatalogueReconciliation
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if !got.ProviderComplete || got.Provider != "hardcover" {
		t.Errorf("provider status = %q complete=%v", got.Provider, got.ProviderComplete)
	}
	wantReasons := map[int64]string{
		spanish.ID: reconcileReasonLanguage,
		missing.ID: reconcileReasonNotInCatalogue,
	}
	if len(got.Candidates) != len(wantReasons) {
		t.Fatalf("candidates = %+v, want %d", got.Candidates, len(wantReasons))
	}
	for _, candidate := range got.Candidates {
		if want := wantReasons[candidate.BookID]; want != candidate.Reason {
			t.Errorf("candidate %d reason = %q, want %q", candidate.BookID, candidate.Reason, want)
		}
	}
	if got.Summary.ProtectedFiles != 1 || got.Summary.ProtectedImported != 1 || got.Summary.ProtectedExcluded != 1 {
		t.Errorf("protection summary = %+v", got.Summary)
	}
	if got.Summary.Indeterminate != 2 {
		t.Errorf("indeterminate = %d, want unknown-language and unmatched previous-provider rows", got.Summary.Indeterminate)
	}
	assertIndeterminateRow(t, got, unknown, reconcileIndeterminateReasonLanguageUnknown)
	assertIndeterminateRow(t, got, previousProvider, reconcileIndeterminateReasonUnmatchedCrossProvider)
	if got.Summary.Kept != 3 {
		t.Errorf("kept = %d, want accepted, unknown-language, and unmatched previous-provider rows (%q and %q included)", got.Summary.Kept, keep.Title, unknown.Title)
	}
	_ = imported
}

func TestPreviewCatalogueReconciliation_UnmatchedCrossProviderRowsAreIndeterminate(t *testing.T) {
	provider := &partialSnapshotProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover"},
		complete:         true,
	}
	f := newReconciliationFixture(t, provider)
	titles := []string{
		"HellBound Books’ Anthology of Science Fiction: Volume One",
		"Shallow River",
		"Where’s Molly",
	}
	localBooks := make([]*models.Book, 0, len(titles))
	for i, title := range titles {
		localBooks = append(localBooks, f.createBook(t, fmt.Sprintf("audible:hdc-%d", i), title, "audible", models.BookStatusWanted))
	}

	preview, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 0 {
		t.Fatalf("unmatched Audible rows became removal candidates: %+v", preview.Candidates)
	}
	if preview.Summary.Kept != len(titles) || preview.Summary.Indeterminate != len(titles) {
		t.Fatalf("summary = %+v, want %d kept and indeterminate rows", preview.Summary, len(titles))
	}
	for _, book := range localBooks {
		assertIndeterminateRow(t, preview, book, reconcileIndeterminateReasonUnmatchedCrossProvider)
	}
}

func TestPreviewCatalogueReconciliation_SameProviderAbsenceRemainsCandidate(t *testing.T) {
	provider := &partialSnapshotProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover"},
		complete:         true,
	}
	f := newReconciliationFixture(t, provider)
	local := f.createBook(t, "hc:missing", "Missing Hardcover Work", "hardcover", models.BookStatusWanted)

	preview, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 1 || preview.Candidates[0].BookID != local.ID ||
		preview.Candidates[0].Reason != reconcileReasonNotInCatalogue {
		t.Fatalf("candidates = %+v, want same-provider absence with reason %q", preview.Candidates, reconcileReasonNotInCatalogue)
	}
}

func TestPreviewCatalogueReconciliation_ExplicitRejectionWinsAcrossProviders(t *testing.T) {
	provider := &partialSnapshotProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
			{ForeignID: "hc:foreign", Title: "Matched Foreign Work", Language: "spa", MetadataProvider: "hardcover"},
		}},
		complete: true,
	}
	f := newReconciliationFixture(t, provider)
	local := f.createBook(t, "audible:foreign", "Matched Foreign Work", "audible", models.BookStatusWanted)

	preview, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 1 || preview.Candidates[0].BookID != local.ID ||
		preview.Candidates[0].Reason != reconcileReasonLanguage {
		t.Fatalf("candidates = %+v, want cross-provider candidate with explicit reason %q", preview.Candidates, reconcileReasonLanguage)
	}
}

func TestApplyCatalogueReconciliation_CannotDeleteUnmatchedCrossProviderRow(t *testing.T) {
	provider := &partialSnapshotProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover"},
		complete:         true,
	}
	f := newReconciliationFixture(t, provider)
	local := f.createBook(t, "audible:underland", "Gregor the Overlander", "audible", models.BookStatusWanted)

	preview, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 0 || preview.Summary.Kept != 1 || preview.Summary.Indeterminate != 1 {
		t.Fatalf("preview = %+v, want one indeterminate kept row", preview)
	}
	assertIndeterminateRow(t, preview, local, reconcileIndeterminateReasonUnmatchedCrossProvider)

	body, err := json.Marshal(applyCatalogueReconciliationRequest{BookIDs: []int64{local.ID}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	f.handler.ApplyCatalogueReconciliation(rec, reconciliationRequest(
		http.MethodPost,
		"/api/v1/author/1/catalogue-reconciliation",
		f.author.ID,
		body,
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var applied CatalogueReconciliation
	if err := json.NewDecoder(rec.Body).Decode(&applied); err != nil {
		t.Fatal(err)
	}
	if applied.Applied == nil || applied.Applied.Requested != 1 || applied.Applied.Deleted != 0 || applied.Applied.Skipped != 1 {
		t.Fatalf("apply summary = %+v, want requested=1 deleted=0 skipped=1", applied.Applied)
	}
	if book, err := f.books.GetByID(context.Background(), local.ID); err != nil || book == nil {
		t.Fatalf("unmatched cross-provider row was deleted: book=%+v err=%v", book, err)
	}
}

func TestPreviewCatalogueReconciliation_TranslatedDefaultKeepsEnglishAudibleRow(t *testing.T) {
	provider := &languageEvidenceMetaProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
			{ForeignID: "hc:translated-default", Title: "Corrupt", Language: "por", MetadataProvider: "hardcover"},
		}},
		evidence: map[string]metadata.AuthorWorkLanguageEvidence{
			"hc:translated-default": {State: metadata.AuthorWorkLanguageAllowed, Language: "eng"},
		},
	}
	f := newReconciliationFixture(t, provider)
	local := f.createBook(t, "audible:B01CZ0WTEM", "Corrupt", "audible", models.BookStatusWanted)
	local.Language = "eng"
	local.MediaType = models.MediaTypeAudiobook
	if err := f.books.Update(context.Background(), local); err != nil {
		t.Fatal(err)
	}

	preview, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 0 {
		t.Fatalf("translated default made the English Audible row removable: %+v", preview.Candidates)
	}
	if preview.Summary.Kept != 1 || preview.Summary.Indeterminate != 0 {
		t.Errorf("summary = %+v, want one definitively kept row", preview.Summary)
	}
	if provider.calls != 1 {
		t.Errorf("language evidence calls = %d, want 1", provider.calls)
	}
}

func TestPreviewCatalogueReconciliation_IncompleteLanguageEvidenceIsIndeterminate(t *testing.T) {
	provider := &languageEvidenceMetaProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
			{ForeignID: "hc:ambiguous", Title: "Ambiguous", MetadataProvider: "hardcover"},
		}},
		evidence: map[string]metadata.AuthorWorkLanguageEvidence{
			"hc:ambiguous": {State: metadata.AuthorWorkLanguageIndeterminate},
		},
	}
	f := newReconciliationFixture(t, provider)
	local := f.createBook(t, "hc:ambiguous", "Ambiguous", "hardcover", models.BookStatusWanted)

	preview, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 0 {
		t.Fatalf("incomplete language evidence produced a removal candidate: %+v", preview.Candidates)
	}
	if preview.Summary.Kept != 1 || preview.Summary.Indeterminate != 1 {
		t.Errorf("summary = %+v, want one indeterminate kept row", preview.Summary)
	}
	assertIndeterminateRow(t, preview, local, reconcileIndeterminateReasonLanguageUnknown)
}

func TestPreviewCatalogueReconciliation_LanguageEvidenceFailureIsIndeterminate(t *testing.T) {
	provider := &languageEvidenceMetaProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
			{ForeignID: "hc:translated-default", Title: "Translated Default", Language: "por", MetadataProvider: "hardcover"},
		}},
		evidence: map[string]metadata.AuthorWorkLanguageEvidence{
			"hc:translated-default": {State: metadata.AuthorWorkLanguageIndeterminate},
		},
		err: errors.New("language evidence unavailable"),
	}
	f := newReconciliationFixture(t, provider)
	local := f.createBook(t, "hc:translated-default", "Translated Default", "hardcover", models.BookStatusWanted)

	preview, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Candidates) != 0 {
		t.Fatalf("failed language lookup produced a removal candidate: %+v", preview.Candidates)
	}
	if preview.Summary.Kept != 1 || preview.Summary.Indeterminate != 1 {
		t.Errorf("summary = %+v, want one indeterminate kept row", preview.Summary)
	}
	assertIndeterminateRow(t, preview, local, reconcileIndeterminateReasonLanguageLookupFailed)
	if provider.calls != 1 {
		t.Errorf("language evidence calls = %d, want 1", provider.calls)
	}
}

func TestApplyCatalogueReconciliation_RecomputesAndProtectsNewFiles(t *testing.T) {
	provider := &stubMetaProvider{name: "hardcover", works: []models.Book{
		{ForeignID: "hc:keep", Title: "Keep", Language: "eng", MetadataProvider: "hardcover"},
	}}
	f := newReconciliationFixture(t, provider)
	deleteMe := f.createBook(t, "hc:gone", "Gone", "hardcover", models.BookStatusWanted)
	becameOwned := f.createBook(t, "hc:owned-after-preview", "Owned after preview", "hardcover", models.BookStatusWanted)
	becameOwned.MediaType = models.MediaTypeBoth
	if err := f.books.Update(context.Background(), becameOwned); err != nil {
		t.Fatal(err)
	}

	preview, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil || len(preview.Candidates) != 2 {
		t.Fatalf("preview candidates=%+v err=%v", preview.Candidates, err)
	}
	if err := f.books.AddBookFile(context.Background(), becameOwned.ID, models.MediaTypeEbook, "/library/new.epub"); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(applyCatalogueReconciliationRequest{BookIDs: []int64{deleteMe.ID, becameOwned.ID}})
	rec := httptest.NewRecorder()
	f.handler.ApplyCatalogueReconciliation(rec, reconciliationRequest(http.MethodPost, "/api/v1/author/1/catalogue-reconciliation", f.author.ID, body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got CatalogueReconciliation
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Applied == nil || got.Applied.Deleted != 1 || got.Applied.Skipped != 1 {
		t.Fatalf("apply summary = %+v", got.Applied)
	}
	if book, _ := f.books.GetByID(context.Background(), deleteMe.ID); book != nil {
		t.Errorf("eligible metadata-only row survived: %+v", book)
	}
	if book, _ := f.books.GetByID(context.Background(), becameOwned.ID); book == nil {
		t.Error("file-bearing row was deleted after preview")
	}
}

func TestApplyCatalogueReconciliation_UsesOnlyUniqueCurrentCandidates(t *testing.T) {
	provider := &stubMetaProvider{name: "hardcover"}
	f := newReconciliationFixture(t, provider)
	deleteMe := f.createBook(t, "hc:gone", "Gone", "hardcover", models.BookStatusWanted)
	body, err := json.Marshal(applyCatalogueReconciliationRequest{
		BookIDs: []int64{0, -1, deleteMe.ID, deleteMe.ID, deleteMe.ID + 999},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	f.handler.ApplyCatalogueReconciliation(rec, reconciliationRequest(
		http.MethodPost,
		"/api/v1/author/1/catalogue-reconciliation",
		f.author.ID,
		body,
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got CatalogueReconciliation
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Applied == nil || got.Applied.Requested != 2 || got.Applied.Deleted != 1 || got.Applied.Skipped != 1 {
		t.Fatalf("apply summary = %+v, want requested=2 deleted=1 skipped=1", got.Applied)
	}
}

func TestPreviewCatalogueReconciliation_PartialProviderNeverUsesAbsence(t *testing.T) {
	provider := &partialSnapshotProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
			{ForeignID: "hc:spanish", Title: "Spanish", Language: "spa", MetadataProvider: "hardcover"},
		}},
		complete: false,
	}
	f := newReconciliationFixture(t, provider)
	missing := f.createBook(t, "hc:not-returned", "Not returned", "hardcover", models.BookStatusWanted)
	spanish := f.createBook(t, "hc:spanish", "Spanish", "hardcover", models.BookStatusWanted)

	got, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if got.ProviderComplete || got.Warning == "" {
		t.Fatalf("partial snapshot not reported: %+v", got)
	}
	if len(got.Candidates) != 1 || got.Candidates[0].BookID != spanish.ID {
		t.Fatalf("partial candidates = %+v, want only explicit language rejection", got.Candidates)
	}
	if got.Summary.Indeterminate != 1 {
		t.Fatalf("indeterminate = %d, want the missing local row", got.Summary.Indeterminate)
	}
	assertIndeterminateRow(t, got, missing, reconcileIndeterminateReasonPartialCatalogue)
	if book, _ := f.books.GetByID(context.Background(), missing.ID); book == nil {
		t.Fatal("preview mutated the database")
	}
}

func TestPreviewCatalogueReconciliation_RejectedEmptyIDDoesNotMatchLocalBook(t *testing.T) {
	provider := &partialSnapshotProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
			{ForeignID: "", Title: "Rejected Provider Work", Language: "spa", MetadataProvider: "hardcover"},
		}},
		complete: false,
	}
	f := newReconciliationFixture(t, provider)
	local := f.createBook(t, "", "Unrelated Local Book", "hardcover", models.BookStatusWanted)

	got, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Candidates) != 0 {
		t.Fatalf("candidates = %+v, want empty-id local book protected by partial snapshot", got.Candidates)
	}
	if got.Summary.Kept != 1 || got.Summary.Indeterminate != 1 {
		t.Fatalf("summary = %+v, want unrelated local book kept as indeterminate", got.Summary)
	}
	if book, err := f.books.GetByID(context.Background(), local.ID); err != nil || book == nil {
		t.Fatalf("local book missing after preview: book=%+v err=%v", book, err)
	}
}

func TestPreviewCatalogueReconciliation_AcceptedEmptyIDDoesNotKeepLocalBook(t *testing.T) {
	provider := &partialSnapshotProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
			{ForeignID: "", Title: "Accepted Provider Work", Language: "eng", MetadataProvider: "hardcover"},
		}},
		complete: true,
	}
	f := newReconciliationFixture(t, provider)
	local := f.createBook(t, "", "Unrelated Local Book", "hardcover", models.BookStatusWanted)

	got, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Candidates) != 1 || got.Candidates[0].BookID != local.ID ||
		got.Candidates[0].Reason != reconcileReasonNotInCatalogue {
		t.Fatalf("candidates = %+v, want unrelated local book missing from current catalogue", got.Candidates)
	}
	if got.Summary.Kept != 0 {
		t.Fatalf("kept = %d, want 0", got.Summary.Kept)
	}
}

func TestPreviewCatalogueReconciliation_InvalidID(t *testing.T) {
	rec := httptest.NewRecorder()
	h := &AuthorHandler{}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/author/nope/catalogue-reconciliation", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "nope")
	h.PreviewCatalogueReconciliation(rec, req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestApplyCatalogueReconciliation_RejectsInvalidRequests(t *testing.T) {
	provider := &stubMetaProvider{name: "hardcover"}
	f := newReconciliationFixture(t, provider)
	tests := []struct {
		name string
		body []byte
	}{
		{name: "invalid json", body: []byte(`{`)},
		{name: "missing book ids", body: []byte(`{}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			f.handler.ApplyCatalogueReconciliation(rec, reconciliationRequest(
				http.MethodPost,
				"/api/v1/author/1/catalogue-reconciliation",
				f.author.ID,
				tt.body,
			))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}

	rec := httptest.NewRecorder()
	f.handler.ApplyCatalogueReconciliation(rec, reconciliationRequest(
		http.MethodPost, "/api/v1/author/0/catalogue-reconciliation", 0, []byte(`{"bookIds":[1]}`),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid author status = %d, want 400", rec.Code)
	}
}

func TestCatalogueReconciliation_ReportsDependencyAndStorageErrors(t *testing.T) {
	t.Run("preview without metadata aggregator", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		f.handler.meta = nil
		rec := httptest.NewRecorder()
		f.handler.PreviewCatalogueReconciliation(rec, reconciliationRequest(
			http.MethodGet, "/api/v1/author/1/catalogue-reconciliation", f.author.ID, nil,
		))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("apply without metadata aggregator", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		f.handler.meta = nil
		rec := httptest.NewRecorder()
		f.handler.ApplyCatalogueReconciliation(rec, reconciliationRequest(
			http.MethodPost, "/api/v1/author/1/catalogue-reconciliation", f.author.ID, []byte(`{"bookIds":[1]}`),
		))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("profile configuration failure", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		f.handler.profiles = nil
		_, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
		if err == nil || !strings.Contains(err.Error(), "metadata profiles") {
			t.Fatalf("error = %v, want metadata profile configuration error", err)
		}
	})

	t.Run("provider failure", func(t *testing.T) {
		providerErr := errors.New("provider unavailable")
		f := newReconciliationFixture(t, &failingSnapshotProvider{
			stubMetaProvider: stubMetaProvider{name: "hardcover"},
			err:              providerErr,
		})
		_, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
		if !errors.Is(err, providerErr) {
			t.Fatalf("error = %v, want wrapped provider error", err)
		}
	})

	t.Run("local catalogue query failure", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		if _, err := f.database.ExecContext(context.Background(), "DROP TABLE books"); err != nil {
			t.Fatal(err)
		}
		_, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
		if err == nil || !strings.Contains(err.Error(), "list local author catalogue") {
			t.Fatalf("error = %v, want local catalogue context", err)
		}
	})

	t.Run("identifier query failure", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		f.createBook(t, "hc:gone", "Gone", "hardcover", models.BookStatusWanted)
		if _, err := f.database.ExecContext(context.Background(), "DROP TABLE book_identifiers"); err != nil {
			t.Fatal(err)
		}
		_, err := f.handler.buildCatalogueReconciliation(context.Background(), f.author)
		if err == nil || !strings.Contains(err.Error(), "list identifiers for author "+strconv.FormatInt(f.author.ID, 10)) {
			t.Fatalf("error = %v, want identifier context", err)
		}
	})

	t.Run("guarded delete failure", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		candidate := f.createBook(t, "hc:gone", "Gone", "hardcover", models.BookStatusWanted)
		if _, err := f.database.ExecContext(context.Background(), `
			CREATE TRIGGER fail_reconciliation_delete
			BEFORE DELETE ON books
			BEGIN
				SELECT RAISE(ABORT, 'blocked delete');
			END`); err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(applyCatalogueReconciliationRequest{BookIDs: []int64{candidate.ID}})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		f.handler.ApplyCatalogueReconciliation(rec, reconciliationRequest(
			http.MethodPost, "/api/v1/author/1/catalogue-reconciliation", f.author.ID, body,
		))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
		}
		if book, err := f.books.GetByID(context.Background(), candidate.ID); err != nil || book == nil {
			t.Fatalf("candidate missing after failed delete: book=%+v err=%v", book, err)
		}
	})
}

func TestOwnedAuthorFromRequest_RejectsMissingUnownedAndUnavailableAuthors(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		rec := httptest.NewRecorder()
		f.handler.PreviewCatalogueReconciliation(rec, reconciliationRequest(
			http.MethodGet, "/api/v1/author/999/catalogue-reconciliation", f.author.ID+999, nil,
		))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("owned by another user", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		owner, err := db.NewUserRepo(f.database).Create(context.Background(), "author-owner", "password-hash")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.database.ExecContext(context.Background(), "UPDATE authors SET owner_user_id = ? WHERE id = ?", owner.ID, f.author.ID); err != nil {
			t.Fatal(err)
		}
		t.Setenv(auth.EnforceTenancyEnv, "true")
		req := reconciliationRequest(http.MethodGet, "/api/v1/author/1/catalogue-reconciliation", f.author.ID, nil)
		ctx := auth.WithUserRole(auth.WithUserID(req.Context(), 7), "user")
		rec := httptest.NewRecorder()
		f.handler.PreviewCatalogueReconciliation(rec, req.WithContext(ctx))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("repository unavailable", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		if err := f.database.Close(); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		f.handler.PreviewCatalogueReconciliation(rec, reconciliationRequest(
			http.MethodGet, "/api/v1/author/1/catalogue-reconciliation", f.author.ID, nil,
		))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestReconciliationProfile_ReportsConfigurationErrors(t *testing.T) {
	if _, err := (&AuthorHandler{}).reconciliationProfile(context.Background(), &models.Author{}); err == nil {
		t.Fatal("missing profile repository returned nil error")
	}

	// A missing profile is no longer an error: the shared resolver substitutes
	// the default profile (#4132). See metadata_profile_missing_test.go.
	t.Run("profile not found falls back to the default", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		missingID := int64(999)
		author := *f.author
		author.MetadataProfileID = &missingID
		got, err := f.handler.reconciliationProfile(context.Background(), &author)
		if err != nil {
			t.Fatalf("error = %v, want the default profile", err)
		}
		if got.name != "Standard" {
			t.Fatalf("profile = %q, want the seeded default", got.name)
		}
	})

	t.Run("profile query failure", func(t *testing.T) {
		f := newReconciliationFixture(t, &stubMetaProvider{name: "hardcover"})
		if _, err := f.database.ExecContext(context.Background(), "DROP TABLE metadata_profiles"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.handler.reconciliationProfile(context.Background(), f.author); err == nil || !strings.Contains(err.Error(), "load metadata profile") {
			t.Fatalf("error = %v, want load context", err)
		}
	})
}

func TestBuildCatalogueReconciliation_UsesConservativeEditionAndIdentityEvidence(t *testing.T) {
	pages100 := 100
	pages300 := 300
	editionErr := errors.New("edition lookup failed")
	provider := &editionResultsProvider{
		partialSnapshotProvider: partialSnapshotProvider{
			stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
				{ForeignID: "", Title: "No ID", Language: "eng", MetadataProvider: "hardcover"},
				{ForeignID: "dnb:123", Title: "DNB Work", Language: "eng", MetadataProvider: "dnb"},
				{ForeignID: "hc:short", Title: "Short Work", Language: "eng", MetadataProvider: "hardcover"},
				{ForeignID: "hc:error", Title: "Edition Error", Language: "eng", MetadataProvider: "hardcover"},
				{ForeignID: "hc:accepted", Title: "Accepted Work", Language: "eng", MetadataProvider: "hardcover"},
				{ForeignID: "hc:spanish", Title: "Matched Spanish", Language: "spa", MetadataProvider: "hardcover"},
			}},
			complete: true,
		},
		editions: map[string][]models.Edition{
			"hc:short":    {{NumPages: &pages100}},
			"hc:accepted": {{NumPages: &pages300}},
		},
		errors: map[string]error{"hc:error": editionErr},
	}
	f := newReconciliationFixture(t, provider)
	profile, err := f.profiles.GetByID(context.Background(), models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("load profile: profile=%+v err=%v", profile, err)
	}
	profile.MinPages = 200
	if err := f.profiles.Update(context.Background(), profile); err != nil {
		t.Fatal(err)
	}

	noID := f.createBook(t, "local:no-id", "No ID", "hardcover", models.BookStatusWanted)
	dnb := f.createBook(t, "dnb:123", "DNB Work", "dnb", models.BookStatusWanted)
	short := f.createBook(t, "hc:short", "Short Work", "hardcover", models.BookStatusWanted)
	editionUnknown := f.createBook(t, "hc:error", "Edition Error", "hardcover", models.BookStatusWanted)
	alias := f.createBook(t, "OL-alias", "Different Local Title", "openlibrary", models.BookStatusWanted)
	if err := f.books.UpsertBookIdentifier(context.Background(), alias.ID, "hc:accepted"); err != nil {
		t.Fatal(err)
	}
	titleMatch := f.createBook(t, "OL-title", "Accepted Work", "openlibrary", models.BookStatusWanted)
	rejectedTitle := f.createBook(t, "OL-spanish", "Matched Spanish", "openlibrary", models.BookStatusWanted)
	fallbackProvider := f.createBook(t, "OL-stale", "Stale Work", "", models.BookStatusWanted)
	skippedStatus := f.createBook(t, "hc:skipped", "Skipped", "hardcover", models.BookStatusSkipped)
	otherOwner, err := db.NewUserRepo(f.database).Create(context.Background(), "other-owner", "password-hash")
	if err != nil {
		t.Fatal(err)
	}
	nonOwner := &models.Book{
		ForeignID: "hc:other-owner", AuthorID: f.author.ID, Title: "Other Owner", SortTitle: "Other Owner",
		MetadataProvider: "hardcover", Monitored: true, Status: models.BookStatusWanted,
		MediaType: models.MediaTypeEbook, OwnerUserID: otherOwner.ID,
	}
	if err := f.books.Create(context.Background(), nonOwner); err != nil {
		t.Fatal(err)
	}

	// The caller owns every row above; a user who is not an admin may only
	// prune their own rows, so a shared row with no owner is protected like
	// another user's.
	caller, err := db.NewUserRepo(f.database).Create(context.Background(), "caller", "password-hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.database.Exec(`UPDATE books SET owner_user_id = ? WHERE owner_user_id IS NULL`, caller.ID); err != nil {
		t.Fatal(err)
	}
	unowned := f.createBook(t, "hc:unowned", "Unowned", "hardcover", models.BookStatusWanted)

	t.Setenv(auth.EnforceTenancyEnv, "true")
	ctx := auth.WithUserRole(auth.WithUserID(context.Background(), caller.ID), "user")
	got, err := f.handler.buildCatalogueReconciliation(ctx, f.author)
	if err != nil {
		t.Fatal(err)
	}
	wantCandidates := map[int64]string{
		short.ID:         reconcileReasonPages,
		rejectedTitle.ID: reconcileReasonLanguage,
	}
	if len(got.Candidates) != len(wantCandidates) {
		t.Fatalf("candidates = %+v, want %d", got.Candidates, len(wantCandidates))
	}
	for _, candidate := range got.Candidates {
		if want := wantCandidates[candidate.BookID]; candidate.Reason != want {
			t.Errorf("candidate %d reason = %q, want %q", candidate.BookID, candidate.Reason, want)
		}
	}
	if got.Summary.Indeterminate != 4 {
		t.Errorf("indeterminate = %d, want no-ID, DNB, edition-error, and unmatched previous-provider rows kept", got.Summary.Indeterminate)
	}
	assertIndeterminateRow(t, got, noID, reconcileIndeterminateReasonEditionUnavailable)
	assertIndeterminateRow(t, got, dnb, reconcileIndeterminateReasonEditionUnavailable)
	assertIndeterminateRow(t, got, editionUnknown, reconcileIndeterminateReasonEditionUnavailable)
	assertIndeterminateRow(t, got, fallbackProvider, reconcileIndeterminateReasonUnmatchedCrossProvider)
	if got.Summary.ProtectedStatus < 2 {
		t.Errorf("protected status = %d, want skipped and unowned rows", got.Summary.ProtectedStatus)
	}
	// Another account's book under the shared author is not counted at all:
	// a total that includes it tells the caller it exists.
	if want := 10; got.Summary.Total != want {
		t.Errorf("total = %d, want %d (the caller's nine rows plus the unowned one, not the other account's)", got.Summary.Total, want)
	}
	for _, protected := range []*models.Book{noID, dnb, editionUnknown, alias, titleMatch, fallbackProvider, skippedStatus, nonOwner, unowned} {
		if book, err := f.books.GetByID(context.Background(), protected.ID); err != nil || book == nil {
			t.Errorf("protected book %q missing: book=%+v err=%v", protected.Title, book, err)
		}
	}
}

// NB and BnF works arrive from the author catalogue with every edition
// attached, so the per-work editions lookup (a full GetBook each) is skipped
// and the work's own editions are the evidence. A work that somehow has none
// stays indeterminate: no editions is not proof of no ISBN or too few pages.
// On a partial catalogue (page cap, failed series recall, BnF's unlinked 2026
// records) a work may be missing editions, so none of them is judged on that
// evidence.
func TestBuildCatalogueReconciliation_NBUsesTheWorksOwnEditions(t *testing.T) {
	for _, tc := range []struct{ provider, authorID string }{
		{"nb", "nb:author:10000001"},
		{"bnf", "bnf:author:11885918"},
	} {
		for _, complete := range []bool{true, false} {
			name := tc.provider
			id := func(s string) string { return name + ":" + s }
			pages100, pages300 := 100, 300
			isbn := "9788200000011"
			lookupErr := errors.New("per-work editions lookup must not run for " + name + " works")
			provider := &editionResultsProvider{
				partialSnapshotProvider: partialSnapshotProvider{
					stubMetaProvider: stubMetaProvider{name: name, works: []models.Book{
						{ForeignID: id("long"), Title: "Long Work", Language: "eng", MetadataProvider: name,
							Editions: []models.Edition{{NumPages: &pages300, ISBN13: &isbn}}},
						{ForeignID: id("short"), Title: "Short Work", Language: "eng", MetadataProvider: name,
							Editions: []models.Edition{{NumPages: &pages100, ISBN13: &isbn}}},
						{ForeignID: id("bare"), Title: "Bare Work", Language: "eng", MetadataProvider: name},
					}},
					complete: complete,
				},
				errors: map[string]error{id("long"): lookupErr, id("short"): lookupErr, id("bare"): lookupErr},
			}
			f := newReconciliationFixture(t, provider)
			profile, err := f.profiles.GetByID(context.Background(), models.DefaultMetadataProfileID)
			if err != nil || profile == nil {
				t.Fatalf("load profile: profile=%+v err=%v", profile, err)
			}
			profile.MinPages = 200
			if err := f.profiles.Update(context.Background(), profile); err != nil {
				t.Fatal(err)
			}
			long := f.createBook(t, id("long"), "Long Work", name, models.BookStatusWanted)
			short := f.createBook(t, id("short"), "Short Work", name, models.BookStatusWanted)
			bare := f.createBook(t, id("bare"), "Bare Work", name, models.BookStatusWanted)
			f.author.ForeignID = tc.authorID // the snapshot routes by prefix

			ctx := auth.WithUserRole(auth.WithUserID(context.Background(), 7), "user")
			got, err := f.handler.buildCatalogueReconciliation(ctx, f.author)
			if err != nil {
				t.Fatal(err)
			}
			assertIndeterminateRow(t, got, bare, reconcileIndeterminateReasonEditionUnavailable)
			if !complete {
				if len(got.Candidates) != 0 {
					t.Errorf("%s partial catalogue: candidates = %+v, want none judged on its editions", name, got.Candidates)
				}
				assertIndeterminateRow(t, got, short, reconcileIndeterminateReasonEditionUnavailable)
				assertIndeterminateRow(t, got, long, reconcileIndeterminateReasonEditionUnavailable)
				continue
			}
			if len(got.Candidates) != 1 || got.Candidates[0].BookID != short.ID || got.Candidates[0].Reason != reconcileReasonPages {
				t.Errorf("%s candidates = %+v, want only the short work, for pages", name, got.Candidates)
			}
			for _, row := range got.IndeterminateRows {
				if row.BookID == long.ID || row.BookID == short.ID {
					t.Errorf("%s %q is indeterminate (%s): its own editions were not used", name, row.Title, row.Reason)
				}
			}
		}
	}
}

func TestReconciliationRejectReason_ProfileReasonsAndIndeterminateEvidence(t *testing.T) {
	pages100 := 100
	pages250 := 250
	tests := []struct {
		name                    string
		work                    models.Book
		profile                 reconciliationProfile
		editionEvidence         editionEvidence
		languageEvidence        map[string]metadata.AuthorWorkLanguageEvidence
		languageEvidenceFailed  bool
		wantReason              string
		wantIndeterminateReason CatalogueReconciliationIndeterminateReason
	}{
		{name: "accepted", work: models.Book{Title: "Dune"}},
		{name: "empty title", work: models.Book{}, wantReason: reconcileReasonCatalogueFilter},
		{name: "author self reference", work: models.Book{Title: "Test Author"}, wantReason: reconcileReasonCatalogueFilter},
		{name: "provider compilation", work: models.Book{Title: "Stories", IsCompilation: true}, wantReason: reconcileReasonCatalogueFilter},
		{name: "unambiguous bundle", work: models.Book{Title: "Dune Box Set"}, wantReason: reconcileReasonCatalogueFilter},
		{
			name: "known language rejected", work: models.Book{Title: "Libro", Language: "spa"},
			profile: reconciliationProfile{allowedLangs: []string{"eng"}}, wantReason: reconcileReasonLanguage,
		},
		{
			name: "unknown language kept", work: models.Book{Title: "Unknown"},
			profile: reconciliationProfile{allowedLangs: []string{"eng"}, unknownFail: true}, wantIndeterminateReason: reconcileIndeterminateReasonLanguageUnknown,
		},
		{
			name:    "allowed edition overrides translated default",
			work:    models.Book{ForeignID: "hc:translated", Title: "Translated", Language: "por"},
			profile: reconciliationProfile{allowedLangs: []string{"eng"}, unknownFail: true},
			languageEvidence: map[string]metadata.AuthorWorkLanguageEvidence{
				"hc:translated": {State: metadata.AuthorWorkLanguageAllowed, Language: "eng"},
			},
		},
		{
			name:    "definitive non-allowed evidence rejects work",
			work:    models.Book{ForeignID: "hc:foreign", Title: "Foreign", Language: "eng"},
			profile: reconciliationProfile{allowedLangs: []string{"eng"}}, wantReason: reconcileReasonLanguage,
			languageEvidence: map[string]metadata.AuthorWorkLanguageEvidence{
				"hc:foreign": {State: metadata.AuthorWorkLanguageNotAllowed, Language: "spa"},
			},
		},
		{
			name:    "indeterminate evidence protects blank scalar",
			work:    models.Book{ForeignID: "hc:unknown", Title: "Unknown"},
			profile: reconciliationProfile{allowedLangs: []string{"eng"}, unknownFail: true}, wantIndeterminateReason: reconcileIndeterminateReasonLanguageUnknown,
			languageEvidence: map[string]metadata.AuthorWorkLanguageEvidence{
				"hc:unknown": {State: metadata.AuthorWorkLanguageIndeterminate},
			},
		},
		{
			name:    "indeterminate evidence uses allowed scalar",
			work:    models.Book{ForeignID: "hc:allowed-scalar", Title: "Allowed", Language: "eng"},
			profile: reconciliationProfile{allowedLangs: []string{"eng"}, unknownFail: true},
			languageEvidence: map[string]metadata.AuthorWorkLanguageEvidence{
				"hc:allowed-scalar": {State: metadata.AuthorWorkLanguageIndeterminate},
			},
		},
		{
			name:    "indeterminate evidence uses non-allowed scalar",
			work:    models.Book{ForeignID: "hc:non-allowed-scalar", Title: "Foreign", Language: "por"},
			profile: reconciliationProfile{allowedLangs: []string{"eng"}, unknownFail: true},
			languageEvidence: map[string]metadata.AuthorWorkLanguageEvidence{
				"hc:non-allowed-scalar": {State: metadata.AuthorWorkLanguageIndeterminate},
			},
			wantReason: reconcileReasonLanguage,
		},
		{
			name:                    "failed evidence lookup protects non-allowed scalar",
			work:                    models.Book{ForeignID: "hc:failed", Title: "Failed", Language: "por"},
			profile:                 reconciliationProfile{allowedLangs: []string{"eng"}, unknownFail: true},
			languageEvidenceFailed:  true,
			wantIndeterminateReason: reconcileIndeterminateReasonLanguageLookupFailed,
		},
		{
			name: "part book", work: models.Book{Title: "The New Turing Omnibus"},
			profile: reconciliationProfile{skipPartBooks: true}, wantReason: reconcileReasonPartBook,
		},
		{
			name: "missing date", work: models.Book{Title: "Undated"},
			profile: reconciliationProfile{skipMissingDate: true}, wantReason: reconcileReasonMissingDate,
		},
		{
			name:    "fractional series position",
			work:    models.Book{Title: "Dead Drop", SeriesRefs: []models.SeriesRef{{Position: "7.5"}}},
			profile: reconciliationProfile{skipFractional: true}, wantReason: reconcileReasonFractional,
		},
		{
			name:    "whole number in another series kept",
			work:    models.Book{Title: "The Triple Frontier", SeriesRefs: []models.SeriesRef{{Position: "7.6"}, {Position: "1"}}},
			profile: reconciliationProfile{skipFractional: true},
		},
		{
			name: "whole number only in AllSeriesRefs kept",
			work: models.Book{Title: "Cold Warrior", SeriesRefs: []models.SeriesRef{{Position: "0.5"}},
				AllSeriesRefs: []models.SeriesRef{{Position: "0.5"}, {Position: "1"}}},
			profile: reconciliationProfile{skipFractional: true},
		},
		{
			name: "no series position kept", work: models.Book{Title: "Standalone"},
			profile: reconciliationProfile{skipFractional: true},
		},
		{
			name: "edition lookup unavailable", work: models.Book{Title: "Unresolved"},
			profile: reconciliationProfile{minPages: 200}, wantIndeterminateReason: reconcileIndeterminateReasonEditionUnavailable,
		},
		{
			name: "missing isbn", work: models.Book{Title: "No ISBN"},
			profile: reconciliationProfile{skipMissingISBN: true}, editionEvidence: editionEvidence{known: true}, wantReason: reconcileReasonISBN,
		},
		{
			name: "below page floor", work: models.Book{Title: "Short"},
			profile:         reconciliationProfile{minPages: 200},
			editionEvidence: editionEvidence{known: true, editions: []models.Edition{{NumPages: &pages100}}},
			wantReason:      reconcileReasonPages,
		},
		{
			name: "page floor accepted", work: models.Book{Title: "Long"},
			profile:         reconciliationProfile{minPages: 200},
			editionEvidence: editionEvidence{known: true, editions: []models.Edition{{NumPages: &pages250}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason, indeterminateReason := reconciliationRejectReason(tt.work, "test author", tt.profile, tt.editionEvidence, tt.languageEvidence, tt.languageEvidenceFailed)
			if reason != tt.wantReason || indeterminateReason != tt.wantIndeterminateReason {
				t.Fatalf("reason=%q indeterminate=%q, want %q/%q", reason, indeterminateReason, tt.wantReason, tt.wantIndeterminateReason)
			}
		})
	}
}
