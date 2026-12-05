package abs

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// countingProvider counts the requests an import sends upstream.
type countingProvider struct {
	bindingStubProvider
	authorSearches atomic.Int32
	isbnLookups    atomic.Int32
}

func (p *countingProvider) SearchAuthors(ctx context.Context, q string) ([]models.Author, error) {
	p.authorSearches.Add(1)
	return p.bindingStubProvider.SearchAuthors(ctx, q)
}

func (p *countingProvider) GetBookByISBN(ctx context.Context, isbn string) (*models.Book, error) {
	p.isbnLookups.Add(1)
	return p.bindingStubProvider.GetBookByISBN(ctx, isbn)
}

const linkedLookupISBN = "9780593135204"

func newCountingHardcover() *countingProvider {
	return &countingProvider{bindingStubProvider: bindingStubProvider{
		name:    "hardcover",
		authors: []models.Author{{Name: "Andy Weir", ForeignID: "hc:author-weir", MetadataProvider: "hardcover"}},
		full: map[string]*models.Author{
			"hc:author-weir": {Name: "Andy Weir", ForeignID: "hc:author-weir", MetadataProvider: "hardcover"},
		},
		booksByISBN: map[string]*models.Book{linkedLookupISBN: {
			ForeignID:        "hc:book-hail-mary",
			Title:            "Project Hail Mary",
			MetadataProvider: "hardcover",
		}},
	}}
}

func linkedLookupItem(itemID, title, isbn string) NormalizedLibraryItem {
	item := sampleABSItem()
	item.ItemID = itemID
	item.Title = title
	item.ISBN = isbn
	item.ASIN = ""
	return item
}

func runLinkedLookupImport(t *testing.T, importer *Importer, provider metadata.Provider, items []NormalizedLibraryItem, full bool) {
	t.Helper()
	importer.WithMetadata(metadata.NewAggregator(provider))
	importer.enumerateFn = func(ctx context.Context, _ string, fn func(context.Context, NormalizedLibraryItem) error) (EnumerationStats, error) {
		for _, item := range items {
			if err := fn(ctx, item); err != nil {
				return EnumerationStats{}, err
			}
		}
		return EnumerationStats{PagesScanned: 1, ItemsSeen: len(items), ItemsNormalized: len(items)}, nil
	}
	cfg := ImportConfig{
		SourceID:  DefaultSourceID,
		BaseURL:   "https://abs.example.com",
		APIKey:    "secret",
		LibraryID: items[0].LibraryID,
		Label:     "Shelf",
		Enabled:   true,
		Full:      full,
	}
	if _, err := importer.Run(context.Background(), cfg); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// A run that stopped on the Hardcover quota is started again. The authors and
// books it already linked must not be looked up once more, or the next run
// spends the new day's quota on the same items (#4264).
func TestImporter_RerunDoesNotLookUpLinkedAuthorsAndBooks(t *testing.T) {
	t.Parallel()
	importer, authors, books, _, _, _, _, _, _, _ := newABSImporterFixture(t)
	ctx := context.Background()
	item := linkedLookupItem("li-hail-mary", "Project Hail Mary", linkedLookupISBN)

	first := newCountingHardcover()
	runLinkedLookupImport(t, importer, first, []NormalizedLibraryItem{item}, false)
	if first.authorSearches.Load() == 0 || first.isbnLookups.Load() == 0 {
		t.Fatalf("first import looked up author %d and book %d times, want both above 0",
			first.authorSearches.Load(), first.isbnLookups.Load())
	}
	author, err := authors.GetByForeignID(ctx, "hc:author-weir")
	if err != nil || author == nil {
		t.Fatalf("author was not linked to Hardcover on the first import: %v, %+v", err, author)
	}
	book, err := books.GetByForeignID(ctx, "hc:book-hail-mary")
	if err != nil || book == nil {
		t.Fatalf("book was not linked to Hardcover on the first import: %v, %+v", err, book)
	}

	second := newCountingHardcover()
	runLinkedLookupImport(t, importer, second, []NormalizedLibraryItem{item}, false)
	if n := second.authorSearches.Load(); n != 0 {
		t.Errorf("second import searched Hardcover for the linked author %d times, want 0", n)
	}
	if n := second.isbnLookups.Load(); n != 0 {
		t.Errorf("second import looked up the linked book %d times, want 0", n)
	}
}

// Linked items cost nothing on a re-run, but an item that is new still gets
// its lookup, and a full run looks everything up again.
func TestImporter_RerunStillLooksUpNewItemsAndFullRuns(t *testing.T) {
	t.Parallel()
	importer, _, _, _, _, _, _, _, _, _ := newABSImporterFixture(t)
	linked := linkedLookupItem("li-hail-mary", "Project Hail Mary", linkedLookupISBN)

	runLinkedLookupImport(t, importer, newCountingHardcover(), []NormalizedLibraryItem{linked}, false)

	// A second book by the same linked author: only the new book is looked up.
	fresh := linkedLookupItem("li-martian", "The Martian", "9780553418026")
	provider := newCountingHardcover()
	provider.booksByISBN["9780553418026"] = &models.Book{
		ForeignID: "hc:book-martian", Title: "The Martian", MetadataProvider: "hardcover",
	}
	runLinkedLookupImport(t, importer, provider, []NormalizedLibraryItem{linked, fresh}, false)
	if n := provider.authorSearches.Load(); n != 0 {
		t.Errorf("linked author was searched %d times, want 0", n)
	}
	if n := provider.isbnLookups.Load(); n != 1 {
		t.Errorf("book lookups = %d, want 1 (only the new book)", n)
	}

	full := newCountingHardcover()
	full.booksByISBN["9780553418026"] = provider.booksByISBN["9780553418026"]
	runLinkedLookupImport(t, importer, full, []NormalizedLibraryItem{linked, fresh}, true)
	if full.authorSearches.Load() == 0 {
		t.Error("full run did not look up the linked author")
	}
	if n := full.isbnLookups.Load(); n != 2 {
		t.Errorf("full run book lookups = %d, want 2", n)
	}
}

// providerFieldsBook is the Hardcover record the two tests below link to. Its
// description, date and language differ from the ABS item's on purpose.
func providerFieldsBook() *models.Book {
	release := time.Date(2021, 5, 4, 0, 0, 0, 0, time.UTC)
	return &models.Book{
		ForeignID:        "hc:book-hail-mary",
		Title:            "Project Hail Mary",
		MetadataProvider: "hardcover",
		Description:      "Hardcover description.",
		ReleaseDate:      &release,
		Language:         "eng",
	}
}

// providerFieldsItem is the ABS side: another description, a year only date
// and another language.
func providerFieldsItem() NormalizedLibraryItem {
	item := linkedLookupItem("li-hail-mary", "Project Hail Mary", linkedLookupISBN)
	item.Description = "ABS description."
	item.PublishedDate = ""
	item.PublishedYear = "2020"
	item.Language = "ger"
	item.Genres = []string{"Science Fiction"}
	return item
}

func assertProviderBookFields(t *testing.T, books interface {
	GetByForeignID(context.Context, string) (*models.Book, error)
}, when string) *models.Book {
	t.Helper()
	got, err := books.GetByForeignID(context.Background(), "hc:book-hail-mary")
	if err != nil || got == nil {
		t.Fatalf("%s: linked book not found: %v", when, err)
	}
	if got.Description != "Hardcover description." {
		t.Errorf("%s: description = %q, want the Hardcover one", when, got.Description)
	}
	if got.ReleaseDate == nil || got.ReleaseDate.Format("2006-01-02") != "2021-05-04" {
		t.Errorf("%s: release date = %v, want 2021-05-04", when, got.ReleaseDate)
	}
	if want := models.NormalizeLanguageCode("eng"); got.Language != want {
		t.Errorf("%s: language = %q, want %q", when, got.Language, want)
	}
	return got
}

// The second run of the same item skips the lookup. Before the skip, the
// lookup's merge put the provider's description, date and language back over
// the ones the item had just written. With no merge to follow, the item may
// only fill fields that are empty (#4264).
func TestImporter_RerunKeepsProviderFieldsOfALinkedBook(t *testing.T) {
	t.Parallel()
	importer, _, books, _, _, _, _, _, _, conflicts := newABSImporterFixture(t)
	ctx := context.Background()
	item := providerFieldsItem()

	provider := newCountingHardcover()
	provider.booksByISBN[linkedLookupISBN] = providerFieldsBook()
	runLinkedLookupImport(t, importer, provider, []NormalizedLibraryItem{item}, false)
	assertProviderBookFields(t, books, "first run")

	runLinkedLookupImport(t, importer, newCountingHardcover(), []NormalizedLibraryItem{item}, false)
	got := assertProviderBookFields(t, books, "second run")
	if len(got.Genres) != 1 || got.Genres[0] != "Science Fiction" {
		t.Errorf("genres = %v, want the item's genres filled in", got.Genres)
	}

	// A conflict the user settled for the ABS side still wins without a lookup.
	conflict, err := conflicts.GetByEntityField(ctx, entityTypeBook, got.ID, "description")
	if err != nil || conflict == nil {
		t.Fatalf("description conflict from the first run: %v, %+v", err, conflict)
	}
	conflict.PreferredSource = MetadataSourceABS
	if err := conflicts.Upsert(ctx, conflict); err != nil {
		t.Fatal(err)
	}
	runLinkedLookupImport(t, importer, newCountingHardcover(), []NormalizedLibraryItem{item}, false)
	got, err = books.GetByID(ctx, got.ID)
	if err != nil || got == nil {
		t.Fatalf("reload: %v", err)
	}
	if got.Description != "ABS description." {
		t.Errorf("description = %q, want the ABS one the stored conflict prefers", got.Description)
	}
}

// A first import onto a book that already has the primary provider's id
// skips the lookup too, so the same rule applies there (#4264).
func TestImporter_FirstImportKeepsProviderFieldsOfALinkedBook(t *testing.T) {
	t.Parallel()
	importer, authors, books, _, _, _, _, _, _, _ := newABSImporterFixture(t)
	ctx := context.Background()

	author := &models.Author{Name: "Andy Weir", SortName: "Weir, Andy", ForeignID: "hc:author-weir", MetadataProvider: "hardcover", Monitored: true}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	existing := providerFieldsBook()
	existing.AuthorID = author.ID
	existing.SortTitle = existing.Title
	existing.Status = models.BookStatusWanted
	existing.MediaType = models.MediaTypeAudiobook
	existing.Genres = []string{}
	existing.Monitored = true
	if err := books.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	provider := newCountingHardcover()
	runLinkedLookupImport(t, importer, provider, []NormalizedLibraryItem{providerFieldsItem()}, false)
	if n := provider.isbnLookups.Load(); n != 0 {
		t.Errorf("book lookups = %d, want 0 for a book already on Hardcover", n)
	}
	assertProviderBookFields(t, books, "first import")
}

// An interrupted full run must resume as a full run, or the resumed part
// skips the lookups the user asked for (#4264).
func TestResumeConfigFromRun_KeepsFull(t *testing.T) {
	t.Parallel()
	cfg := ImportConfig{SourceID: DefaultSourceID, BaseURL: "https://abs.example.com", LibraryID: "lib-books", Enabled: true, Full: true}
	run := models.ABSImportRun{SourceConfigJSON: mustJSONForTest(t, sourceSnapshot(cfg))}
	if got := resumeConfigFromRun(run, ImportConfig{}); !got.Full {
		t.Fatal("resumed config lost full")
	}
	cfg.Full = false
	run.SourceConfigJSON = mustJSONForTest(t, sourceSnapshot(cfg))
	if got := resumeConfigFromRun(run, ImportConfig{Full: true}); got.Full {
		t.Fatal("resumed config is full, but the interrupted run was not")
	}
}
