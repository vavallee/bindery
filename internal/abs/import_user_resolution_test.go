package abs

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// An author the user picked in the review queue must still be that author on
// the next import, however unlike the two names are (#3796). The rows are the
// ones earlier versions wrote too: a resolved review item, an alias with no
// source and a provenance link.
func TestImporter_UserResolvedAuthorHoldsOnNextImport(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, absName, canonical string
		existing                 bool
		nextName                 string
		wantLinked               bool
	}{
		{"non latin initial", "Ф. Достоевский", "Фёдор Достоевский", true, "Ф. Достоевский", true},
		{"dropped initial", "R. Salvatore", "R.A. Salvatore", true, "R. Salvatore", true},
		{"pen name", "Richard Bachman", "Stephen King", true, "Richard Bachman", true},
		{"author created by the approval", "Richard Bachman", "Stephen King", false, "Richard Bachman", true},
		// The ABS record now says a name the user never picked an author for.
		{"a name the user never resolved", "Richard Bachman", "Stephen King", true, "John Swithen", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			importer, authors, _, _, _, _, _, _, reviews, _ := newABSImporterFixture(t)
			const foreignID = "OL-RESOLVED"
			if tc.existing {
				if err := authors.Create(ctx, &models.Author{ForeignID: foreignID, Name: tc.canonical, SortName: tc.canonical, MetadataProvider: "openlibrary"}); err != nil {
					t.Fatal(err)
				}
			}
			cfg := ImportConfig{SourceID: DefaultSourceID, BaseURL: "https://abs.example.com", APIKey: "secret", LibraryID: "lib-books", Label: "Shelf", Enabled: true}
			item := sampleABSItem()
			item.Authors = []NormalizedAuthor{{ID: "author-abs-1", Name: tc.absName}}

			// Queue, resolve and approve, as the review handlers do.
			if err := importer.queueReviewItem(ctx, 0, cfg, item, reviewReasonAmbiguousAuthor); err != nil {
				t.Fatal(err)
			}
			if _, err := reviews.ResolveAuthorForPrimary(ctx, cfg.SourceID, item.LibraryID, tc.absName, foreignID, tc.canonical); err != nil {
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
			approved.ResolvedAuthorName = tc.canonical
			if _, err := importer.ImportReview(ctx, cfg, approved); err != nil {
				t.Fatal(err)
			}
			first, err := authors.List(ctx)
			if err != nil || len(first) != 1 {
				t.Fatalf("after approval authors = %+v %v", first, err)
			}

			// The next import sees what ABS says, with no resolution on it, for
			// a second book without an ASIN so an unsure author is queued.
			next := sampleABSItem()
			next.ItemID, next.Title, next.ASIN = "li-second", "A Second Book", ""
			next.Authors = []NormalizedAuthor{{ID: "author-abs-1", Name: tc.nextName}}
			runSingleABSImport(t, importer, next)

			after, err := authors.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			queued, err := reviews.ListByStatus(ctx, "pending")
			if err != nil {
				t.Fatal(err)
			}
			progress := importer.Progress()
			linked := len(after) == 1 && len(queued) == 0 && len(progress.Results) == 1 && progress.Results[0].MatchedBy == "provenance"
			if linked != tc.wantLinked {
				t.Fatalf("linked = %v, want %v (authors=%d queued=%d results=%+v)", linked, tc.wantLinked, len(after), len(queued), progress.Results)
			}
		})
	}
}
