package hardcoverlistsyncer

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata/hardcover"
	"github.com/vavallee/bindery/internal/models"
)

// A book the user merged into another by hand is not created again by a list
// sync (#1358), and the sync counts it as skipped rather than failed.
func TestSyncOne_DoesNotRecreateAMergedBook(t *testing.T) {
	s, repo := newTestSyncer(t)
	ctx := context.Background()

	author := &models.Author{ForeignID: "ol:OL123A", Name: "George R. R. Martin", SortName: "Martin, George R. R.", MetadataProvider: "openlibrary"}
	if err := s.authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	mk := func(fid, title string) *models.Book {
		b := &models.Book{ForeignID: fid, Title: title, AuthorID: author.ID, MetadataProvider: "openlibrary", Status: models.BookStatusWanted}
		if err := s.books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	winner := mk("ol:OL1W", "Songs of Ice and Fire Origin")
	loser := mk("hc:clash", "Scontro di re")
	if _, err := s.books.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}

	il := testImportList("HC", "hardcover", true)
	if err := repo.Create(ctx, &il); err != nil {
		t.Fatal(err)
	}
	s.WithClientFactory(func(string) hardcoverClient {
		return &fakeHardcoverClient{
			lists: []hardcover.HCList{{ID: 5, Slug: il.URL, Name: il.Name}},
			books: []models.Book{{
				ForeignID: "hc:clash", Title: "A Clash of Kings", MetadataProvider: "hardcover",
				Author: &models.Author{ForeignID: "hc:grrm", Name: "George R. R. Martin", MetadataProvider: "hardcover"},
			}},
		}
	})
	if err := s.SyncOne(ctx, il.ID); err != nil {
		t.Fatalf("SyncOne: %v", err)
	}
	if got, _ := s.books.GetByForeignID(ctx, "hc:clash"); got != nil {
		t.Fatalf("the list sync created the merged book again: %+v", got)
	}
	if st := s.Progress().Stats; st.Skipped != 1 || st.Failed != 0 || st.Imported != 0 {
		t.Errorf("stats = %+v, want the merged book counted as skipped, not failed", st)
	}
}
