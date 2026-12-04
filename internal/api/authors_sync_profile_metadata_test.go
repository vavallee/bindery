package api

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// TestFetchAuthorBooks_RefreshesAuthorProfile verifies that a metadata refresh
// repopulates the author's OWN profile fields (description + image) from the
// linked provider, not just the catalogue. Before the fix the refresh fetched
// books but left Description/ImageURL empty even when the provider supplied them
// (Discussion #1226).
func TestFetchAuthorBooks_RefreshesAuthorProfile(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	// An already-linked OpenLibrary author whose local profile is empty,
	// mirroring the reporter's "linked but bio/photo blank" state.
	author := &models.Author{
		ForeignID: "OL6094856A", Name: "Paul Cornell", SortName: "Cornell, Paul",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL700W", Title: "London Falling", SortTitle: "london falling", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
		author: &models.Author{
			ForeignID:        "OL6094856A",
			Name:             "Paul Cornell",
			Description:      "British writer of novels, comics and TV.",
			ImageURL:         "https://covers.openlibrary.org/a/id/14431281-L.jpg",
			Disambiguation:   "British author",
			RatingsCount:     42,
			AverageRating:    4.1,
			MetadataProvider: "openlibrary",
		},
	}
	agg := metadata.NewAggregator(stub)

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	got, err := authorRepo.GetByID(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != "British writer of novels, comics and TV." {
		t.Errorf("Description not refreshed: got %q", got.Description)
	}
	if got.ImageURL != "https://covers.openlibrary.org/a/id/14431281-L.jpg" {
		t.Errorf("ImageURL not refreshed: got %q", got.ImageURL)
	}
	if got.Disambiguation != "British author" {
		t.Errorf("Disambiguation not refreshed: got %q", got.Disambiguation)
	}
	if got.RatingsCount != 42 || got.AverageRating != 4.1 {
		t.Errorf("ratings not refreshed: count=%d avg=%v", got.RatingsCount, got.AverageRating)
	}
	if got.LastMetadataRefreshAt == nil {
		t.Error("LastMetadataRefreshAt not stamped on profile refresh")
	}
	// The catalogue must still be populated by the same refresh.
	books, _ := bookRepo.ListByAuthor(ctx, author.ID)
	if len(books) != 1 {
		t.Errorf("expected 1 book synced, got %d", len(books))
	}
}

// Refresh Metadata backfills a missing cover on an existing book row and never
// clobbers a cover that is already present (#1748). Before the fix the
// existing-row branch updated ratings and genres only, so a row created with a
// blank image_url stayed blank on every refresh even once the provider carried
// a cover.
func TestFetchAuthorBooks_BackfillsMissingBookCover(t *testing.T) {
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
		ForeignID: "OL6094856A", Name: "Paul Cornell", SortName: "Cornell, Paul",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// One row imported with no cover, one row that already has a cover.
	blank := &models.Book{
		ForeignID: "OL700W", Title: "London Falling", SortTitle: "london falling",
		AuthorID: author.ID, Language: "eng", Status: models.BookStatusWanted,
		MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	kept := &models.Book{
		ForeignID: "OL701W", Title: "The Severed Streets", SortTitle: "the severed streets",
		AuthorID: author.ID, Language: "eng", Status: models.BookStatusWanted,
		MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
		ImageURL: "https://covers.openlibrary.org/b/id/1111-L.jpg",
	}
	if err := bookRepo.Create(ctx, blank); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.Create(ctx, kept); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL700W", Title: "London Falling", SortTitle: "london falling", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", ImageURL: "https://covers.openlibrary.org/b/id/2222-L.jpg"},
			{ForeignID: "OL701W", Title: "The Severed Streets", SortTitle: "the severed streets", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", ImageURL: "https://covers.openlibrary.org/b/id/9999-L.jpg"},
		},
	}
	agg := metadata.NewAggregator(stub)

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	filled, err := bookRepo.GetByForeignID(ctx, "OL700W")
	if err != nil {
		t.Fatal(err)
	}
	if filled.ImageURL != "https://covers.openlibrary.org/b/id/2222-L.jpg" {
		t.Errorf("blank cover not backfilled: got %q", filled.ImageURL)
	}
	unchanged, err := bookRepo.GetByForeignID(ctx, "OL701W")
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.ImageURL != "https://covers.openlibrary.org/b/id/1111-L.jpg" {
		t.Errorf("existing cover clobbered: got %q, want the original", unchanged.ImageURL)
	}
}

// TestFetchAuthorBooks_SkipsSearchForOwnedBooks verifies that when the
// LibraryFinder reports a book is already on disk, FetchAuthorBooks sets the
// file path on the book row and does NOT call SearchAndGrabBook for it. Books
// NOT found on disk should still be searched normally.
// TestFetchAuthorBooks_BackfillsHardcoverGenres verifies that refreshing an
// author updates an existing book's genres when the incoming work carries
// Hardcover provenance, so libraries imported before genre sourcing get cleaned.
func TestFetchAuthorBooks_BackfillsHardcoverGenres(t *testing.T) {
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
		ForeignID: "OL800A", Name: "Backfill Author", SortName: "Author, Backfill",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	// Pre-existing row with noisy OpenLibrary subjects and no Hardcover link.
	existing := &models.Book{
		ForeignID: "OL801W", AuthorID: author.ID, Title: "Old Book", SortTitle: "old book",
		Language: "eng", Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
		Genres: []string{"Fiction", "American literature"},
	}
	if err := bookRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	// Refresh returns the same work, now Hardcover-matched with clean genres.
	stub := &stubMetaProvider{
		works: []models.Book{
			{
				ForeignID: "OL801W", Title: "Old Book", SortTitle: "old book", Language: "eng",
				Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
				HardcoverForeignID: "hc:old-book", Genres: []string{"Fantasy"},
			},
		},
	}
	agg := metadata.NewAggregator(stub)

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, &searcherSpy{})
	h.FetchAuthorBooks(author, false, "")

	got, err := bookRepo.GetByForeignID(ctx, "OL801W")
	if err != nil || got == nil {
		t.Fatalf("reload book: %v", err)
	}
	if want := []string{"Fantasy"}; !slices.Equal(got.Genres, want) {
		t.Errorf("genres should be backfilled from hardcover: want %v, got %v", want, got.Genres)
	}
}

// When the author row disappears while fetchAuthorBooks is fetching the
// catalogue (AddBook's orphan cleanup after a poll timeout, or a user
// deleting the author mid-refresh), the sync must abort before the insert
// loop instead of emitting one FK-constraint WARN per work (#804, #1559 —
// 180 warns in one burst).
func TestFetchAuthorBooks_AuthorDeletedDuringFetch_AbortsWithoutFKBurst(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	author := &models.Author{
		ForeignID: "OL-GONE", Name: "Michael Lewis", SortName: "Lewis, Michael",
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	snapshot := *author // what fetchAuthorBooksAsync hands the goroutine

	provider := &stubMetaProvider{works: []models.Book{
		{ForeignID: "OL-W1", Title: "The Big Short", Status: models.BookStatusWanted, Genres: []string{}},
		{ForeignID: "OL-W2", Title: "Moneyball", Status: models.BookStatusWanted, Genres: []string{}},
		{ForeignID: "OL-W3", Title: "Liar's Poker", Status: models.BookStatusWanted, Genres: []string{}},
	}}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)

	// Simulate the race: the row is gone by the time the goroutine's slow
	// catalogue fetch would have completed.
	if err := authorRepo.Delete(ctx, author.ID); err != nil {
		t.Fatal(err)
	}

	logs := captureSlog(t)
	h.fetchAuthorBooks(context.Background(), &snapshot, catalogueSyncOptions{mediaType: models.MediaTypeEbook, discovery: true})

	if got := logs.String(); strings.Contains(got, "failed to create book") {
		t.Errorf("sync against deleted author emitted per-book create failures:\n%s", got)
	} else if !strings.Contains(got, "aborting sync") {
		t.Errorf("expected sync to log an abort, got:\n%s", got)
	}
	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 0 {
		t.Errorf("expected no books for deleted author, got %d", len(books))
	}
}

// editingEditionsMetaProvider runs edit once, while it handles the first
// edition lookup for editForeignID: a user change committed after the
// catalogue sync read the author's books and before it writes one (#2926).
type editingEditionsMetaProvider struct {
	stubMetaProvider
	editForeignID string
	once          sync.Once
	edit          func()
}

func (p *editingEditionsMetaProvider) GetEditions(ctx context.Context, fid string) ([]models.Edition, error) {
	if fid == p.editForeignID && p.edit != nil {
		p.once.Do(p.edit)
	}
	return p.stubMetaProvider.GetEditions(ctx, fid)
}

// TestRefreshAuthorBooks_TitleMatchKeepsEditMadeDuringSync covers #2926 for
// the catalogue sync's title match branch. The rows it updates are read when
// the sync starts, and provider calls (here the MinPages edition prefetch)
// run before the write, so writing that snapshot back undid an edit saved in
// between. The calibre stub upgrade must land on top of the edit instead.
func TestRefreshAuthorBooks_TitleMatchKeepsEditMadeDuringSync(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.MinPages = 50
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL-RACE-AUTHOR", Name: "Race Author", SortName: "Author, Race",
		MetadataProvider: "openlibrary", Monitored: true,
		MonitorMode: models.AuthorMonitorModeAll, MonitorNewItems: models.AuthorMonitorNewItemsAll,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	stub := &models.Book{
		ForeignID: "calibre:book:41", AuthorID: author.ID, Title: "Race Title",
		SortTitle: "race title", Status: models.BookStatusWanted, Monitored: true,
		Genres: []string{}, MetadataProvider: "calibre",
	}
	if err := bookRepo.Create(ctx, stub); err != nil {
		t.Fatal(err)
	}

	provider := &editingEditionsMetaProvider{
		stubMetaProvider: stubMetaProvider{name: "openlibrary", works: []models.Book{{
			ForeignID: "OL-RACE-W", Title: "Race Title", SortTitle: "race title", Language: "eng",
			RatingsCount: 50, AverageRating: 4.2, Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "openlibrary",
		}}},
		editForeignID: "OL-RACE-W",
	}
	provider.edit = func() {
		current, err := bookRepo.GetByID(ctx, stub.ID)
		if err != nil || current == nil {
			t.Errorf("load book for concurrent edit: %v", err)
			return
		}
		current.Monitored = false
		current.ImageURL = "/covers/user-choice.jpg"
		if err := bookRepo.Update(ctx, current); err != nil {
			t.Errorf("concurrent edit: %v", err)
		}
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(provider), nil, profileRepo, &searcherSpy{})
	h.RefreshAuthorBooks(author, false, "")

	provider.editionCallsMu.Lock()
	calls := len(provider.editionCalls)
	provider.editionCallsMu.Unlock()
	if calls == 0 {
		t.Fatal("the edition prefetch never ran, so nothing raced the write")
	}
	stored, err := bookRepo.GetByID(ctx, stub.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.Monitored || stored.ImageURL != "/covers/user-choice.jpg" {
		t.Fatalf("edit made during the sync was overwritten: monitored=%v image=%q", stored.Monitored, stored.ImageURL)
	}
	if stored.ForeignID != "OL-RACE-W" || stored.RatingsCount != 50 || stored.Language != "eng" {
		t.Fatalf("calibre stub upgrade not applied on top of the edit: foreignID=%q ratings=%d language=%q",
			stored.ForeignID, stored.RatingsCount, stored.Language)
	}
}

// TestRefreshAuthorBooks_LostTitleMatchIsRetriedNextSync: when the guarded
// write of a calibre stub upgrade loses, the sync must not record the work's
// ids against the stub. Recorded ids would send the next sync down the id
// branch, which never relinks a stub, so the upgrade would never happen. A
// trigger that silently ignores the relink stands in for an edit landing
// between the re-read and the write.
func TestRefreshAuthorBooks_LostTitleMatchIsRetriedNextSync(t *testing.T) {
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
		ForeignID: "OL-RETRY-AUTHOR", Name: "Retry Author", SortName: "Author, Retry",
		MetadataProvider: "openlibrary", Monitored: true,
		MonitorMode: models.AuthorMonitorModeAll, MonitorNewItems: models.AuthorMonitorNewItemsAll,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	stub := &models.Book{
		ForeignID: "calibre:book:77", AuthorID: author.ID, Title: "Retry Title",
		SortTitle: "retry title", Status: models.BookStatusWanted, Monitored: true,
		Genres: []string{}, MetadataProvider: "calibre",
	}
	if err := bookRepo.Create(ctx, stub); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `
		CREATE TRIGGER test_ignore_stub_upgrade BEFORE UPDATE OF foreign_id ON books
		WHEN NEW.foreign_id = 'OL-RETRY-W'
		BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{{
		ForeignID: "OL-RETRY-W", Title: "Retry Title", SortTitle: "retry title", Language: "eng",
		Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary",
	}}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(&stubMetaProvider{name: "openlibrary", works: works}), nil, profileRepo, &searcherSpy{})
	h.RefreshAuthorBooks(author, false, "")

	stored, err := bookRepo.GetByID(ctx, stub.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.ForeignID != "calibre:book:77" {
		t.Fatalf("the trigger should have made the first upgrade lose, foreignID=%q", stored.ForeignID)
	}
	if ident, err := bookRepo.GetBookIdentifier(ctx, "OL-RETRY-W"); err != nil || ident != nil {
		t.Errorf("work ids recorded against a stub whose upgrade did not land: %+v err=%v", ident, err)
	}

	if _, err := database.ExecContext(ctx, `DROP TRIGGER test_ignore_stub_upgrade`); err != nil {
		t.Fatal(err)
	}
	h.RefreshAuthorBooks(author, false, "")

	stored, err = bookRepo.GetByID(ctx, stub.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.ForeignID != "OL-RETRY-W" {
		t.Fatalf("second sync did not perform the upgrade: foreignID=%q", stored.ForeignID)
	}
	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("want the one upgraded row, got %d: %v", len(books), bookTitles(books))
	}
}
