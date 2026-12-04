package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func newBulkRelinkFixture(t *testing.T, hc metadata.Provider) *relinkUpstreamFixture {
	t.Helper()
	pace := bulkRelinkPace
	bulkRelinkPace = 0
	t.Cleanup(func() { bulkRelinkPace = pace })
	return newRelinkUpstreamFixture(t, &searchableAuthorProvider{stubMetaProvider: stubMetaProvider{name: "openlibrary"}}, hc)
}

// bulkRelinkProvider answers a Hardcover search for each name with that many
// same name records.
func bulkRelinkProvider(sameName map[string]int) *searchableAuthorProvider {
	p := &searchableAuthorProvider{
		stubMetaProvider:     stubMetaProvider{name: "hardcover"},
		searchAuthorsByQuery: map[string][]models.Author{},
		authors:              map[string]*models.Author{},
	}
	for name, n := range sameName {
		for i := range n {
			a := models.Author{ForeignID: fmt.Sprintf("hc:%s-%d", name, i), Name: name, MetadataProvider: "hardcover"}
			p.searchAuthorsByQuery[name] = append(p.searchAuthorsByQuery[name], a)
			p.authors[a.ForeignID] = &a
		}
	}
	return p
}

func (f *relinkUpstreamFixture) seed(t *testing.T, name, foreignID, provider string) *models.Author {
	t.Helper()
	return f.createAuthor(t, &models.Author{ForeignID: foreignID, Name: name, SortName: name, MetadataProvider: provider})
}

func startBulkRelink(ctx context.Context, h *AuthorHandler, provider string, ids ...int64) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"ids": ids, "provider": provider})
	rec := httptest.NewRecorder()
	h.StartBulkRelink(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/bulk-relink", bytes.NewReader(body)).WithContext(ctx))
	return rec
}

func bulkRelinkResult(t *testing.T, ctx context.Context, h *AuthorHandler) bulkRelinkStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec := httptest.NewRecorder()
		h.BulkRelinkStatus(rec, httptest.NewRequest(http.MethodGet, "/api/v1/author/bulk-relink", nil).WithContext(ctx))
		var status bulkRelinkStatus
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatalf("status %d %s: %v", rec.Code, rec.Body, err)
		}
		if status.Status != bulkRelinkRunning {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatal("bulk relink did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *relinkUpstreamFixture) foreignID(t *testing.T, id int64) string {
	t.Helper()
	author, err := f.authors.GetByID(f.ctx, id)
	if err != nil || author == nil {
		t.Fatalf("author %d: %v", id, err)
	}
	return author.ForeignID
}

func TestBulkRelink_AppliesOnlyConfidentMatchesAndListsTheRest(t *testing.T) {
	f := newBulkRelinkFixture(t, bulkRelinkProvider(map[string]int{
		"Placeholder Person": 1, "Linked Person": 1, "Twin Person": 2, "Typed Person": 1, "Done Person": 1,
	}))
	placeholder := f.seed(t, "Placeholder Person", "abs:author:1", "audiobookshelf")
	linked := f.seed(t, "Linked Person", "OL1A", "openlibrary")
	twin := f.seed(t, "Twin Person", "calibre:author:2", "calibre")
	typed := f.seed(t, "Typed Person", models.ManualForeignIDPrefix+"typed", models.ManualMetadataProvider)
	unknown := f.seed(t, "Nobody Known", "OL2A", "openlibrary")
	done := f.seed(t, "Done Person", "hc:done", "hardcover")

	rec := startBulkRelink(f.ctx, f.handler, "hardcover", placeholder.ID, linked.ID, twin.ID, typed.ID, unknown.ID, done.ID, 9999)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	got := bulkRelinkResult(t, f.ctx, f.handler)

	if got.Status != bulkRelinkCompleted || got.Total != 7 || got.Done != 7 || got.Skipped != 1 || got.Failed != 1 {
		t.Fatalf("status = %+v", got)
	}
	if len(got.Linked) != 1 || got.Linked[0].AuthorID != placeholder.ID {
		t.Fatalf("linked = %+v, want only the placeholder author", got.Linked)
	}
	reasons := map[int64]string{}
	for _, item := range got.Review {
		reasons[item.AuthorID] = item.Reason
	}
	want := map[int64]string{linked.ID: relinkReviewConfirm, twin.ID: relinkReviewAmbiguous, typed.ID: relinkReviewConfirm, unknown.ID: relinkReviewNoMatch}
	if !reflect.DeepEqual(reasons, want) {
		t.Fatalf("review reasons = %v, want %v", reasons, want)
	}
	// Nothing in the review list was written.
	for _, a := range []*models.Author{linked, twin, typed, unknown, done} {
		if id := f.foreignID(t, a.ID); id != a.ForeignID {
			t.Errorf("%s moved to %s without being asked", a.Name, id)
		}
	}

	// A person resolves one through the existing relink; it leaves the list.
	body, _ := json.Marshal(map[string]string{"foreignAuthorId": "hc:Linked Person-0", "authorName": "Linked Person"})
	if rec := relinkWithBody(f, linked.ID, body); rec.Code != http.StatusOK {
		t.Fatalf("resolve = %d %s", rec.Code, rec.Body)
	}
	after := bulkRelinkResult(t, f.ctx, f.handler)
	if len(after.Review) != 3 {
		t.Fatalf("review after resolving = %+v, want 3 entries", after.Review)
	}

	rec = httptest.NewRecorder()
	f.handler.CancelBulkRelink(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/author/bulk-relink", nil))
	if got := bulkRelinkResult(t, f.ctx, f.handler); got.Status != "idle" {
		t.Fatalf("after dismiss status = %q, want idle", got.Status)
	}
}

func TestBulkRelink_KeepsBooksFilesAndMonitoring(t *testing.T) {
	f := newBulkRelinkFixture(t, bulkRelinkProvider(map[string]int{"Kept Person": 1}))
	profile := int64(1)
	author := f.createAuthor(t, &models.Author{
		ForeignID: "abs:author:kept", Name: "Kept Person", SortName: "Person, Kept", MetadataProvider: "audiobookshelf",
		Monitored: true, MonitorMode: models.AuthorMonitorModeLatest, MonitorLatestCount: 3,
		MonitorNewItems: models.AuthorMonitorNewItemsNone, MetadataProfileID: &profile,
	})
	for i, monitored := range []bool{true, false} {
		book := &models.Book{
			ForeignID: fmt.Sprintf("abs:book:%d", i), AuthorID: author.ID, Title: fmt.Sprintf("Book %d", i),
			Status: models.BookStatusWanted, Genres: []string{}, Monitored: monitored, MetadataProvider: "audiobookshelf",
		}
		if err := f.books.Create(f.ctx, book); err != nil {
			t.Fatal(err)
		}
		if err := f.books.AddBookFile(f.ctx, book.ID, models.MediaTypeEbook, fmt.Sprintf("/library/book%d.epub", i)); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() ([]models.Book, [][]models.BookFile) {
		books, err := f.books.ListByAuthorIncludingExcluded(f.ctx, author.ID)
		if err != nil {
			t.Fatal(err)
		}
		files := make([][]models.BookFile, len(books))
		for i := range books {
			// The embedded author is the row that is meant to change.
			books[i].Author = nil
			if files[i], err = f.books.ListFiles(f.ctx, books[i].ID); err != nil {
				t.Fatal(err)
			}
		}
		return books, files
	}
	booksBefore, filesBefore := snapshot()
	before, err := f.authors.GetByID(f.ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}

	startBulkRelink(f.ctx, f.handler, "hardcover", author.ID, author.ID)
	got := bulkRelinkResult(t, f.ctx, f.handler)
	if got.Total != 1 || len(got.Linked) != 1 {
		t.Fatalf("status = %+v", got)
	}

	after, err := f.authors.GetByID(f.ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.ForeignID != "hc:Kept Person-0" || after.MetadataProvider != "hardcover" {
		t.Fatalf("not relinked: %s %s", after.ForeignID, after.MetadataProvider)
	}
	if after.Monitored != before.Monitored || after.MonitorMode != before.MonitorMode ||
		after.MonitorLatestCount != before.MonitorLatestCount || after.MonitorNewItems != before.MonitorNewItems ||
		!reflect.DeepEqual(after.MetadataProfileID, before.MetadataProfileID) {
		t.Errorf("monitoring or profile changed: before %+v after %+v", before, after)
	}
	booksAfter, filesAfter := snapshot()
	if len(booksAfter) != 2 || !reflect.DeepEqual(booksBefore, booksAfter) || !reflect.DeepEqual(filesBefore, filesAfter) {
		t.Errorf("books or files changed:\nbefore %+v %+v\nafter  %+v %+v", booksBefore, filesBefore, booksAfter, filesAfter)
	}
	all, err := f.authors.List(f.ctx)
	if err != nil || len(all) != 1 {
		t.Errorf("authors = %d (%v), want 1", len(all), err)
	}
}

func TestBulkRelink_ListsRecordHeldByAnotherAuthorAsConflict(t *testing.T) {
	f := newBulkRelinkFixture(t, bulkRelinkProvider(map[string]int{"Held Person": 1}))
	holder := f.seed(t, "Someone Else", "hc:Held Person-0", "hardcover")
	author := f.seed(t, "Held Person", "abs:author:held", "audiobookshelf")

	startBulkRelink(f.ctx, f.handler, "hardcover", author.ID)
	got := bulkRelinkResult(t, f.ctx, f.handler)
	if len(got.Linked) != 0 || len(got.Review) != 1 || got.Review[0].Reason != relinkReviewConflict || got.Review[0].CanonicalAuthorID != holder.ID {
		t.Fatalf("status = %+v", got)
	}
	if id := f.foreignID(t, author.ID); id != author.ForeignID {
		t.Errorf("moved to %s despite the conflict", id)
	}
}

func TestBulkRelink_StopsWhenTheProviderCannotAnswer(t *testing.T) {
	for want, providerErr := range map[string]error{
		metadata.FailureRateLimited: metadata.ErrRateLimited,
		"not_configured":            metadata.ErrProviderNotConfigured,
	} {
		t.Run(want, func(t *testing.T) {
			hc := bulkRelinkProvider(nil)
			hc.searchAuthorsErr = providerErr
			f := newBulkRelinkFixture(t, hc)
			first := f.seed(t, "First Person", "OL1A", "openlibrary")
			second := f.seed(t, "Second Person", "OL2A", "openlibrary")

			startBulkRelink(f.ctx, f.handler, "hardcover", first.ID, second.ID)
			got := bulkRelinkResult(t, f.ctx, f.handler)
			if got.Status != bulkRelinkFailed || got.StopReason != want || got.Done != 0 {
				t.Fatalf("status = %+v", got)
			}
			if len(hc.searchAuthorQueries) != 1 {
				t.Errorf("provider asked %d times after it failed, want 1", len(hc.searchAuthorQueries))
			}
		})
	}
}

type blockingAuthorProvider struct {
	*searchableAuthorProvider
	entered chan struct{}
}

func (p blockingAuthorProvider) SearchAuthors(ctx context.Context, _ string) ([]models.Author, error) {
	p.entered <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestBulkRelink_CancelStopsARunAndOnlyOneRuns(t *testing.T) {
	hc := blockingAuthorProvider{searchableAuthorProvider: bulkRelinkProvider(nil), entered: make(chan struct{}, 4)}
	f := newBulkRelinkFixture(t, hc)
	author := f.seed(t, "Slow Person", "abs:author:slow", "audiobookshelf")

	startBulkRelink(f.ctx, f.handler, "hardcover", author.ID)
	<-hc.entered
	if rec := startBulkRelink(f.ctx, f.handler, "hardcover", author.ID); rec.Code != http.StatusConflict {
		t.Errorf("second start = %d, want 409", rec.Code)
	}
	f.handler.CancelBulkRelink(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/v1/author/bulk-relink", nil))
	got := bulkRelinkResult(t, f.ctx, f.handler)
	if got.Status != bulkRelinkCancelled || got.Done != 0 || len(got.Review) != 0 {
		t.Fatalf("status = %+v", got)
	}
}

func TestBulkRelink_IsOwnerScoped(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	f := newBulkRelinkFixture(t, bulkRelinkProvider(map[string]int{"Alice Person": 1}))
	author := &models.Author{ForeignID: "abs:author:alice", Name: "Alice Person", SortName: "Alice Person", MetadataProvider: "audiobookshelf"}
	// Owner 0 is a shared author: a non admin may see it but not change it.
	if err := f.authors.Create(f.ctx, author); err != nil {
		t.Fatal(err)
	}
	bob := auth.WithUserID(f.ctx, 42)

	startBulkRelink(bob, f.handler, "hardcover", author.ID)
	got := bulkRelinkResult(t, bob, f.handler)
	if got.Failed != 1 || len(got.Linked) != 0 || len(got.Review) != 0 {
		t.Fatalf("status = %+v", got)
	}
	if id := f.foreignID(t, author.ID); id != author.ForeignID {
		t.Errorf("another owner's author moved to %s", id)
	}
	if other := bulkRelinkResult(t, auth.WithUserID(f.ctx, 43), f.handler); other.Status != "idle" {
		t.Errorf("another user sees the run: %+v", other)
	}
}

func TestBulkRelink_RejectsBadRequests(t *testing.T) {
	f := newBulkRelinkFixture(t, bulkRelinkProvider(nil))
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"no ids":           startBulkRelink(f.ctx, f.handler, "hardcover"),
		"unknown provider": startBulkRelink(f.ctx, f.handler, "goodreads", 1),
	} {
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, rec.Code)
		}
	}
}

func relinkWithBody(f *relinkUpstreamFixture, authorID int64, body []byte) *httptest.ResponseRecorder {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(authorID, 10))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/"+strconv.FormatInt(authorID, 10)+"/relink-upstream", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	f.handler.RelinkUpstream(rec, req.WithContext(context.WithValue(f.ctx, chi.RouteCtxKey, rctx)))
	return rec
}
