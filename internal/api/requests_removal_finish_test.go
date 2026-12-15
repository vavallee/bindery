package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// These tests came out of the second review of #4488. They pin what an
// approval stores about the book it made, and that a removal which has
// started finishes and tells the truth about the files.

func (f *removalFixture) createdBook(t *testing.T, foreignID string) int {
	t.Helper()
	var n int
	if err := f.database.QueryRow(
		`SELECT created_book FROM requests WHERE kind = 'book' AND foreign_id = ?`, foreignID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// adoptingAdder stands in for an add core that found the book already in the
// library under another record and adopted it: a row exists afterwards, and
// the add did not make it.
type adoptingAdder struct {
	*fakeAdder
	adopt func() *models.Book
}

func (a *adoptingAdder) addBookCore(context.Context, addBookParams) (addBookResult, error) {
	return addBookResult{Book: a.adopt(), BookCreated: false}, nil
}

// An approval stores whether its add made the book row. Self service removal
// reads nothing else to decide whose book it is.
func TestRequestApprove_StoresWhetherTheAddMadeTheBook(t *testing.T) {
	t.Run("the add core inserted the row", func(t *testing.T) {
		f := realAddRemovalFixture(t)
		f.askAndApprove(t, f.requester, `{"kind":"book","foreignId":"OL27482W","mediaType":"ebook"}`)
		if got := f.createdBook(t, "OL27482W"); got != 1 {
			t.Errorf("created_book = %d after an approval whose add inserted the book, want 1", got)
		}
	})

	t.Run("the add core adopted a row that was there", func(t *testing.T) {
		f := newRemovalFixture(t)
		f.h.adder = &adoptingAdder{fakeAdder: &fakeAdder{}, adopt: func() *models.Book { return f.book(t, "OL27482W", 0) }}
		f.set(t, SettingRequestsRemovalSelfService, "true")
		f.askAndApprove(t, f.requester, `{"kind":"book","foreignId":"OL27482W","mediaType":"ebook"}`)
		if got := f.createdBook(t, "OL27482W"); got != 0 {
			t.Errorf("created_book = %d after an approval whose add adopted an existing book, want 0", got)
		}
		b := f.libraryBook(t, "OL27482W")
		if got := f.removeBook(t, f.requester, b); got.Status != models.RequestStatusPending || !f.inLibrary(t, b) {
			t.Errorf("removal of an adopted book: %+v, in library %v; want it waiting for an admin", got, f.inLibrary(t, b))
		}
	})
}

// cancellingRemover is the real delete behind a client that goes away the
// moment the removal starts.
type cancellingRemover struct {
	requestRemover
	cancel context.CancelFunc
	fail   error
}

func (c *cancellingRemover) deleteBookCore(ctx context.Context, id int64, deleteFiles bool) (bookDeleteResult, error) {
	c.cancel()
	if c.fail != nil {
		return bookDeleteResult{}, c.fail
	}
	return c.requestRemover.deleteBookCore(ctx, id, deleteFiles)
}

func (f *removalFixture) approveWithContext(ctx context.Context, id int64, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/requests/x/approve", strings.NewReader(body)).WithContext(ctx)
	f.h.Approve(rec, withID(asUser(r, f.admin), id))
	return rec
}

// The admin's browser disconnects as the removal starts. The removal still
// runs to the end: files and record both go, and the request is approved, not
// left in approving with half a book.
func TestRemovalApprove_FinishesAfterTheClientDisconnects(t *testing.T) {
	f := newRemovalFixture(t)
	b := f.book(t, "OL-REM-C1", 0)
	path := f.withFile(t, b)
	id := f.removeBook(t, f.requester, b).ID

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.h.WithRemover(&cancellingRemover{requestRemover: NewBookHandler(f.books, nil, nil, nil), cancel: cancel})
	f.approveWithContext(ctx, id, `{"deleteFiles":true}`)

	if fileExists(path) || f.inLibrary(t, b) {
		t.Errorf("after a disconnect: file on disk %v, record in library %v; want both gone", fileExists(path), f.inLibrary(t, b))
	}
	got, err := f.requests.GetByID(context.Background(), id)
	if err != nil || got == nil || got.Status != models.RequestStatusApproved {
		t.Errorf("request after a disconnect: %+v, %v; want approved", got, err)
	}
}

// The removal fails and the client is gone. The claim is still released, so
// the request is pending again at once and not stuck until the claim expires.
func TestRemovalApprove_ReleasesItsClaimAfterTheClientDisconnects(t *testing.T) {
	f := newRemovalFixture(t)
	b := f.book(t, "OL-REM-C2", 0)
	id := f.removeBook(t, f.requester, b).ID

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.h.WithRemover(&cancellingRemover{cancel: cancel, fail: errors.New("disk on fire")})
	f.approveWithContext(ctx, id, `{}`)

	got, err := f.requests.GetByID(context.Background(), id)
	if err != nil || got == nil || got.Status != models.RequestStatusPending {
		t.Errorf("request after a failed removal and a disconnect: %+v, %v; want pending", got, err)
	}
	if !f.inLibrary(t, b) {
		t.Error("the book should still be in the library")
	}
}

// The book's files cannot be read from the database. Deleting the record
// anyway would orphan them on disk under a notice that says it had none, so
// nothing is deleted.
func TestDeleteBookCore_StopsWhenTheFilesCannotBeListed(t *testing.T) {
	f := newRemovalFixture(t)
	b := f.book(t, "OL-REM-L1", 0)
	path := f.withFile(t, b)
	if _, err := f.database.Exec(`ALTER TABLE book_files RENAME TO book_files_unreadable`); err != nil {
		t.Fatal(err)
	}

	_, err := NewBookHandler(f.books, nil, nil, nil).deleteBookCore(context.Background(), b.ID, true)
	if err == nil {
		t.Error("deleteBookCore returned no error although the book's files could not be listed")
	}
	var rows int
	if qerr := f.database.QueryRow(`SELECT COUNT(*) FROM books WHERE id = ?`, b.ID).Scan(&rows); qerr != nil {
		t.Fatal(qerr)
	}
	if rows != 1 || !fileExists(path) {
		t.Errorf("book rows = %d, file on disk %v; want the record kept with its file", rows, fileExists(path))
	}
}

// The notice never says files were left or deleted when there were none on
// disk to leave or delete.
func TestRemovalApprove_NoticeForABookWithNothingOnDisk(t *testing.T) {
	f := newRemovalFixture(t)

	bare := f.book(t, "OL-REM-F1", 0)
	rec := f.approve(f.admin, f.removeBook(t, f.requester, bare).ID, `{}`)
	if notice := decodeRequest(t, rec).Notice; rec.Code != http.StatusOK || strings.Contains(notice, "left on disk") || !strings.Contains(notice, "no files") {
		t.Errorf("a book with no files, files kept: %d %q; want no claim that files were left", rec.Code, notice)
	}

	kept := f.book(t, "OL-REM-F2", 0)
	f.withFile(t, kept)
	rec = f.approve(f.admin, f.removeBook(t, f.requester, kept).ID, `{}`)
	if notice := decodeRequest(t, rec).Notice; rec.Code != http.StatusOK || !strings.Contains(notice, "left on disk") {
		t.Errorf("a book with a file, files kept: %d %q; want it said that they were left", rec.Code, notice)
	}

	vanished := f.book(t, "OL-REM-F3", 0)
	if err := os.Remove(f.withFile(t, vanished)); err != nil {
		t.Fatal(err)
	}
	rec = f.approve(f.admin, f.removeBook(t, f.requester, vanished).ID, `{"deleteFiles":true}`)
	if notice := decodeRequest(t, rec).Notice; rec.Code != http.StatusOK || strings.Contains(notice, "files were deleted") {
		t.Errorf("a book whose file was already gone: %d %q; want no claim that files were deleted", rec.Code, notice)
	}
}
