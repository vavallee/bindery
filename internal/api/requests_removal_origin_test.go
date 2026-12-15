package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// These tests pin which books self service removal may take, and what an
// approval says about what it did. They came out of the review of #4488.

// realAddRemovalFixture is the removal fixture over the real add cores, so an
// approval records for itself whether it created the book.
func realAddRemovalFixture(t *testing.T) *removalFixture {
	t.Helper()
	f := newRequestsFixture(t, wellsRequestStub(), nil)
	f.h.WithRemover(NewBookHandler(f.books, nil, nil, nil))
	author := &models.Author{ForeignID: "OL-REM-A", Name: "Rem Author", SortName: "Author, Rem", MetadataProvider: "openlibrary"}
	if err := f.authors.Create(context.Background(), author); err != nil {
		t.Fatal(err)
	}
	return &removalFixture{requestsFixture: f, author: author}
}

func (f *removalFixture) libraryBook(t *testing.T, foreignID string) *models.Book {
	t.Helper()
	b, err := f.books.GetByForeignID(context.Background(), foreignID)
	if err != nil || b == nil {
		t.Fatalf("book %s in the library: %+v, %v", foreignID, b, err)
	}
	return b
}

func (f *removalFixture) askAndApprove(t *testing.T, u *db.User, body string) {
	t.Helper()
	rec := f.create(t, u, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.approve(f.admin, decodeRequest(t, rec).ID, `{"searchOnAdd":false}`); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
}

// A book the requester's own request brought into the library is theirs to
// remove with self service on.
func TestRemovalSelfService_BookTheRequestBroughtIn(t *testing.T) {
	f := realAddRemovalFixture(t)
	f.set(t, SettingRequestsRemovalSelfService, "true")
	f.askAndApprove(t, f.requester, `{"kind":"book","foreignId":"OL27482W","mediaType":"ebook"}`)
	b := f.libraryBook(t, "OL27482W")

	if got := f.removeBook(t, f.requester, b); got.Status != models.RequestStatusApproved || f.inLibrary(t, b) {
		t.Errorf("removal of a book the account's request created: %+v, want approved and gone", got)
	}
}

// An admin added the book. The requester's request only added a format to it.
// That request did not bring the book in, so removing it is the admin's call.
func TestRemovalSelfService_NotABookTheRequestOnlyWidened(t *testing.T) {
	f := realAddRemovalFixture(t)
	f.set(t, SettingRequestsRemovalSelfService, "true")
	b := f.book(t, "OL27482W", 0) // the admin's own add: an ebook, imported
	path := f.withFile(t, b)
	f.askAndApprove(t, f.requester, `{"kind":"book","foreignId":"OL27482W","mediaType":"audiobook"}`)
	if widened := f.libraryBook(t, "OL27482W"); widened.ID != b.ID || widened.MediaType != models.MediaTypeBoth {
		t.Fatalf("the approval did not widen the admin's book: %+v", widened)
	}

	got := f.removeBook(t, f.requester, b)
	if got.Status != models.RequestStatusPending || !f.inLibrary(t, b) || !fileExists(path) {
		t.Errorf("removal of a book the request only widened: %+v, in library %v; want it waiting for an admin", got, f.inLibrary(t, b))
	}
}

// The request was still waiting when an admin added the book themselves, so
// approving it resolved against the admin's book and added nothing.
func TestRemovalSelfService_NotABookTheAdminAddedWhileTheRequestWaited(t *testing.T) {
	f := realAddRemovalFixture(t)
	f.set(t, SettingRequestsRemovalSelfService, "true")
	rec := f.create(t, f.requester, `{"kind":"book","foreignId":"OL27482W","mediaType":"ebook"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	b := f.book(t, "OL27482W", 0)
	if rec := f.approve(f.admin, decodeRequest(t, rec).ID, `{"searchOnAdd":false}`); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}

	got := f.removeBook(t, f.requester, b)
	if got.Status != models.RequestStatusPending || !f.inLibrary(t, b) {
		t.Errorf("removal of a book the admin added while the request waited: %+v, in library %v; want it waiting", got, f.inLibrary(t, b))
	}
}

// The requester's book was removed, and later an admin added the same title
// again. The old approval is about the old copy: it must not take the new one
// or its file.
func TestRemovalSelfService_NotACopyAddedAfterTheirsWasDeleted(t *testing.T) {
	f := newRemovalFixture(t)
	f.set(t, SettingRequestsRemovalSelfService, "true")
	f.set(t, SettingRequestsRemovalSelfServiceDeleteFiles, "true")
	old := f.book(t, "OL-REM-S1", 0)
	f.requested(t, f.requester, old)
	if err := f.books.Delete(context.Background(), old.ID); err != nil {
		t.Fatal(err)
	}
	again := f.book(t, "OL-REM-S1", 0) // the admin's own add; nobody requested it
	path := f.withFile(t, again)

	got := f.removeBook(t, f.requester, again)
	if got.Status != models.RequestStatusPending || !f.inLibrary(t, again) || !fileExists(path) {
		t.Errorf("removal of a copy added after theirs was deleted: %+v, in library %v, file on disk %v; want it waiting for an admin",
			got, f.inLibrary(t, again), fileExists(path))
	}
}

// Another account asked for the author. Merging that author into another one
// must not make the book look like nobody else wants it.
func TestRemovalSelfService_AuthorMergeKeepsTheOtherRequester(t *testing.T) {
	f := newRemovalFixture(t)
	ctx := context.Background()
	f.set(t, SettingRequestsRemovalSelfService, "true")
	b := f.book(t, "OL-REM-M1", 0)
	f.requested(t, f.requester, b)
	req := &models.LibraryRequest{OwnerUserID: f.other.ID, Kind: models.RequestKindAuthor, ForeignID: f.author.ForeignID, Title: "A", PayloadJSON: "{}"}
	if err := f.requests.Create(ctx, req, 0); err != nil {
		t.Fatal(err)
	}
	claimed, err := f.requests.Claim(ctx, req.ID, f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.requests.Complete(ctx, req.ID, claimed.ClaimToken, nil, &f.author.ID, ""); err != nil {
		t.Fatal(err)
	}
	target := &models.Author{ForeignID: "OL-REM-T", Name: "Target", SortName: "Target", MetadataProvider: "openlibrary"}
	if err := f.authors.Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NewAuthorAliasRepo(f.database).Merge(ctx, f.author.ID, target.ID, db.MergeOptions{}); err != nil {
		t.Fatal(err)
	}

	got := f.removeBook(t, f.requester, b)
	if got.Status != models.RequestStatusPending || !f.inLibrary(t, b) {
		t.Errorf("after an author merge: %+v, in library %v; want the removal waiting, the other account asked for this author", got, f.inLibrary(t, b))
	}
	if items := f.queue(t); len(items) != 1 || len(items[0].OtherRequesters) != 1 || items[0].OtherRequesters[0] != f.other.Username {
		t.Errorf("queue after the merge = %+v, want the other requester named", items)
	}
}

// A book that was matched to a different record since the request was made is
// still in the library. Approving must not claim it left, and must not close
// the request with the book still on the shelf.
func TestRemovalApprove_RematchedBookIsRefusedNotClosed(t *testing.T) {
	f := newRemovalFixture(t)
	b := f.book(t, "OL-REM-B1", 0)
	got := f.removeBook(t, f.requester, b)
	if _, err := f.database.Exec(`UPDATE books SET foreign_id = 'OL-REM-B1-new' WHERE id = ?`, b.ID); err != nil {
		t.Fatal(err)
	}

	rec := f.approve(f.admin, got.ID, `{"deleteFiles":true}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("approve after a rematch: %d %s, want 409", rec.Code, rec.Body.String())
	}
	if msg := requestErrorBody(rec); !strings.Contains(msg, "still in the library") || strings.Contains(msg, "left the library") {
		t.Errorf("refusal = %q, want it to say the book is still in the library", msg)
	}
	if !f.inLibrary(t, b) {
		t.Error("the rematched book was deleted")
	}
	if items := f.queue(t); len(items) != 1 || items[0].ID != got.ID || items[0].Status != models.RequestStatusPending {
		t.Errorf("queue = %+v, want the request still pending", items)
	}
	// It can still be declined.
	dec := httptest.NewRecorder()
	f.h.Decline(dec, withID(asUser(httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`)), f.admin), got.ID))
	if dec.Code != http.StatusOK {
		t.Errorf("decline after the refusal: %d %s", dec.Code, dec.Body.String())
	}
}

// "Its files were deleted" is only said when they were. A path the delete
// refuses (here one outside every library root) stays on disk, and the
// approver is told so; a book with no files is not said to have had any.
func TestRemovalApprove_SaysWhatHappenedToTheFiles(t *testing.T) {
	f := newRemovalFixture(t)
	root := t.TempDir()
	f.h.WithRemover(NewBookHandler(f.books, nil, nil, nil).WithRoots(NewLibraryRoots(nil, root)))

	outside := f.book(t, "OL-REM-N1", 0)
	outsidePath := f.withFile(t, outside) // its own temp dir, not under root
	rec := f.approve(f.admin, f.removeBook(t, f.requester, outside).ID, `{"deleteFiles":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	notice := decodeRequest(t, rec).Notice
	if !fileExists(outsidePath) {
		t.Fatal("a file outside the library roots was deleted")
	}
	if strings.Contains(notice, "files were deleted") || !strings.Contains(notice, "still on disk") {
		t.Errorf("notice = %q, but the file is still on disk", notice)
	}
	if f.inLibrary(t, outside) {
		t.Error("the record should be gone even though the file stayed")
	}

	inside := f.book(t, "OL-REM-N2", 0)
	insidePath := filepath.Join(root, "inside.epub")
	if err := os.WriteFile(insidePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.books.SetFilePath(context.Background(), inside.ID, insidePath); err != nil {
		t.Fatal(err)
	}
	rec = f.approve(f.admin, f.removeBook(t, f.requester, inside).ID, `{"deleteFiles":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(decodeRequest(t, rec).Notice, "files were deleted") || fileExists(insidePath) {
		t.Errorf("a file inside the root: %d %s, on disk %v; want it deleted and said so", rec.Code, rec.Body.String(), fileExists(insidePath))
	}

	bare := f.book(t, "OL-REM-N3", 0)
	rec = f.approve(f.admin, f.removeBook(t, f.requester, bare).ID, `{"deleteFiles":true}`)
	if rec.Code != http.StatusOK || strings.Contains(decodeRequest(t, rec).Notice, "files were deleted") {
		t.Errorf("a book with no files: %d %s, want no claim that files were deleted", rec.Code, rec.Body.String())
	}
}
