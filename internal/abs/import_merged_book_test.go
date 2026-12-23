package abs

import (
	"context"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// An ABS item whose provider lookup (by ISBN or ASIN, or by title) lands on the
// upstream id of a book merged away by hand must not be relinked to that id:
// the relink writes foreign_id with UpdateIfUnchanged, which does not consult
// the tombstone, so it would bring the duplicate back (#1358).
func TestEnrichBookDoesNotRelinkToAMergedAwayUpstreamID(t *testing.T) {
	importer, author, placeholder := ambiguityFixture(t, "abs:book:othersource-1:1", providerAudiobookshelf, prideWorks("OL-W1"))
	ctx := context.Background()
	repo := importer.books
	mk := func(fid string) *models.Book {
		b := &models.Book{ForeignID: fid, AuthorID: author.ID, Title: "Pride and Prejudice", SortTitle: "Pride and Prejudice",
			Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", MediaType: models.MediaTypeEbook, Monitored: true}
		if err := repo.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	winner, loser := mk("OL-WIN"), mk("OL-W1")
	if _, err := repo.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}

	got := enrichMessages(t, importer, author, placeholder)
	after, err := repo.GetByID(ctx, placeholder.ID)
	if err != nil || after == nil {
		t.Fatal(err)
	}
	if after.ForeignID != "abs:book:othersource-1:1" {
		t.Errorf("foreign id = %q, the item was relinked to the merged away id", after.ForeignID)
	}
	if !strings.Contains(got, "merged") {
		t.Errorf("messages = %q, want the skip to say the book was merged", got)
	}
}
