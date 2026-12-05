package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// TestCreateAuthor_DuplicateConstraint_Returns409 is a regression test for
// issue #91: when the database INSERT fails with a UNIQUE constraint violation
// (the race-condition path where GetByForeignID passes but the row already
// exists by the time the INSERT executes), the handler must return 409 instead
// of 500.
func TestCreateAuthor_DuplicateConstraint_Returns409(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	const existingForeignID = "OL_DUPL_99A"

	// Pre-populate the DB with an author that has existingForeignID.
	existing := &models.Author{
		ForeignID: existingForeignID, Name: "Existing Author", SortName: "Author, Existing",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	// The metadata provider returns an author with the *same* ForeignID as the
	// one already in the DB, even though the request uses a different ID. This
	// reproduces the race-condition path: GetByForeignID("OL_NEW") returns nil
	// (check passes), but meta.GetAuthor returns ForeignID="OL_DUPL_99A" which
	// already exists, so the INSERT hits the UNIQUE constraint.
	provider := &fixedAuthorProvider{
		result: &models.Author{
			ForeignID:        existingForeignID,
			Name:             "Existing Author",
			SortName:         "Author, Existing",
			MetadataProvider: "openlibrary",
		},
	}
	agg := metadata.NewAggregator(provider)

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL_NEW_99A", // different from existingForeignID — GetByForeignID passes
		"authorName":      "Existing Author",
		"monitored":       false,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Create(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for UNIQUE constraint violation, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal("response body not valid JSON:", err)
	}
	if resp["error"] == "" {
		t.Error("expected non-empty error field in response body")
	}
	if _, ok := resp["canonicalAuthor"]; !ok {
		t.Error("expected canonicalAuthor in response body")
	}
}

func TestCreateAuthor_DirectDuplicateReturnsCanonicalAuthor(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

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

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(&stubMetaProvider{}), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL13200512A",
		"authorName":      "Emilia Jae",
		"monitored":       true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Create(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if int(resp["canonicalAuthorId"].(float64)) != int(existing.ID) {
		t.Fatalf("canonicalAuthorId = %v, want %d", resp["canonicalAuthorId"], existing.ID)
	}
	if resp["canonicalAuthor"] == nil {
		t.Fatalf("canonicalAuthor missing from response: %+v", resp)
	}
}

func TestCreateAuthor_AlternateDuplicateReturnsCanonicalAuthor(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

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
	if err := authorRepo.UpsertAuthorIdentifier(ctx, existing.ID, "hc:emilia-jae"); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(&stubMetaProvider{}), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "hc:emilia-jae",
		"authorName":      "Emilia Jae",
		"monitored":       true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Create(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if int(resp["canonicalAuthorId"].(float64)) != int(existing.ID) {
		t.Fatalf("canonicalAuthorId = %v, want %d", resp["canonicalAuthorId"], existing.ID)
	}
	if resp["canonicalAuthor"] == nil {
		t.Fatalf("canonicalAuthor missing from response: %+v", resp)
	}
}

func TestCreateAuthor_UsesCanonicalMetadataAndRecordsAlias(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	aliasRepo := db.NewAuthorAliasRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	provider := &fixedAuthorProvider{
		result: &models.Author{
			ForeignID:        "OL23919A",
			Name:             "J. K. Rowling",
			SortName:         "Rowling, J. K.",
			Description:      "Canonical author row",
			ImageURL:         "https://example.com/jk.jpg",
			MetadataProvider: "openlibrary",
		},
	}

	h := NewAuthorHandler(authorRepo, aliasRepo, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL23919A",
		"authorName":      "J.K. Rowling",
		"monitored":       true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Create(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	authors, err := authorRepo.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 1 {
		t.Fatalf("authors = %d, want 1", len(authors))
	}
	if authors[0].Name != "J. K. Rowling" {
		t.Fatalf("name = %q, want canonical name", authors[0].Name)
	}
	aliases, err := aliasRepo.ListByAuthor(context.Background(), authors[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 1 || aliases[0].Name != "J.K. Rowling" {
		t.Fatalf("aliases = %+v, want J.K. Rowling alias", aliases)
	}
}

func TestCreateAuthor_UsesGlobalMonitorDefaultsWhenOmitted(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	if err := settingsRepo.Set(ctx, SettingAuthorDefaultMonitorMode, models.AuthorMonitorModeFuture); err != nil {
		t.Fatal(err)
	}
	if err := settingsRepo.Set(ctx, SettingAuthorDefaultMonitorLatestCount, "4"); err != nil {
		t.Fatal(err)
	}

	provider := &fixedAuthorProvider{
		result: &models.Author{
			ForeignID:        "OL-GLOBAL-A",
			Name:             "Global Defaults",
			SortName:         "Defaults, Global",
			MetadataProvider: "openlibrary",
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), settingsRepo, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL-GLOBAL-A",
		"authorName":      "Global Defaults",
		"monitored":       true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Create(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := authorRepo.GetByForeignID(ctx, "OL-GLOBAL-A")
	if err != nil || got == nil {
		t.Fatalf("fetch author: %v, got=%+v", err, got)
	}
	if got.MonitorMode != models.AuthorMonitorModeFuture || got.MonitorLatestCount != 4 {
		t.Fatalf("monitor defaults = %q/%d, want future/4", got.MonitorMode, got.MonitorLatestCount)
	}
}

// TestCreateAuthor_AcceptsMonitorNewItems: the Add Author dialog now offers
// Monitor new items, so Create has to take it. Before this it was Update only,
// and "catalogue once, never let a refresh grow it" could not be said at add
// time. Invalid values are rejected the same way Update rejects them.
func TestCreateAuthor_AcceptsMonitorNewItems(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()
	provider := &fixedAuthorProvider{
		result: &models.Author{
			ForeignID:        "OL-MNI-A",
			Name:             "New Items",
			SortName:         "Items, New",
			MetadataProvider: "openlibrary",
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), settingsRepo, profileRepo, nil)

	post := func(body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.Create(rec, req)
		return rec
	}

	if rec := post(map[string]any{"foreignAuthorId": "OL-MNI-A", "authorName": "New Items", "monitored": true, "monitorNewItems": "bogus"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid monitorNewItems: expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := post(map[string]any{"foreignAuthorId": "OL-MNI-A", "authorName": "New Items", "monitored": true, "monitorNewItems": "none"}); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := authorRepo.GetByForeignID(ctx, "OL-MNI-A")
	if err != nil || got == nil {
		t.Fatalf("fetch author: %v, got=%+v", err, got)
	}
	if got.MonitorNewItems != models.AuthorMonitorNewItemsNone {
		t.Fatalf("monitorNewItems = %q, want none", got.MonitorNewItems)
	}
}

func TestCreateAuthor_RelinksExistingABSAuthor(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	aliasRepo := db.NewAuthorAliasRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	existing := &models.Author{
		ForeignID:        "abs:author:lib-books:author-tolkien",
		Name:             "J. R. R. Tolkien",
		SortName:         "Tolkien, J. R. R.",
		MetadataProvider: "audiobookshelf",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	provider := &fixedAuthorProvider{
		result: &models.Author{
			ForeignID:        "OL26320A",
			Name:             "J.R.R. Tolkien",
			SortName:         "Tolkien, J.R.R.",
			Description:      "Author of The Hobbit.",
			ImageURL:         "https://example.com/tolkien.jpg",
			MetadataProvider: "openlibrary",
		},
	}
	h := NewAuthorHandler(authorRepo, aliasRepo, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL26320A",
		"authorName":      "J.R.R. Tolkien",
		"monitored":       true,
		"searchOnAdd":     false,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Create(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	authors, err := authorRepo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 1 {
		t.Fatalf("authors = %d, want 1", len(authors))
	}
	got := authors[0]
	if got.ID != existing.ID || got.ForeignID != "OL26320A" || got.Name != "J.R.R. Tolkien" || got.MetadataProvider != "openlibrary" {
		t.Fatalf("author = %+v, want relinked existing Tolkien", got)
	}
	aliases, err := aliasRepo.ListByAuthor(ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 1 || aliases[0].Name != "J. R. R. Tolkien" {
		t.Fatalf("aliases = %+v, want old ABS spelling", aliases)
	}
}

func TestCreateAuthor_HiddenIdentifierConflictDoesNotLeakCanonicalAuthor(t *testing.T) {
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

	provider := &fixedAuthorProvider{
		result: &models.Author{
			ForeignID:        "OL13200512A",
			Name:             "Emilia Jae",
			SortName:         "Jae, Emilia",
			MetadataProvider: "openlibrary",
		},
	}
	h := NewAuthorHandler(authorRepo, aliasRepo, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL13200512A",
		"authorName":      "Emilia Jae",
		"monitored":       true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(auth.WithUserID(req.Context(), bob.ID))
	rec := httptest.NewRecorder()

	h.Create(rec, req)

	// Alice's author carrying OL13200512A as an alternate id used to block
	// bob's relink with a 409. Authors are keyed per owner since #3555, so
	// bob's own Emilia Jae is relinked to the id, and nothing about alice's
	// author reaches the response or changes.
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (bob's own author relinked), got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if _, ok := resp["canonicalAuthorId"]; ok {
		t.Fatalf("response leaked canonicalAuthorId: %v", resp)
	}
	if id, _ := resp["id"].(float64); int64(id) != bobAuthor.ID {
		t.Fatalf("response is author %v, want bob's %d", resp["id"], bobAuthor.ID)
	}
	got, err := authorRepo.GetByID(ctx, bobAuthor.ID)
	if err != nil || got == nil || got.ForeignID != "OL13200512A" || got.OwnerUserID != bob.ID {
		t.Fatalf("bob author after relink = %+v err=%v", got, err)
	}
	alices, err := authorRepo.GetByID(ctx, aliceAuthor.ID)
	if err != nil || alices == nil || alices.ForeignID != "hc:emilia-jae" || alices.OwnerUserID != alice.ID {
		t.Fatalf("alice author changed: %+v err=%v", alices, err)
	}
	ids, err := authorRepo.ListAuthorIdentifiers(ctx, aliceAuthor.ID)
	if err != nil || len(ids) != 2 {
		t.Fatalf("alice's identifiers = %+v err=%v, want her two untouched", ids, err)
	}
}

func TestCreateAuthor_HiddenPrimaryConflictDoesNotLeakCanonicalAuthor(t *testing.T) {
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
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	aliceAuthor := &models.Author{
		ForeignID:        "OL13200512A",
		Name:             "Canonical Emilia",
		SortName:         "Emilia, Canonical",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.CreateForUser(ctx, aliceAuthor, alice.ID); err != nil {
		t.Fatalf("seed alice author: %v", err)
	}

	provider := &fixedAuthorProvider{
		result: &models.Author{
			ForeignID:        "OL13200512A",
			Name:             "Emilia Jae",
			SortName:         "Jae, Emilia",
			MetadataProvider: "openlibrary",
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL13200512A",
		"authorName":      "Emilia Jae",
		"monitored":       true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(auth.WithUserID(req.Context(), bob.ID))
	rec := httptest.NewRecorder()

	h.Create(rec, req)

	// Bob used to get a 409 here because alice held the id. Since #3555 he
	// gets his own row; the response is that row, never alice's.
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 (bob's own row), got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if _, ok := resp["canonicalAuthorId"]; ok {
		t.Fatalf("response leaked canonicalAuthorId: %v", resp)
	}
	if id, _ := resp["id"].(float64); id == 0 || int64(id) == aliceAuthor.ID {
		t.Fatalf("response is author %v, want a new row for bob (alice's is %d)", resp["id"], aliceAuthor.ID)
	}
	if got, err := authorRepo.GetByID(ctx, aliceAuthor.ID); err != nil || got == nil || got.ForeignID != aliceAuthor.ForeignID || got.Name != "Canonical Emilia" {
		t.Fatalf("alice author after Create = %+v err=%v", got, err)
	}
	if bobs, err := authorRepo.GetByForeignIDForUser(ctx, "OL13200512A", bob.ID); err != nil || bobs == nil || bobs.OwnerUserID != bob.ID {
		t.Fatalf("bob's row = %+v err=%v", bobs, err)
	}
}

func TestCreateAuthor_RejectsNormalizedDuplicate(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	aliasRepo := db.NewAuthorAliasRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	existing := &models.Author{
		ForeignID:        "OL23919A",
		Name:             "J. K. Rowling",
		SortName:         "Rowling, J. K.",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	provider := &fixedAuthorProvider{
		result: &models.Author{
			ForeignID:        "OL_NEW_ROWLING",
			Name:             "J.K. Rowling",
			SortName:         "Rowling, J.K.",
			MetadataProvider: "openlibrary",
		},
	}
	h := NewAuthorHandler(authorRepo, aliasRepo, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL_NEW_ROWLING",
		"authorName":      "J.K. Rowling",
		"monitored":       true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.Create(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if int(resp["canonicalAuthorId"].(float64)) != int(existing.ID) {
		t.Fatalf("canonicalAuthorId = %v, want %d", resp["canonicalAuthorId"], existing.ID)
	}
	authors, err := authorRepo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 1 {
		t.Fatalf("authors = %d, want 1", len(authors))
	}
}

// TestCreateAuthor_StampsProviderMismatch is the regression test for #2237:
// with metadata.primary_provider = hardcover, a Hardcover author-search miss
// makes the add flow create an author from another provider, and that author
// syncs from the other provider forever. The fallback used to be silent; the
// response must now name both providers so the UI can surface it.
func TestCreateAuthor_StampsProviderMismatch(t *testing.T) {
	newHandler := func(t *testing.T) (*AuthorHandler, *db.AuthorRepo) {
		t.Helper()
		database, err := db.OpenMemory()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = database.Close() })
		primary := &searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "hardcover"},
			authors: map[string]*models.Author{
				"hc:jane-doe": {
					ForeignID:        "hc:jane-doe",
					Name:             "Jane Doe",
					SortName:         "Doe, Jane",
					MetadataProvider: "hardcover",
				},
			},
		}
		enricher := &searchableAuthorProvider{
			stubMetaProvider: stubMetaProvider{name: "openlibrary"},
			authors: map[string]*models.Author{
				"OL999A": {
					ForeignID:        "OL999A",
					Name:             "John Roe",
					SortName:         "Roe, John",
					MetadataProvider: "openlibrary",
				},
			},
		}
		authorRepo := db.NewAuthorRepo(database)
		return NewAuthorHandler(authorRepo, db.NewAuthorAliasRepo(database), db.NewBookRepo(database), nil, metadata.NewAggregator(primary, enricher), nil, db.NewMetadataProfileRepo(database), nil), authorRepo
	}

	create := func(t *testing.T, h *AuthorHandler, foreignID, name string, wantStatus int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"foreignAuthorId": foreignID,
			"authorName":      name,
			"monitored":       true,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/author", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.Create(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("expected %d, got %d: %s", wantStatus, rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	requireMismatch := func(t *testing.T, resp map[string]any) {
		t.Helper()
		mismatch, ok := resp["providerMismatch"].(map[string]any)
		if !ok {
			t.Fatalf("providerMismatch missing from response: %v", resp)
		}
		if mismatch["primaryProvider"] != "hardcover" || mismatch["linkedProvider"] != "openlibrary" {
			t.Fatalf("providerMismatch = %v, want hardcover/openlibrary", mismatch)
		}
	}

	t.Run("openlibrary record under hardcover primary is flagged", func(t *testing.T) {
		h, _ := newHandler(t)
		requireMismatch(t, create(t, h, "OL999A", "John Roe", http.StatusCreated))
	})

	t.Run("hardcover record under hardcover primary is not flagged", func(t *testing.T) {
		h, _ := newHandler(t)
		resp := create(t, h, "hc:jane-doe", "Jane Doe", http.StatusCreated)
		if _, ok := resp["providerMismatch"]; ok {
			t.Fatalf("unexpected providerMismatch in response: %v", resp)
		}
	})

	// The add flow's other success path: the name matches an existing
	// relinkable local author (abs:/calibre: import), so Create relinks it to
	// the fetched record and returns 200 instead of 201. The stamp must ride
	// that response too.
	t.Run("relinked canonical author under hardcover primary is flagged", func(t *testing.T) {
		h, authorRepo := newHandler(t)
		local := &models.Author{
			ForeignID:        "abs:author:john-roe",
			Name:             "John Roe",
			SortName:         "Roe, John",
			MetadataProvider: "audiobookshelf",
			Monitored:        true,
		}
		if err := authorRepo.Create(context.Background(), local); err != nil {
			t.Fatalf("seed local author: %v", err)
		}
		requireMismatch(t, create(t, h, "OL999A", "John Roe", http.StatusOK))
	})

	// Defensive guards: a nil author, a handler without an aggregator, and an
	// aggregator without a wired primary must all leave the record unstamped.
	t.Run("guards leave the author unstamped", func(t *testing.T) {
		noMeta := &AuthorHandler{}
		noMeta.stampProviderMismatch(nil)
		author := &models.Author{ForeignID: "OL999A"}
		noMeta.stampProviderMismatch(author)
		if author.ProviderMismatch != nil {
			t.Fatalf("nil-aggregator handler stamped the author: %+v", author.ProviderMismatch)
		}
		noPrimary := &AuthorHandler{meta: metadata.NewAggregator(nil)}
		noPrimary.stampProviderMismatch(author)
		if author.ProviderMismatch != nil {
			t.Fatalf("primaryless aggregator stamped the author: %+v", author.ProviderMismatch)
		}
	})
}

// TestFetchAuthorForCreate_LabelsProviderFromForeignID: when the provider
// lookup fails or is not configured, the author is built from the request and
// labelled with the provider its foreign id belongs to (#2117). DNB has no
// author lookup by id at all, so every DNB author added from a search result
// took this path and was labelled openlibrary.
func TestFetchAuthorForCreate_LabelsProviderFromForeignID(t *testing.T) {
	cases := []struct{ id, want string }{
		{"dnb:gnd:118540238", "dnb"},
		{"hc:andy-weir", "hardcover"},
		{"OL7234434A", "openlibrary"},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			// No metadata configured.
			h := &AuthorHandler{}
			got, err := h.fetchAuthorForCreate(context.Background(), tc.id, "Some Author")
			if err != nil {
				t.Fatal(err)
			}
			if got.MetadataProvider != tc.want {
				t.Errorf("without metadata: metadata_provider = %q, want %q", got.MetadataProvider, tc.want)
			}
			// Metadata configured, but nothing answers for the id.
			h = &AuthorHandler{meta: metadata.NewAggregator(&stubMetaProvider{})}
			got, err = h.fetchAuthorForCreate(context.Background(), tc.id, "Some Author")
			if err != nil {
				t.Fatal(err)
			}
			if got.MetadataProvider != tc.want {
				t.Errorf("lookup missed: metadata_provider = %q, want %q", got.MetadataProvider, tc.want)
			}
		})
	}
}

// TestSaveAlternateNames_OnlyBindsNonLatinAuthor is the regression test for
// #2268: saveAlternateNames minted every all-ASCII OpenLibrary alternate name
// as an alias without checking the author's own name, so a latin-script author
// (a pen name, or a two-author collaboration credit) had unrelated real
// authors' names filed under it as aliases. Latin aliases must only be saved
// when the author's primary name is non-latin, mirroring aliasBindsAuthor on
// the read side.
func TestSaveAlternateNames_OnlyBindsNonLatinAuthor(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	aliasRepo := db.NewAuthorAliasRepo(database)
	h := &AuthorHandler{authors: authorRepo, aliases: aliasRepo}

	// A latin-script author (here a pen name) whose OpenLibrary "alternate
	// names" are in fact other real authors. None of these may become aliases.
	penName := &models.Author{
		ForeignID:      "ol:kem-antilles",
		Name:           "Kem Antilles",
		SortName:       "Antilles, Kem",
		AlternateNames: []string{"Kevin J. Anderson", "Rebecca Moesta"},
	}
	if err := authorRepo.Create(ctx, penName); err != nil {
		t.Fatalf("create latin-script author: %v", err)
	}
	h.saveAlternateNames(ctx, penName)
	if got, err := aliasRepo.ListByAuthor(ctx, penName.ID); err != nil {
		t.Fatalf("list aliases for latin-script author: %v", err)
	} else if len(got) != 0 {
		t.Fatalf("latin-script author minted %d aliases, want 0: %+v", len(got), got)
	}

	// A non-latin author still gets its latin alternate names as aliases, so a
	// latin release name can reach the non-latin primary name (the feature).
	murakami := &models.Author{
		ForeignID:      "ol:murakami",
		Name:           "村上春樹",
		SortName:       "村上春樹",
		AlternateNames: []string{"Haruki Murakami", "Murakami"},
	}
	if err := authorRepo.Create(ctx, murakami); err != nil {
		t.Fatalf("create non-latin author: %v", err)
	}
	h.saveAlternateNames(ctx, murakami)
	got, err := aliasRepo.ListByAuthor(ctx, murakami.ID)
	if err != nil {
		t.Fatalf("list aliases for non-latin author: %v", err)
	}
	names := map[string]bool{}
	for _, a := range got {
		names[a.Name] = true
	}
	if len(got) != 2 || !names["Haruki Murakami"] || !names["Murakami"] {
		t.Fatalf("non-latin author aliases = %+v, want exactly [Haruki Murakami, Murakami] (feature regressed)", got)
	}
}

// TestSaveAlternateNames_SharedLatinRule pins saveAlternateNames to the shared
// textutil.LatinAliasBinds rule (#2419). The old guard tested for 7-bit ASCII,
// so an accented latin author counted as non-latin and had every unrelated
// alternate name minted as an alias — the exact bug #2268 fixed for "Kem
// Antilles" was still live for "Jo Nesbø". The rule must separate the two kinds
// of alternate name an accented author has: a different person's name is
// refused, while the ASCII transliteration of the author's OWN name is kept,
// because it is the only alias that can reach a scene release. The same rule
// makes an accented romanisation of a non-latin author savable, which ASCII
// refused outright.
func TestSaveAlternateNames_SharedLatinRule(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	aliasRepo := db.NewAuthorAliasRepo(database)
	h := &AuthorHandler{authors: authorRepo, aliases: aliasRepo}

	// Accented latin author. "Karin Fossum" is a different person and must be
	// refused; "Jo Nesbo" is this author's own name transliterated and must be
	// kept, because "nesbø" never meets a release named "Jo.Nesbo.-.…".
	nesbo := &models.Author{
		ForeignID:      "ol:jo-nesbo",
		Name:           "Jo Nesbø",
		SortName:       "Nesbo, Jo",
		AlternateNames: []string{"Karin Fossum", "Jo Nesbo"},
	}
	if err := authorRepo.Create(ctx, nesbo); err != nil {
		t.Fatalf("create accented latin author: %v", err)
	}
	h.saveAlternateNames(ctx, nesbo)
	got, err := aliasRepo.ListByAuthor(ctx, nesbo.ID)
	if err != nil {
		t.Fatalf("list aliases for accented latin author: %v", err)
	}
	if len(got) != 1 || got[0].Name != "Jo Nesbo" {
		t.Fatalf("accented latin author %q aliases = %+v, want exactly [Jo Nesbo] "+
			"(the transliteration kept, the unrelated author refused)", nesbo.Name, got)
	}

	// Non-latin author with an accented latin romanisation: latin script, so
	// it binds. The old ASCII test dropped it over the "ø".
	kim := &models.Author{
		ForeignID:      "ol:mixed-script",
		Name:           "村上 Haruki",
		SortName:       "村上 Haruki",
		AlternateNames: []string{"Haruki Murakamø", "村上春樹"},
	}
	if err := authorRepo.Create(ctx, kim); err != nil {
		t.Fatalf("create mixed-script author: %v", err)
	}
	h.saveAlternateNames(ctx, kim)
	got, err = aliasRepo.ListByAuthor(ctx, kim.ID)
	if err != nil {
		t.Fatalf("list aliases for mixed-script author: %v", err)
	}
	if len(got) != 1 || got[0].Name != "Haruki Murakamø" {
		t.Fatalf("mixed-script author aliases = %+v, want exactly [Haruki Murakamø]", got)
	}
}
