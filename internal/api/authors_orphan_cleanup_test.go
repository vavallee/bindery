package api

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// --- Issue #667 regression tests --------------------------------------------

// TestCleanupOrphanIfNoBooks_DeletesAuthorWithZeroBooks is the unit-level
// guarantee that the orphan-cleanup helper removes a just-created author
// who has no books — the failure mode reported in issue #667 bug 3.
func TestCleanupOrphanIfNoBooks_DeletesAuthorWithZeroBooks(t *testing.T) {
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
		ForeignID:        "dnb:author:should-be-deleted",
		Name:             "Should Be Deleted",
		SortName:         "Deleted, Should Be",
		MetadataProvider: "dnb",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil)
	bookCreated := false
	h.cleanupOrphanIfNoBooks(author, &bookCreated)

	if got, _ := authorRepo.GetByID(ctx, author.ID); got != nil {
		t.Fatalf("expected author deleted, still present: %+v", got)
	}
}

// TestCleanupOrphanIfNoBooks_KeepsAuthorWithBooks is the safety guard:
// if the async FetchAuthorBooks goroutine has already raced ahead and
// inserted books for this author (the OL/Hardcover happy path) we MUST
// NOT delete — the user still gets value from those books even though
// the specific add-book request failed.
func TestCleanupOrphanIfNoBooks_KeepsAuthorWithBooks(t *testing.T) {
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
		ForeignID: "OL999A", Name: "Has Books", SortName: "Books, Has",
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "OL999W", AuthorID: author.ID, Title: "Some Other Book",
		SortTitle: "some other book", Status: models.BookStatusWanted,
		Genres: []string{}, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil)
	bookCreated := false
	h.cleanupOrphanIfNoBooks(author, &bookCreated)

	if got, _ := authorRepo.GetByID(ctx, author.ID); got == nil {
		t.Fatal("author with existing books was wrongly deleted")
	}
}

// TestCleanupOrphanIfNoBooks_NoopWhenBookCreated covers the happy path:
// the AddBook flow succeeded, bookCreated=true, the defer must do
// nothing. Belt-and-braces — even though the defer is only registered
// when authorWasJustCreated is true, the bookCreated flag is the final
// gate that the deletion is unwanted.
func TestCleanupOrphanIfNoBooks_NoopWhenBookCreated(t *testing.T) {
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
		ForeignID: "OL777A", Name: "Survivor", SortName: "Survivor",
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil)
	bookCreated := true
	h.cleanupOrphanIfNoBooks(author, &bookCreated)

	if got, _ := authorRepo.GetByID(ctx, author.ID); got == nil {
		t.Fatal("author wrongly deleted despite bookCreated=true")
	}
}
