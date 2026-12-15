package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/notifier"
)

// removalFixture is the requests fixture with the real book delete wired in,
// one author and a small library.
type removalFixture struct {
	*requestsFixture
	author *models.Author
}

func newRemovalFixture(t *testing.T) *removalFixture {
	t.Helper()
	f := newRequestsFixture(t, wellsRequestStub(), &fakeAdder{})
	f.h.WithRemover(NewBookHandler(f.books, nil, nil, nil))
	author := &models.Author{ForeignID: "OL-REM-A", Name: "Rem Author", SortName: "Author, Rem", MetadataProvider: "openlibrary"}
	if err := f.authors.Create(context.Background(), author); err != nil {
		t.Fatal(err)
	}
	return &removalFixture{requestsFixture: f, author: author}
}

func (f *removalFixture) book(t *testing.T, foreignID string, owner int64) *models.Book {
	t.Helper()
	b := &models.Book{
		ForeignID: foreignID, AuthorID: f.author.ID, Title: "Title " + foreignID, SortTitle: foreignID,
		Status: models.BookStatusImported, Genres: []string{}, MetadataProvider: "openlibrary",
		Monitored: true, MediaType: models.MediaTypeEbook, OwnerUserID: owner,
	}
	if err := f.books.Create(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	return b
}

// withFile gives the book a real file on disk and returns its path.
func (f *removalFixture) withFile(t *testing.T, b *models.Book) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), b.ForeignID+".epub")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.books.SetFilePath(context.Background(), b.ID, path); err != nil {
		t.Fatal(err)
	}
	return path
}

// requested records that u asked for the book and the request was approved,
// the way an approval leaves the row.
func (f *removalFixture) requested(t *testing.T, u *db.User, b *models.Book) {
	t.Helper()
	ctx := context.Background()
	req := &models.LibraryRequest{OwnerUserID: u.ID, Kind: models.RequestKindBook, ForeignID: b.ForeignID, Title: b.Title,
		PayloadJSON: `{"kind":"book","foreignId":"` + b.ForeignID + `"}`}
	if err := f.requests.Create(ctx, req, 0); err != nil {
		t.Fatal(err)
	}
	claimed, err := f.requests.Claim(ctx, req.ID, f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.requests.Complete(ctx, req.ID, claimed.ClaimToken, &b.ID, &b.AuthorID, ""); err != nil {
		t.Fatal(err)
	}
}

func (f *removalFixture) set(t *testing.T, key, value string) {
	t.Helper()
	if err := f.settings.Set(context.Background(), key, value); err != nil {
		t.Fatal(err)
	}
}

func (f *removalFixture) remove(u *db.User, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.h.CreateRemoval(rec, asUser(httptest.NewRequest(http.MethodPost, "/api/v1/requests/removal", strings.NewReader(body)), u))
	return rec
}

func (f *removalFixture) removeBook(t *testing.T, u *db.User, b *models.Book) requestResponse {
	t.Helper()
	rec := f.remove(u, `{"bookId":`+strconv.FormatInt(b.ID, 10)+`}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("removal request for %s by %s: %d %s", b.ForeignID, u.Username, rec.Code, rec.Body.String())
	}
	return decodeRequest(t, rec)
}

func (f *removalFixture) inLibrary(t *testing.T, b *models.Book) bool {
	t.Helper()
	got, err := f.books.GetByID(context.Background(), b.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got != nil
}

func (f *removalFixture) queue(t *testing.T) []requestResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	f.h.Queue(rec, asUser(httptest.NewRequest(http.MethodGet, "/api/v1/requests/queue", nil), f.admin))
	if rec.Code != http.StatusOK {
		t.Fatalf("queue: %d %s", rec.Code, rec.Body.String())
	}
	var out requestListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Items
}

// A requester files a removal request for a library book. It waits: nothing
// is deleted, the admin queue lists it as a removal, and the webhook says so.
func TestRemovalRequest_WaitsInTheQueueAndDeletesNothing(t *testing.T) {
	f := newRemovalFixture(t)
	capture := &capturingNotifier{events: make(chan capturedEvent, 4)}
	f.h.WithNotifier(capture)
	b := f.book(t, "OL-REM-1", 0)

	got := f.removeBook(t, f.requester, b)
	if got.Kind != models.RequestKindBookRemoval || got.Status != models.RequestStatusPending ||
		got.Title != b.Title || got.AuthorName != "Rem Author" || got.ForeignID != b.ForeignID {
		t.Fatalf("removal request = %+v", got)
	}
	if got.Username != "" || got.OtherRequesters != nil || got.Notice != "" {
		t.Errorf("requester response carries admin fields: %+v", got)
	}
	if !f.inLibrary(t, b) {
		t.Fatal("filing a removal request deleted the book")
	}

	select {
	case ev := <-capture.events:
		if ev.event != notifier.EventRequestCreated || ev.payload["kind"] != models.RequestKindBookRemoval || ev.payload["removal"] != true {
			t.Errorf("event = %q %+v, want requestCreated marked as a removal", ev.event, ev.payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no requestCreated event for the removal request")
	}

	items := f.queue(t)
	if len(items) != 1 || items[0].Kind != models.RequestKindBookRemoval || items[0].Username != f.requester.Username {
		t.Fatalf("queue = %+v, want the removal request", items)
	}

	// Asking twice is a 409, and the requester can still withdraw.
	if rec := f.remove(f.requester, `{"bookId":`+strconv.FormatInt(b.ID, 10)+`}`); rec.Code != http.StatusConflict {
		t.Errorf("second removal request: %d, want 409", rec.Code)
	}
	rec := httptest.NewRecorder()
	f.h.Withdraw(rec, withID(asUser(httptest.NewRequest(http.MethodDelete, "/api/v1/requests/x", nil), f.requester), got.ID))
	if rec.Code != http.StatusNoContent {
		t.Errorf("withdraw a pending removal request: %d", rec.Code)
	}
	if !f.inLibrary(t, b) {
		t.Error("withdrawing a removal request deleted the book")
	}
}

func TestRemovalRequest_Refusals(t *testing.T) {
	f := newRemovalFixture(t)
	b := f.book(t, "OL-REM-R1", 0)
	excluded := f.book(t, "OL-REM-R2", 0)
	if _, err := f.database.Exec(`UPDATE books SET excluded = 1 WHERE id = ?`, excluded.ID); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(b.ID, 10)
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"no body", ``, http.StatusBadRequest},
		{"no book id", `{}`, http.StatusBadRequest},
		{"negative id", `{"bookId":-4}`, http.StatusBadRequest},
		{"delete files smuggled in", `{"bookId":` + id + `,"deleteFiles":true}`, http.StatusBadRequest},
		{"an author named instead", `{"bookId":` + id + `,"authorId":1}`, http.StatusBadRequest},
		{"a kind named", `{"bookId":` + id + `,"kind":"author"}`, http.StatusBadRequest},
		{"for another user", `{"bookId":` + id + `,"forUser":1}`, http.StatusBadRequest},
		{"unknown book", `{"bookId":987654}`, http.StatusNotFound},
		{"excluded book", `{"bookId":` + strconv.FormatInt(excluded.ID, 10) + `}`, http.StatusNotFound},
	} {
		if rec := f.remove(f.requester, tc.body); rec.Code != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
	}
	// The add route does not take the removal kind: a removal names a library
	// book by its row, never a provider id.
	if rec := f.create(t, f.requester, `{"kind":"book_removal","foreignId":"OL-REM-R1"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("POST /requests with the removal kind: %d, want 400", rec.Code)
	}
	rec := httptest.NewRecorder()
	f.h.CreateRemoval(rec, httptest.NewRequest(http.MethodPost, "/api/v1/requests/removal", strings.NewReader(`{"bookId":`+id+`}`)))
	if rec.Code != http.StatusForbidden {
		t.Errorf("no signed in person: %d, want 403", rec.Code)
	}
	if n, _ := f.requests.CountPending(context.Background()); n != 0 {
		t.Errorf("refused removal requests stored %d rows", n)
	}

	// A declined removal request stays declined.
	got := f.removeBook(t, f.requester, b)
	if err := f.requests.Decline(context.Background(), got.ID, f.admin.ID, "keep it"); err != nil {
		t.Fatal(err)
	}
	if rec := f.remove(f.requester, `{"bookId":`+id+`}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "declined") {
		t.Errorf("asking again after a decline: %d %s, want 409", rec.Code, rec.Body.String())
	}

	// Removal requests share the pending cap with add requests.
	f.set(t, SettingRequestsMaxPendingPerUser, "1")
	other := f.book(t, "OL-REM-R3", 0)
	f.removeBook(t, f.other, b)
	if rec := f.remove(f.other, `{"bookId":`+strconv.FormatInt(other.ID, 10)+`}`); rec.Code != http.StatusTooManyRequests {
		t.Errorf("removal request past the pending cap: %d, want 429", rec.Code)
	}
}

// With tenancy on a requester can ask for the removal of a book they can see
// (their own, or a shared one) and learns nothing about anyone else's.
func TestRemovalRequest_TenancyLimitsItToVisibleBooks(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	f := newRemovalFixture(t)
	mine := f.book(t, "OL-REM-T1", f.requester.ID)
	shared := f.book(t, "OL-REM-T2", 0)
	theirs := f.book(t, "OL-REM-T3", f.other.ID)

	f.removeBook(t, f.requester, mine)
	f.removeBook(t, f.requester, shared)
	rec := f.remove(f.requester, `{"bookId":`+strconv.FormatInt(theirs.ID, 10)+`}`)
	missing := f.remove(f.requester, `{"bookId":987654}`)
	if rec.Code != http.StatusNotFound || rec.Body.String() != missing.Body.String() {
		t.Errorf("another account's book: %d %s, want the same 404 an unknown id gets (%s)", rec.Code, rec.Body.String(), missing.Body.String())
	}
	// An admin sees every book.
	f.removeBook(t, f.admin, theirs)
}

// Approving deletes the named book through the book delete, and only that:
// the author, the series and the author's other books stay, and the files
// stay unless the admin asks.
func TestRemovalApprove_DeletesOnlyTheNamedBook(t *testing.T) {
	f := newRemovalFixture(t)
	ctx := context.Background()
	b := f.book(t, "OL-REM-A1", 0)
	sibling := f.book(t, "OL-REM-A2", 0)
	path := f.withFile(t, b)
	siblingPath := f.withFile(t, sibling)
	seriesRepo := db.NewSeriesRepo(f.database)
	series := &models.Series{ForeignID: "OL-REM-S", Title: "Rem Series"}
	if err := seriesRepo.Create(ctx, series); err != nil {
		t.Fatal(err)
	}
	for i, book := range []*models.Book{b, sibling} {
		if err := seriesRepo.LinkBook(ctx, series.ID, book.ID, strconv.Itoa(i+1), true); err != nil {
			t.Fatal(err)
		}
	}
	got := f.removeBook(t, f.requester, b)

	rec := f.approve(f.admin, got.ID, ``)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve removal: %d %s", rec.Code, rec.Body.String())
	}
	done := decodeRequest(t, rec)
	if done.Status != models.RequestStatusApproved || done.Notice != removalKeptFiles || done.ResultBookID != nil {
		t.Errorf("approved removal = %+v", done)
	}
	if f.inLibrary(t, b) {
		t.Fatal("the book is still in the library after its removal was approved")
	}
	if !fileExists(path) {
		t.Error("the files were deleted although the approval did not ask for that")
	}
	if !f.inLibrary(t, sibling) || !fileExists(siblingPath) {
		t.Error("the author's other book was touched")
	}
	if a, err := f.authors.GetByID(ctx, f.author.ID); err != nil || a == nil {
		t.Errorf("the author was removed: %+v, %v", a, err)
	}
	var n int
	if err := f.database.QueryRow(`SELECT COUNT(*) FROM series WHERE id = ?`, series.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("the series was removed: %d, %v", n, err)
	}

	// With deleteFiles the files go too, still for this book only.
	got = f.removeBook(t, f.requester, sibling)
	rec = f.approve(f.admin, got.ID, `{"deleteFiles":true}`)
	if rec.Code != http.StatusOK || decodeRequest(t, rec).Notice != removalDeletedFiles {
		t.Fatalf("approve removal with files: %d %s", rec.Code, rec.Body.String())
	}
	if f.inLibrary(t, sibling) || fileExists(siblingPath) {
		t.Error("deleteFiles left the book or its file behind")
	}
	if !fileExists(path) {
		t.Error("deleting one book's files removed another's")
	}
}

// The book a request names is one row with one foreign id. When that row is
// gone, or its id now belongs to a different book, nothing is deleted.
func TestRemovalApprove_NeverDeletesADifferentBook(t *testing.T) {
	f := newRemovalFixture(t)
	gone := f.book(t, "OL-REM-G1", 0)
	swapped := f.book(t, "OL-REM-G2", 0)
	bystander := f.book(t, "OL-REM-G3", 0)
	goneReq := f.removeBook(t, f.requester, gone)
	swappedReq := f.removeBook(t, f.requester, swapped)

	if err := f.books.Delete(context.Background(), gone.ID); err != nil {
		t.Fatal(err)
	}
	// The row id the second request names now carries another book.
	if _, err := f.database.Exec(`UPDATE books SET foreign_id = 'OL-REM-OTHER' WHERE id = ?`, swapped.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{goneReq.ID, swappedReq.ID} {
		rec := f.approve(f.admin, id, `{"deleteFiles":true}`)
		if rec.Code != http.StatusOK || decodeRequest(t, rec).Notice != removalGoneNotice {
			t.Errorf("approve removal of a book that left: %d %s", rec.Code, rec.Body.String())
		}
	}
	if !f.inLibrary(t, swapped) || !f.inLibrary(t, bystander) {
		t.Error("a book the request did not name was deleted")
	}

	// A stored payload that does not match its row is refused outright.
	tampered := f.removeBook(t, f.other, bystander)
	if _, err := f.database.Exec(`UPDATE requests SET payload_json = ? WHERE id = ?`,
		`{"kind":"book_removal","foreignId":"OL-REM-G3","bookId":0}`, tampered.ID); err != nil {
		t.Fatal(err)
	}
	if rec := f.approve(f.admin, tampered.ID, ``); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("approve with a tampered payload: %d, want 422", rec.Code)
	}
	if !f.inLibrary(t, bystander) {
		t.Error("a tampered payload deleted a book")
	}
}

// Only an admin's approval, or the self service rules, delete anything; and
// the files option belongs to removal requests alone.
func TestRemovalApprove_Guards(t *testing.T) {
	f := newRemovalFixture(t)
	b := f.book(t, "OL-REM-Q1", 0)
	got := f.removeBook(t, f.requester, b)

	// The route is admin only at the router; the handler refuses as well.
	if rec := f.approve(f.requester, got.ID, `{"deleteFiles":true}`); rec.Code != http.StatusForbidden {
		t.Errorf("a requester approving a removal: %d %s, want 403", rec.Code, rec.Body.String())
	}
	if !f.inLibrary(t, b) {
		t.Fatal("a requester's approval deleted the book")
	}
	if rec := f.approve(f.admin, got.ID, `{"deleteFiles":"yes"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("deleteFiles that is not a boolean: %d, want 400", rec.Code)
	}

	// deleteFiles on an add request is refused, and the request stays pending.
	if rec := f.create(t, f.requester, `{"kind":"book","foreignId":"OL27482W"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	} else if rec := f.approve(f.admin, decodeRequest(t, rec).ID, `{"deleteFiles":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("deleteFiles on an add request: %d %s, want 400", rec.Code, rec.Body.String())
	}

	// Without the book delete wired in, approving answers 503 and keeps the book.
	f.h.WithRemover(nil)
	if rec := f.approve(f.admin, got.ID, ``); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("approve with no remover: %d, want 503", rec.Code)
	}
	if pending, _ := f.requests.CountPending(context.Background()); pending != 2 {
		t.Errorf("pending = %d, want both requests still waiting", pending)
	}

	// Decline works as for any request, with the reason.
	rec := httptest.NewRecorder()
	f.h.Decline(rec, withID(asUser(httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"reason":"others read it"}`)), f.admin), got.ID))
	if rec.Code != http.StatusOK || decodeRequest(t, rec).DeclineReason != "others read it" {
		t.Errorf("decline removal: %d %s", rec.Code, rec.Body.String())
	}
	if !f.inLibrary(t, b) {
		t.Error("declining a removal deleted the book")
	}
}

// The self service setting: off by default, and when on it covers exactly the
// books the account itself requested.
func TestRemovalSelfService_OnlyBooksTheAccountRequested(t *testing.T) {
	f := newRemovalFixture(t)
	requested := f.book(t, "OL-REM-S1", 0)
	notRequested := f.book(t, "OL-REM-S2", 0)
	path := f.withFile(t, requested)
	f.requested(t, f.requester, requested)

	// Off (the default): even the account's own book waits.
	if got := f.removeBook(t, f.requester, requested); got.Status != models.RequestStatusPending {
		t.Fatalf("self service off: status %q, want pending", got.Status)
	}
	if !f.inLibrary(t, requested) {
		t.Fatal("self service off deleted the book")
	}
	if err := f.requests.DeletePendingForOwner(context.Background(), f.queue(t)[0].ID, f.requester.ID); err != nil {
		t.Fatal(err)
	}

	f.set(t, SettingRequestsRemovalSelfService, "true")
	capture := &capturingNotifier{events: make(chan capturedEvent, 4)}
	f.h.WithNotifier(capture)

	// A book the account did not request still waits for an admin.
	if got := f.removeBook(t, f.requester, notRequested); got.Status != models.RequestStatusPending {
		t.Errorf("a book the account did not request: status %q, want pending", got.Status)
	}
	if !f.inLibrary(t, notRequested) {
		t.Fatal("self service removed a book the account did not request")
	}
	select {
	case <-capture.events:
	case <-time.After(5 * time.Second):
		t.Fatal("a removal left for an admin sent no requestCreated")
	}

	// The account's own book goes at once, without its files, and no admin is pinged.
	got := f.removeBook(t, f.requester, requested)
	if got.Status != models.RequestStatusApproved || got.Notice != "" {
		t.Fatalf("own book with self service on = %+v, want approved", got)
	}
	if f.inLibrary(t, requested) {
		t.Fatal("the account's own book is still in the library")
	}
	if !fileExists(path) {
		t.Error("self service deleted the files with the files setting off")
	}
	select {
	case ev := <-capture.events:
		t.Errorf("a self approved removal sent %q", ev.event)
	case <-time.After(100 * time.Millisecond):
	}
	stored, err := f.requests.GetByID(context.Background(), got.ID)
	if err != nil || stored == nil || stored.DecidedBy != nil {
		t.Errorf("self approved removal row = %+v, %v; want no deciding admin", stored, err)
	}
}

// The second setting lets a self approved removal take the files too. It does
// nothing on its own.
func TestRemovalSelfService_FilesFollowTheirOwnSetting(t *testing.T) {
	f := newRemovalFixture(t)
	first := f.book(t, "OL-REM-F1", 0)
	firstPath := f.withFile(t, first)
	f.requested(t, f.requester, first)

	f.set(t, SettingRequestsRemovalSelfServiceDeleteFiles, "true")
	if got := f.removeBook(t, f.requester, first); got.Status != models.RequestStatusPending || !f.inLibrary(t, first) {
		t.Fatalf("the files setting alone approved a removal: %+v", got)
	}
	if err := f.requests.DeletePendingForOwner(context.Background(), f.queue(t)[0].ID, f.requester.ID); err != nil {
		t.Fatal(err)
	}

	f.set(t, SettingRequestsRemovalSelfService, "true")
	if got := f.removeBook(t, f.requester, first); got.Status != models.RequestStatusApproved {
		t.Fatalf("status %q, want approved", got.Status)
	}
	if f.inLibrary(t, first) || fileExists(firstPath) {
		t.Error("with both settings on the book or its file was left behind")
	}
}

// Another account wanting the same book always sends the removal to an admin,
// and the queue names them.
func TestRemovalSelfService_NeverWhenAnotherAccountRequestedTheBook(t *testing.T) {
	f := newRemovalFixture(t)
	ctx := context.Background()
	f.set(t, SettingRequestsRemovalSelfService, "true")

	approvedByOther := f.book(t, "OL-REM-O1", 0)
	pendingByOther := f.book(t, "OL-REM-O2", 0)
	authorByOther := f.book(t, "OL-REM-O3", 0)
	for _, b := range []*models.Book{approvedByOther, pendingByOther, authorByOther} {
		f.requested(t, f.requester, b)
	}
	f.requested(t, f.other, approvedByOther)
	if err := f.requests.Create(ctx, &models.LibraryRequest{OwnerUserID: f.other.ID, Kind: models.RequestKindBook,
		ForeignID: pendingByOther.ForeignID, MediaType: models.MediaTypeAudiobook}, 0); err != nil {
		t.Fatal(err)
	}

	for _, b := range []*models.Book{approvedByOther, pendingByOther} {
		if got := f.removeBook(t, f.requester, b); got.Status != models.RequestStatusPending || got.OtherRequesters != nil {
			t.Errorf("%s: %+v, want pending and no names for the requester", b.ForeignID, got)
		}
		if !f.inLibrary(t, b) {
			t.Fatalf("%s was removed although another account asked for it", b.ForeignID)
		}
	}
	for _, it := range f.queue(t) {
		if it.Kind != models.RequestKindBookRemoval {
			continue
		}
		if len(it.OtherRequesters) != 1 || it.OtherRequesters[0] != f.other.Username {
			t.Errorf("queue row for %s: otherRequesters = %v, want [%s]", it.ForeignID, it.OtherRequesters, f.other.Username)
		}
	}

	// An approved author request by someone else covers the author's books.
	authorReq := &models.LibraryRequest{OwnerUserID: f.other.ID, Kind: models.RequestKindAuthor, ForeignID: f.author.ForeignID}
	if err := f.requests.Create(ctx, authorReq, 0); err != nil {
		t.Fatal(err)
	}
	claimed, err := f.requests.Claim(ctx, authorReq.ID, f.admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.requests.Complete(ctx, authorReq.ID, claimed.ClaimToken, nil, &f.author.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := f.removeBook(t, f.requester, authorByOther); got.Status != models.RequestStatusPending || !f.inLibrary(t, authorByOther) {
		t.Errorf("a book of an author someone else requested: %+v, want pending", got)
	}

	// A request the other account had declined is not interest in the book.
	declined := f.book(t, "OL-REM-O4", 0)
	f.requested(t, f.requester, declined)
	theirs := &models.LibraryRequest{OwnerUserID: f.admin.ID, Kind: models.RequestKindBook, ForeignID: declined.ForeignID}
	if err := f.requests.Create(ctx, theirs, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.requests.Decline(ctx, theirs.ID, f.admin.ID, ""); err != nil {
		t.Fatal(err)
	}
	// The author request above covers every book of this author, so move the
	// book to an author nobody requested.
	solo := &models.Author{ForeignID: "OL-REM-SOLO", Name: "Solo", SortName: "Solo", MetadataProvider: "openlibrary"}
	if err := f.authors.Create(ctx, solo); err != nil {
		t.Fatal(err)
	}
	if _, err := f.database.Exec(`UPDATE books SET author_id = ? WHERE id = ?`, solo.ID, declined.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.removeBook(t, f.requester, declined); got.Status != models.RequestStatusApproved || f.inLibrary(t, declined) {
		t.Errorf("only a declined request by someone else: %+v, want approved", got)
	}
}

// With tenancy on, self service obeys the rule DELETE /book/{id} applies: a
// requester's own book goes, a shared one waits for an admin.
func TestRemovalSelfService_TenancyKeepsSharedBooksForAnAdmin(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	f := newRemovalFixture(t)
	f.set(t, SettingRequestsRemovalSelfService, "true")
	mine := f.book(t, "OL-REM-X1", f.requester.ID)
	shared := f.book(t, "OL-REM-X2", 0)
	f.requested(t, f.requester, mine)
	f.requested(t, f.requester, shared)

	if got := f.removeBook(t, f.requester, shared); got.Status != models.RequestStatusPending || !f.inLibrary(t, shared) {
		t.Errorf("shared book under tenancy: %+v, want pending and still in the library", got)
	}
	if got := f.removeBook(t, f.requester, mine); got.Status != models.RequestStatusApproved || f.inLibrary(t, mine) {
		t.Errorf("own book under tenancy: %+v, want approved and gone", got)
	}
}

// Self approved removals draw on the daily automatic approval allowance, and
// the rules are checked again once the claim is held.
func TestRemovalSelfService_DailyAllowanceAndRecheck(t *testing.T) {
	f := newRemovalFixture(t)
	f.set(t, SettingRequestsRemovalSelfService, "true")
	f.set(t, SettingRequestsMaxPendingPerUser, "1")
	first := f.book(t, "OL-REM-D1", 0)
	second := f.book(t, "OL-REM-D2", 0)
	f.requested(t, f.requester, first)
	f.requested(t, f.requester, second)

	if got := f.removeBook(t, f.requester, first); got.Status != models.RequestStatusApproved {
		t.Fatalf("first removal of the day: %q, want approved", got.Status)
	}
	if got := f.removeBook(t, f.requester, second); got.Status != models.RequestStatusPending || !f.inLibrary(t, second) {
		t.Errorf("removal past the daily allowance: %+v, want pending", got)
	}

	// A claimed self service approval whose rules no longer hold is refused
	// and the claim released: here the setting was turned off meanwhile.
	f.set(t, SettingRequestsRemovalSelfService, "false")
	ctx := context.Background()
	pending := f.queue(t)[0]
	claimed, err := f.requests.Claim(ctx, pending.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := auth.WithUserRole(auth.WithUserID(ctx, f.requester.ID), auth.RoleRequester)
	done, status, msg, err := f.h.runClaimedApproval(ownerCtx, claimed, approveBody{selfService: true})
	if done != nil || status != http.StatusConflict || msg == "" || err != nil {
		t.Errorf("recheck = %+v, %d, %q, %v; want a 409 refusal", done, status, msg, err)
	}
	if !f.inLibrary(t, second) {
		t.Error("a refused self service approval deleted the book")
	}
	if n, _ := f.requests.CountPending(ctx); n != 1 {
		t.Errorf("pending = %d, want the request released back to the queue", n)
	}
}

// After an approved removal the book can come back, and asking again reopens
// the same row.
func TestRemovalRequest_ReopensAfterTheBookReturns(t *testing.T) {
	f := newRemovalFixture(t)
	b := f.book(t, "OL-REM-B1", 0)
	first := f.removeBook(t, f.requester, b)
	if rec := f.approve(f.admin, first.ID, ``); rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	back := f.book(t, "OL-REM-B1", 0)
	again := f.removeBook(t, f.requester, back)
	if again.ID != first.ID || again.Status != models.RequestStatusPending {
		t.Fatalf("second removal request = %+v, want request %d pending again", again, first.ID)
	}
	if rec := f.approve(f.admin, again.ID, ``); rec.Code != http.StatusOK || f.inLibrary(t, back) {
		t.Errorf("approve the reopened removal: %d %s", rec.Code, rec.Body.String())
	}
}

// Both settings are admin only to read, registered, and take true or false.
func TestRemovalSettings_AdminOnlyAndValidated(t *testing.T) {
	for _, key := range []string{SettingRequestsRemovalSelfService, SettingRequestsRemovalSelfServiceDeleteFiles} {
		if !isAdminOnlySetting(key) {
			t.Errorf("%s is readable by non admins", key)
		}
		d, ok := settingDescriptorsByKey[key]
		if !ok || d.Type != SettingTypeBool || d.Default != "false" || d.State != SettingStateActive {
			t.Errorf("%s descriptor = %+v, %v", key, d, ok)
		}
		for value, valid := range map[string]bool{"": true, "true": true, "false": true, "yes": false, "1": false, "TRUE": false} {
			if err := validateSettingValue(key, value); (err == nil) != valid {
				t.Errorf("validateSettingValue(%s, %q) = %v, want valid=%v", key, value, err, valid)
			}
		}
	}
}
