package abs

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// An author the user picked in the review queue for a shortened ABS name must
// still be that author on a later import: in the same library, from another
// library under another ABS author id (no stored link there, only the alias),
// and after the resolved review row was dismissed (#3796). The rows are the
// ones earlier versions wrote: an alias with no source and a provenance link.
func TestImporter_UserResolvedAuthorHoldsOnNextImport(t *testing.T) {
	t.Parallel()
	pairs := []struct{ absName, canonical string }{
		{"Ф. Достоевский", "Фёдор Достоевский"},
		{"R. Salvatore", "R.A. Salvatore"},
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
