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
// and "someone else requested it" mean for a removal: an approved book request
// by row or by foreign id for the owner, and for others any book request not
// declined or an approved request for the book's author.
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
		ok, err := repo.OwnerHasApprovedBookRequest(ctx, owner, b.ID, b.ForeignID)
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
	approveForTest(t, repo, mine, &b1.ID, &author.ID)
	if !has(alice.ID, b1) || has(bob.ID, b1) || has(alice.ID, b2) {
		t.Error("approved request not matched to its owner and book alone")
	}
	// Filed under another id, but the approval produced this row.
	alias := mustRequest(t, repo, bob.ID, models.RequestKindBook, "OL-RS-2-ALIAS")
	approveForTest(t, repo, alias, &b2.ID, &author.ID)
	if !has(bob.ID, b2) {
		t.Error("a request whose approval produced the book row was not matched")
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
