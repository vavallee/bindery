package api

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func TestFetchAuthorBooksHydratesOnlySupplementalHardcoverBooks(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()
	author := &models.Author{
		ForeignID:        "OL-HYDRATE-A",
		Name:             "Author",
		SortName:         "Author",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	primary := &stubMetaProvider{
		name: "openlibrary",
		works: []models.Book{{
			ForeignID:        "OL-HYDRATE-W",
			Title:            "Primary Book",
			SortTitle:        "Primary Book",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "openlibrary",
		}},
	}
	audioASIN := "B000AUTHOR"
	hardcover := &stubMetaProvider{
		name: "hardcover",
		authorWorksByName: []models.Book{{
			ForeignID:        "hc:audio-book",
			Title:            "Audio Book",
			SortTitle:        "Audio Book",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "hardcover",
			MediaType:        models.MediaTypeAudiobook,
		}},
		editionsByBook: map[string][]models.Edition{
			"hc:audio-book": {{
				ForeignID: "hc:audio-book-edition",
				Title:     "Audio Book",
				ASIN:      &audioASIN,
				Format:    "Audiobook",
				Monitored: true,
			}},
		},
	}
	agg := metadata.NewAggregator(primary, hardcover).WithAudnexClient(nil)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil).
		WithEditionHydration(editionRepo)
	h.FetchAuthorBooks(author, false, "")

	primaryBook, err := bookRepo.GetByForeignID(ctx, "OL-HYDRATE-W")
	if err != nil {
		t.Fatal(err)
	}
	if primaryBook == nil {
		t.Fatal("expected primary book")
		return
	}
	if primaryBook.ASIN != "" {
		t.Fatalf("primary OpenLibrary book was unexpectedly hydrated: %+v", primaryBook)
	}
	hardcoverBook, err := bookRepo.GetByForeignID(ctx, "hc:audio-book")
	if err != nil {
		t.Fatal(err)
	}
	if hardcoverBook == nil || hardcoverBook.ASIN != audioASIN {
		t.Fatalf("hardcover book was not hydrated: %+v", hardcoverBook)
	}
	if len(primary.editionCalls) != 0 {
		t.Fatalf("primary provider edition calls = %+v", primary.editionCalls)
	}
	if len(hardcover.editionCalls) != 1 || hardcover.editionCalls[0] != "hc:audio-book" {
		t.Fatalf("hardcover edition calls = %+v", hardcover.editionCalls)
	}
	editions, err := editionRepo.ListByBook(ctx, hardcoverBook.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(editions) != 1 || editions[0].ForeignID != "hc:audio-book-edition" {
		t.Fatalf("expected hydrated edition, got %+v", editions)
	}
}

func TestFetchAuthorBooksHydratesMatchedOpenLibraryHardcoverEditions(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()
	enableHardcoverFeatureForTest(t, ctx, settingsRepo)
	author := &models.Author{
		ForeignID:        "OL-MATCH-A",
		Name:             "Author",
		SortName:         "Author",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	primary := &stubMetaProvider{
		name: "openlibrary",
		works: []models.Book{{
			ForeignID:        "OL-MATCH-W",
			Title:            "Matched Book",
			SortTitle:        "Matched Book",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "openlibrary",
		}},
	}
	audioASIN := "B000MATCH"
	hardcover := &stubMetaProvider{
		name: "hardcover",
		authorWorksByName: []models.Book{{
			ForeignID:        "hc:matched-book",
			Title:            "Matched Book",
			SortTitle:        "Matched Book",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "hardcover",
			MediaType:        models.MediaTypeAudiobook,
		}},
		editionsByBook: map[string][]models.Edition{
			"hc:matched-book": {{
				ForeignID: "hc:matched-book-audio",
				Title:     "Matched Book",
				ASIN:      &audioASIN,
				Format:    "Audiobook",
				Monitored: true,
			}},
		},
	}
	agg := metadata.NewAggregator(primary, hardcover).WithAudnexClient(nil)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil).
		WithHardcoverFeatureSettings(settingsRepo, true).
		WithEditionHydration(editionRepo)
	h.FetchAuthorBooks(author, false, "")

	book, err := bookRepo.GetByForeignID(ctx, "OL-MATCH-W")
	if err != nil {
		t.Fatal(err)
	}
	if book == nil {
		t.Fatal("expected OpenLibrary book")
		return
	}
	if book.ForeignID != "OL-MATCH-W" || book.MetadataProvider != "openlibrary" {
		t.Fatalf("book identity was rebound unexpectedly: %+v", book)
	}
	if book.MediaType != models.MediaTypeAudiobook || book.ASIN != audioASIN {
		t.Fatalf("matched book was not hydrated: %+v", book)
	}
	if len(primary.editionCalls) != 0 {
		t.Fatalf("primary provider edition calls = %+v", primary.editionCalls)
	}
	if len(hardcover.editionCalls) != 1 || hardcover.editionCalls[0] != "hc:matched-book" {
		t.Fatalf("hardcover edition calls = %+v", hardcover.editionCalls)
	}
	editions, err := editionRepo.ListByBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(editions) != 1 || editions[0].ForeignID != "hc:matched-book-audio" {
		t.Fatalf("expected matched edition, got %+v", editions)
	}
}

func TestFetchAuthorBooksDoesNotHydrateMatchedHardcoverWhenEnhancedDisabled(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()
	author := &models.Author{
		ForeignID:        "OL-MATCH-DISABLED-A",
		Name:             "Author",
		SortName:         "Author",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	primary := &stubMetaProvider{
		name: "openlibrary",
		works: []models.Book{{
			ForeignID:        "OL-MATCH-DISABLED-W",
			Title:            "Matched Disabled Book",
			SortTitle:        "Matched Disabled Book",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "openlibrary",
		}},
	}
	audioASIN := "B000DISABL"
	hardcover := &stubMetaProvider{
		name: "hardcover",
		authorWorksByName: []models.Book{{
			ForeignID:        "hc:matched-disabled-book",
			Title:            "Matched Disabled Book",
			SortTitle:        "Matched Disabled Book",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "hardcover",
			MediaType:        models.MediaTypeAudiobook,
		}},
		editionsByBook: map[string][]models.Edition{
			"hc:matched-disabled-book": {{
				ForeignID: "hc:matched-disabled-book-audio",
				Title:     "Matched Disabled Book",
				ASIN:      &audioASIN,
				Format:    "Audiobook",
				Monitored: true,
			}},
		},
	}
	agg := metadata.NewAggregator(primary, hardcover).WithAudnexClient(nil)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil).
		WithHardcoverFeatureSettings(settingsRepo, true).
		WithEditionHydration(editionRepo)
	h.FetchAuthorBooks(author, false, "")

	book, err := bookRepo.GetByForeignID(ctx, "OL-MATCH-DISABLED-W")
	if err != nil {
		t.Fatal(err)
	}
	if book == nil {
		t.Fatal("expected OpenLibrary book")
		return
	}
	if book.ASIN != "" {
		t.Fatalf("matched book was hydrated while enhanced Hardcover was disabled: %+v", book)
	}
	if len(hardcover.editionCalls) != 0 {
		t.Fatalf("hardcover edition calls = %+v, want none", hardcover.editionCalls)
	}
	editions, err := editionRepo.ListByBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(editions) != 0 {
		t.Fatalf("editions were persisted while enhanced Hardcover was disabled: %+v", editions)
	}
}

func TestFetchAuthorBooksHydratesMatchedHardcoverTitleDedupUpgrade(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()
	enableHardcoverFeatureForTest(t, ctx, settingsRepo)
	author := &models.Author{
		ForeignID:        "OL-DEDUP-HYDRATE-A",
		Name:             "Author",
		SortName:         "Author",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	existing := &models.Book{
		ForeignID:        "OL-DEDUP-EXISTING-W",
		AuthorID:         author.ID,
		Title:            "Shared Book",
		SortTitle:        "Shared Book",
		Status:           models.BookStatusWanted,
		Genres:           []string{},
		MetadataProvider: "openlibrary",
		MediaType:        models.MediaTypeEbook,
		Monitored:        true,
	}
	if err := bookRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	primary := &stubMetaProvider{
		name: "openlibrary",
		works: []models.Book{{
			ForeignID:        "OL-DEDUP-NEW-W",
			Title:            "Shared Book",
			SortTitle:        "Shared Book",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "openlibrary",
		}},
	}
	audioASIN := "B000DEDUP"
	hardcover := &stubMetaProvider{
		name: "hardcover",
		authorWorksByName: []models.Book{{
			ForeignID:        "hc:dedup-book",
			Title:            "Shared Book",
			SortTitle:        "Shared Book",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "hardcover",
			MediaType:        models.MediaTypeAudiobook,
		}},
		editionsByBook: map[string][]models.Edition{
			"hc:dedup-book": {{
				ForeignID: "hc:dedup-book-audio",
				Title:     "Shared Book",
				ASIN:      &audioASIN,
				Format:    "Audiobook",
				Monitored: true,
			}},
		},
	}
	agg := metadata.NewAggregator(primary, hardcover).WithAudnexClient(nil)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil).
		WithHardcoverFeatureSettings(settingsRepo, true).
		WithEditionHydration(editionRepo)
	h.FetchAuthorBooks(author, false, "")

	updated, err := bookRepo.GetByID(ctx, existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.MediaType != models.MediaTypeBoth || updated.ASIN != audioASIN {
		t.Fatalf("existing book was not upgraded and hydrated: %+v", updated)
	}
	if created, err := bookRepo.GetByForeignID(ctx, "OL-DEDUP-NEW-W"); err != nil {
		t.Fatal(err)
	} else if created != nil {
		t.Fatalf("dedup path created a second book: %+v", created)
	}
	if len(hardcover.editionCalls) != 1 || hardcover.editionCalls[0] != "hc:dedup-book" {
		t.Fatalf("hardcover edition calls = %+v", hardcover.editionCalls)
	}
	editions, err := editionRepo.ListByBook(ctx, existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(editions) != 1 || editions[0].ForeignID != "hc:dedup-book-audio" {
		t.Fatalf("expected dedup hydrated edition, got %+v", editions)
	}
}
