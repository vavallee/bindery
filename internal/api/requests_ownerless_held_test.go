package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/notifier"
)

// seedOwnerlessEbook adds the shared (no owner) ebook only book the requests
// below ask the audiobook of.
func seedOwnerlessEbook(t *testing.T, f *requestsFixture) *models.Book {
	t.Helper()
	return seedEbookOwnedBy(t, f, 0)
}

// seedEbookOwnedBy is seedOwnerlessEbook with an owner; 0 means shared.
func seedEbookOwnedBy(t *testing.T, f *requestsFixture, owner int64) *models.Book {
	t.Helper()
	author := seedWells(t, f.authors)
	book := &models.Book{ForeignID: "OL27482W", AuthorID: author.ID, Title: "The War of the Worlds", SortTitle: "war",
		OwnerUserID: owner, Status: models.BookStatusWanted, Monitored: true, MediaType: models.MediaTypeEbook}
	if err := f.books.Create(context.Background(), book); err != nil {
		t.Fatal(err)
	}
	return book
}

func autoApproveCreated(t *testing.T, f *requestsFixture, mediaType string) requestResponse {
	t.Helper()
	ctx := context.Background()
	req := models.LibraryRequest{
		OwnerUserID: f.requester.ID, Kind: models.RequestKindBook, ForeignID: "OL27482W", MediaType: mediaType,
		Title: "The War of the Worlds", PayloadJSON: `{"kind":"book","foreignId":"OL27482W","mediaType":"` + mediaType + `"}`,
	}
	if err := f.requests.Create(ctx, &req, 0); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	f.h.writeCreated(ctx, rec, req, f.requester.ID, "")
	return decodeRequest(t, rec)
}

func addCalls(a *fakeAdder) int32 {
	return a.existingCalls.Load() + a.searchCalls.Load() + a.calls.Load()
}

// With tenancy on, a requester's auto approval acts like the book routes: it
// may not widen a shared book. The request stays pending.
func TestRequestsCreate_AutoApproveOwnerlessBookStaysPending(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	adder := &fakeAdder{}
	f := newRequestsFixture(t, wellsRequestStub(), adder)
	setAutoApprove(t, f, f.requester.ID, true)
	book := seedOwnerlessEbook(t, f)
	before, _ := f.books.GetByID(context.Background(), book.ID)
	if got := autoApproveCreated(t, f, "audiobook"); got.Status != models.RequestStatusPending {
		t.Fatalf("status %q, want pending", got.Status)
	}
	if n := addCalls(adder); n != 0 {
		t.Fatalf("add core ran %d times for a shared book", n)
	}
	if after, _ := f.books.GetByID(context.Background(), book.ID); !reflect.DeepEqual(before, after) {
		t.Fatalf("shared book changed: %+v -> %+v", before, after)
	}
}

// Covered by monitoring but not on disk: no search starts either.
func TestRequestsCreate_AutoApproveOwnerlessCoveredBookIsNotSearched(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	adder := &fakeAdder{}
	f := newRequestsFixture(t, wellsRequestStub(), adder)
	setAutoApprove(t, f, f.requester.ID, true)
	seedOwnerlessEbook(t, f)
	autoApproveCreated(t, f, "ebook")
	if n := addCalls(adder); n != 0 {
		t.Fatalf("add core ran %d times for a shared book", n)
	}
}

// #4089: a requester asking for a missing format of a book they can't change,
// a shared one or another account's, gets a request in the admin's queue
// instead of a refusal. It is never auto approved, whatever the account's
// setting, so the book is neither widened nor searched until an admin
// approves, and the admin is notified. The admin's approval then adds the
// format to the book, which keeps its owner.
func TestRequestsCreate_MissingFormatOfBookRequesterCannotChangeWaitsForAdmin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		owner  func(f *requestsFixture) int64
		accept string // the account's auto approve setting
	}{
		{"shared book, auto approve on", func(*requestsFixture) int64 { return 0 }, "on"},
		{"shared book, auto approve from the default", func(*requestsFixture) int64 { return 0 }, "default"},
		{"another account's book, auto approve on", func(f *requestsFixture) int64 { return f.other.ID }, "on"},
		{"another account's book, auto approve off", func(f *requestsFixture) int64 { return f.other.ID }, "off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth.SetEnforceTenancyForTests(t, true)
			ctx := context.Background()
			adder := &fakeAdder{}
			f := newRequestsFixture(t, wellsRequestStub(), adder)
			capture := &capturingNotifier{events: make(chan capturedEvent, 4)}
			f.h.WithNotifier(capture)
			switch tc.accept {
			case "on":
				setAutoApprove(t, f, f.requester.ID, true)
			case "off":
				setAutoApprove(t, f, f.requester.ID, false)
			case "default":
				setAutoApproveDefault(t, f.settings, "true")
			}
			owner := tc.owner(f)
			book := seedEbookOwnedBy(t, f, owner)
			before, _ := f.books.GetByID(ctx, book.ID)

			rec := f.create(t, f.requester, `{"kind":"book","foreignId":"OL27482W","mediaType":"audiobook"}`)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create: %d %s, want 201", rec.Code, rec.Body.String())
			}
			created := decodeRequest(t, rec)
			if created.Status != models.RequestStatusPending {
				t.Fatalf("status %q, want pending", created.Status)
			}
			if n := addCalls(adder); n != 0 {
				t.Fatalf("add core ran %d times before an admin approved", n)
			}
			if after, _ := f.books.GetByID(ctx, book.ID); !reflect.DeepEqual(before, after) {
				t.Fatalf("book changed before an admin approved: %+v -> %+v", before, after)
			}
			select {
			case ev := <-capture.events:
				if ev.event != notifier.EventRequestCreated {
					t.Fatalf("event %q, want %q", ev.event, notifier.EventRequestCreated)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("a request waiting for an admin sent no requestCreated event")
			}

			approved := f.approve(f.admin, created.ID, `{}`)
			if approved.Code != http.StatusOK {
				t.Fatalf("approve: %d %s", approved.Code, approved.Body.String())
			}
			if got := decodeRequest(t, approved); got.Status != models.RequestStatusApproved {
				t.Fatalf("approved status %q", got.Status)
			}
			if adder.existingCalls.Load() != 1 {
				t.Fatalf("monitor core ran %d times on approval, want 1", adder.existingCalls.Load())
			}
			if after, _ := f.books.GetByID(ctx, book.ID); after.OwnerUserID != owner {
				t.Fatalf("owner %d after approval, want %d", after.OwnerUserID, owner)
			}
		})
	}
}

// The account's own book is not held: its auto approval widens it as before.
func TestRequestsCreate_MissingFormatOfOwnBookStillAutoApproves(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	adder := &fakeAdder{}
	f := newRequestsFixture(t, wellsRequestStub(), adder)
	setAutoApprove(t, f, f.requester.ID, true)
	seedEbookOwnedBy(t, f, f.requester.ID)
	rec := f.create(t, f.requester, `{"kind":"book","foreignId":"OL27482W","mediaType":"audiobook"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if got := decodeRequest(t, rec); got.Status != models.RequestStatusApproved {
		t.Fatalf("status %q, want approved", got.Status)
	}
	if adder.existingCalls.Load() != 1 {
		t.Fatalf("monitor core ran %d times, want 1", adder.existingCalls.Load())
	}
}

// An admin files for a requester who auto approves, for a missing format of a
// shared book. The admin may file it, but the approval acts as the requester,
// so the request stays pending and the book is neither monitored nor searched.
func TestRequestsCreate_ForUserAutoApproveOwnerlessBookStaysPending(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	adder := &fakeAdder{}
	f := newRequestsFixture(t, wellsRequestStub(), adder)
	setAutoApprove(t, f, f.requester.ID, true)
	book := seedOwnerlessEbook(t, f)
	before, _ := f.books.GetByID(context.Background(), book.ID)
	rec := f.create(t, f.admin, `{"kind":"book","foreignId":"OL27482W","mediaType":"audiobook","forUser":`+strconv.FormatInt(f.requester.ID, 10)+`}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create for user: %d %s", rec.Code, rec.Body.String())
	}
	if got := decodeRequest(t, rec); got.Status != models.RequestStatusPending {
		t.Fatalf("status %q, want pending", got.Status)
	}
	if n := addCalls(adder); n != 0 {
		t.Fatalf("add core ran %d times for a shared book", n)
	}
	if after, _ := f.books.GetByID(context.Background(), book.ID); !reflect.DeepEqual(before, after) {
		t.Fatalf("shared book changed: %+v -> %+v", before, after)
	}
}

// An admin approving by hand may still widen a shared book.
func TestRequestsApprove_OwnerlessBookAdminWidens(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	adder := &fakeAdder{}
	f := newRequestsFixture(t, wellsRequestStub(), adder)
	created, _ := pendingRequestThenInLibrary(t, f, "audiobook", models.Book{
		MediaType: models.MediaTypeEbook, Monitored: true, Status: models.BookStatusWanted,
	})
	rec := f.approve(f.admin, created.ID, `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	if adder.existingCalls.Load() != 1 {
		t.Fatalf("monitor core ran %d times, want 1", adder.existingCalls.Load())
	}
}

// With tenancy off nothing is held: a requester's auto approval widens a book
// with no owner as before.
func TestRequestsCreate_AutoApproveOwnerlessBookTenancyOffUnchanged(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	adder := &fakeAdder{}
	f := newRequestsFixture(t, wellsRequestStub(), adder)
	setAutoApprove(t, f, f.requester.ID, true)
	seedOwnerlessEbook(t, f)
	if got := autoApproveCreated(t, f, "audiobook"); got.Status != models.RequestStatusApproved {
		t.Fatalf("status %q, want approved", got.Status)
	}
	if adder.existingCalls.Load() != 1 {
		t.Fatalf("monitor core ran %d times, want 1", adder.existingCalls.Load())
	}
}

// A requester who auto approves files for a format missing from a book they
// may not change, shared or another account's. writeCreated must not even
// claim the request (needsAdminToAddFormat, #4089): a claim moves it to
// approving, counts against the day's auto approve quota while it runs, and is
// released only when the approval then refuses. updated_at equal to created_at
// shows the row was never claimed, since a claim and its release each rewrite
// updated_at.
func TestRequestsCreate_BookOwnerCannotChangeIsNeverClaimed(t *testing.T) {
	for _, shared := range []bool{true, false} {
		t.Run(map[bool]string{true: "shared book", false: "another account's book"}[shared], func(t *testing.T) {
			auth.SetEnforceTenancyForTests(t, true)
			adder := &fakeAdder{}
			f := newRequestsFixture(t, wellsRequestStub(), adder)
			setAutoApprove(t, f, f.requester.ID, true)
			book := seedOwnerlessEbook(t, f)
			if !shared {
				book.OwnerUserID = f.other.ID
				if err := f.books.Update(context.Background(), book); err != nil {
					t.Fatal(err)
				}
			}
			rec := f.create(t, f.requester, `{"kind":"book","foreignId":"OL27482W","mediaType":"audiobook"}`)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
			}
			row, err := f.requests.GetByID(context.Background(), decodeRequest(t, rec).ID)
			if err != nil || row == nil {
				t.Fatalf("request row = %+v err=%v", row, err)
			}
			if row.Status != models.RequestStatusPending || row.DecidedAt != nil {
				t.Fatalf("request = %+v, want pending and undecided", row)
			}
			if !row.UpdatedAt.Equal(row.CreatedAt) {
				t.Fatalf("request was claimed for auto approval: created %v, updated %v", row.CreatedAt, row.UpdatedAt)
			}
			if n := addCalls(adder); n != 0 {
				t.Fatalf("add core ran %d times", n)
			}
		})
	}
}

// autoApprove acts as the request's owner. When the owner cannot be read it
// must stop, not run on with the caller's context: for a request an admin
// filed with forUser that context is the admin's, who may change any book, so
// the approval would widen another account's book on the requester's behalf.
// The request stays pending and unclaimed.
func TestRequestsAutoApprove_OwnerLookupFailureFailsClosed(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	adder := &fakeAdder{}
	f := newRequestsFixture(t, wellsRequestStub(), adder)
	ctx := context.Background()
	author := seedWells(t, f.authors)
	held := &models.Book{ForeignID: "OL27482W", AuthorID: author.ID, Title: "The War of the Worlds", SortTitle: "war",
		OwnerUserID: f.other.ID, Status: models.BookStatusWanted, Monitored: true, MediaType: models.MediaTypeEbook}
	if err := f.books.Create(ctx, held); err != nil {
		t.Fatal(err)
	}
	before, _ := f.books.GetByID(ctx, held.ID)
	adminID := f.admin.ID
	req := models.LibraryRequest{
		OwnerUserID: f.requester.ID, Kind: models.RequestKindBook, ForeignID: "OL27482W", MediaType: models.MediaTypeAudiobook,
		Title: "The War of the Worlds", PayloadJSON: `{"kind":"book","foreignId":"OL27482W","mediaType":"audiobook"}`,
		CreatedVia: models.RequestCreatedViaAdmin, CreatedByUserID: &adminID,
	}
	if err := f.requests.Create(ctx, &req, 0); err != nil {
		t.Fatal(err)
	}

	// A user repo over a closed database: every lookup fails.
	broken, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	f.h.users = db.NewUserRepo(broken)

	adminCtx := auth.WithUserRole(auth.WithUserID(ctx, f.admin.ID), auth.RoleAdmin)
	done, _, msg, err := f.h.autoApprove(adminCtx, req, f.requester.ID)
	if err == nil || done != nil || msg != "" {
		t.Fatalf("autoApprove = (%+v, %q, %v), want an error and no approval", done, msg, err)
	}
	if n := addCalls(adder); n != 0 {
		t.Fatalf("add core ran %d times on another account's book", n)
	}
	if after, _ := f.books.GetByID(ctx, held.ID); !reflect.DeepEqual(before, after) {
		t.Fatalf("another account's book changed: %+v -> %+v", before, after)
	}
	row, err := f.requests.GetByID(ctx, req.ID)
	if err != nil || row == nil || row.Status != models.RequestStatusPending || !row.UpdatedAt.Equal(row.CreatedAt) {
		t.Fatalf("request = %+v err=%v, want pending and never claimed", row, err)
	}
}

// autoApprove stops before the claim when there is no user repo or the owner
// no longer exists, as it does on a lookup error. With tenancy off too: the
// check does not depend on it.
func TestRequestsAutoApprove_MissingOwnerFailsClosed(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	f := newRequestsFixture(t, wellsRequestStub(), &fakeAdder{})
	ctx := context.Background()
	req := models.LibraryRequest{
		OwnerUserID: f.requester.ID, Kind: models.RequestKindBook, ForeignID: "OL27482W",
		Title: "The War of the Worlds", PayloadJSON: `{"kind":"book","foreignId":"OL27482W"}`,
	}
	if err := f.requests.Create(ctx, &req, 0); err != nil {
		t.Fatal(err)
	}
	users := f.h.users
	f.h.users = nil
	if done, _, _, err := f.h.autoApprove(ctx, req, f.requester.ID); err == nil || done != nil {
		t.Fatalf("no user repo: done %+v err %v, want an error", done, err)
	}
	f.h.users = users
	if done, _, _, err := f.h.autoApprove(ctx, req, 9999); err == nil || done != nil {
		t.Fatalf("unknown owner: done %+v err %v, want an error", done, err)
	}
	row, err := f.requests.GetByID(ctx, req.ID)
	if err != nil || row == nil || row.Status != models.RequestStatusPending || !row.UpdatedAt.Equal(row.CreatedAt) {
		t.Fatalf("request = %+v err=%v, want pending and never claimed", row, err)
	}
}

// needsAdminToAddFormat answers true whenever it cannot show the owner may
// change the book, so an auto approval never runs on a guess.
func TestNeedsAdminToAddFormat_Branches(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	f := newRequestsFixture(t, wellsRequestStub(), &fakeAdder{})
	ctx := context.Background()
	seedOwnerlessEbook(t, f)
	h := f.h
	bookReq := func(foreignID, mediaType string) models.LibraryRequest {
		return models.LibraryRequest{Kind: models.RequestKindBook, ForeignID: foreignID, MediaType: mediaType}
	}
	audio := bookReq("OL27482W", models.MediaTypeAudiobook)
	if h.needsAdminToAddFormat(ctx, f.requester.ID, models.LibraryRequest{Kind: models.RequestKindAuthor, ForeignID: "OL27482W"}, "") {
		t.Error("author request: want false")
	}
	if h.needsAdminToAddFormat(ctx, f.requester.ID, bookReq("OL-NOT-THERE", models.MediaTypeAudiobook), "") {
		t.Error("book not in the library: want false")
	}
	if !h.needsAdminToAddFormat(ctx, f.requester.ID, bookReq("OL-NOT-THERE", models.MediaTypeAudiobook), "OL27482W") {
		t.Error("shared book under the resolved id: want true")
	}
	if !h.needsAdminToAddFormat(ctx, f.requester.ID, audio, "") {
		t.Error("shared book, missing format, requester: want true")
	}
	if h.needsAdminToAddFormat(ctx, f.admin.ID, audio, "") {
		t.Error("shared book for an admin: want false")
	}
	if !h.needsAdminToAddFormat(ctx, 9999, audio, "") {
		t.Error("unknown owner: want true")
	}
	t.Run("tenancy off", func(t *testing.T) {
		auth.SetEnforceTenancyForTests(t, false)
		if h.needsAdminToAddFormat(ctx, f.requester.ID, audio, "") {
			t.Error("tenancy off: want false")
		}
	})
	broken, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	books := h.books
	h.books = db.NewBookRepo(broken)
	if !h.needsAdminToAddFormat(ctx, f.requester.ID, audio, "") {
		t.Error("book lookup error: want true")
	}
	h.books = books
}
