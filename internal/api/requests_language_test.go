package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// A book request may ask for a language (#4384). It is stored normalised, and
// approving puts it, locked, on the book before the search sees it.
func TestRequestsLanguage_AppliedBeforeSearch(t *testing.T) {
	for _, tt := range []struct {
		name, create, approve, want string
	}{
		{"asked for", `,"language":"fr"`, `{"searchOnAdd":true}`, "fre"},
		{"admin changes it", `,"language":"fre"`, `{"searchOnAdd":true,"language":"German"}`, "ger"},
		{"admin clears it", `,"language":"fre"`, `{"searchOnAdd":true,"language":""}`, ""},
		{"none asked for", ``, `{"searchOnAdd":true}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRequestsFixture(t, wellsRequestStub(), nil)
			searcher := newMockBookSearcher()
			f.author.searcher = searcher

			rec := f.create(t, f.requester, `{"kind":"book","foreignId":"OL27482W"`+tt.create+`}`)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", rec.Code, rec.Body)
			}
			rec = f.approve(f.admin, decodeRequest(t, rec).ID, tt.approve)
			if rec.Code != http.StatusOK {
				t.Fatalf("approve: %d %s", rec.Code, rec.Body)
			}

			searched := searcher.waitForCall(t, 5*time.Second)
			stored, err := f.books.GetByForeignID(context.Background(), "OL27482W")
			if err != nil || stored == nil {
				t.Fatalf("book: %v %v", stored, err)
			}
			want := tt.want
			if want == "" {
				want = "eng" // the provider's, left alone
			}
			for _, b := range []models.Book{searched, *stored} {
				locked := b.IsFieldLocked(models.BookFieldLanguage)
				if b.Language != want || locked != (tt.want != "") {
					t.Errorf("language = %q locked = %v, want %q locked = %v", b.Language, locked, want, tt.want != "")
				}
			}
		})
	}
}

func TestRequestsLanguage_Validation(t *testing.T) {
	f := newRequestsFixture(t, wellsRequestStub(), &fakeAdder{})
	for _, body := range []string{
		`{"kind":"book","foreignId":"OL27482W","language":"any"}`,
		`{"kind":"book","foreignId":"OL27482W","language":"klingonese"}`,
		`{"kind":"book","foreignId":"OL27482W","language":5}`,
		`{"kind":"author","foreignId":"OL39307A","language":"fre"}`,
	} {
		if rec := f.create(t, f.requester, body); rec.Code != http.StatusBadRequest {
			t.Errorf("create %s: %d %s", body, rec.Code, rec.Body)
		}
	}

	rec := f.create(t, f.requester, `{"kind":"author","foreignId":"OL39307A"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create author: %d %s", rec.Code, rec.Body)
	}
	id := decodeRequest(t, rec).ID
	for _, body := range []string{`{"language":"fre"}`, `{"language":"xxx"}`} {
		if rec := f.approve(f.admin, id, body); rec.Code != http.StatusBadRequest {
			t.Errorf("approve %s: %d %s", body, rec.Code, rec.Body)
		}
	}
	// The refusals released the claim.
	if rec := f.approve(f.admin, id, `{}`); rec.Code != http.StatusOK {
		t.Errorf("approve after refusals: %d %s", rec.Code, rec.Body)
	}
}

// A book already in the library keeps its language: a different one is refused
// until the approver clears it, and an auto approval leaves the request queued.
func TestRequestsLanguage_ExistingBookIsNotChanged(t *testing.T) {
	for _, auto := range []bool{false, true} {
		f := newRequestsFixture(t, wellsRequestStub(), &fakeAdder{})
		ctx := context.Background()
		author := &models.Author{ForeignID: "OL39307A", Name: "H. G. Wells", SortName: "Wells, H. G."}
		if err := f.authors.Create(ctx, author); err != nil {
			t.Fatal(err)
		}
		book := &models.Book{ForeignID: "OL27482W", AuthorID: author.ID, Title: "The War of the Worlds",
			Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, Genres: []string{}}
		if err := f.books.Create(ctx, book); err != nil {
			t.Fatal(err)
		}
		if auto {
			if err := f.users.SetRequestsAutoApprove(ctx, f.requester.ID, &auto); err != nil {
				t.Fatal(err)
			}
		}

		rec := f.create(t, f.requester, `{"kind":"book","foreignId":"OL27482W","language":"fre"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("auto=%v create: %d %s", auto, rec.Code, rec.Body)
		}
		created := decodeRequest(t, rec)
		if created.Status != models.RequestStatusPending || created.Language != "fre" {
			t.Fatalf("auto=%v created = %+v", auto, created)
		}
		rec = f.approve(f.admin, created.ID, `{}`)
		if rec.Code != http.StatusConflict || !strings.Contains(requestErrorBody(rec), "French") {
			t.Fatalf("auto=%v approve: %d %s", auto, rec.Code, rec.Body)
		}
		if rec = f.approve(f.admin, created.ID, `{"language":""}`); rec.Code != http.StatusOK {
			t.Fatalf("auto=%v approve cleared: %d %s", auto, rec.Code, rec.Body)
		}
		got, err := f.books.GetByForeignID(ctx, "OL27482W")
		if err != nil || got == nil {
			t.Fatal(err)
		}
		if got.Language != "eng" || got.IsFieldLocked(models.BookFieldLanguage) {
			t.Errorf("auto=%v book changed: %q %v", auto, got.Language, got.LockedFields)
		}
	}
}

// A title match adopted by the add is a book already in the library: one in
// another language refuses the approval before anything writes to it, and one
// with no language does not.
func TestRequestsLanguage_AdoptedTitleMatch(t *testing.T) {
	for _, have := range []string{"eng", "", "und"} {
		t.Run("row language "+have, func(t *testing.T) {
			f := newRequestsFixture(t, wellsRequestStub(), nil)
			searcher := newMockBookSearcher()
			f.author.searcher = searcher
			ctx := context.Background()
			author := &models.Author{ForeignID: "OL39307A", Name: "H. G. Wells", SortName: "Wells, H. G."}
			if err := f.authors.Create(ctx, author); err != nil {
				t.Fatal(err)
			}
			row := &models.Book{ForeignID: "calibre:1", AuthorID: author.ID, Title: "The War of the Worlds",
				Language: have, MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, Genres: []string{}}
			if err := f.books.Create(ctx, row); err != nil {
				t.Fatal(err)
			}
			auto := true
			if err := f.users.SetRequestsAutoApprove(ctx, f.requester.ID, &auto); err != nil {
				t.Fatal(err)
			}

			rec := f.create(t, f.requester, `{"kind":"book","foreignId":"OL27482W","language":"fre"}`)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", rec.Code, rec.Body)
			}
			created := decodeRequest(t, rec)
			if have != "eng" {
				if created.Status != models.RequestStatusApproved {
					t.Fatalf("status = %q, want approved", created.Status)
				}
				return
			}
			if created.Status != models.RequestStatusPending {
				t.Fatalf("status = %q, want pending", created.Status)
			}
			if rec = f.approve(f.admin, created.ID, `{"searchOnAdd":true}`); rec.Code != http.StatusConflict {
				t.Fatalf("approve: %d %s", rec.Code, rec.Body)
			}
			got, err := f.books.GetByID(ctx, row.ID)
			if err != nil || got == nil {
				t.Fatal(err)
			}
			if got.ForeignID != "calibre:1" || got.Monitored || got.Language != "eng" || len(got.LockedFields) != 0 {
				t.Errorf("row changed: %q monitored=%v %q %v", got.ForeignID, got.Monitored, got.Language, got.LockedFields)
			}
			select {
			case b := <-searcher.ch:
				t.Errorf("searched %q", b.Title)
			case <-time.After(200 * time.Millisecond):
			}

			// Default approves, and the queue records what the admin chose.
			rec = f.approve(f.admin, created.ID, `{"language":""}`)
			if rec.Code != http.StatusOK || decodeRequest(t, rec).Language != "" {
				t.Errorf("approve cleared: %d %s", rec.Code, rec.Body)
			}
		})
	}
}

// A row that a concurrent write put there between the existence check and the
// insert is refused like any other book in another language.
func TestRequestsLanguage_ConcurrentInsert(t *testing.T) {
	provider := &insertingProvider{stubMetaProvider: wellsRequestStub()}
	f := newRequestsFixture(t, provider, nil)
	ctx := context.Background()
	author := &models.Author{ForeignID: "OL39307A", Name: "H. G. Wells", SortName: "Wells, H. G."}
	if err := f.authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	provider.insert = func() {
		row := &models.Book{ForeignID: "OL27482W", AuthorID: author.ID, Title: "The War of the Worlds",
			Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, Genres: []string{}}
		if err := f.books.Create(ctx, row); err != nil {
			t.Error(err)
		}
	}

	_, err := f.author.addBookCore(ctx, addBookParams{ForeignBookID: "OL27482W", ForeignAuthorID: "OL39307A", Language: "fre"})
	var refused *bookLanguageError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want a language refusal", err)
	}
	got, err := f.books.GetByForeignID(ctx, "OL27482W")
	if err != nil || got == nil || got.Monitored || got.Language != "eng" {
		t.Errorf("row = %+v, %v", got, err)
	}
}

// insertingProvider runs insert during the book lookup.
type insertingProvider struct {
	*stubMetaProvider
	insert func()
}

func (p *insertingProvider) GetBook(ctx context.Context, id string) (*models.Book, error) {
	if p.insert != nil {
		p.insert()
		p.insert = nil
	}
	return p.stubMetaProvider.GetBook(ctx, id)
}
