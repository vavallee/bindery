package api

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// TestFetchAuthorBooks_StrictMediaType verifies the #1575 strict policy: with
// default.media_type=ebook and default.media_type_strict=true, an audiobook-only
// work is skipped (never created), a "both" work is narrowed to ebook, and an
// ebook work is created unchanged.
func TestFetchAuthorBooks_StrictMediaType(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)

	ctx := context.Background()
	if err := settingsRepo.Set(ctx, SettingDefaultMediaTypeStrict, "true"); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL900A", Name: "Strict Author", SortName: "Author, Strict",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{
		{ForeignID: "OL901W", Title: "Ebook Only", SortTitle: "ebook only", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL902W", Title: "Audio Only", SortTitle: "audio only", Language: "eng",
			MediaType: models.MediaTypeAudiobook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL903W", Title: "Both Formats", SortTitle: "both formats", Language: "eng",
			MediaType: models.MediaTypeBoth, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
	}
	agg := metadata.NewAggregator(&stubMetaProvider{works: works})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]models.Book, len(got))
	for _, b := range got {
		byTitle[b.Title] = b
	}
	if _, ok := byTitle["Audio Only"]; ok {
		t.Errorf("audiobook-only work should have been skipped under strict ebook default, but it was created")
	}
	if b, ok := byTitle["Ebook Only"]; !ok {
		t.Errorf("ebook work should have been created")
	} else if b.MediaType != models.MediaTypeEbook {
		t.Errorf("ebook work MediaType = %q, want ebook", b.MediaType)
	}
	if b, ok := byTitle["Both Formats"]; !ok {
		t.Errorf("both-format work should have been created (narrowed to ebook)")
	} else if b.MediaType != models.MediaTypeEbook {
		t.Errorf("both-format work MediaType = %q, want ebook (narrowed)", b.MediaType)
	}
}

// missingDateTestWorks returns a fixed mix of works with and without a
// release date, so SkipMissingDate's effect can be checked against both.
func missingDateTestWorks() []models.Book {
	dated := time.Date(2019, 6, 15, 0, 0, 0, 0, time.UTC)
	return []models.Book{
		{ForeignID: "OL920W", Title: "Leviathan Wakes", SortTitle: "leviathan wakes", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			ReleaseDate: &dated},
		{ForeignID: "OL921W", Title: "Caliban's War", SortTitle: "caliban's war", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			ReleaseDate: &dated},
		{ForeignID: "OL922W", Title: "Undated Work One", SortTitle: "undated work one", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL923W", Title: "Undated Work Two", SortTitle: "undated work two", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
	}
}

// TestFetchAuthorBooks_SkipsMissingDate verifies that once a metadata
// profile's SkipMissingDate is enabled, works with no release date are
// dropped from author sync while dated works still come through, and that
// the drop is reflected in both the SkippedMissingDate and SkippedTotal
// summary counters.
func TestFetchAuthorBooks_SkipsMissingDate(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.SkipMissingDate = true
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL930A", Name: "Missing-Date Author", SortName: "Author, Missing-Date",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	agg := metadata.NewAggregator(&stubMetaProvider{works: missingDateTestWorks()})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}

	for _, undated := range []string{"Undated Work One", "Undated Work Two"} {
		if byTitle[undated] {
			t.Errorf("undated work %q should have been skipped, but was created", undated)
		}
	}
	for _, dated := range []string{"Leviathan Wakes", "Caliban's War"} {
		if !byTitle[dated] {
			t.Errorf("dated work %q should have been created, but was skipped", dated)
		}
	}

	summary := h.syncSummaries.get(author.ID)
	if summary == nil {
		t.Fatal("expected a recorded sync summary, got nil")
	}
	if want := 2; summary.SkippedMissingDate != want {
		t.Errorf("summary.SkippedMissingDate = %d, want %d", summary.SkippedMissingDate, want)
	}
	if summary.SkippedTotal() < summary.SkippedMissingDate {
		t.Errorf("summary.SkippedTotal() = %d should include SkippedMissingDate = %d", summary.SkippedTotal(), summary.SkippedMissingDate)
	}
	sampleTitles := make(map[string]bool, len(summary.SkippedMissingDateSample))
	for _, b := range summary.SkippedMissingDateSample {
		sampleTitles[b.Title] = true
	}
	for _, undated := range []string{"Undated Work One", "Undated Work Two"} {
		if !sampleTitles[undated] {
			t.Errorf("expected %q in summary.SkippedMissingDateSample, got %+v", undated, summary.SkippedMissingDateSample)
		}
	}
}

// TestFetchAuthorBooks_MissingDateKeptWhenSkipDisabled verifies the inverse
// of TestFetchAuthorBooks_SkipsMissingDate: with SkipMissingDate left at its
// default (false), undated works are still cataloged exactly as before this
// change — the filter is opt-in, not a behavior change for profiles that
// never touch the setting.
func TestFetchAuthorBooks_MissingDateKeptWhenSkipDisabled(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL931A", Name: "Missing-Date Author Two", SortName: "Author, Missing-Date Two",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	agg := metadata.NewAggregator(&stubMetaProvider{works: missingDateTestWorks()})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(missingDateTestWorks()) {
		t.Errorf("got %d books, want %d (SkipMissingDate defaults to false, nothing should be dropped)",
			len(got), len(missingDateTestWorks()))
	}

	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedMissingDate != 0 {
		t.Errorf("summary.SkippedMissingDate = %d, want 0 (filter is opt-in)", summary.SkippedMissingDate)
	}
}

// TestFetchAuthorBooks_SkipMissingDateExemptsAlreadyTrackedBook verifies that
// SkipMissingDate does not stop maintaining a book the user already owns: an
// undated work that is already in the library must keep receiving updates
// (ratings here) and must not be counted as skipped, even though a fresh
// candidate with no release date would be filtered out (vavallee, PR review
// — filtering screens works out of discovery, it must not also stop
// maintaining ones already accepted).
func TestFetchAuthorBooks_SkipMissingDateExemptsAlreadyTrackedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.SkipMissingDate = true
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL932A", Name: "Missing-Date Author Three", SortName: "Author, Missing-Date Three",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	owned := &models.Book{
		ForeignID: "OL933W", Title: "Undated Owned Work", SortTitle: "undated owned work",
		AuthorID: author.ID, Language: "eng", Status: models.BookStatusWanted,
		MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}

	agg := metadata.NewAggregator(&stubMetaProvider{works: []models.Book{
		{ForeignID: "OL933W", Title: "Undated Owned Work", SortTitle: "undated owned work",
			Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			AverageRating: 4.2, RatingsCount: 250},
	}})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	updated, err := bookRepo.GetByForeignID(ctx, "OL933W")
	if err != nil {
		t.Fatal(err)
	}
	if updated == nil {
		t.Fatal("already-tracked undated work was deleted, want it kept")
	}
	if updated.RatingsCount != 250 {
		t.Errorf("RatingsCount = %d, want 250 (already-tracked book should still receive updates)", updated.RatingsCount)
	}

	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedMissingDate != 0 {
		t.Errorf("summary.SkippedMissingDate = %d, want 0 (already-tracked book must not be counted as skipped)", summary.SkippedMissingDate)
	}
}

// minPagesTestWorks returns a fixed mix of works exercising the MinPages
// floor: a short book, a long book, and a book whose only edition reports no
// page count at all (should be treated as unknown, not zero, and pass).
func minPagesTestWorks() ([]models.Book, map[string][]models.Edition) {
	works := []models.Book{
		{ForeignID: "OL960W", Title: "Short Book", SortTitle: "short book", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL961W", Title: "Long Book", SortTitle: "long book", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL962W", Title: "Unknown-Pages Book", SortTitle: "unknown-pages book", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
	}
	editions := map[string][]models.Edition{
		"OL960W": {{ForeignID: "OLED960", NumPages: intPtr(50)}},
		"OL961W": {{ForeignID: "OLED961", NumPages: intPtr(350)}},
		"OL962W": {{ForeignID: "OLED962"}}, // NumPages nil: no page data reported
	}
	return works, editions
}

// TestFetchAuthorBooks_SkipsBelowMinPages verifies that once a metadata
// profile's MinPages is set, works whose editions all fall below the floor
// are dropped, while works meeting the floor and works with no page data at
// all (treated as unknown, not zero) still come through.
func TestFetchAuthorBooks_SkipsBelowMinPages(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.MinPages = 200
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL980A", Name: "Pages Author", SortName: "Author, Pages",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works, editions := minPagesTestWorks()
	agg := metadata.NewAggregator(&stubMetaProvider{works: works, editionsByBook: editions})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}

	if byTitle["Short Book"] {
		t.Error("work below the page-count floor should have been skipped, but was created")
	}
	for _, want := range []string{"Long Book", "Unknown-Pages Book"} {
		if !byTitle[want] {
			t.Errorf("work %q should have been created, but was skipped", want)
		}
	}

	summary := h.syncSummaries.get(author.ID)
	if summary == nil {
		t.Fatal("expected a recorded sync summary, got nil")
	}
	if want := 1; summary.SkippedMinPages != want {
		t.Errorf("summary.SkippedMinPages = %d, want %d", summary.SkippedMinPages, want)
	}
	if summary.SkippedTotal() < summary.SkippedMinPages {
		t.Errorf("summary.SkippedTotal() = %d should include SkippedMinPages = %d", summary.SkippedTotal(), summary.SkippedMinPages)
	}
	minPagesSampleTitles := make(map[string]bool, len(summary.SkippedMinPagesSample))
	for _, b := range summary.SkippedMinPagesSample {
		minPagesSampleTitles[b.Title] = true
	}
	if !minPagesSampleTitles["Short Book"] {
		t.Errorf("expected %q in summary.SkippedMinPagesSample, got %+v", "Short Book", summary.SkippedMinPagesSample)
	}
}

// TestFetchAuthorBooks_MinPagesKeptWhenZero verifies the inverse of
// TestFetchAuthorBooks_SkipsBelowMinPages: with MinPages left at its default
// (0), no work is dropped by page count, and no edition lookup is even
// attempted — the filter is opt-in and its cost is opt-in too.
func TestFetchAuthorBooks_MinPagesKeptWhenZero(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL981A", Name: "Pages Author Two", SortName: "Author, Pages Two",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works, editions := minPagesTestWorks()
	provider := &stubMetaProvider{works: works, editionsByBook: editions}
	agg := metadata.NewAggregator(provider)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(works) {
		t.Errorf("got %d books, want %d (MinPages defaults to 0, nothing should be dropped)", len(got), len(works))
	}
	if len(provider.editionCalls) != 0 {
		t.Errorf("expected no edition lookups when MinPages is 0 and SkipMissingISBN is false, got %d", len(provider.editionCalls))
	}

	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedMinPages != 0 {
		t.Errorf("summary.SkippedMinPages = %d, want 0 (filter is opt-in)", summary.SkippedMinPages)
	}
}

// TestFetchAuthorBooks_BnFWorksJudgedOnTheirOwnEditions: BnF's author
// catalogue arrives with every edition attached, and its per work editions
// lookup is a full GetBook (up to four paced requests, one a second). So
// MinPages and SkipMissingISBN judge a BnF work on the editions it carries,
// with no GetEditions call, and reach the same verdicts.
func TestFetchAuthorBooks_BnFWorksJudgedOnTheirOwnEditions(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.MinPages = 200
	profile.SkipMissingISBN = true
	profile.AllowedLanguages = "fre"
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}
	author := &models.Author{
		ForeignID: "bnf:author:11885918", Name: "Lewis Carroll", SortName: "Carroll, Lewis",
		MetadataProvider: "bnf", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	work := func(ark, title string, pages int, isbn string) models.Book {
		ed := models.Edition{ForeignID: "bnf:" + ark, Title: title, NumPages: intPtr(pages)}
		if isbn != "" {
			ed.ISBN13 = strPtr(isbn)
		}
		return models.Book{ForeignID: "bnf:" + ark, Title: title, SortTitle: title, Language: "fre",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "bnf",
			Editions: []models.Edition{ed}}
	}
	works := []models.Book{
		work("cb10000001b", "Court", 50, "9782070000017"),
		work("cb10000002c", "Long", 350, "9782070000024"),
		work("cb10000003d", "Sans ISBN", 300, ""),
	}
	provider := &stubMetaProvider{name: "bnf", works: works}
	agg := metadata.NewAggregator(provider)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, b := range got {
		titles = append(titles, b.Title)
	}
	if len(titles) != 1 || titles[0] != "Long" {
		t.Errorf("created %v, want only Long: Court is under the page floor and Sans ISBN has no ISBN", titles)
	}
	if calls := provider.editionCalls; len(calls) != 0 {
		t.Errorf("GetEditions called for %v, want none: BnF works carry their editions", calls)
	}
	summary := h.syncSummaries.get(author.ID)
	if summary == nil || summary.SkippedMinPages != 1 || summary.SkippedMissingISBN != 1 {
		t.Errorf("summary = %+v, want one skipped for pages and one for the missing ISBN", summary)
	}
}

// TestFetchAuthorBooks_EditionLookupSkipsFreeFilterRejects verifies that the
// edition prefetch only runs for works surviving the free (in-memory)
// filters ahead of it — a junk-title work and a wrong-language work should
// never trigger a GetEditions call, even though MinPages is configured and
// would otherwise gate one for every work in the list. This is the ordering
// the original inline-per-item check relied on ("every free check gets a
// chance to reject the work first"); the batched prefetch has to preserve
// it, not just preserve the final pass/fail outcome.
func TestFetchAuthorBooks_EditionLookupSkipsFreeFilterRejects(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.MinPages = 200
	profile.AllowedLanguages = "eng"
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL984A", Name: "Free Filter Author", SortName: "Author, Free Filter",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{
		{ForeignID: "", Title: "", SortTitle: "", Language: "eng", // junk: empty title
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL986W", Title: "Roman de Test", SortTitle: "roman de test", Language: "fre", // wrong language
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL987W", Title: "Real Candidate", SortTitle: "real candidate", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
	}
	editions := map[string][]models.Edition{
		"OL987W": {{ForeignID: "OLED987", NumPages: intPtr(300)}},
	}
	provider := &stubMetaProvider{works: works, editionsByBook: editions}
	agg := metadata.NewAggregator(provider)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	if len(provider.editionCalls) != 1 || provider.editionCalls[0] != "OL987W" {
		t.Errorf("expected exactly one edition lookup for the real candidate (OL987W), got %v", provider.editionCalls)
	}

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}
	if !byTitle["Real Candidate"] {
		t.Error("Real Candidate should have been created (meets the page-count floor), but was skipped")
	}
	if byTitle["Roman de Test"] {
		t.Error("wrong-language work should have been skipped by the language filter, not created")
	}
}

// missingISBNTestWorks returns a fixed mix of works exercising
// SkipMissingISBN: a work with a real ISBN, a work whose only edition has no
// ISBN, and a work with no edition data at all (also counts as missing).
func missingISBNTestWorks() ([]models.Book, map[string][]models.Edition) {
	works := []models.Book{
		{ForeignID: "OL970W", Title: "Has ISBN Book", SortTitle: "has isbn book", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL971W", Title: "No ISBN Book", SortTitle: "no isbn book", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL972W", Title: "No Editions Book", SortTitle: "no editions book", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
	}
	editions := map[string][]models.Edition{
		"OL970W": {{ForeignID: "OLED970", ISBN13: strPtr("9780000000001")}},
		"OL971W": {{ForeignID: "OLED971", NumPages: intPtr(300)}}, // has data, but no ISBN
		// OL972W intentionally absent: provider returns no editions at all.
	}
	return works, editions
}

// TestFetchAuthorBooks_SkipsMissingISBN verifies that once a metadata
// profile's SkipMissingISBN is enabled, works with no ISBN on any edition
// are dropped (whether they have other edition data or none at all), while
// works carrying a real ISBN still come through.
func TestFetchAuthorBooks_SkipsMissingISBN(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.SkipMissingISBN = true
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL982A", Name: "ISBN Author", SortName: "Author, ISBN",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works, editions := missingISBNTestWorks()
	agg := metadata.NewAggregator(&stubMetaProvider{works: works, editionsByBook: editions})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}

	for _, junk := range []string{"No ISBN Book", "No Editions Book"} {
		if byTitle[junk] {
			t.Errorf("work %q with no ISBN should have been skipped, but was created", junk)
		}
	}
	if !byTitle["Has ISBN Book"] {
		t.Error("work with a real ISBN should have been created, but was skipped")
	}

	summary := h.syncSummaries.get(author.ID)
	if summary == nil {
		t.Fatal("expected a recorded sync summary, got nil")
	}
	if want := 2; summary.SkippedMissingISBN != want {
		t.Errorf("summary.SkippedMissingISBN = %d, want %d", summary.SkippedMissingISBN, want)
	}
	if summary.SkippedTotal() < summary.SkippedMissingISBN {
		t.Errorf("summary.SkippedTotal() = %d should include SkippedMissingISBN = %d", summary.SkippedTotal(), summary.SkippedMissingISBN)
	}
	isbnSampleTitles := make(map[string]bool, len(summary.SkippedMissingISBNSample))
	for _, b := range summary.SkippedMissingISBNSample {
		isbnSampleTitles[b.Title] = true
	}
	for _, want := range []string{"No ISBN Book", "No Editions Book"} {
		if !isbnSampleTitles[want] {
			t.Errorf("expected %q in summary.SkippedMissingISBNSample, got %+v", want, summary.SkippedMissingISBNSample)
		}
	}
}

// TestFetchAuthorBooks_MissingISBNKeptWhenDisabled verifies the inverse of
// TestFetchAuthorBooks_SkipsMissingISBN: with SkipMissingISBN left at its
// default (false), works with no ISBN are still cataloged exactly as before
// this change.
func TestFetchAuthorBooks_MissingISBNKeptWhenDisabled(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL983A", Name: "ISBN Author Two", SortName: "Author, ISBN Two",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works, editions := missingISBNTestWorks()
	agg := metadata.NewAggregator(&stubMetaProvider{works: works, editionsByBook: editions})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(works) {
		t.Errorf("got %d books, want %d (SkipMissingISBN defaults to false, nothing should be dropped)", len(got), len(works))
	}

	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedMissingISBN != 0 {
		t.Errorf("summary.SkippedMissingISBN = %d, want 0 (filter is opt-in)", summary.SkippedMissingISBN)
	}
}

// TestFetchAuthorBooks_SkipMissingISBNExemptsAlreadyTrackedBook verifies
// that SkipMissingISBN does not stop maintaining a book the user already
// owns: a work with no ISBN on any edition that is already in the library
// must keep receiving updates and must not be counted as skipped, even
// though a fresh candidate with no ISBN would be filtered out (vavallee, PR
// review — filtering screens works out of discovery, it must not also stop
// maintaining ones already accepted).
func TestFetchAuthorBooks_SkipMissingISBNExemptsAlreadyTrackedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.SkipMissingISBN = true
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL985A", Name: "ISBN Author Three", SortName: "Author, ISBN Three",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	owned := &models.Book{
		ForeignID: "OL973W", Title: "Owned No-ISBN Book", SortTitle: "owned no-isbn book",
		AuthorID: author.ID, Language: "eng", Status: models.BookStatusWanted,
		MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{
		{ForeignID: "OL973W", Title: "Owned No-ISBN Book", SortTitle: "owned no-isbn book", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			AverageRating: 4.2, RatingsCount: 250},
	}
	editions := map[string][]models.Edition{
		"OL973W": {{ForeignID: "OLED973", NumPages: intPtr(300)}}, // has data, but no ISBN
	}
	agg := metadata.NewAggregator(&stubMetaProvider{works: works, editionsByBook: editions})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	updated, err := bookRepo.GetByForeignID(ctx, "OL973W")
	if err != nil {
		t.Fatal(err)
	}
	if updated == nil {
		t.Fatal("already-tracked no-ISBN work was deleted, want it kept")
	}
	if updated.RatingsCount != 250 {
		t.Errorf("RatingsCount = %d, want 250 (already-tracked book should still receive updates)", updated.RatingsCount)
	}

	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedMissingISBN != 0 {
		t.Errorf("summary.SkippedMissingISBN = %d, want 0 (already-tracked book must not be counted as skipped)", summary.SkippedMissingISBN)
	}
}
