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

// One book_files row with a created_at that cannot be parsed makes the file
// list unreadable for good. Removing the record alone never needed the list,
// so it still works, by the delete route and by an approved removal. Only a
// delete that was asked to take the files refuses.
func TestDeleteBookCore_UnreadableFileRowBlocksOnlyAFileDelete(t *testing.T) {
	f := newRemovalFixture(t)
	spoil := func(b *models.Book) string {
		t.Helper()
		path := f.withFile(t, b)
		res, err := f.database.Exec(`UPDATE book_files SET created_at = 'not a time' WHERE book_id = ?`, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("spoiled %d book_files rows, want 1", n)
		}
		if _, err := f.books.ListFiles(context.Background(), b.ID); err == nil {
			t.Fatal("the file list is still readable; the test proves nothing")
		}
		return path
	}
	rows := func(b *models.Book) (n int) {
		t.Helper()
		if err := f.database.QueryRow(`SELECT COUNT(*) FROM books WHERE id = ?`, b.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	core := NewBookHandler(f.books, nil, nil, nil)

	plain := f.book(t, "OL-REM-U1", 0)
	plainPath := spoil(plain)
	res, err := core.deleteBookCore(context.Background(), plain.ID, false)
	if err != nil || rows(plain) != 0 || !fileExists(plainPath) {
		t.Errorf("record only delete: err %v, rows %d, file on disk %v; want the record gone and the file left", err, rows(plain), fileExists(plainPath))
	}
	if !res.FilesUnknown {
		t.Error("FilesUnknown = false although the file list could not be read")
	}

	withFiles := f.book(t, "OL-REM-U2", 0)
	withFilesPath := spoil(withFiles)
	if _, err := core.deleteBookCore(context.Background(), withFiles.ID, true); err == nil || rows(withFiles) != 1 || !fileExists(withFilesPath) {
		t.Errorf("delete with files: err %v, rows %d, file on disk %v; want an error and nothing deleted", err, rows(withFiles), fileExists(withFilesPath))
	}

	asked := f.book(t, "OL-REM-U3", 0)
	askedPath := spoil(asked)
	rec := f.approve(f.admin, f.removeBook(t, f.requester, asked).ID, `{}`)
	if rec.Code != http.StatusOK || rows(asked) != 0 || !fileExists(askedPath) {
		t.Fatalf("approved removal: %d %s, rows %d; want the record removed", rec.Code, rec.Body.String(), rows(asked))
	}
	if notice := decodeRequest(t, rec).Notice; strings.Contains(notice, "no files") || !strings.Contains(notice, "still on disk") {
		t.Errorf("notice = %q; want it to say the files are still on disk", notice)
	}
}

// The approve body is checked before the request is claimed, whatever the
// request's kind, so a bad mediaType or language is 400 on a removal too and
// leaves it pending with the book in place.
func TestRemovalApprove_BadBodyIsRefusedBeforeTheClaim(t *testing.T) {
	f := newRemovalFixture(t)
	b := f.book(t, "OL-REM-V1", 0)
	id := f.removeBook(t, f.requester, b).ID
	for _, body := range []string{`{"mediaType":"vinyl"}`, `{"language":"not a language"}`, `{"deleteFiles":true,"mediaType":"vinyl"}`} {
		if rec := f.approve(f.admin, id, body); rec.Code != http.StatusBadRequest {
			t.Errorf("approve %s: %d %s, want 400", body, rec.Code, rec.Body.String())
		}
		got, err := f.requests.GetByID(context.Background(), id)
		if err != nil || got == nil || got.Status != models.RequestStatusPending || !f.inLibrary(t, b) {
			t.Errorf("after %s: %+v, %v, in library %v; want pending and untouched", body, got, err, f.inLibrary(t, b))
		}
	}
}
