package calibre

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// A Calibre entry whose book was merged into another book that already has a
// different calibre_id cannot be linked, and the importer must say so once in
// its summary instead of warning about it on every sync (#1358).
func TestImporter_MergedAwayCalibreEntryIsCountedNotWarned(t *testing.T) {
	imp, fr, authorRepo, bookRepo, _, _, _ := newImporterFixture(t)
	ctx := context.Background()
	fr.books = []CalibreBook{
		sampleCalibreBook(1, "Mortal Engines", "Philip Reeve"),
		sampleCalibreBook(2, "Macchine mortali", "Philip Reeve"),
	}
	if _, err := imp.Run(ctx, "/lib"); err != nil {
		t.Fatal(err)
	}
	winner, _ := bookRepo.GetByCalibreID(ctx, 1)
	loser, _ := bookRepo.GetByCalibreID(ctx, 2)
	if winner == nil || loser == nil {
		t.Fatalf("setup: winner %v loser %v", winner, loser)
	}
	// A merge needs one side without files.
	files, _ := bookRepo.ListFiles(ctx, loser.ID)
	for _, f := range files {
		if _, err := bookRepo.RemoveBookFile(ctx, f.Path); err != nil {
			t.Fatal(err)
		}
	}
	// Different calibre ids on both books, so the merge keeps the winner's.
	if _, err := bookRepo.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}

	stats, err := imp.Run(ctx, "/lib")
	if err != nil {
		t.Fatal(err)
	}
	if stats.MergedAway != 1 || stats.Skipped != 0 || stats.BooksAdded != 0 {
		t.Errorf("stats = merged %d skipped %d added %d; want 1 merged away, nothing skipped or added", stats.MergedAway, stats.Skipped, stats.BooksAdded)
	}
	author, _ := authorRepo.GetByForeignID(ctx, winner.Author.ForeignID)
	books, _ := bookRepo.ListByAuthorIncludingExcluded(ctx, author.ID)
	if len(books) != 1 || books[0].Status == "" || books[0].ID != winner.ID {
		t.Errorf("books = %d, want only the winner", len(books))
	}
}
