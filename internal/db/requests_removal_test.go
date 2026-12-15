package db

import (
	"context"
	"reflect"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func approveForTest(t *testing.T, repo *RequestRepo, req *models.LibraryRequest, bookID, authorID *int64) {
	t.Helper()
	ctx := context.Background()
	claimed, err := repo.Claim(ctx, req.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Complete(ctx, req.ID, claimed.ClaimToken, bookID, authorID, ""); err != nil {
		t.Fatal(err)
	}
}

// TestRequestRepo_RemovalStanding pins what "the account requested this book"
// and "someone else requested it" mean for a removal: for the owner, an
// approved book request that points at this row and inserted it; for others,
// any book request not declined or an approved request for the book's author.
func TestRequestRepo_RemovalStanding(t *testing.T) {
	database, repo, users := newRequestsFixture(t)
	ctx := context.Background()
	alice, bob, cara := mustUser(t, users, "alice"), mustUser(t, users, "bob"), mustUser(t, users, "cara")
	author := mkAuthor(t, NewAuthorRepo(database), ctx, "OL-RS-A")
	books := NewBookRepo(database)
	book := func(fid string) *models.Book {
		t.Helper()
		b := &models.Book{ForeignID: fid, AuthorID: author.ID, Title: fid, SortTitle: fid,
			Status: models.BookStatusImported, Genres: []string{}, MetadataProvider: "openlibrary"}
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	b1, b2 := book("OL-RS-1"), book("OL-RS-2")

	has := func(owner int64, b *models.Book) bool {
		t.Helper()
		ok, err := repo.OwnerRequestCreatedBook(ctx, owner, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	// A pending request is not yet "a book they requested".
	mine := mustRequest(t, repo, alice.ID, models.RequestKindBook, "OL-RS-1")
	if has(alice.ID, b1) {
		t.Error("a pending request counted as approved")
	}
	// Approved against a book that was already there (a widen, or resolved):
	// the request points at the row but did not bring it in.
	approveForTest(t, repo, mine, &b1.ID, &author.ID)
	if has(alice.ID, b1) {
		t.Error("an approval that did not create the book counted as bringing it in")
	}
	created := func(req *models.LibraryRequest, b *models.Book) {
		t.Helper()
		claimed, err := repo.Claim(ctx, req.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.CompleteApproval(ctx, req.ID, claimed.ClaimToken, RequestOutcome{BookID: &b.ID, AuthorID: &author.ID, CreatedBook: true}); err != nil {
			t.Fatal(err)
		}
	}
	// Reopened and approved again, this time creating the row.
	if err := repo.Reopen(ctx, mine.ID, alice.ID, "", "", mine.PayloadJSON, "", nil, 0); err != nil {
		t.Fatal(err)
	}
	created(mine, b1)
	if !has(alice.ID, b1) || has(bob.ID, b1) || has(alice.ID, b2) {
		t.Error("a request that created the book not matched to its owner and book alone")
	}
	// Filed under another id, but the approval produced this row.
	alias := mustRequest(t, repo, bob.ID, models.RequestKindBook, "OL-RS-2-ALIAS")
	created(alias, b2)
	if !has(bob.ID, b2) {
		t.Error("a request whose approval produced the book row was not matched")
	}
	// The same foreign id on a different row proves nothing, and reopening
	// forgets that the request once created a book.
	b3 := book("OL-RS-3")
	stale := mustRequest(t, repo, bob.ID, models.RequestKindBook, "OL-RS-3")
	created(stale, b3)
	if err := books.Delete(ctx, b3.ID); err != nil {
		t.Fatal(err)
	}
	readded := book("OL-RS-3")
	if has(bob.ID, readded) {
		t.Error("a request for an earlier copy of the book counted for the copy added since")
	}
	if got, err := repo.GetByID(ctx, stale.ID); err != nil || got == nil || got.ResultBookID != nil {
		t.Fatalf("stale request = %+v, %v; want its book link cleared by the delete", got, err)
	}
	if err := repo.Reopen(ctx, stale.ID, bob.ID, "", "", stale.PayloadJSON, "", nil, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.GetByID(ctx, stale.ID); err != nil || got == nil || got.CreatedBook {
		t.Errorf("reopened request = %+v, %v; want created_book cleared", got, err)
	}
	// An author request is not a request for the book.
	authorReq := mustRequest(t, repo, cara.ID, models.RequestKindAuthor, "OL-RS-A")
	if has(cara.ID, b1) {
		t.Error("an author request counted as a book request")
	}

	rem1 := mustRequest(t, repo, alice.ID, models.RequestKindBookRemoval, "OL-RS-1")
	rem2 := mustRequest(t, repo, alice.ID, models.RequestKindBookRemoval, "OL-RS-2")
	others := func() map[int64][]string {
		t.Helper()
		got, err := repo.OtherRequestersForRemovals(ctx, []int64{rem1.ID, rem2.ID, mine.ID, 987654})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Alice's own request never lists her; bob's approved request for book 2
	// does. The pending author request does not count yet.
	if got, want := others(), map[int64][]string{rem2.ID: {"bob"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("others = %v, want %v", got, want)
	}
	// Approved, the author request covers both books; a pending book request
	// by cara for book 1 lists her once, not twice.
	approveForTest(t, repo, authorReq, nil, &author.ID)
	mustRequest(t, repo, cara.ID, models.RequestKindBook, "OL-RS-1")
	if got, want := others(), map[int64][]string{rem1.ID: {"cara"}, rem2.ID: {"bob", "cara"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("others = %v, want %v", got, want)
	}
	// A declined request is not interest, and a removal whose book is gone
	// has nobody to list.
	if _, err := database.ExecContext(ctx, `UPDATE requests SET status = 'declined' WHERE owner_user_id = ? AND kind = 'book'`, cara.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE requests SET status = 'declined' WHERE id = ?`, authorReq.ID); err != nil {
		t.Fatal(err)
	}
	if err := books.Delete(ctx, b2.ID); err != nil {
		t.Fatal(err)
	}
	if got := others(); len(got) != 0 {
		t.Errorf("others = %v, want none", got)
	}
	if got, err := repo.OtherRequestersForRemovals(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("no ids: %v, %v", got, err)
	}
}
