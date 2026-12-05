package api

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// TestFetchAuthorBooks_DedupsEditionSuffix is a regression test for issue #283.
// When two provider results for the same work differ only in a trailing
// parenthesised edition qualifier (e.g. "Dune" vs "Dune (German Edition)"),
// ingestion must create exactly one book row, not two.
func TestFetchAuthorBooks_DedupsEditionSuffix(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL900A", Name: "Frank Herbert", SortName: "Herbert, Frank",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// Two works for the same book — one with, one without the edition suffix.
	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL901W", Title: "Dune", SortTitle: "dune", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
			{ForeignID: "OL902W", Title: "Dune (German Edition)", SortTitle: "dune german edition", Language: "ger", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("expected 1 book after dedup, got %d: %v", len(books), func() []string {
			var titles []string
			for _, b := range books {
				titles = append(titles, b.Title)
			}
			return titles
		}())
	}
}

// TestFetchAuthorBooks_DedupsExistingRows verifies that when the DB already
// contains a row for "Dune (German Edition)" and the provider returns "Dune",
// the sync does not create a second row — the existing row is recognised as the
// same work via NormalizeTitleForDedup.
func TestFetchAuthorBooks_DedupsExistingRows(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL910A", Name: "Frank Herbert", SortName: "Herbert, Frank",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// Seed the DB with the edition-qualified title (simulates an older sync).
	existing := &models.Book{
		ForeignID: "OL911W", AuthorID: author.ID,
		Title: "Dune (German Edition)", SortTitle: "dune german edition",
		Language: "ger", Status: models.BookStatusWanted,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := bookRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	// Provider now returns the non-qualified form.
	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL912W", Title: "Dune", SortTitle: "dune", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("expected 1 book (no duplicate created), got %d", len(books))
	}
}

// TestFetchAuthorBooks_DeduplicatesEbookAndAudiobookEditions is the regression
// test for issue #442. When OpenLibrary returns two Work records for the same
// title — one with media_type=ebook and one with media_type=audiobook —
// FetchAuthorBooks must create exactly one book row and upgrade its media_type
// to "both" rather than creating a second book entry.
func TestFetchAuthorBooks_DeduplicatesEbookAndAudiobookEditions(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL3101279A", Name: "Matt Dinniman", SortName: "Dinniman, Matt",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// Simulate OL returning two Work records for the same title: one ebook Work
	// and one audiobook Work (different foreign IDs, same normalized title).
	stub := &stubMetaProvider{
		works: []models.Book{
			{
				ForeignID: "OL1001W", Title: "Dungeon Crawler Carl",
				SortTitle: "dungeon crawler carl", Language: "eng",
				MediaType: models.MediaTypeEbook,
				Status:    models.BookStatusWanted, Genres: []string{},
				MetadataProvider: "openlibrary",
			},
			{
				ForeignID: "OL1002W", Title: "Dungeon Crawler Carl",
				SortTitle: "dungeon crawler carl", Language: "eng",
				MediaType: models.MediaTypeAudiobook,
				Status:    models.BookStatusWanted, Genres: []string{},
				MetadataProvider: "openlibrary",
			},
		},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Must produce exactly one book row.
	if len(books) != 1 {
		t.Fatalf("expected 1 book after dedup, got %d: %v", len(books), func() []string {
			var titles []string
			for _, b := range books {
				titles = append(titles, b.Title+" ("+b.MediaType+")")
			}
			return titles
		}())
	}
	// The single row must be upgraded to dual-format.
	if books[0].MediaType != models.MediaTypeBoth {
		t.Errorf("expected media_type=%q after ebook+audiobook merge, got %q",
			models.MediaTypeBoth, books[0].MediaType)
	}
}

// TestFetchAuthorBooks_DeduplicatesEbookAndAudiobookEditions_Resync checks
// that a second sync (re-sync) of the same author does not create duplicate
// entries when the DB already contains a dual-format row created by the first
// sync. This is the re-sync arm of issue #442.
func TestFetchAuthorBooks_DeduplicatesEbookAndAudiobookEditions_Resync(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL3101279A", Name: "Matt Dinniman", SortName: "Dinniman, Matt",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// Pre-populate the DB with the ebook work (simulates a prior sync that only
	// saw the ebook Work from OL before the audiobook Work existed).
	existing := &models.Book{
		ForeignID: "OL1001W", AuthorID: author.ID,
		Title: "Dungeon Crawler Carl", SortTitle: "dungeon crawler carl",
		Language: "eng", MediaType: models.MediaTypeEbook,
		Status: models.BookStatusWanted, Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := bookRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	// On re-sync, OL now returns both Work records (ebook and audiobook).
	stub := &stubMetaProvider{
		works: []models.Book{
			{
				ForeignID: "OL1001W", Title: "Dungeon Crawler Carl",
				SortTitle: "dungeon crawler carl", Language: "eng",
				MediaType: models.MediaTypeEbook,
				Status:    models.BookStatusWanted, Genres: []string{},
				MetadataProvider: "openlibrary",
			},
			{
				ForeignID: "OL1002W", Title: "Dungeon Crawler Carl",
				SortTitle: "dungeon crawler carl", Language: "eng",
				MediaType: models.MediaTypeAudiobook,
				Status:    models.BookStatusWanted, Genres: []string{},
				MetadataProvider: "openlibrary",
			},
		},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("re-sync: expected 1 book, got %d", len(books))
	}
	if books[0].MediaType != models.MediaTypeBoth {
		t.Errorf("re-sync: expected media_type=%q after audiobook Work discovered, got %q",
			models.MediaTypeBoth, books[0].MediaType)
	}
}

// TestCanUpgradeToBoth validates the helper that decides whether two
// complementary media types should be merged into a dual-format row.
func TestCanUpgradeToBoth(t *testing.T) {
	cases := []struct {
		existing, incoming string
		want               bool
	}{
		{models.MediaTypeEbook, models.MediaTypeAudiobook, true},
		{models.MediaTypeAudiobook, models.MediaTypeEbook, true},
		{models.MediaTypeEbook, models.MediaTypeEbook, false},
		{models.MediaTypeAudiobook, models.MediaTypeAudiobook, false},
		{models.MediaTypeBoth, models.MediaTypeEbook, false},
		{models.MediaTypeBoth, models.MediaTypeAudiobook, false},
		{models.MediaTypeEbook, models.MediaTypeBoth, false},
		{"", models.MediaTypeEbook, false},
	}
	for _, c := range cases {
		got := canUpgradeToBoth(c.existing, c.incoming)
		if got != c.want {
			t.Errorf("canUpgradeToBoth(%q, %q) = %v, want %v",
				c.existing, c.incoming, got, c.want)
		}
	}
}

// TestFetchAuthorBooks_DoesNotWidenAnOwnedBook is #2096. The dedup merge above
// exists so one Work does not become two rows, which is a real problem for a
// book nobody has yet. Applied to a book already on disk it invented a want for
// a format the user never asked for, and since status is derived from the
// formats still missing, the book dropped out of Imported and back onto the
// Wanted list with its file untouched. One reporter's routine refresh flipped
// 29 owned books in a single run, some added two months earlier.
func TestFetchAuthorBooks_DoesNotWidenAnOwnedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL49A", Name: "Brooke Averick", SortName: "Averick, Brooke",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	owned := &models.Book{
		ForeignID: "OL2001W", AuthorID: author.ID, Title: "Phoebe Berman's Gonna Lose It",
		SortTitle: "phoebe bermans gonna lose it", Language: "eng",
		MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted,
		Genres: []string{}, Monitored: true, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.SetFormatFilePath(ctx, owned.ID, models.MediaTypeEbook, "/books/Brooke Averick/Phoebe.epub"); err != nil {
		t.Fatal(err)
	}
	before, err := bookRepo.GetByID(ctx, owned.ID)
	if err != nil || before == nil {
		t.Fatalf("reload owned book: %v", err)
	}
	if before.Status != models.BookStatusImported {
		t.Fatalf("precondition: owned book status = %q, want imported", before.Status)
	}

	// The refresh finds the same work listed as an audiobook by another
	// provider. Nothing new is added; the question is only what happens to the
	// row that is already there.
	stub := &stubMetaProvider{
		works: []models.Book{{
			ForeignID: "audible:B0FQ11QZP7", Title: "Phoebe Berman's Gonna Lose It",
			SortTitle: "phoebe bermans gonna lose it", Language: "eng",
			MediaType: models.MediaTypeAudiobook, Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "openlibrary",
		}},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("books = %d, want 1", len(books))
	}
	if books[0].MediaType != models.MediaTypeEbook {
		t.Errorf("mediaType = %q, want ebook — a refresh must not change the format of a book already on disk", books[0].MediaType)
	}
	if books[0].Status != models.BookStatusImported {
		t.Errorf("status = %q, want imported — the ebook is still there", books[0].Status)
	}
}

// The merge itself must survive: a book nobody owns yet is exactly what it is
// for, and this is the #442 behaviour the gate must not break.
func TestFetchAuthorBooks_StillWidensAnUnownedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL50A", Name: "Wanted Only", SortName: "Only, Wanted",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	wanted := &models.Book{
		ForeignID: "OL3001W", AuthorID: author.ID, Title: "Not Yet Mine",
		SortTitle: "not yet mine", Language: "eng",
		MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted,
		Genres: []string{}, Monitored: true, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, wanted); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{{
			ForeignID: "OL3002W", Title: "Not Yet Mine",
			SortTitle: "not yet mine", Language: "eng",
			MediaType: models.MediaTypeAudiobook, Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "openlibrary",
		}},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("books = %d, want 1 (the merge must still prevent a second row)", len(books))
	}
	if books[0].MediaType != models.MediaTypeBoth {
		t.Errorf("mediaType = %q, want both — an unowned book still merges", books[0].MediaType)
	}
}
