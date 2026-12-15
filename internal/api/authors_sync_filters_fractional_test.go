package api

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func fractionalPositionTestWorks() []models.Book {
	work := func(foreignID, title string, refs ...models.SeriesRef) models.Book {
		return models.Book{
			ForeignID: foreignID, Title: title, SortTitle: title, Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			SeriesRefs: refs,
		}
	}
	jq := func(position string) models.SeriesRef {
		return models.SeriesRef{ForeignID: "OL-S1", Title: "Jericho Quinn", Position: position, Primary: true}
	}
	coldWarrior := work("OL1006W", "Cold Warrior", jq("0.5"))
	coldWarrior.AllSeriesRefs = []models.SeriesRef{jq("0.5"),
		{ForeignID: "OL-S2", Title: "Jericho Quinn Novellas", Position: "1"}}
	return []models.Book{
		work("OL1001W", "Dead Drop", jq("7.5")),
		work("OL1002W", "Brute Force", jq("7")),
		work("OL1003W", "The Triple Frontier", jq("7.6"),
			models.SeriesRef{ForeignID: "OL-S2", Title: "Jericho Quinn Novellas", Position: "1"}),
		coldWarrior,
		work("OL1004W", "Standalone"),
		work("OL1005W", "Prequel Story", jq("Prequel")),
	}
}

func newFractionalPositionTestHandler(t *testing.T, skip bool, authorForeignID string, works []models.Book) (*AuthorHandler, *db.BookRepo, *models.Author) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.SkipFractionalSeriesPositions = skip
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: authorForeignID, Name: "Series Author " + authorForeignID, SortName: "Author, Series",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	agg := metadata.NewAggregator(&stubMetaProvider{works: works})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	return h, bookRepo, author
}

func TestFetchAuthorBooks_SkipsFractionalSeriesPositions(t *testing.T) {
	h, bookRepo, author := newFractionalPositionTestHandler(t, true, "OL1000A", fractionalPositionTestWorks())
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(context.Background(), author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}
	if byTitle["Dead Drop"] {
		t.Error("work at a fractional series position should have been skipped, but was created")
	}
	for _, want := range []string{"Brute Force", "The Triple Frontier", "Cold Warrior", "Standalone", "Prequel Story"} {
		if !byTitle[want] {
			t.Errorf("work %q should have been created, but was skipped", want)
		}
	}

	summary := h.syncSummaries.get(author.ID)
	if summary == nil {
		t.Fatal("expected a recorded sync summary, got nil")
	}
	if want := 1; summary.SkippedFractionalPosition != want {
		t.Errorf("summary.SkippedFractionalPosition = %d, want %d", summary.SkippedFractionalPosition, want)
	}
	if summary.SkippedTotal() < summary.SkippedFractionalPosition {
		t.Errorf("summary.SkippedTotal() = %d should include SkippedFractionalPosition = %d",
			summary.SkippedTotal(), summary.SkippedFractionalPosition)
	}
	if len(summary.SkippedFractionalPositionSample) != 1 || summary.SkippedFractionalPositionSample[0].Title != "Dead Drop" {
		t.Errorf("summary.SkippedFractionalPositionSample = %+v, want [Dead Drop]", summary.SkippedFractionalPositionSample)
	}
	if n := summary.Unaccounted(); n != 0 {
		t.Errorf("summary.Unaccounted() = %d, want 0", n)
	}
}

func TestFetchAuthorBooks_FractionalPositionsKeptWhenOff(t *testing.T) {
	works := fractionalPositionTestWorks()
	h, bookRepo, author := newFractionalPositionTestHandler(t, false, "OL1001A", works)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(context.Background(), author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(works) {
		t.Errorf("got %d books, want %d (the filter is off, nothing should be dropped)", len(got), len(works))
	}
	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedFractionalPosition != 0 {
		t.Errorf("summary.SkippedFractionalPosition = %d, want 0 (filter is opt-in)", summary.SkippedFractionalPosition)
	}
}

func TestFetchAuthorBooks_FractionalPositionExemptsAlreadyTrackedBook(t *testing.T) {
	works := []models.Book{fractionalPositionTestWorks()[0]}
	works[0].AverageRating, works[0].RatingsCount = 4.1, 120
	h, bookRepo, author := newFractionalPositionTestHandler(t, true, "OL1002A", works)
	ctx := context.Background()

	owned := &models.Book{
		ForeignID: "OL1001W", Title: "Dead Drop", SortTitle: "Dead Drop",
		AuthorID: author.ID, Language: "eng", Status: models.BookStatusImported,
		MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	updated, err := bookRepo.GetByForeignID(ctx, "OL1001W")
	if err != nil {
		t.Fatal(err)
	}
	if updated == nil {
		t.Fatal("already-tracked novella was deleted, want it kept")
	}
	if updated.RatingsCount != 120 {
		t.Errorf("RatingsCount = %d, want 120 (an already-tracked book should still receive updates)", updated.RatingsCount)
	}
	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedFractionalPosition != 0 {
		t.Errorf("summary.SkippedFractionalPosition = %d, want 0 (an already-tracked book must not be counted as skipped)",
			summary.SkippedFractionalPosition)
	}
}

func TestFetchAuthorBooks_FractionalPositionSingleWorkExempt(t *testing.T) {
	works := []models.Book{fractionalPositionTestWorks()[0]}
	h, bookRepo, author := newFractionalPositionTestHandler(t, true, "OL1003A", works)
	ctx := context.Background()
	h.fetchAuthorBooks(ctx, author, catalogueSyncOptions{mediaType: models.MediaTypeEbook, onlyForeignID: "OL1001W"})

	created, err := bookRepo.GetByForeignID(ctx, "OL1001W")
	if err != nil {
		t.Fatal(err)
	}
	if created == nil {
		t.Fatal("explicitly added single work was vetoed by the fractional position filter, want it created (#1612)")
	}
}
