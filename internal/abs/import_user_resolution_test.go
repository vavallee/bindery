package abs

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// An author the user picked in the review queue for a shortened ABS name or a
// pen name (#4463) must still be that author on a later import: in the same library, from another
// library under another ABS author id (no stored link there, only the alias),
// and after the resolved review row was dismissed (#3796).
func TestImporter_UserResolvedAuthorHoldsOnNextImport(t *testing.T) {
	t.Parallel()
	pairs := []struct{ absName, canonical string }{
		{"Ф. Достоевский", "Фёдор Достоевский"},
		{"R. Salvatore", "R.A. Salvatore"},
		{"Richard Bachman", "Stephen King"},
	}
	for _, when := range []struct {
		name, libraryID, absAuthorID, matchedBy string
		dismiss, createdByApproval              bool
	}{
		{name: "same library", libraryID: "lib-books", absAuthorID: "author-abs-1", matchedBy: "provenance"},
		{name: "author created by the approval", libraryID: "lib-books", absAuthorID: "author-abs-1", matchedBy: "provenance", createdByApproval: true},
		{name: "second library", libraryID: "lib-other", absAuthorID: "author-abs-2", matchedBy: "alias"},
		{name: "resolved row dismissed", libraryID: "lib-books", absAuthorID: "author-abs-1", matchedBy: "provenance", dismiss: true},
	} {
		for _, pair := range pairs {
			t.Run(when.name+"/"+pair.absName, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				importer, authors, _, _, _, _, _, _, reviews, _ := newABSImporterFixture(t)
				const foreignID = "OL-RESOLVED"
				if !when.createdByApproval {
					if err := authors.Create(ctx, &models.Author{ForeignID: foreignID, Name: pair.canonical, SortName: pair.canonical, MetadataProvider: "openlibrary"}); err != nil {
						t.Fatal(err)
					}
				}
				cfg := ImportConfig{SourceID: DefaultSourceID, BaseURL: "https://abs.example.com", APIKey: "secret", LibraryID: "lib-books", Label: "Shelf", Enabled: true}
				item := sampleABSItem()
				item.Authors = []NormalizedAuthor{{ID: "author-abs-1", Name: pair.absName}}

				// Queue, resolve and approve, as the review handlers do.
				if err := importer.queueReviewItem(ctx, 0, cfg, item, reviewReasonAmbiguousAuthor); err != nil {
					t.Fatal(err)
				}
				if _, err := reviews.ResolveAuthorForPrimary(ctx, cfg.SourceID, item.LibraryID, pair.absName, foreignID, pair.canonical); err != nil {
					t.Fatal(err)
				}
				pending, err := reviews.ListByStatus(ctx, "pending")
				if err != nil || len(pending) != 1 {
					t.Fatalf("pending = %d %v", len(pending), err)
				}
				if err := reviews.UpdateStatus(ctx, pending[0].ID, "approved"); err != nil {
					t.Fatal(err)
				}
				approved := item
				approved.ResolvedAuthorForeignID = foreignID
				approved.ResolvedAuthorName = pair.canonical
				if _, err := importer.ImportReview(ctx, cfg, approved); err != nil {
					t.Fatal(err)
				}
				if when.dismiss {
					if err := reviews.UpdateStatus(ctx, pending[0].ID, "dismissed"); err != nil {
						t.Fatal(err)
					}
				}

				// The next import sees what ABS says, with no resolution on it, for
				// a second book without an ASIN so an unsure author is queued.
				next := sampleABSItem()
				next.LibraryID = when.libraryID
				next.ItemID, next.Title, next.ASIN = "li-second", "A Second Book", ""
				next.Authors = []NormalizedAuthor{{ID: when.absAuthorID, Name: pair.absName}}
				runSingleABSImport(t, importer, next)

				after, err := authors.List(ctx)
				if err != nil {
					t.Fatal(err)
				}
				queued, err := reviews.ListByStatus(ctx, "pending")
				if err != nil {
					t.Fatal(err)
				}
				results := importer.Progress().Results
				if len(after) != 1 || len(queued) != 0 || len(results) != 1 || results[0].MatchedBy != when.matchedBy {
					t.Fatalf("authors=%d queued=%d results=%+v, want one author matched by %s", len(after), len(queued), results, when.matchedBy)
				}
			})
		}
	}
}

// A review choice does not take a name that another author already holds for
// another reason. The approved book still goes to the chosen author.
func TestImporter_ReviewChoiceLeavesAnotherAuthorsAlias(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	importer, authors, _, _, _, _, _, _, _, _ := newABSImporterFixture(t)
	king := &models.Author{ForeignID: "OL-KING", Name: "Stephen King", SortName: "King, Stephen", MetadataProvider: "openlibrary"}
	hill := &models.Author{ForeignID: "OL-HILL", Name: "Joe Hill", SortName: "Hill, Joe", MetadataProvider: "openlibrary"}
	for _, author := range []*models.Author{king, hill} {
		if err := authors.Create(ctx, author); err != nil {
			t.Fatal(err)
		}
	}
	if err := importer.aliases.Create(ctx, &models.AuthorAlias{AuthorID: hill.ID, Name: "Richard Bachman", SourceOLID: "OL-OLD"}); err != nil {
		t.Fatal(err)
	}

	item := sampleABSItem()
	item.Authors = []NormalizedAuthor{{ID: "author-abs-1", Name: "Richard Bachman"}}
	item.ResolvedAuthorForeignID, item.ResolvedAuthorName = king.ForeignID, king.Name
	cfg := ImportConfig{SourceID: DefaultSourceID, BaseURL: "https://abs.example.com", APIKey: "secret", LibraryID: "lib-books", Label: "Shelf", Enabled: true}
	if _, err := importer.ImportReview(ctx, cfg, item); err != nil {
		t.Fatal(err)
	}

	books, err := importer.books.ListByAuthor(ctx, king.ID)
	if err != nil || len(books) != 1 {
		t.Errorf("books by the chosen author = %d, %v; want 1", len(books), err)
	}
	aliases, err := importer.aliases.List(ctx)
	if err != nil || len(aliases) != 1 || aliases[0].AuthorID != hill.ID || aliases[0].SourceOLID != "OL-OLD" {
		t.Errorf("aliases = %+v, %v; want the other author's alias unchanged", aliases, err)
	}
}

// A review choice takes the name from another author whose alias for it the
// importer does not honour: one with no source, or the "abs" source, on a name
// nothing like its holder's. That alias is what sent the item to review, and
// leaving it in place dropped the choice and asked again on the next import
// (#4463).
func TestImporter_ReviewChoiceReplacesAnUnhonouredAlias(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"", "abs"} {
		t.Run("source "+source, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			importer, authors, _, _, _, _, _, _, reviews, _ := newABSImporterFixture(t)
			king := &models.Author{ForeignID: "OL-KING", Name: "Stephen King", SortName: "King, Stephen", MetadataProvider: "openlibrary"}
			hill := &models.Author{ForeignID: "OL-HILL", Name: "Joe Hill", SortName: "Hill, Joe", MetadataProvider: "openlibrary"}
			for _, author := range []*models.Author{king, hill} {
				if err := authors.Create(ctx, author); err != nil {
					t.Fatal(err)
				}
			}
			if err := importer.aliases.Create(ctx, &models.AuthorAlias{AuthorID: hill.ID, Name: "Richard Bachman", SourceOLID: source}); err != nil {
				t.Fatal(err)
			}

			// Approve with the choice on the item, so the importer is the one
			// that stores it.
			item := sampleABSItem()
			item.Authors = []NormalizedAuthor{{ID: "author-abs-1", Name: "Richard Bachman"}}
			item.ResolvedAuthorForeignID, item.ResolvedAuthorName = king.ForeignID, king.Name
			cfg := ImportConfig{SourceID: DefaultSourceID, BaseURL: "https://abs.example.com", APIKey: "secret", LibraryID: "lib-books", Label: "Shelf", Enabled: true}
			if _, err := importer.ImportReview(ctx, cfg, item); err != nil {
				t.Fatal(err)
			}
			aliases, err := importer.aliases.List(ctx)
			if err != nil || len(aliases) != 1 || aliases[0].AuthorID != king.ID || aliases[0].SourceOLID != models.AuthorAliasSourceReview {
				t.Fatalf("aliases = %+v, %v; want the name moved to the chosen author as a review choice", aliases, err)
			}

			// Another library, another ABS author id, no ASIN: only the alias
			// can settle it, and an unsure author would be queued.
			next := sampleABSItem()
			next.LibraryID = "lib-other"
			next.ItemID, next.Title, next.ASIN = "li-second", "A Second Book", ""
			next.Authors = []NormalizedAuthor{{ID: "author-abs-2", Name: "Richard Bachman"}}
			runSingleABSImport(t, importer, next)

			after, err := authors.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			queued, err := reviews.ListByStatus(ctx, "pending")
			if err != nil {
				t.Fatal(err)
			}
			books, err := importer.books.ListByAuthor(ctx, king.ID)
			if err != nil {
				t.Fatal(err)
			}
			results := importer.Progress().Results
			if len(after) != 2 || len(queued) != 0 || len(books) != 2 || len(results) != 1 || results[0].MatchedBy != "alias" {
				t.Fatalf("authors=%d queued=%d books by the chosen author=%d results=%+v, want both books on the chosen author, matched by alias", len(after), len(queued), len(books), results)
			}
		})
	}
}

// dropAlias makes the matcher forget an alias that moved to another author.
func TestAuthorMatcherDropAlias(t *testing.T) {
	t.Parallel()
	m := &authorMatcher{aliasLoaded: map[authorAliasKey]struct{}{}}
	m.addAlias(models.AuthorAlias{AuthorID: 1, Name: "Richard Bachman"})
	m.addAlias(models.AuthorAlias{AuthorID: 2, Name: "John Swithen"})
	m.dropAlias(models.AuthorAlias{AuthorID: 1, Name: " richard bachman "})
	if len(m.aliases) != 1 || m.aliases[0].AuthorID != 2 {
		t.Fatalf("aliases = %+v, want only the second author's", m.aliases)
	}
	m.addAlias(models.AuthorAlias{AuthorID: 1, Name: "Richard Bachman"})
	if len(m.aliases) != 2 {
		t.Fatalf("aliases = %+v, want the dropped alias addable again", m.aliases)
	}
	var none *authorMatcher
	none.dropAlias(models.AuthorAlias{AuthorID: 1, Name: "x"})
}

// When the choice could not take the name, the alias keeps deciding later
// imports: the next book under that name goes to the alias's holder without a
// review item. This is what the review page tells the person.
func TestImporter_KeptAliasStillDecidesLaterImports(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	importer, authors, _, _, _, _, _, _, reviews, _ := newABSImporterFixture(t)
	king := &models.Author{ForeignID: "OL-KING", Name: "Stephen King", SortName: "King, Stephen", MetadataProvider: "openlibrary"}
	hill := &models.Author{ForeignID: "OL-HILL", Name: "Joe Hill", SortName: "Hill, Joe", MetadataProvider: "openlibrary"}
	for _, author := range []*models.Author{king, hill} {
		if err := authors.Create(ctx, author); err != nil {
			t.Fatal(err)
		}
	}
	if err := importer.aliases.Create(ctx, &models.AuthorAlias{AuthorID: hill.ID, Name: "Richard Bachman", SourceOLID: "OL-OLD"}); err != nil {
		t.Fatal(err)
	}
	item := sampleABSItem()
	item.Authors = []NormalizedAuthor{{ID: "author-abs-1", Name: "Richard Bachman"}}
	item.ResolvedAuthorForeignID, item.ResolvedAuthorName = king.ForeignID, king.Name
	cfg := ImportConfig{SourceID: DefaultSourceID, BaseURL: "https://abs.example.com", APIKey: "secret", LibraryID: "lib-books", Label: "Shelf", Enabled: true}
	if _, err := importer.ImportReview(ctx, cfg, item); err != nil {
		t.Fatal(err)
	}

	next := sampleABSItem()
	next.LibraryID = "lib-other"
	next.ItemID, next.Title, next.ASIN = "li-second", "A Second Book", ""
	next.Authors = []NormalizedAuthor{{ID: "author-abs-2", Name: "Richard Bachman"}}
	runSingleABSImport(t, importer, next)

	queued, err := reviews.ListByStatus(ctx, "pending")
	if err != nil {
		t.Fatal(err)
	}
	chosen, err := importer.books.ListByAuthor(ctx, king.ID)
	if err != nil {
		t.Fatal(err)
	}
	held, err := importer.books.ListByAuthor(ctx, hill.ID)
	if err != nil {
		t.Fatal(err)
	}
	results := importer.Progress().Results
	if len(queued) != 0 || len(chosen) != 1 || len(held) != 1 || len(results) != 1 || results[0].MatchedBy != "alias" {
		t.Fatalf("queued=%d books by the chosen author=%d by the alias holder=%d results=%+v, want the second book on the alias holder, matched by alias", len(queued), len(chosen), len(held), results)
	}
}
