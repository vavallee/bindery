package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

type relinkUpstreamFixture struct {
	ctx     context.Context
	authors *db.AuthorRepo
	aliases *db.AuthorAliasRepo
	books   *db.BookRepo
	handler *AuthorHandler
}

func newRelinkUpstreamFixture(t *testing.T, provider metadata.Provider, enrichers ...metadata.Provider) *relinkUpstreamFixture {
	t.Helper()

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})

	authorRepo := db.NewAuthorRepo(database)
	aliasRepo := db.NewAuthorAliasRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	return &relinkUpstreamFixture{
		ctx:     context.Background(),
		authors: authorRepo,
		aliases: aliasRepo,
		books:   bookRepo,
		handler: NewAuthorHandler(authorRepo, aliasRepo, bookRepo, nil, metadata.NewAggregator(provider, enrichers...), nil, profileRepo, nil),
	}
}

func (f *relinkUpstreamFixture) createAuthor(t *testing.T, author *models.Author) *models.Author {
	t.Helper()
	if err := f.authors.Create(f.ctx, author); err != nil {
		t.Fatal(err)
	}
	return author
}

func (f *relinkUpstreamFixture) relink(t *testing.T, authorID int64) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/"+strconv.FormatInt(authorID, 10)+"/relink-upstream", bytes.NewReader(nil))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(authorID, 10))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()

	f.handler.RelinkUpstream(rec, req)
	return rec
}

func (f *relinkUpstreamFixture) relinkTo(t *testing.T, authorID int64, foreignID string) *httptest.ResponseRecorder {
	t.Helper()

	return f.relinkToCandidate(t, authorID, foreignID, "")
}

func (f *relinkUpstreamFixture) relinkToCandidate(t *testing.T, authorID int64, foreignID, authorName string) *httptest.ResponseRecorder {
	t.Helper()

	return f.relinkToCandidateAs(t, 0, authorID, foreignID, authorName)
}

func (f *relinkUpstreamFixture) relinkToCandidateAs(t *testing.T, userID int64, authorID int64, foreignID, authorName string) *httptest.ResponseRecorder {
	t.Helper()

	payload := map[string]string{"foreignAuthorId": foreignID}
	if authorName != "" {
		payload["authorName"] = authorName
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/"+strconv.FormatInt(authorID, 10)+"/relink-upstream", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(authorID, 10))
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	if userID != 0 {
		ctx = auth.WithUserID(ctx, userID)
	}
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()

	f.handler.RelinkUpstream(rec, req)
	return rec
}

func (f *relinkUpstreamFixture) candidates(t *testing.T, authorID int64, term string) *httptest.ResponseRecorder {
	t.Helper()

	return f.candidatesAs(t, 0, authorID, term)
}

func (f *relinkUpstreamFixture) candidatesAs(t *testing.T, userID int64, authorID int64, term string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/author/"+strconv.FormatInt(authorID, 10)+"/relink-upstream/candidates?term="+term, nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(authorID, 10))
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	if userID != 0 {
		ctx = auth.WithUserID(ctx, userID)
	}
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()

	f.handler.RelinkCandidates(rec, req)
	return rec
}

func TestRelinkUpstream_RelinksPlaceholderAuthorUsingInitialsFallback(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{
		searchAuthorsByQuery: map[string][]models.Author{
			"J.R.R. Tolkien": {{ForeignID: "OL26320A", Name: "J.R.R. Tolkien"}},
		},
		authors: map[string]*models.Author{
			"OL26320A": {
				ForeignID:        "OL26320A",
				Name:             "J.R.R. Tolkien",
				SortName:         "Tolkien, J.R.R.",
				Description:      "Author of The Hobbit.",
				ImageURL:         "https://example.com/tolkien.jpg",
				MetadataProvider: "openlibrary",
			},
		},
	})

	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "abs:author:lib-books:author-tolkien",
		Name:             "J. R. R. Tolkien",
		SortName:         "Tolkien, J. R. R.",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	})
	rec := fixture.relink(t, existing.ID)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, existing.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.ForeignID != "OL26320A" || got.Name != "J.R.R. Tolkien" || got.MetadataProvider != "openlibrary" {
		t.Fatalf("author = %+v, want relinked upstream Tolkien", got)
	}
	aliases, err := fixture.aliases.ListByAuthor(fixture.ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 1 || aliases[0].Name != "J. R. R. Tolkien" || aliases[0].SourceOLID != "abs:author:lib-books:author-tolkien" {
		t.Fatalf("aliases = %+v, want original placeholder spelling with previous foreign id", aliases)
	}
}

func TestRelinkUpstream_InvalidRequestBodyReturns400(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{})
	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "abs:author:library:emilia-jae",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/"+strconv.FormatInt(existing.ID, 10)+"/relink-upstream", bytes.NewBufferString("{"))
	req.Header.Set("Content-Type", "application/json")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(existing.ID, 10))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()

	fixture.handler.RelinkUpstream(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRelinkUpstream_PreservesNonNormalizedPreviousNameAlias(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{
		authors: map[string]*models.Author{
			"OL398175A": {
				ForeignID:        "OL398175A",
				Name:             "Donald Trump",
				SortName:         "Trump, Donald",
				MetadataProvider: "openlibrary",
			},
		},
	})

	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "abs:author:lib-books:donald-j-trump",
		Name:             "Donald J. Trump",
		SortName:         "Trump, Donald J.",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	})
	rec := fixture.relinkToCandidate(t, existing.ID, "OL398175A", "Donald Trump")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, existing.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.ForeignID != "OL398175A" || got.Name != "Donald Trump" {
		t.Fatalf("author = %+v, want relinked Donald Trump", got)
	}
	aliases, err := fixture.aliases.ListByAuthor(fixture.ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 1 || aliases[0].AuthorID != got.ID || aliases[0].Name != "Donald J. Trump" {
		t.Fatalf("aliases = %+v, want previous name pointing at relinked author", aliases)
	}
	if aliases[0].SourceOLID != "abs:author:lib-books:donald-j-trump" {
		t.Fatalf("alias sourceOlId = %q, want previous foreign id", aliases[0].SourceOLID)
	}
}

func TestRelinkUpstream_PreviousNameAliasFallsBackToNewForeignID(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{
		authors: map[string]*models.Author{
			"OL-CANON": {
				ForeignID:        "OL-CANON",
				Name:             "Canonical Author",
				SortName:         "Author, Canonical",
				MetadataProvider: "openlibrary",
			},
		},
	})

	existing := fixture.createAuthor(t, &models.Author{
		Name:             "Placeholder Author",
		SortName:         "Author, Placeholder",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	})
	rec := fixture.relinkToCandidate(t, existing.ID, "OL-CANON", "Canonical Author")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, existing.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	aliases, err := fixture.aliases.ListByAuthor(fixture.ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 1 || aliases[0].Name != "Placeholder Author" {
		t.Fatalf("aliases = %+v, want previous name alias", aliases)
	}
	if aliases[0].SourceOLID != "OL-CANON" {
		t.Fatalf("alias sourceOlId = %q, want new upstream foreign id fallback", aliases[0].SourceOLID)
	}
}

func TestRelinkUpstream_AutomaticUsesPrimaryProviderWhenEnricherAlsoMatches(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t,
		&searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "openlibrary"},
			searchAuthorsByQuery: map[string][]models.Author{
				"Emilia Jae": {{ForeignID: "OL13200512A", Name: "Emilia Jae", MetadataProvider: "openlibrary"}},
			},
			authors: map[string]*models.Author{
				"OL13200512A": {
					ForeignID:        "OL13200512A",
					Name:             "Emilia Jae",
					SortName:         "Jae, Emilia",
					Description:      "OpenLibrary author.",
					MetadataProvider: "openlibrary",
				},
			},
		},
		&searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "hardcover"},
			searchAuthorsByQuery: map[string][]models.Author{
				"Emilia Jae": {{ForeignID: "hc:emilia-jae", Name: "Emilia Jae", MetadataProvider: "hardcover"}},
			},
		},
	)

	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "abs:author:library:emilia-jae",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	})

	rec := fixture.relink(t, existing.ID)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, existing.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.ForeignID != "OL13200512A" || got.MetadataProvider != "openlibrary" {
		t.Fatalf("author = %+v, want primary OpenLibrary relink", got)
	}
	aliases, err := fixture.aliases.ListByAuthor(fixture.ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 0 {
		t.Fatalf("aliases = %+v, want no alias for exact same-name relink", aliases)
	}
}

func TestRelinkUpstream_ManualCandidateReplacesSparseCanonicalLink(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t,
		&searchableAuthorProvider{stubMetaProvider: stubMetaProvider{name: "openlibrary"}},
		&searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "hardcover"},
			authors: map[string]*models.Author{
				"hc:emilia-jae": {
					ForeignID:        "hc:emilia-jae",
					Name:             "Emilia Jae",
					SortName:         "Jae, Emilia",
					Description:      "Fantasy author.",
					ImageURL:         "https://example.com/emilia.jpg",
					MetadataProvider: "hardcover",
				},
			},
		},
	)

	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:          "OL13200512A",
		Name:               "Emilia Jae",
		SortName:           "Jae, Emilia",
		MetadataProvider:   "openlibrary",
		Monitored:          true,
		MonitorMode:        models.AuthorMonitorModeLatest,
		MonitorLatestCount: 2,
	})
	book := &models.Book{
		ForeignID:        "hc:a-throne-of-wings-and-embers-2024",
		AuthorID:         existing.ID,
		Title:            "A Throne of Wings and Embers",
		SortTitle:        "A Throne of Wings and Embers",
		Status:           models.BookStatusImported,
		MediaType:        models.MediaTypeAudiobook,
		MetadataProvider: "hardcover",
	}
	if err := fixture.books.Create(fixture.ctx, book); err != nil {
		t.Fatal(err)
	}

	rec := fixture.relinkTo(t, existing.ID, "hc:emilia-jae")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, existing.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.ID != existing.ID || got.ForeignID != "hc:emilia-jae" || got.MetadataProvider != "hardcover" {
		t.Fatalf("author identity = %+v, want same ID relinked to Hardcover", got)
	}
	oldIdentifier, err := fixture.authors.GetAuthorIdentifier(fixture.ctx, "OL13200512A")
	if err != nil {
		t.Fatal(err)
	}
	if oldIdentifier == nil || oldIdentifier.AuthorID != existing.ID {
		t.Fatalf("old identifier = %+v, want attached to relinked author %d", oldIdentifier, existing.ID)
	}
	newIdentifier, err := fixture.authors.GetAuthorIdentifier(fixture.ctx, "hc:emilia-jae")
	if err != nil {
		t.Fatal(err)
	}
	if newIdentifier == nil || newIdentifier.AuthorID != existing.ID {
		t.Fatalf("new identifier = %+v, want attached to relinked author %d", newIdentifier, existing.ID)
	}
	if got.Description != "Fantasy author." || got.ImageURL != "https://example.com/emilia.jpg" {
		t.Fatalf("author metadata not updated: %+v", got)
	}
	if got.MonitorMode != models.AuthorMonitorModeLatest || got.MonitorLatestCount != 2 || !got.Monitored {
		t.Fatalf("monitor settings changed unexpectedly: %+v", got)
	}
	books, err := fixture.books.ListByAuthor(fixture.ctx, existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].ID != book.ID {
		t.Fatalf("books = %+v, want existing book preserved", books)
	}
}

func TestRelinkUpstream_ManualCandidateFallsBackToVerifiedSearchResult(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t,
		&searchableAuthorProvider{stubMetaProvider: stubMetaProvider{name: "openlibrary"}},
		&searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "dnb"},
			searchAuthorsByQuery: map[string][]models.Author{
				"Emilia Jae": {{
					ForeignID:        "dnb:123456789",
					Name:             "Emilia Jae",
					SortName:         "Jae, Emilia",
					Description:      "DNB author record.",
					MetadataProvider: "dnb",
				}},
			},
			getAuthorErr: errors.New("dnb does not support author lookup by ID"),
		},
	)

	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "OL13200512A",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	})

	rec := fixture.relinkToCandidate(t, existing.ID, "dnb:123456789", "Emilia Jae")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, existing.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.ForeignID != "dnb:123456789" || got.MetadataProvider != "dnb" || got.Description != "DNB author record." {
		t.Fatalf("author = %+v, want DNB search candidate relink", got)
	}
}

func TestRelinkUpstream_AllowsIdentifierAlreadyAttachedToSameAuthor(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{
		authors: map[string]*models.Author{
			"OL13200512A": {
				ForeignID:        "OL13200512A",
				Name:             "Emilia Jae",
				SortName:         "Jae, Emilia",
				MetadataProvider: "openlibrary",
			},
		},
	})
	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "hc:emilia-jae",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "hardcover",
		Monitored:        true,
	})
	if err := fixture.authors.UpsertAuthorIdentifier(fixture.ctx, existing.ID, "OL13200512A"); err != nil {
		t.Fatal(err)
	}

	rec := fixture.relinkTo(t, existing.ID, "OL13200512A")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, existing.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.ForeignID != "OL13200512A" || got.MetadataProvider != "openlibrary" {
		t.Fatalf("author = %+v, want alternate promoted to primary", got)
	}
}

func TestRelinkUpstream_ManualCandidateRejectsUnverifiedFallback(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t,
		&searchableAuthorProvider{stubMetaProvider: stubMetaProvider{name: "openlibrary"}},
		&searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "dnb"},
			searchAuthorsByQuery: map[string][]models.Author{
				"Emilia Jae": {{ForeignID: "dnb:other", Name: "Emilia Jae", MetadataProvider: "dnb"}},
			},
			getAuthorErr: errors.New("dnb does not support author lookup by ID"),
		},
	)

	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "OL13200512A",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	})

	rec := fixture.relinkToCandidate(t, existing.ID, "dnb:missing", "Emilia Jae")

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, existing.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.ForeignID != existing.ForeignID || got.MetadataProvider != existing.MetadataProvider {
		t.Fatalf("author mutated unexpectedly: %+v", got)
	}
}

func TestRelinkUpstream_RejectsOtherUsersAuthor(t *testing.T) {
	// The cross-user 404 is a tenancy-enforcement property: with the gate off
	// (the default) every read/mutate path is unscoped and the relink must
	// succeed instead (#2243, covered below).
	auth.SetEnforceTenancyForTests(t, true)

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx := context.Background()
	users := db.NewUserRepo(database)
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := users.Create(ctx, "bob", "h2")
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	authorRepo := db.NewAuthorRepo(database)
	aliasRepo := db.NewAuthorAliasRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	handler := NewAuthorHandler(authorRepo, aliasRepo, bookRepo, nil, metadata.NewAggregator(&searchableAuthorProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover"},
		authors: map[string]*models.Author{
			"hc:emilia-jae": {
				ForeignID:        "hc:emilia-jae",
				Name:             "Emilia Jae",
				SortName:         "Jae, Emilia",
				MetadataProvider: "hardcover",
			},
		},
	}), nil, profileRepo, nil)
	aliceAuthor := &models.Author{
		ForeignID:        "abs:author:alice:emilia-jae",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	}
	if err := authorRepo.CreateForUser(ctx, aliceAuthor, alice.ID); err != nil {
		t.Fatalf("seed alice author: %v", err)
	}

	body, _ := json.Marshal(map[string]string{"foreignAuthorId": "hc:emilia-jae"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/"+strconv.FormatInt(aliceAuthor.ID, 10)+"/relink-upstream", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(aliceAuthor.ID, 10))
	req = req.WithContext(auth.WithUserID(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), bob.ID))
	rec := httptest.NewRecorder()

	handler.RelinkUpstream(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := authorRepo.GetByID(ctx, aliceAuthor.ID)
	if err != nil || got == nil {
		t.Fatalf("alice author lookup: %+v err=%v", got, err)
	}
	if got.ForeignID != aliceAuthor.ForeignID || got.MetadataProvider != aliceAuthor.MetadataProvider {
		t.Fatalf("alice author mutated: %+v", got)
	}
}

// relinkTenancyFixture seeds alice's author and returns a handler whose
// aggregator can resolve "hc:emilia-jae", for exercising the relink endpoints
// from bob's context in both tenancy modes (#2243).
func relinkTenancyFixture(t *testing.T) (*relinkUpstreamFixture, *models.Author, int64) {
	t.Helper()

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	users := db.NewUserRepo(database)
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := users.Create(ctx, "bob", "h2")
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	authorRepo := db.NewAuthorRepo(database)
	fixture := &relinkUpstreamFixture{
		ctx:     ctx,
		authors: authorRepo,
		aliases: db.NewAuthorAliasRepo(database),
		books:   db.NewBookRepo(database),
		handler: NewAuthorHandler(authorRepo, db.NewAuthorAliasRepo(database), db.NewBookRepo(database), nil, metadata.NewAggregator(&searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "hardcover"},
			authors: map[string]*models.Author{
				"hc:emilia-jae": {
					ForeignID:        "hc:emilia-jae",
					Name:             "Emilia Jae",
					SortName:         "Jae, Emilia",
					MetadataProvider: "hardcover",
				},
			},
		}), nil, db.NewMetadataProfileRepo(database), nil),
	}
	aliceAuthor := &models.Author{
		ForeignID:        "abs:author:alice:emilia-jae",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	}
	if err := authorRepo.CreateForUser(ctx, aliceAuthor, alice.ID); err != nil {
		t.Fatalf("seed alice author: %v", err)
	}
	return fixture, aliceAuthor, bob.ID
}

// TestRelinkUpstream_TenancyOffAllowsCrossUserAuthor is the regression test
// for #2243: with BINDERY_ENFORCE_TENANCY off (the default) every other
// author endpoint lets a caller whose user id differs from the owner read and
// delete the author, but the relink lookup passed the raw context user id to
// GetByIDForUser and 404ed. The lookup must scope through ListScopeUserID
// like Get and Delete.
func TestRelinkUpstream_TenancyOffAllowsCrossUserAuthor(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	fixture, aliceAuthor, bobID := relinkTenancyFixture(t)

	rec := fixture.relinkToCandidateAs(t, bobID, aliceAuthor.ID, "hc:emilia-jae", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with tenancy enforcement off, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := fixture.authors.GetByID(fixture.ctx, aliceAuthor.ID)
	if err != nil || got == nil {
		t.Fatalf("author lookup: %+v err=%v", got, err)
	}
	if got.ForeignID != "hc:emilia-jae" || got.MetadataProvider != "hardcover" {
		t.Fatalf("author not relinked: foreignID=%q provider=%q", got.ForeignID, got.MetadataProvider)
	}
}

func TestRelinkCandidates_TenancyOffAllowsCrossUserAuthor(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	fixture, aliceAuthor, bobID := relinkTenancyFixture(t)

	rec := fixture.candidatesAs(t, bobID, aliceAuthor.ID, "Emilia+Jae")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with tenancy enforcement off, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRelinkCandidates_TenancyOnRejectsCrossUserAuthor(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	fixture, aliceAuthor, bobID := relinkTenancyFixture(t)

	rec := fixture.candidatesAs(t, bobID, aliceAuthor.ID, "Emilia+Jae")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 with tenancy enforcement on, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRelinkUpstream_HiddenIdentifierConflictDoesNotLeakCanonicalAuthor(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx := context.Background()
	users := db.NewUserRepo(database)
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := users.Create(ctx, "bob", "h2")
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	authorRepo := db.NewAuthorRepo(database)
	fixture := &relinkUpstreamFixture{
		ctx:     ctx,
		authors: authorRepo,
		aliases: db.NewAuthorAliasRepo(database),
		books:   db.NewBookRepo(database),
		handler: NewAuthorHandler(authorRepo, db.NewAuthorAliasRepo(database), db.NewBookRepo(database), nil, metadata.NewAggregator(&searchableAuthorProvider{
			authors: map[string]*models.Author{
				"OL13200512A": {
					ForeignID:        "OL13200512A",
					Name:             "Emilia Jae",
					SortName:         "Jae, Emilia",
					MetadataProvider: "openlibrary",
				},
			},
		}), nil, db.NewMetadataProfileRepo(database), nil),
	}
	aliceAuthor := &models.Author{
		ForeignID:        "hc:emilia-jae",
		Name:             "Canonical Emilia",
		SortName:         "Emilia, Canonical",
		MetadataProvider: "hardcover",
		Monitored:        true,
	}
	if err := authorRepo.CreateForUser(ctx, aliceAuthor, alice.ID); err != nil {
		t.Fatalf("seed alice author: %v", err)
	}
	if err := authorRepo.UpsertAuthorIdentifier(ctx, aliceAuthor.ID, "OL13200512A"); err != nil {
		t.Fatalf("seed alice identifier: %v", err)
	}
	bobAuthor := &models.Author{
		ForeignID:        "abs:author:bob:emilia-jae",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	}
	if err := authorRepo.CreateForUser(ctx, bobAuthor, bob.ID); err != nil {
		t.Fatalf("seed bob author: %v", err)
	}

	rec := fixture.relinkToCandidateAs(t, bob.ID, bobAuthor.ID, "OL13200512A", "")

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if _, ok := resp["canonicalAuthorId"]; ok {
		t.Fatalf("response leaked canonicalAuthorId: %v", resp)
	}
	if _, ok := resp["canonicalAuthor"]; ok {
		t.Fatalf("response leaked canonicalAuthor: %v", resp)
	}
	got, err := authorRepo.GetByID(ctx, bobAuthor.ID)
	if err != nil || got == nil {
		t.Fatalf("bob author lookup: %+v err=%v", got, err)
	}
	if got.ForeignID != bobAuthor.ForeignID || got.MetadataProvider != bobAuthor.MetadataProvider {
		t.Fatalf("bob author mutated unexpectedly: %+v", got)
	}
}

func TestRelinkCandidates_SearchesPrimaryAndEnrichers(t *testing.T) {
	primary := &searchableAuthorProvider{
		stubMetaProvider: stubMetaProvider{name: "openlibrary"},
		searchAuthorsByQuery: map[string][]models.Author{
			"Emilia Jae": {{
				ForeignID:        "OL13200512A",
				Name:             "Emilia Jae",
				ImageURL:         "https://example.com/search-emilia.jpg",
				MetadataProvider: "openlibrary",
			}},
		},
		authors: map[string]*models.Author{
			"OL13200512A": {
				ForeignID:        "OL13200512A",
				Name:             "Emilia Jae",
				ImageURL:         "https://example.com/full-emilia.jpg",
				MetadataProvider: "openlibrary",
			},
		},
	}
	fixture := newRelinkUpstreamFixture(t,
		primary,
		&searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "hardcover"},
			searchAuthorsByQuery: map[string][]models.Author{
				"Emilia Jae": {{ForeignID: "hc:emilia-jae", Name: "Emilia Jae", Description: "Fantasy author.", MetadataProvider: "hardcover"}},
			},
		},
	)
	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "OL13200512A",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	})

	rec := fixture.candidates(t, existing.ID, "Emilia%20Jae")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var got []models.Author
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("candidates = %d, want 1: %+v", len(got), got)
	}
	if got[0].ForeignID != "hc:emilia-jae" {
		t.Fatalf("candidate ids = %+v", got)
	}
	if primary.getAuthorCalls != 0 {
		t.Fatalf("GetAuthor calls = %d, want 0 for candidate image hydration", primary.getAuthorCalls)
	}
	if got[0].ImageURL != "" {
		t.Fatalf("hardcover candidate image = %q, want unchanged empty image", got[0].ImageURL)
	}
}

func TestRelinkCandidates_DefaultsToAuthorNameAndReturnsEmptySlice(t *testing.T) {
	provider := &searchableAuthorProvider{stubMetaProvider: stubMetaProvider{name: "openlibrary"}}
	fixture := newRelinkUpstreamFixture(t, provider)
	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "OL13200512A",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	})

	rec := fixture.candidates(t, existing.ID, "")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != "[]\n" {
		t.Fatalf("body = %q, want empty JSON array", got)
	}
	if len(provider.searchAuthorQueries) != 1 || provider.searchAuthorQueries[0] != "Emilia Jae" {
		t.Fatalf("search queries = %+v, want fallback author name", provider.searchAuthorQueries)
	}
}

func TestRelinkCandidates_ReturnsBadGatewayOnProviderError(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{
		stubMetaProvider: stubMetaProvider{name: "openlibrary"},
		searchAuthorsErr: errors.New("provider unavailable"),
	})
	existing := fixture.createAuthor(t, &models.Author{
		ForeignID:        "OL13200512A",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	})

	rec := fixture.candidates(t, existing.ID, "Emilia%20Jae")

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRelinkCandidates_ReturnsFailedDependencyWithoutMetadataAggregator(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	existing := &models.Author{
		ForeignID:        "OL13200512A",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}
	handler := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/author/"+strconv.FormatInt(existing.ID, 10)+"/relink-upstream/candidates", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(existing.ID, 10))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()

	handler.RelinkCandidates(rec, req)

	if rec.Code != http.StatusFailedDependency {
		t.Fatalf("expected 424, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRelinkUpstream_RejectsCanonicalConflict(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{
		searchAuthorsByQuery: map[string][]models.Author{
			"Andrzej Sapkowski": {{ForeignID: "OL368638A", Name: "Andrzej Sapkowski"}},
		},
		authors: map[string]*models.Author{
			"OL368638A": {
				ForeignID:        "OL368638A",
				Name:             "Andrzej Sapkowski",
				SortName:         "Sapkowski, Andrzej",
				MetadataProvider: "openlibrary",
			},
		},
	})

	placeholder := fixture.createAuthor(t, &models.Author{
		ForeignID:        "abs:author:lib-books:author-sapkowski",
		Name:             "Andrzej Sapkowski",
		SortName:         "Sapkowski, Andrzej",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	})
	canonical := fixture.createAuthor(t, &models.Author{
		ForeignID:        "OL368638A",
		Name:             "Canonical Sapkowski",
		SortName:         "Sapkowski, Canonical",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	})
	rec := fixture.relink(t, placeholder.ID)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if int(resp["canonicalAuthorId"].(float64)) != int(canonical.ID) {
		t.Fatalf("canonicalAuthorId = %v, want %d", resp["canonicalAuthorId"], canonical.ID)
	}
	got, err := fixture.authors.GetByID(fixture.ctx, placeholder.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID placeholder: %v", err)
	}
	if got.ForeignID != placeholder.ForeignID || got.MetadataProvider != placeholder.MetadataProvider {
		t.Fatalf("placeholder author mutated unexpectedly: %+v", got)
	}
}

func TestRelinkUpstream_RejectsAlternateIdentifierConflict(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{
		authors: map[string]*models.Author{
			"OL13200512A": {
				ForeignID:        "OL13200512A",
				Name:             "Emilia Jae",
				SortName:         "Jae, Emilia",
				MetadataProvider: "openlibrary",
			},
		},
	})

	placeholder := fixture.createAuthor(t, &models.Author{
		ForeignID:        "abs:author:lib-books:author-emilia-jae",
		Name:             "Emilia Jae",
		SortName:         "Jae, Emilia",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	})
	canonical := fixture.createAuthor(t, &models.Author{
		ForeignID:        "hc:emilia-jae",
		Name:             "Canonical Emilia",
		SortName:         "Emilia, Canonical",
		MetadataProvider: "hardcover",
		Monitored:        true,
	})
	if err := fixture.authors.UpsertAuthorIdentifier(fixture.ctx, canonical.ID, "OL13200512A"); err != nil {
		t.Fatal(err)
	}

	rec := fixture.relinkTo(t, placeholder.ID, "OL13200512A")

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if int(resp["canonicalAuthorId"].(float64)) != int(canonical.ID) {
		t.Fatalf("canonicalAuthorId = %v, want %d", resp["canonicalAuthorId"], canonical.ID)
	}
	got, err := fixture.authors.GetByID(fixture.ctx, placeholder.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID placeholder: %v", err)
	}
	if got.ForeignID != placeholder.ForeignID || got.MetadataProvider != placeholder.MetadataProvider {
		t.Fatalf("placeholder author mutated unexpectedly: %+v", got)
	}
}

func TestRelinkUpstream_RejectsCanonicalNameConflict(t *testing.T) {
	fixture := newRelinkUpstreamFixture(t, &searchableAuthorProvider{
		searchAuthorsByQuery: map[string][]models.Author{
			"J.R.R. Tolkien": {{ForeignID: "OL26320A", Name: "J.R.R. Tolkien"}},
		},
		authors: map[string]*models.Author{
			"OL26320A": {
				ForeignID:        "OL26320A",
				Name:             "J.R.R. Tolkien",
				SortName:         "Tolkien, J.R.R.",
				Description:      "Author of The Hobbit.",
				MetadataProvider: "openlibrary",
			},
		},
	})

	placeholder := fixture.createAuthor(t, &models.Author{
		ForeignID:        "abs:author:lib-books:author-tolkien",
		Name:             "J. R. R. Tolkien",
		SortName:         "Tolkien, J. R. R.",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	})
	canonical := fixture.createAuthor(t, &models.Author{
		ForeignID:        "manual:tolkien",
		Name:             "J.R.R. Tolkien",
		SortName:         "Tolkien, J.R.R.",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	})
	rec := fixture.relink(t, placeholder.ID)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if int(resp["canonicalAuthorId"].(float64)) != int(canonical.ID) {
		t.Fatalf("canonicalAuthorId = %v, want %d", resp["canonicalAuthorId"], canonical.ID)
	}
	got, err := fixture.authors.GetByID(fixture.ctx, placeholder.ID)
	if err != nil || got == nil {
		t.Fatalf("GetByID placeholder: %v", err)
	}
	if got.ForeignID != placeholder.ForeignID || got.MetadataProvider != placeholder.MetadataProvider {
		t.Fatalf("placeholder author mutated unexpectedly: %+v", got)
	}
}
