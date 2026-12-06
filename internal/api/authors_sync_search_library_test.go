package api

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// TestFetchAuthorBooks_FiresSearchForMonitoredAuthor verifies that
// FetchAuthorBooks calls SearchAndGrabBook once per newly created book when
// the author is monitored. The stub metadata provider returns two works so we
// expect exactly two search calls.
func TestFetchAuthorBooks_FiresSearchForMonitoredAuthor(t *testing.T) {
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
		ForeignID: "OL500A", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL501W", Title: "First Book", SortTitle: "first book", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
			{ForeignID: "OL502W", Title: "Second Book", SortTitle: "second book", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
	}
	agg := metadata.NewAggregator(stub)
	spy := &searcherSpy{}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, spy)
	h.FetchAuthorBooks(author, true, "")

	titles := spy.titles()
	if len(titles) != 2 {
		t.Fatalf("expected 2 searcher calls, got %d: %v", len(titles), titles)
	}
}

func TestFetchAuthorBooks_AutoSearchUsesBoundedConcurrency(t *testing.T) {
	// This test asserts the concurrency cap; disable search pacing so launches
	// aren't spaced out (pacing is covered in the concurrency package).
	searchPaceInterval = 0
	t.Cleanup(func() { searchPaceInterval = 3 * time.Second })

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
		ForeignID: "OL800A", Name: "Parallel Author", SortName: "Author, Parallel",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works := make([]models.Book, 8)
	for i := range works {
		works[i] = models.Book{
			ForeignID:        "OL80" + strconv.Itoa(i) + "W",
			Title:            "Book " + strconv.Itoa(i),
			SortTitle:        "book " + strconv.Itoa(i),
			Language:         "eng",
			Status:           models.BookStatusWanted,
			Genres:           []string{},
			MetadataProvider: "openlibrary",
		}
	}
	stub := &stubMetaProvider{works: works}
	agg := metadata.NewAggregator(stub)
	spy := &concurrentSearcherSpy{}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, spy)
	h.FetchAuthorBooks(author, true, "")

	calls, maxActive := spy.stats()
	if calls != len(works) {
		t.Fatalf("expected %d search calls, got %d", len(works), calls)
	}
	if maxActive > authorAutoSearchConcurrency {
		t.Fatalf("max concurrent searches = %d, want <= %d", maxActive, authorAutoSearchConcurrency)
	}
	if maxActive < 2 {
		t.Fatalf("expected searches to run concurrently, max active = %d", maxActive)
	}
}

// stubLibraryFinder is a mock LibraryFinder that returns a fixed path for
// a specific title and "" for everything else.
type stubLibraryFinder struct {
	ownedTitle string
	ownedPath  string
}

func (f *stubLibraryFinder) FindExisting(_ context.Context, title, _, _ string) string {
	if title == f.ownedTitle {
		return f.ownedPath
	}
	return ""
}

func TestFetchAuthorBooks_SkipsSearchForOwnedBooks(t *testing.T) {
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
		ForeignID: "OL700A", Name: "Owned Author", SortName: "Author, Owned",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL701W", Title: "Already Owned", SortTitle: "already owned", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
			{ForeignID: "OL702W", Title: "Not Yet Owned", SortTitle: "not yet owned", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
	}
	agg := metadata.NewAggregator(stub)
	spy := &searcherSpy{}
	finder := &stubLibraryFinder{
		ownedTitle: "Already Owned",
		ownedPath:  "/library/Owned Author/Already Owned.epub",
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, spy).WithFinder(finder)
	h.FetchAuthorBooks(author, true, "")

	titles := spy.titles()
	// Only "Not Yet Owned" should have triggered a search.
	if len(titles) != 1 {
		t.Fatalf("expected 1 searcher call, got %d: %v", len(titles), titles)
	}
	if titles[0] != "Not Yet Owned" {
		t.Errorf("expected search for 'Not Yet Owned', got %q", titles[0])
	}

	// The owned book's file path should have been persisted in the DB.
	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ownedBook *models.Book
	for i := range books {
		if books[i].Title == "Already Owned" {
			ownedBook = &books[i]
			break
		}
	}
	if ownedBook == nil {
		t.Fatal("expected 'Already Owned' book to be created in DB")
		return
	}
	if ownedBook.FilePath != finder.ownedPath {
		t.Errorf("expected file path %q, got %q", finder.ownedPath, ownedBook.FilePath)
	}
}

// TestHandleNewWantedBook_DoesNotBindAnotherBooksFile is the ownership half of
// #2810: FindExisting matches on the title alone, so a new book must not take
// a file that book_files already gives to another book. Volume 1 owns its
// audiobook folder; the match FindExisting offers volume 17 is the m4b inside
// it. The book must stay unbound so auto-search runs. A file nobody owns is
// still bound.
func TestHandleNewWantedBook_DoesNotBindAnotherBooksFile(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	ctx := context.Background()

	author := &models.Author{ForeignID: "hc:thefirstdefier", Name: "TheFirstDefier", SortName: "TheFirstDefier"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	vol1Dir := "/books/audiobooks/TheFirstDefier/Defiance of the Fall"
	vol1 := &models.Book{ForeignID: "hc:defiance-of-the-fall", AuthorID: author.ID, Title: "Defiance of the Fall",
		Status: models.BookStatusImported, MediaType: models.MediaTypeAudiobook, Genres: []string{}}
	if err := bookRepo.Create(ctx, vol1); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.AddBookFile(ctx, vol1.ID, models.MediaTypeAudiobook, vol1Dir); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, title, path string
		wantBound         bool
	}{
		{"track inside an owned folder", "Defiance of the Fall 17", vol1Dir + "/Defiance of the Fall [B094JZMCJX].m4b", false},
		{"the owned path itself", "Defiance of the Fall 18", vol1Dir, false},
		{"a file nobody owns", "Defiance of the Fall 19", "/books/audiobooks/TheFirstDefier/Defiance of the Fall 19/Defiance of the Fall 19.m4b", true},
	} {
		book := &models.Book{ForeignID: "hc:" + tc.title, AuthorID: author.ID, Title: tc.title,
			Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, Genres: []string{}}
		if err := bookRepo.Create(ctx, book); err != nil {
			t.Fatal(err)
		}
		finder := &stubLibraryFinder{ownedTitle: tc.title, ownedPath: tc.path}
		if got := handleNewWantedBook(ctx, bookRepo, nil, finder, *book, author.Name); got != tc.wantBound {
			t.Errorf("%s: handleNewWantedBook = %v, want %v", tc.name, got, tc.wantBound)
		}
		files, err := bookRepo.ListFiles(ctx, book.ID)
		if err != nil {
			t.Fatal(err)
		}
		if bound := len(files) > 0; bound != tc.wantBound {
			t.Errorf("%s: book_files rows = %v, want bound=%v", tc.name, files, tc.wantBound)
		}
	}
}

// TestHandleNewWantedBook_BindsAFileLeftByADeletedBook is the other half: a
// book_files row whose book no longer exists (foreign keys lost, #1727) does
// not belong to anyone. The write takes such a row over since #2937, so the
// pre-check must not decline the bind on its account and send the book off to
// search for a file it already has.
func TestHandleNewWantedBook_BindsAFileLeftByADeletedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	ctx := context.Background()

	author := &models.Author{ForeignID: "hc:leckie", Name: "Ann Leckie", SortName: "Leckie, Ann"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	gone := &models.Book{ForeignID: "hc:gone", AuthorID: author.ID, Title: "Gone",
		Status: models.BookStatusImported, MediaType: models.MediaTypeEbook, Genres: []string{}}
	if err := bookRepo.Create(ctx, gone); err != nil {
		t.Fatal(err)
	}
	const path = "/books/Ann Leckie/Provenance/Provenance.epub"
	if err := bookRepo.AddBookFile(ctx, gone.ID, models.MediaTypeEbook, path); err != nil {
		t.Fatal(err)
	}
	orphanBook(t, database, gone.ID)

	book := &models.Book{ForeignID: "hc:provenance", AuthorID: author.ID, Title: "Provenance",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Genres: []string{}}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	finder := &stubLibraryFinder{ownedTitle: book.Title, ownedPath: path}
	if !handleNewWantedBook(ctx, bookRepo, nil, finder, *book, author.Name) {
		t.Fatal("handleNewWantedBook declined a file only a deleted book's row held")
	}
	files, err := bookRepo.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != path {
		t.Fatalf("book_files = %+v, want the row taken over", files)
	}
}

// orphanBook deletes a book row with foreign keys off, leaving its book_files
// rows pointing at a book that no longer exists (#1727).
func orphanBook(t *testing.T, database *sql.DB, bookID int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := database.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, "DELETE FROM books WHERE id = ?", bookID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
		t.Fatal(err)
	}
}

// TestFetchAuthorBooks_SkipsSearchWhenNotMonitored confirms that books added
// for an unmonitored author do NOT trigger an indexer search — the user has
// opted out of automatic activity for this author.
func TestFetchAuthorBooks_SkipsSearchWhenNotMonitored(t *testing.T) {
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
		ForeignID: "OL600A", Name: "Unmonitored", SortName: "Unmonitored",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL601W", Title: "Some Book", SortTitle: "some book", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
	}
	agg := metadata.NewAggregator(stub)
	spy := &searcherSpy{}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, spy)
	h.FetchAuthorBooks(author, true, "")

	if titles := spy.titles(); len(titles) != 0 {
		t.Errorf("expected no searcher calls for unmonitored author, got %v", titles)
	}
}

// snapshottingStubFinder implements the librarySnapshotter capability so the
// sync-side seam can be pinned: FetchAuthorBooks must take ONE snapshot before
// its create loop and route every per-book lookup through it, never through
// the finder's own per-call FindExisting. If the loop regressed to h.finder
// directly, perCallQueries would record the lookups and the assertion below
// names the regression.
type snapshottingStubFinder struct {
	snapshot       *importer.LibrarySnapshot
	snapshotsTaken int
	perCallQueries []string
}

func (f *snapshottingStubFinder) FindExisting(_ context.Context, title, _, _ string) string {
	f.perCallQueries = append(f.perCallQueries, title)
	return ""
}

func (f *snapshottingStubFinder) SnapshotFinder() *importer.LibrarySnapshot {
	f.snapshotsTaken++
	return f.snapshot
}

// TestFetchAuthorBooks_UsesOneLibrarySnapshotForTheLoop is the api half of
// #1888/#1929: the create loop calls FindExisting once per new book, and each
// call used to walk the whole library. The fix is one snapshot per sync, so
// this pins three things at once — the snapshot is taken exactly once, the
// per-book lookups all go through it (the on-disk book gets its file path from
// the snapshot's temp library), and the finder's per-call path is never used.
func TestFetchAuthorBooks_UsesOneLibrarySnapshotForTheLoop(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	libDir := t.TempDir()
	ownedPath := filepath.Join(libDir, "Snapshot Author", "Owned Book - Snapshot Author.epub")
	if err := os.MkdirAll(filepath.Dir(ownedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Book sized: FindExisting skips a file too small to be a book (#2944).
	if err := os.WriteFile(ownedPath, bytes.Repeat([]byte("x"), int(importer.MinPlausibleEbookBytes)), 0o644); err != nil {
		t.Fatal(err)
	}

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL900A", Name: "Snapshot Author", SortName: "Author, Snapshot",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL901W", Title: "Owned Book", SortTitle: "owned book", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", MediaType: models.MediaTypeEbook},
			{ForeignID: "OL902W", Title: "Missing Book", SortTitle: "missing book", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", MediaType: models.MediaTypeEbook},
		},
	}
	finder := &snapshottingStubFinder{snapshot: importer.NewLibrarySnapshot(libDir, "")}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, nil).WithFinder(finder)

	h.FetchAuthorBooks(author, false, "")

	if finder.snapshotsTaken != 1 {
		t.Errorf("snapshots taken = %d, want exactly 1 per sync", finder.snapshotsTaken)
	}
	if len(finder.perCallQueries) != 0 {
		t.Errorf("per-call FindExisting ran for %v — the loop bypassed the snapshot and paid a library walk per book", finder.perCallQueries)
	}
	owned, err := bookRepo.GetByForeignID(ctx, "OL901W")
	if err != nil || owned == nil {
		t.Fatalf("owned book not created: err=%v", err)
	}
	if owned.FilePath != ownedPath {
		t.Errorf("owned book file path = %q, want %q from the snapshot's library", owned.FilePath, ownedPath)
	}
	missing, err := bookRepo.GetByForeignID(ctx, "OL902W")
	if err != nil || missing == nil {
		t.Fatalf("missing book not created: err=%v", err)
	}
	if missing.FilePath != "" {
		t.Errorf("missing book unexpectedly got a file path %q", missing.FilePath)
	}
}

// TestFetchAuthorBooks_FileGoesToExactTitleNotShorterBook is #2941 on the add
// author path. The library holds one untracked epub titled exactly as one of
// the author's books; a second book, "Harry Potter", is created first and its
// title also clears FindExisting's word match. It used to take the file, skip
// its search, and leave the exact book unbound because the file was by then
// owned. The file must go to the exact title and the shorter book stay
// without one.
func TestFetchAuthorBooks_FileGoesToExactTitleNotShorterBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	libDir := t.TempDir()
	dutchPath := filepath.Join(libDir, "J. K. Rowling", "Harry Potter en het vervloekte kind (2016)", "Harry Potter en het vervloekte kind - J. K. Rowling.epub")
	if err := os.MkdirAll(filepath.Dir(dutchPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dutchPath, bytes.Repeat([]byte("x"), int(importer.MinPlausibleEbookBytes)), 0o644); err != nil {
		t.Fatal(err)
	}

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL910A", Name: "J. K. Rowling", SortName: "Rowling, J. K.",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{
			{ForeignID: "OL911W", Title: "Harry Potter", SortTitle: "harry potter", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", MediaType: models.MediaTypeBoth},
			{ForeignID: "OL912W", Title: "Harry Potter en het vervloekte kind", SortTitle: "harry potter en het vervloekte kind", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", MediaType: models.MediaTypeBoth},
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, nil).
		WithFinder(importer.NewLibrarySnapshot(libDir, ""))

	h.FetchAuthorBooks(author, false, "")

	short, err := bookRepo.GetByForeignID(ctx, "OL911W")
	if err != nil || short == nil {
		t.Fatalf("Harry Potter not created: err=%v", err)
	}
	exact, err := bookRepo.GetByForeignID(ctx, "OL912W")
	if err != nil || exact == nil {
		t.Fatalf("Harry Potter en het vervloekte kind not created: err=%v", err)
	}
	if short.FilePath != "" {
		t.Errorf("%q took %q, which is titled exactly as another book of the author", short.Title, short.FilePath)
	}
	if exact.FilePath != dutchPath {
		t.Errorf("%q file path = %q, want %q", exact.Title, exact.FilePath, dutchPath)
	}
}

// TestHandleNewWantedBook_ExcludedRowDoesNotBlockBind: a row the user
// excluded is out of the catalogue, so its title must not withdraw a file
// from the book they kept. An excluded "Project Hail Mary" duplicate would
// otherwise keep "Project Hail Mary.epub" from "Project Hail Mary: A Novel"
// forever, and the owned book would be downloaded again (#2941 review).
func TestHandleNewWantedBook_ExcludedRowDoesNotBlockBind(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	ctx := context.Background()

	libDir := t.TempDir()
	path := filepath.Join(libDir, "Andy Weir", "Project Hail Mary.epub")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), int(importer.MinPlausibleEbookBytes)), 0o644); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{ForeignID: "OL920A", Name: "Andy Weir", SortName: "Weir, Andy"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	dup := &models.Book{ForeignID: "OL921W", AuthorID: author.ID, Title: "Project Hail Mary",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Genres: []string{}}
	if err := bookRepo.Create(ctx, dup); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.SetExcluded(ctx, dup.ID, true); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{ForeignID: "OL922W", AuthorID: author.ID, Title: "Project Hail Mary: A Novel",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Genres: []string{}}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	if !handleNewWantedBook(ctx, bookRepo, nil, importer.NewLibrarySnapshot(libDir, ""), *book, author.Name) {
		t.Fatalf("%q was not bound to %q: the excluded %q row withdrew it", book.Title, path, dup.Title)
	}
	got, err := bookRepo.GetByID(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FilePath != path {
		t.Errorf("file path = %q, want %q", got.FilePath, path)
	}
}

// TestHandleNewWantedBook_RivalFileStepsAside is the add path half of the
// rival drop: "The Way of Kings Prime.epub" belongs to the catalogue book of
// that title, so "The Way of Kings" must still find its own file beside it
// rather than nothing.
func TestHandleNewWantedBook_RivalFileStepsAside(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	ctx := context.Background()

	libDir := t.TempDir()
	dir := filepath.Join(libDir, "Brandon Sanderson")
	own := filepath.Join(dir, "Stormlight Archive The Way of Kings - Brandon Sanderson.epub")
	for _, p := range []string{own, filepath.Join(dir, "The Way of Kings Prime - Brandon Sanderson.epub")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), int(importer.MinPlausibleEbookBytes)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	author := &models.Author{ForeignID: "OL930A", Name: "Brandon Sanderson", SortName: "Sanderson, Brandon"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	prime := &models.Book{ForeignID: "OL931W", AuthorID: author.ID, Title: "The Way of Kings Prime",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Genres: []string{}}
	if err := bookRepo.Create(ctx, prime); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{ForeignID: "OL932W", AuthorID: author.ID, Title: "The Way of Kings",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Genres: []string{}}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	if !handleNewWantedBook(ctx, bookRepo, nil, importer.NewLibrarySnapshot(libDir, ""), *book, author.Name) {
		t.Fatalf("%q was not bound to its own file %q", book.Title, own)
	}
	got, err := bookRepo.GetByID(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FilePath != own {
		t.Errorf("file path = %q, want %q", got.FilePath, own)
	}
}
