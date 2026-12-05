package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/abs"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// --- ABS review --------------------------------------------------------------

type covSyABSReviewImporter struct {
	err   error
	calls int
}

func (s *covSyABSReviewImporter) ImportReview(context.Context, abs.ImportConfig, abs.NormalizedLibraryItem) (abs.ImportItemResult, error) {
	s.calls++
	return abs.ImportItemResult{}, s.err
}

func (s *covSyABSReviewImporter) ReviewFileMapping(context.Context, abs.ImportConfig, abs.NormalizedLibraryItem) abs.ReviewFileMapping {
	return abs.ReviewFileMapping{}
}

func covSyValidABSConfig(context.Context) ABSStoredConfig {
	return ABSStoredConfig{BaseURL: "https://abs.example.com", APIKey: "secret", LibraryID: "lib-books", Enabled: true}
}

func covSySeedReview(t *testing.T, reviews *db.ABSReviewItemRepo, itemID, payload string) *models.ABSReviewItem {
	t.Helper()
	item := &models.ABSReviewItem{
		SourceID: abs.DefaultSourceID, LibraryID: "lib-books", ItemID: itemID,
		Title: "Title " + itemID, PrimaryAuthor: "Author " + itemID,
		MediaType: models.MediaTypeAudiobook, ReviewReason: "unmatched_book",
		PayloadJSON: payload, Status: "pending",
	}
	if err := reviews.UpsertPending(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	items, err := reviews.ListByStatus(context.Background(), "pending")
	if err != nil {
		t.Fatal(err)
	}
	for i := range items {
		if items[i].ItemID == itemID {
			return &items[i]
		}
	}
	t.Fatalf("seeded review %s not found", itemID)
	return nil
}

func covSyReviewStatus(t *testing.T, reviews *db.ABSReviewItemRepo, id int64) string {
	t.Helper()
	got, err := reviews.GetByID(context.Background(), id)
	if err != nil || got == nil {
		t.Fatalf("GetByID(%d): %v", id, err)
	}
	return got.Status
}

func TestABSReviewCoverage_ItemHandlersRejectBadIDs(t *testing.T) {
	_, h, _ := absReviewFixture(t)
	handlers := map[string]http.HandlerFunc{
		"approve":        h.Approve,
		"resolve-author": h.ResolveAuthor,
		"resolve-book":   h.ResolveBook,
		"dismiss":        h.Dismiss,
	}
	for name, fn := range handlers {
		for _, tc := range []struct {
			raw     string
			want    int
			wantErr string
		}{
			{"", http.StatusBadRequest, "review item id is required"},
			{"x", http.StatusBadRequest, "invalid review item id"},
			{"0", http.StatusBadRequest, "invalid review item id"},
			{"777", http.StatusNotFound, "review item not found"},
		} {
			rec := httptest.NewRecorder()
			fn(rec, covSyChiReq(http.MethodPost, "/x", `{}`, map[string]string{"id": tc.raw}))
			if rec.Code != tc.want || covSyErrorBody(t, rec) != tc.wantErr {
				t.Fatalf("%s(%q): status=%d body=%s, want %d %q", name, tc.raw, rec.Code, rec.Body.String(), tc.want, tc.wantErr)
			}
		}
	}
}

func TestABSReviewCoverage_ApproveGuards(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(1)
	reviews := db.NewABSReviewItemRepo(database)
	runs := db.NewABSImportRunRepo(database)

	valid := `{"itemId":"ok","libraryId":"lib-books","title":"T"}`

	t.Run("not pending is 409 and never imports", func(t *testing.T) {
		imp := &covSyABSReviewImporter{}
		h := NewABSReviewHandler(reviews, runs, imp, covSyValidABSConfig)
		item := covSySeedReview(t, reviews, "done", valid)
		if err := reviews.UpdateStatus(context.Background(), item.ID, "approved"); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		h.Approve(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"id": covSyID(item.ID)}))
		if rec.Code != http.StatusConflict || !strings.Contains(covSyErrorBody(t, rec), "status: approved") {
			t.Fatalf("status=%d body=%s, want 409", rec.Code, rec.Body.String())
		}
		if imp.calls != 0 {
			t.Fatal("ImportReview ran for a non-pending item")
		}
	})

	t.Run("corrupt payload is 400", func(t *testing.T) {
		imp := &covSyABSReviewImporter{}
		h := NewABSReviewHandler(reviews, runs, imp, covSyValidABSConfig)
		item := covSySeedReview(t, reviews, "corrupt", `{not json`)
		rec := httptest.NewRecorder()
		h.Approve(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"id": covSyID(item.ID)}))
		if rec.Code != http.StatusBadRequest || covSyErrorBody(t, rec) != "stored review payload is invalid" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if got := covSyReviewStatus(t, reviews, item.ID); got != "pending" {
			t.Fatalf("status = %q, want pending", got)
		}
	})

	t.Run("disabled source is 400 and stays pending", func(t *testing.T) {
		imp := &covSyABSReviewImporter{}
		h := NewABSReviewHandler(reviews, runs, imp, func(context.Context) ABSStoredConfig { return ABSStoredConfig{} })
		item := covSySeedReview(t, reviews, "disabled", valid)
		rec := httptest.NewRecorder()
		h.Approve(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"id": covSyID(item.ID)}))
		if rec.Code != http.StatusBadRequest || covSyErrorBody(t, rec) != "abs source is disabled" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if imp.calls != 0 || covSyReviewStatus(t, reviews, item.ID) != "pending" {
			t.Fatalf("calls=%d, item should remain pending and unimported", imp.calls)
		}
	})

	t.Run("import failure reverts to pending", func(t *testing.T) {
		imp := &covSyABSReviewImporter{err: errors.New("no matching author upstream")}
		h := NewABSReviewHandler(reviews, runs, imp, covSyValidABSConfig)
		item := covSySeedReview(t, reviews, "fails", valid)
		rec := httptest.NewRecorder()
		h.Approve(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"id": covSyID(item.ID)}))
		if rec.Code != http.StatusBadRequest || covSyErrorBody(t, rec) != "no matching author upstream" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if imp.calls != 1 {
			t.Fatalf("ImportReview calls = %d, want 1", imp.calls)
		}
		if got := covSyReviewStatus(t, reviews, item.ID); got != "pending" {
			t.Fatalf("status = %q, want reverted to pending", got)
		}
	})
}

func TestABSReviewCoverage_ResolveValidation(t *testing.T) {
	_, h, reviews := absReviewFixture(t)
	item := covSySeedReview(t, reviews, "resolve", `{"itemId":"resolve"}`)
	id := covSyID(item.ID)

	cases := []struct {
		name    string
		fn      http.HandlerFunc
		body    string
		wantErr string
	}{
		{"author malformed body", h.ResolveAuthor, `{`, "invalid request body"},
		{"author bad applyTo", h.ResolveAuthor, `{"foreignAuthorId":"OL1A","authorName":"A","applyTo":"everyone"}`, "applyTo must be same_author"},
		{"author missing fields", h.ResolveAuthor, `{"applyTo":"same_author"}`, "foreignAuthorId and authorName required"},
		{"book malformed body", h.ResolveBook, `[`, "invalid request body"},
		{"book missing fields", h.ResolveBook, `{"title":"only a title"}`, "foreignBookId and title required"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		tc.fn(rec, covSyChiReq(http.MethodPost, "/x", tc.body, map[string]string{"id": id}))
		if rec.Code != http.StatusBadRequest || covSyErrorBody(t, rec) != tc.wantErr {
			t.Fatalf("%s: status=%d body=%s, want 400 %q", tc.name, rec.Code, rec.Body.String(), tc.wantErr)
		}
	}
	stored, _ := reviews.GetByID(context.Background(), item.ID)
	if stored.ResolvedAuthorForeignID != "" || stored.ResolvedBookForeignID != "" {
		t.Fatalf("rejected resolves wrote data: %+v", stored)
	}
}

func TestABSReviewCoverage_DismissRunValidation(t *testing.T) {
	_, h, reviews := absReviewFixture(t)
	for _, tc := range []struct{ raw, wantErr string }{
		{"", "run id is required"},
		{"nope", "invalid run id"},
		{"-1", "invalid run id"},
	} {
		rec := httptest.NewRecorder()
		h.DismissRun(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"runID": tc.raw}))
		if rec.Code != http.StatusBadRequest || covSyErrorBody(t, rec) != tc.wantErr {
			t.Fatalf("DismissRun(%q): status=%d body=%s", tc.raw, rec.Code, rec.Body.String())
		}
	}

	// Without a run repo the existence check is skipped and the dismissal is
	// scoped to the run id alone: an unknown run dismisses nothing.
	item := covSySeedReview(t, reviews, "keep", `{}`)
	noRuns := NewABSReviewHandler(reviews, nil, &covSyABSReviewImporter{}, covSyValidABSConfig)
	rec := httptest.NewRecorder()
	noRuns.DismissRun(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"runID": "55"}))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"dismissed":0}` {
		t.Fatalf("status=%d body=%s, want 200 dismissed 0", rec.Code, rec.Body.String())
	}
	if got := covSyReviewStatus(t, reviews, item.ID); got != "pending" {
		t.Fatalf("unrelated item status = %q, want pending", got)
	}
}
