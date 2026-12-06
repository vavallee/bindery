package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func TestFetchAuthorBooks_AppliesAuthorMonitorModes(t *testing.T) {
	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -30)
	middleDate := now.AddDate(0, 0, -7)
	futureDate := now.AddDate(0, 0, 7)

	testCases := []struct {
		name        string
		mode        string
		latestCount int
		want        map[string]bool
	}{
		{
			name:        "all",
			mode:        models.AuthorMonitorModeAll,
			latestCount: 1,
			want: map[string]bool{
				"Old Book":     true,
				"Middle Book":  true,
				"Future Book":  true,
				"Unknown Book": true,
			},
		},
		{
			name:        "future",
			mode:        models.AuthorMonitorModeFuture,
			latestCount: 1,
			want: map[string]bool{
				"Old Book":     false,
				"Middle Book":  false,
				"Future Book":  true,
				"Unknown Book": false,
			},
		},
		{
			name:        "latest",
			mode:        models.AuthorMonitorModeLatest,
			latestCount: 2,
			want: map[string]bool{
				"Old Book":     false,
				"Middle Book":  true,
				"Future Book":  true,
				"Unknown Book": false,
			},
		},
		{
			name:        "none",
			mode:        models.AuthorMonitorModeNone,
			latestCount: 1,
			want: map[string]bool{
				"Old Book":     false,
				"Middle Book":  false,
				"Future Book":  false,
				"Unknown Book": false,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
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
				ForeignID:          "OL-MODE-" + tc.name,
				Name:               "Mode Author",
				SortName:           "Author, Mode",
				MetadataProvider:   "openlibrary",
				Monitored:          true,
				MonitorMode:        tc.mode,
				MonitorLatestCount: tc.latestCount,
			}
			if err := authorRepo.Create(ctx, author); err != nil {
				t.Fatal(err)
			}

			stub := &stubMetaProvider{
				works: []models.Book{
					{ForeignID: "OL-MODE-OLD-" + tc.name, Title: "Old Book", SortTitle: "old book", ReleaseDate: &oldDate, Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
					{ForeignID: "OL-MODE-MID-" + tc.name, Title: "Middle Book", SortTitle: "middle book", ReleaseDate: &middleDate, Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
					{ForeignID: "OL-MODE-FUT-" + tc.name, Title: "Future Book", SortTitle: "future book", ReleaseDate: &futureDate, Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
					{ForeignID: "OL-MODE-UNK-" + tc.name, Title: "Unknown Book", SortTitle: "unknown book", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
				},
			}
			spy := &searcherSpy{}
			h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, spy)
			h.FetchAuthorBooks(author, true, "")

			books, err := bookRepo.ListByAuthor(ctx, author.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(books) != len(tc.want) {
				t.Fatalf("books = %d, want %d", len(books), len(tc.want))
			}
			for _, book := range books {
				want, ok := tc.want[book.Title]
				if !ok {
					t.Fatalf("unexpected book %q", book.Title)
				}
				if book.Monitored != want {
					t.Errorf("%s monitored = %v, want %v", book.Title, book.Monitored, want)
				}
			}

			seenSearches := map[string]bool{}
			for _, title := range spy.titles() {
				seenSearches[title] = true
			}
			for title, wantMonitored := range tc.want {
				if seenSearches[title] != wantMonitored {
					t.Errorf("search for %q = %v, want %v", title, seenSearches[title], wantMonitored)
				}
			}
		})
	}
}

// TestFetchAuthorBooks_NoneMode_PreservesListedBook_DropsBackCatalogue is the
// #1290 reconcile guarantee from the API side. A Hardcover-list-created author
// is monitored but pinned to MonitorMode "none", and the single listed book was
// already inserted as monitored + wanted. When the scheduler's catalogue
// discovery (FetchAuthorBooks) then surfaces the author's whole back-catalogue,
// the listed book must stay monitored (already-tracked rows are left untouched)
// while every newly-discovered work stays unmonitored — no back-catalogue
// blowup.
func TestFetchAuthorBooks_NoneMode_PreservesListedBook_DropsBackCatalogue(t *testing.T) {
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
		ForeignID:          "OL-LIST-AUTHOR",
		Name:               "List Author",
		SortName:           "Author, List",
		MetadataProvider:   "openlibrary",
		Monitored:          true,
		MonitorMode:        models.AuthorMonitorModeNone,
		MonitorLatestCount: 1,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// The listed book, as the syncer inserts it: monitored + wanted, sharing the
	// foreign id of one of the catalogue works the provider will surface.
	listed := &models.Book{
		ForeignID:        "OL-LISTED",
		Title:            "The Listed Book",
		AuthorID:         author.ID,
		MetadataProvider: "openlibrary",
		Monitored:        true,
		Status:           models.BookStatusWanted,
		Genres:           []string{},
	}
	if err := bookRepo.Create(ctx, listed); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{
			// The listed book reappears as part of the discovered catalogue.
			{ForeignID: "OL-LISTED", Title: "The Listed Book", SortTitle: "the listed book", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
			// Back-catalogue the user never asked for.
			{ForeignID: "OL-BACK1", Title: "Back Catalogue One", SortTitle: "back catalogue one", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
			{ForeignID: "OL-BACK2", Title: "Back Catalogue Two", SortTitle: "back catalogue two", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
			{ForeignID: "OL-BACK3", Title: "Back Catalogue Three", SortTitle: "back catalogue three", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
	}
	spy := &searcherSpy{}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, spy)
	h.FetchAuthorBooks(author, true, "")

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantMonitored := map[string]bool{
		"The Listed Book":      true,  // preserved
		"Back Catalogue One":   false, // never auto-wanted
		"Back Catalogue Two":   false,
		"Back Catalogue Three": false,
	}
	if len(books) != len(wantMonitored) {
		t.Fatalf("books = %d, want %d: %+v", len(books), len(wantMonitored), books)
	}
	for _, b := range books {
		want, ok := wantMonitored[b.Title]
		if !ok {
			t.Fatalf("unexpected book %q", b.Title)
		}
		if b.Monitored != want {
			t.Errorf("%s monitored = %v, want %v", b.Title, b.Monitored, want)
		}
	}

	// The discovery pass searches only newly-discovered monitored books. Under
	// "none" nothing new is monitored, and the already-tracked listed book is
	// skipped (it was searched when the syncer created it). So this pass must
	// queue zero searches — in particular none for the back-catalogue.
	if got := spy.titles(); len(got) != 0 {
		t.Errorf("unexpected searches queued by discovery pass: %v", got)
	}
}

// --- MonitorNewItems: refresh discovery vs initial sync (#1348) ---

// monitorNewItemsFixture runs a catalogue sync for an author with the given
// MonitorNewItems policy and returns the created book. initial selects the
// add-flow entry point (FetchAuthorBooks) vs the refresh/discovery one
// (RefreshAuthorBooks).
func monitorNewItemsFixture(t *testing.T, monitorNewItems string, initial bool) *models.Book {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL800A", Name: "Prolific Author", SortName: "Author, Prolific",
		MetadataProvider: "openlibrary", Monitored: true,
		MonitorMode: models.AuthorMonitorModeAll, MonitorNewItems: monitorNewItems,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{{
			ForeignID: "OL801W", Title: "Back Catalogue Book", SortTitle: "back catalogue book",
			Language: "eng", Status: models.BookStatusWanted, Genres: []string{},
			MetadataProvider: "openlibrary",
		}},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, &searcherSpy{})
	if initial {
		h.FetchAuthorBooks(author, false, "")
	} else {
		h.RefreshAuthorBooks(author, false, "")
	}

	got, err := bookRepo.GetByForeignID(ctx, "OL801W")
	if err != nil || got == nil {
		t.Fatalf("re-read book: %v (nil=%v)", err, got == nil)
	}
	return got
}

// With MonitorNewItems=none, a refresh that does discover new works creates
// them unmonitored — the #1348 trap (refresh mass-monitoring a back-catalogue
// under monitor-mode 'all') is defused.
//
// The fixture's author has no books yet, which is the one case where a refresh
// still populates an author who isn't taking new items (see
// TestRefreshAuthorBooks_EmptyAuthorStillPopulates). Once the author owns
// books, #1815's rule applies first and the works aren't created at all.
func TestRefreshAuthorBooks_MonitorNewItemsNone_CreatesUnmonitored(t *testing.T) {
	got := monitorNewItemsFixture(t, models.AuthorMonitorNewItemsNone, false)
	if got.Monitored {
		t.Error("refresh-discovered book must be unmonitored under monitorNewItems=none")
	}
	if got.Status != models.BookStatusWanted {
		t.Errorf("book status should still be wanted (it just isn't monitored), got %q", got.Status)
	}
}

// The default policy keeps the historical behaviour: refresh-discovered works
// follow the author's monitor mode.
func TestRefreshAuthorBooks_MonitorNewItemsAll_FollowsMode(t *testing.T) {
	got := monitorNewItemsFixture(t, models.AuthorMonitorNewItemsAll, false)
	if !got.Monitored {
		t.Error("refresh-discovered book should follow monitor-mode 'all' under monitorNewItems=all")
	}
}

// The initial sync (add flow, migrations) is governed by MonitorMode alone —
// MonitorNewItems only constrains later discovery.
func TestFetchAuthorBooks_InitialSyncIgnoresMonitorNewItems(t *testing.T) {
	got := monitorNewItemsFixture(t, models.AuthorMonitorNewItemsNone, true)
	if !got.Monitored {
		t.Error("initial sync must honour monitor-mode 'all' even with monitorNewItems=none")
	}
}

// ── #1815: a refresh must not import a back catalogue ───────────────────────

// refreshDiscoveryFixture builds an author who already owns one book and runs
// a metadata refresh against a provider offering that book plus three works
// the library has never seen. It returns every book under the author
// afterwards, plus the owned row re-read from the DB.
//
// The owned work is offered back with a cover the local row lacks, so a caller
// can tell the two halves of "refresh" apart: updating the metadata of books
// you have (must always happen) versus inserting books you don't (the part
// monitoring governs).
func refreshDiscoveryFixture(t *testing.T, author *models.Author, withOwnedBook bool) ([]models.Book, *models.Book, *models.AuthorSyncSummary) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	if withOwnedBook {
		owned := &models.Book{
			ForeignID: "OL-OWNED", AuthorID: author.ID, Title: "The Book I Imported",
			SortTitle: "the book i imported", Language: "eng", Status: models.BookStatusImported,
			Genres: []string{}, MetadataProvider: "openlibrary",
		}
		if err := bookRepo.Create(ctx, owned); err != nil {
			t.Fatal(err)
		}
	}

	works := []models.Book{
		// The book the user already has, now with the cover art they were
		// refreshing to get.
		{ForeignID: "OL-OWNED", Title: "The Book I Imported", SortTitle: "the book i imported",
			Language: "eng", Status: models.BookStatusWanted, Genres: []string{},
			ImageURL: "https://covers.example/owned.jpg", MetadataProvider: "openlibrary"},
	}
	for _, title := range []string{"Back Catalogue One", "Back Catalogue Two", "Back Catalogue Three"} {
		works = append(works, models.Book{
			ForeignID: "OL-" + strings.ReplaceAll(title, " ", ""), Title: title,
			SortTitle: strings.ToLower(title), Language: "eng", Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "openlibrary",
		})
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(&stubMetaProvider{works: works}), nil, profileRepo, &searcherSpy{})
	h.RefreshAuthorBooks(author, false, "")

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	owned, err := bookRepo.GetByForeignID(ctx, "OL-OWNED")
	if err != nil {
		t.Fatal(err)
	}
	return books, owned, h.syncSummaries.get(author.ID)
}

// TestRefreshAuthorBooks_UnmonitoredAuthorImportsNothing is the #1815 repro:
// author unmonitored, monitor mode None, click "Refresh metadata" (the bulk
// action) — and the author's entire back catalogue arrived as new book rows.
// The reporter's actual goal was cover art on books they had already imported,
// so the refresh must still do that half of the job.
func TestRefreshAuthorBooks_UnmonitoredAuthorImportsNothing(t *testing.T) {
	books, owned, summary := refreshDiscoveryFixture(t, &models.Author{
		ForeignID: "OL-UNMONITORED", Name: "Unmonitored Author", SortName: "Author, Unmonitored",
		MetadataProvider: "openlibrary", Monitored: false,
		MonitorMode: models.AuthorMonitorModeNone, MonitorNewItems: models.AuthorMonitorNewItemsAll,
	}, true)

	if len(books) != 1 {
		t.Fatalf("refresh of an unmonitored author added books: %d rows, want 1: %+v", len(books), bookTitles(books))
	}
	if owned == nil || owned.ImageURL != "https://covers.example/owned.jpg" {
		t.Errorf("refresh must still update the books the user has; cover = %q", owned.ImageURL)
	}
	// "The refresh added nothing" has to say why, or it reads as a broken
	// refresh — the author page's sync notice renders this count (#1889).
	if summary == nil || summary.SkippedNotAccepted != 3 {
		t.Errorf("sync summary should report the 3 works it declined to add, got %+v", summary)
	}
}

// The importers (ABS, Calibre) stamp MonitorNewItems=none on every author they
// create, which is how the #1815 reporter's authors were configured. "None"
// now means the refresh doesn't add the works at all — before, it added them
// unmonitored, which is still a library that grew by hundreds of rows nobody
// asked for.
func TestRefreshAuthorBooks_MonitorNewItemsNoneImportsNothing(t *testing.T) {
	books, _, _ := refreshDiscoveryFixture(t, &models.Author{
		ForeignID: "OL-NEWITEMS-NONE", Name: "Imported Author", SortName: "Author, Imported",
		MetadataProvider: "openlibrary", Monitored: true,
		MonitorMode: models.AuthorMonitorModeAll, MonitorNewItems: models.AuthorMonitorNewItemsNone,
	}, true)

	if len(books) != 1 {
		t.Fatalf("refresh under monitorNewItems=none added books: %d rows, want 1: %+v", len(books), bookTitles(books))
	}
}

// The legitimate flow must survive: an author you monitor and have set to take
// new items is one you asked Bindery to follow, so a refresh still discovers
// their new work and monitors it per the mode.
func TestRefreshAuthorBooks_MonitoredAuthorStillDiscovers(t *testing.T) {
	books, _, _ := refreshDiscoveryFixture(t, &models.Author{
		ForeignID: "OL-MONITORED", Name: "Followed Author", SortName: "Author, Followed",
		MetadataProvider: "openlibrary", Monitored: true,
		MonitorMode: models.AuthorMonitorModeAll, MonitorNewItems: models.AuthorMonitorNewItemsAll,
	}, true)

	if len(books) != 4 {
		t.Fatalf("refresh of a monitored author should discover the catalogue: %d rows, want 4: %+v", len(books), bookTitles(books))
	}
	for _, b := range books {
		if b.ForeignID != "OL-OWNED" && !b.Monitored {
			t.Errorf("%q should be monitored under monitor-mode 'all'", b.Title)
		}
	}
}

// The empty-author carve-out: bulk "refresh" and "Refresh all authors" exist
// partly to populate authors that arrived with no catalogue (plain-name CSV
// rows, an add whose initial sync failed). An author with zero books can't be
// surprised by gaining some, so discovery still runs there.
func TestRefreshAuthorBooks_EmptyAuthorStillPopulates(t *testing.T) {
	books, _, _ := refreshDiscoveryFixture(t, &models.Author{
		ForeignID: "OL-EMPTY", Name: "Empty Author", SortName: "Author, Empty",
		MetadataProvider: "openlibrary", Monitored: false,
		MonitorMode: models.AuthorMonitorModeNone, MonitorNewItems: models.AuthorMonitorNewItemsNone,
	}, false)

	if len(books) != 4 {
		t.Fatalf("refresh of an author with no books should populate it: %d rows, want 4: %+v", len(books), bookTitles(books))
	}
	for _, b := range books {
		if b.Monitored {
			t.Errorf("%q must not be monitored: the author is unmonitored and in monitor mode 'none'", b.Title)
		}
	}
}

// bookTitles renders a book slice for failure messages.
// ── #1815: the two ways an "empty" author isn't actually empty ──────────────

// emptiedAuthorFixture stands up an author who is NOT accepting newly
// discovered books, lets the caller shape their (possibly zero) book rows, and
// then runs a metadata refresh against a provider offering a four-work
// catalogue. It returns every book row afterwards, excluded ones included.
//
// The provider's catalogue deliberately reuses the seeded titles so the tests
// can pin the title-dedup path as well as the foreign-id one.
func emptiedAuthorFixture(t *testing.T, seed func(ctx context.Context, authorRepo *db.AuthorRepo, bookRepo *db.BookRepo, author *models.Author)) []models.Book {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL-EMPTIED", Name: "Emptied Author", SortName: "Author, Emptied",
		MetadataProvider: "openlibrary", Monitored: false,
		MonitorMode: models.AuthorMonitorModeNone, MonitorNewItems: models.AuthorMonitorNewItemsNone,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	if seed != nil {
		seed(ctx, authorRepo, bookRepo, author)
	}

	works := make([]models.Book, 0, 4)
	for _, title := range []string{"Back Catalogue One", "Back Catalogue Two", "Back Catalogue Three", "Back Catalogue Four"} {
		works = append(works, models.Book{
			ForeignID: "OL-" + strings.ReplaceAll(title, " ", ""), Title: title,
			SortTitle: strings.ToLower(title), Language: "eng", Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "openlibrary",
		})
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(&stubMetaProvider{name: "openlibrary", works: works}), nil, profileRepo, &searcherSpy{})
	h.RefreshAuthorBooks(author, false, "")

	books, err := bookRepo.ListByAuthorIncludingExcluded(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	return books
}

// The delete-all loophole. The zero-books carve-out exists so an author who
// arrived without a catalogue still gets one, but "no books" was also the state
// a user reached by bulk-deleting an unmonitored author's catalogue — which is
// the cleanup this feature's own troubleshooting text recommends. The next
// bulk "Refresh metadata" then re-imported the whole bibliography.
//
// authors.catalogue_populated_at is what separates the two. Stamped once, when
// a sync first creates books; never cleared.
func TestRefreshAuthorBooks_DeletedCatalogueIsNotReimported(t *testing.T) {
	books := emptiedAuthorFixture(t, func(ctx context.Context, authorRepo *db.AuthorRepo, _ *db.BookRepo, author *models.Author) {
		// The author was populated at some point in the past and the user has
		// since deleted every row.
		if err := authorRepo.MarkCataloguePopulated(ctx, author.ID, time.Now().UTC().Add(-24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	})

	if len(books) != 0 {
		t.Fatalf("refresh re-imported a catalogue the user deleted: %d rows: %v", len(books), bookTitles(books))
	}
}

// The exclude-all loophole. ListByAuthor filters `excluded = 0`, so an author
// whose every book is excluded read as an author with no books, the carve-out
// fired, and discovery ran. Exact foreign-id matches were contained by the
// global GetByForeignID lookup, but a work whose local row carries a different
// id — a calibre: stub, a re-ided provider work — was created afresh under the
// title the exclusion covered.
func TestRefreshAuthorBooks_ExcludedCatalogueIsNotReimported(t *testing.T) {
	books := emptiedAuthorFixture(t, func(ctx context.Context, _ *db.AuthorRepo, bookRepo *db.BookRepo, author *models.Author) {
		// Same title as a work the provider offers, under a different foreign
		// id — the calibre-stub shape, which the foreign-id lookup can't catch.
		excluded := &models.Book{
			ForeignID: "calibre:book:9", AuthorID: author.ID, Title: "Back Catalogue One",
			SortTitle: "back catalogue one", Language: "eng", Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "calibre",
		}
		if err := bookRepo.Create(ctx, excluded); err != nil {
			t.Fatal(err)
		}
		if err := bookRepo.SetExcluded(ctx, excluded.ID, true); err != nil {
			t.Fatal(err)
		}
	})

	if len(books) != 1 {
		t.Fatalf("refresh treated an all-excluded author as empty and repopulated it: %d rows: %v",
			len(books), bookTitles(books))
	}
	if !books[0].Excluded || books[0].ForeignID != "calibre:book:9" {
		t.Errorf("the excluded row was replaced rather than left alone: %+v", books[0])
	}
}

// An excluded book must stay excluded even for an author who IS accepting new
// work — the exclusion is about the book, not the author's monitoring. The
// title-dedup map is built from the non-excluded rows, so without the separate
// excluded-title veto this recreates the book under the provider's id.
func TestRefreshAuthorBooks_ExcludedTitleNotRecreatedForAMonitoredAuthor(t *testing.T) {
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
		ForeignID: "OL-MONITORED-EXCL", Name: "Followed Author", SortName: "Author, Followed",
		MetadataProvider: "openlibrary", Monitored: true,
		MonitorMode: models.AuthorMonitorModeAll, MonitorNewItems: models.AuthorMonitorNewItemsAll,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	excluded := &models.Book{
		ForeignID: "calibre:book:3", AuthorID: author.ID, Title: "Back Catalogue One",
		SortTitle: "back catalogue one", Language: "eng", Status: models.BookStatusWanted,
		Genres: []string{}, MetadataProvider: "calibre",
	}
	if err := bookRepo.Create(ctx, excluded); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.SetExcluded(ctx, excluded.ID, true); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{
		{ForeignID: "OL-BackCatalogueOne", Title: "Back Catalogue One", SortTitle: "back catalogue one",
			Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		{ForeignID: "OL-BackCatalogueTwo", Title: "Back Catalogue Two", SortTitle: "back catalogue two",
			Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(&stubMetaProvider{name: "openlibrary", works: works}), nil, profileRepo, &searcherSpy{})
	h.RefreshAuthorBooks(author, false, "")

	live, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 1 || live[0].Title != "Back Catalogue Two" {
		t.Fatalf("an excluded title was recreated: %v", bookTitles(live))
	}
}

// End to end, without the test seeding the marker itself: the carve-out
// populates a never-seen author, the user deletes the lot, and the next
// refresh leaves it deleted. This is the loop the troubleshooting text sends
// people around, so it has to close.
func TestRefreshAuthorBooks_PopulateThenDeleteAllStaysDeleted(t *testing.T) {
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
		ForeignID: "OL-ROUNDTRIP", Name: "Round Trip", SortName: "Trip, Round",
		MetadataProvider: "openlibrary", Monitored: false,
		MonitorMode: models.AuthorMonitorModeNone, MonitorNewItems: models.AuthorMonitorNewItemsNone,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{
		{ForeignID: "OL-W1", Title: "Work One", SortTitle: "work one", Language: "eng",
			Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		{ForeignID: "OL-W2", Title: "Work Two", SortTitle: "work two", Language: "eng",
			Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(&stubMetaProvider{name: "openlibrary", works: works}), nil, profileRepo, &searcherSpy{})

	// 1. The repair the carve-out exists for: an author with no catalogue gets one.
	h.RefreshAuthorBooks(author, false, "")
	populated, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(populated) != 2 {
		t.Fatalf("the never-populated author was not repaired: %v", bookTitles(populated))
	}

	// 2. The user bulk-deletes the clutter, exactly as the user guide says to.
	for _, b := range populated {
		if err := bookRepo.Delete(ctx, b.ID); err != nil {
			t.Fatal(err)
		}
	}

	// 3. The next bulk refresh must not undo that.
	h.RefreshAuthorBooks(author, false, "")
	after, err := bookRepo.ListByAuthorIncludingExcluded(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 0 {
		t.Fatalf("the refresh re-imported the catalogue the user just deleted: %v", bookTitles(after))
	}
}
