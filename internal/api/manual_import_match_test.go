package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

type fakeProposalSource struct {
	mu       sync.Mutex
	byASIN   map[string]*models.Book
	results  []models.Book
	searches []string
	err      error
	block    bool
}

func (f *fakeProposalSource) GetCanonicalBookByASIN(_ context.Context, asin string) (*models.Book, error) {
	return f.byASIN[asin], nil
}

func (f *fakeProposalSource) SearchPrimaryBooks(ctx context.Context, q string) ([]models.Book, error) {
	f.mu.Lock()
	f.searches = append(f.searches, q)
	f.mu.Unlock()
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.results, f.err
}

func (f *fakeProposalSource) CheckQuota(context.Context) error { return nil }

func providerBook(id, title, author string) models.Book {
	return models.Book{ForeignID: id, Title: title, Author: &models.Author{ForeignID: "A-" + author, Name: author}}
}

func startMatchAll(t *testing.T, h *ManualImportHandler, items []matchAllItem) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.StartMatchAll(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body))))
	return rec
}

func waitMatchAll(t *testing.T, h *ManualImportHandler) matchAllStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec := httptest.NewRecorder()
		h.MatchAllStatus(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		var status matchAllStatus
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if status.Status != matchAllRunning {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not finish: %+v", status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestMatchAll_ProposesWithoutWriting: the ASIN answers first and is
// confident only when it agrees with the unit, a title guess needs the
// author, rows that fit nothing get nothing, and nothing is created.
func TestMatchAll_ProposesWithoutWriting(t *testing.T) {
	h, _, _, books, ctx := manualImportFixture(t)
	smoke := providerBook("OL1W", "Citadel of Smoke", "Carrie Summers")
	source := &fakeProposalSource{
		byASIN:  map[string]*models.Book{"B07X7KKYSC": &smoke},
		results: []models.Book{providerBook("OL9W", "The Citadel of the Autarch", "Gene Wolfe"), providerBook("OL2W", "Emma", "Jane Austen")},
	}
	h.WithMatchAll(source, nil)
	h.match.pacing = 0

	rec := startMatchAll(t, h, []matchAllItem{
		{Path: "/a/title", Title: "Emma", Author: "Jane Austen"},
		{Path: "/a/emma-again", Title: "Emma", Author: "Jane Austen"},
		{Path: "/a/asin", ASIN: "B07X7KKYSC", Title: "Citadel of Smoke", Author: "Carrie Summers"},
		{Path: "/a/wrong-tag", ASIN: "B07X7KKYSC", Title: "Something Else", Author: "Carrie Summers"},
		{Path: "/a/nothing", Title: "Citadel of Smoke", Author: "Carrie Summers"},
		{Path: "/a/blank"},
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start = %d %s", rec.Code, rec.Body.String())
	}
	status := waitMatchAll(t, h)
	if status.Status != matchAllCompleted || status.Done != 6 {
		t.Fatalf("status = %+v", status)
	}
	got := map[string]matchProposal{}
	for _, p := range status.Proposals {
		got[p.Path] = p
	}
	if len(got) != 4 {
		t.Fatalf("proposals = %+v, want 4", status.Proposals)
	}
	if p := got["/a/asin"]; p.Source != "asin" || !p.Confident || p.ForeignBookID != "OL1W" {
		t.Errorf("asin proposal = %+v", p)
	}
	if p := got["/a/wrong-tag"]; p.Confident {
		t.Errorf("an ASIN that disagrees with the unit must not be confident: %+v", p)
	}
	if p := got["/a/title"]; p.Source != "search" || !p.Confident || p.ForeignBookID != "OL2W" {
		t.Errorf("title proposal = %+v", p)
	}
	if _, ok := got["/a/nothing"]; ok {
		t.Errorf("proposed a book by another author: %+v", got["/a/nothing"])
	}
	if len(source.searches) != 2 {
		t.Errorf("searches = %v, want one per distinct row", source.searches)
	}
	if all, err := books.List(ctx); err != nil || len(all) != 0 {
		t.Fatalf("matching created books: %v %v", all, err)
	}
}

func TestMatchAll_OneRunAtATimeAndCancel(t *testing.T) {
	h, _, _, _, _ := manualImportFixture(t)
	h.WithMatchAll(&fakeProposalSource{block: true}, nil)
	items := []matchAllItem{{Path: "/a", Title: "Emma"}}
	if rec := startMatchAll(t, h, items); rec.Code != http.StatusAccepted {
		t.Fatalf("start = %d", rec.Code)
	}
	if rec := startMatchAll(t, h, items); rec.Code != http.StatusConflict {
		t.Fatalf("second start = %d, want 409", rec.Code)
	}
	h.CancelMatchAll(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/", nil))
	if status := waitMatchAll(t, h); status.Status != matchAllCancelled {
		t.Fatalf("status = %+v", status)
	}
}

// A provider that keeps failing stops the run rather than being asked for
// every row.
func TestMatchAll_StopsWhenProviderKeepsFailing(t *testing.T) {
	h, _, _, _, _ := manualImportFixture(t)
	source := &fakeProposalSource{err: fmt.Errorf("boom")}
	h.WithMatchAll(source, nil)
	var items []matchAllItem
	for i := range 20 {
		items = append(items, matchAllItem{Path: fmt.Sprint(i), Title: fmt.Sprintf("Book %d", i)})
	}
	startMatchAll(t, h, items)
	status := waitMatchAll(t, h)
	if status.Status != matchAllStopped || status.Message == "" {
		t.Fatalf("status = %+v", status)
	}
	if len(source.searches) != matchAllFailureLimit {
		t.Errorf("searches = %d, want %d", len(source.searches), matchAllFailureLimit)
	}
}

type failingImportScanner struct {
	stubManualImportScanner
	downloads *db.DownloadRepo
}

func (s *failingImportScanner) ImportFromPath(ctx context.Context, dl *models.Download, _, _ string) {
	_ = s.downloads.UpdateStatus(ctx, dl.ID, models.StateImportPending)
	_ = s.downloads.UpdateStatus(ctx, dl.ID, models.StateImporting)
	_ = s.downloads.SetErrorWithStatus(ctx, dl.ID, models.StateImportFailed, "no space")
}

func importProposal(t *testing.T, h *ManualImportHandler, path string) BatchImportResponse {
	t.Helper()
	body, err := json.Marshal([]BatchImportItem{{Path: path, Format: models.MediaTypeEbook, Proposal: &batchProposal{
		ForeignBookID: "OL27482W", ForeignAuthorID: "OL39307A", AuthorName: "H. G. Wells",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ImportBatch(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body))))
	var resp BatchImportResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("batch = %d %s", rec.Code, rec.Body.String())
	}
	return resp
}

// TestImportBatch_Proposal: importing a proposal adds the book unmonitored in
// the files' format under an author already known by name, and a failed
// import removes it again.
func TestImportBatch_Proposal(t *testing.T) {
	for _, failing := range []bool{false, true} {
		t.Run(fmt.Sprintf("failing=%v", failing), func(t *testing.T) {
			f := newAdoptionFixture(t, addBookBackCatalogueStub(false))
			ctx := context.Background()
			downloads := db.NewDownloadRepo(f.db)
			var scanner manualImportScanner = &stubManualImportScanner{}
			if failing {
				scanner = &failingImportScanner{downloads: downloads}
			}
			authorHandler := f.h.adder.(*AuthorHandler)
			h := NewManualImportHandler(scanner, downloads, f.books).
				WithMatchAll(&fakeProposalSource{}, authorHandler)
			path := f.write(t, "wells.epub")

			if resp := importProposal(t, h, path); resp.Accepted != 1 {
				t.Fatalf("resp = %+v", resp)
			}
			// The import runs in the background; give the undo time to act.
			for deadline := time.Now().Add(5 * time.Second); failing && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				if left, err := f.authors.List(ctx); err == nil && len(left) == 0 {
					break
				}
			}
			if !failing {
				time.Sleep(50 * time.Millisecond)
			}

			book, err := f.books.GetByForeignID(ctx, "OL27482W")
			if err != nil {
				t.Fatal(err)
			}
			authors, err := f.authors.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if failing {
				if book != nil || len(authors) != 0 {
					t.Fatalf("failed import left book %+v and authors %+v", book, authors)
				}
				return
			}
			if book == nil || book.Monitored || book.MediaType != models.MediaTypeEbook {
				t.Fatalf("book = %+v, want unmonitored ebook", book)
			}
		})
	}
}

func TestImportBatch_ProposalReusesAuthorByName(t *testing.T) {
	f := newAdoptionFixture(t, addBookBackCatalogueStub(false))
	ctx := context.Background()
	known := &models.Author{ForeignID: "hc:hg-wells", Name: "H. G. Wells", SortName: "Wells, H. G.", MetadataProvider: "hardcover"}
	if err := f.authors.Create(ctx, known); err != nil {
		t.Fatal(err)
	}
	authorHandler := f.h.adder.(*AuthorHandler)
	h := NewManualImportHandler(&stubManualImportScanner{}, db.NewDownloadRepo(f.db), f.books).
		WithMatchAll(&fakeProposalSource{}, authorHandler)
	if resp := importProposal(t, h, f.write(t, "wells.epub")); resp.Accepted != 1 {
		t.Fatalf("resp = %+v", resp)
	}
	authors, err := f.authors.List(ctx)
	if err != nil || len(authors) != 1 {
		t.Fatalf("authors = %+v %v, want the existing one only", authors, err)
	}
	book, err := f.books.GetByForeignID(ctx, "OL27482W")
	if err != nil || book == nil || book.AuthorID != known.ID {
		t.Fatalf("book = %+v %v", book, err)
	}
}

// A proposal for a path that cannot be imported adds nothing.
func TestImportBatch_ProposalBadPathAddsNothing(t *testing.T) {
	f := newAdoptionFixture(t, addBookBackCatalogueStub(false))
	authorHandler := f.h.adder.(*AuthorHandler)
	h := NewManualImportHandler(&stubManualImportScanner{}, db.NewDownloadRepo(f.db), f.books).
		WithMatchAll(&fakeProposalSource{}, authorHandler)
	if resp := importProposal(t, h, f.lib+"/missing.epub"); resp.Failed != 1 {
		t.Fatalf("resp = %+v", resp)
	}
	if all, err := f.books.List(context.Background()); err != nil || len(all) != 0 {
		t.Fatalf("books = %v %v", all, err)
	}
}

var _ proposalSource = (*metadata.Aggregator)(nil)

func TestAsinProposalAgreement(t *testing.T) {
	book := providerBook("OL1W", "Dune", "Frank Herbert")
	sub := providerBook("OL2W", "Mistborn: The Final Empire", "Brandon Sanderson")
	cases := []struct {
		title     string
		record    models.Book
		confident bool
	}{
		{"Dune", book, true},
		{"Dune: Messiah", book, false},
		{"", book, false},
		{"Mistborn", sub, true},
	}
	for _, c := range cases {
		if got := asinProposal(matchKey{title: c.title}, &c.record); got.Confident != c.confident {
			t.Errorf("%q against %q: confident %v, want %v", c.title, c.record.Title, got.Confident, c.confident)
		}
	}
}

func TestMatchAll_FlagsLibraryBookWithAFile(t *testing.T) {
	f := newAdoptionFixture(t, addBookBackCatalogueStub(false))
	ctx := context.Background()
	author := &models.Author{ForeignID: "A1", Name: "Jane Austen", SortName: "Austen, Jane"}
	if err := f.authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{ForeignID: "OL2W", AuthorID: author.ID, Title: "Emma", SortTitle: "Emma", Status: models.BookStatusWanted}
	if err := f.books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := f.books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, f.write(t, "emma.epub")); err != nil {
		t.Fatal(err)
	}
	h := NewManualImportHandler(&stubManualImportScanner{}, db.NewDownloadRepo(f.db), f.books).
		WithMatchAll(&fakeProposalSource{results: []models.Book{providerBook("OL2W", "Emma", "Jane Austen")}}, nil)
	h.match.pacing = 0
	startMatchAll(t, h, []matchAllItem{{Path: "/a", Title: "Emma", Author: "Jane Austen"}})
	status := waitMatchAll(t, h)
	if len(status.Proposals) != 1 || !status.Proposals[0].LibraryHasFile {
		t.Fatalf("proposals = %+v, want the library book flagged as having a file", status.Proposals)
	}
}

func TestUndoFailedProposalKeepsABookAnotherImportIsUsing(t *testing.T) {
	f := newAdoptionFixture(t, addBookBackCatalogueStub(false))
	ctx := context.Background()
	authorHandler := f.h.adder.(*AuthorHandler)
	downloads := db.NewDownloadRepo(f.db)
	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, f.books).WithMatchAll(&fakeProposalSource{}, authorHandler)
	res, err := authorHandler.addProposedBook(ctx, addBookParams{
		ForeignBookID: "OL27482W", ForeignAuthorID: "OL39307A", AuthorName: "H. G. Wells", MediaType: models.MediaTypeEbook,
	})
	if err != nil {
		t.Fatal(err)
	}
	other, _, msg := h.createManualDownload(ctx, res.Book)
	if other == nil {
		t.Fatal(msg)
	}
	added := map[string]*proposedAdd{"OL27482W": {res: res, book: res.Book}}
	h.undoFailedProposals(ctx, added, nil)
	if book, err := f.books.GetByID(ctx, res.Book.ID); err != nil || book == nil {
		t.Fatalf("removed a book another import points at: %v", err)
	}
	(&failingImportScanner{downloads: downloads}).ImportFromPath(ctx, other, "", "")
	h.undoFailedProposals(ctx, added, nil)
	if book, _ := f.books.GetByID(ctx, res.Book.ID); book != nil {
		t.Fatal("kept a book nothing is importing into")
	}
}
