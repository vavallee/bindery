package migrate

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// A Goodreads import counts a book merged into another by hand as skipped, not
// failed, and does not create it (#1358).
func TestCommitGoodreadsImport_SkipsAMergedBook(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	authors, books, settings := db.NewAuthorRepo(database), db.NewBookRepo(database), db.NewSettingsRepo(database)

	author := &models.Author{ForeignID: "OL-GR-A", Name: "Frank Herbert", SortName: "Herbert, Frank", MetadataProvider: "openlibrary", Monitored: true}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	mk := func(fid, title string) *models.Book {
		b := &models.Book{ForeignID: fid, AuthorID: author.ID, Title: title, SortTitle: title, Status: models.BookStatusWanted,
			Monitored: true, MediaType: models.MediaTypeEbook, Genres: []string{}}
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	winner := mk("OL-GR-W", "Dune")
	loser := mk("OL-GR-L", "Duna")
	if _, err := books.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}

	rows := []GoodreadsResolvedRow{{
		Outcome: outcomeResolved,
		book: &models.Book{ForeignID: "OL-GR-L", Title: "Duna", SortTitle: "Duna", Genres: []string{},
			Author: &models.Author{ForeignID: "OL-GR-A", Name: "Frank Herbert", MetadataProvider: "openlibrary"}},
	}}
	res := CommitGoodreadsImport(ctx, rows, authors, settings, books)
	if res.Skipped != 1 || res.Failed != 0 || res.Added != 0 {
		t.Errorf("result = %+v, want 1 skipped, none failed or added", res)
	}
	if got, _ := books.GetByForeignID(ctx, "OL-GR-L"); got != nil {
		t.Errorf("the import created the merged book again: %+v", got)
	}
}
