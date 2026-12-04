package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/abs"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// covSyChiReq builds a request carrying chi URL params, for the ABS handlers
// that read {id} or {runID}.
func covSyChiReq(method, target, body string, params map[string]string) *http.Request {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	rctx := chi.NewRouteContext()
	for k, v := range params {
		rctx.URLParams.Add(k, v)
	}
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

func covSyErrorBody(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	s, _ := out["error"].(string)
	return s
}

// --- ABS conflicts -----------------------------------------------------------

func covSySeedConflict(t *testing.T, conflicts *db.ABSMetadataConflictRepo, c *models.ABSMetadataConflict) *models.ABSMetadataConflict {
	t.Helper()
	if c.SourceID == "" {
		c.SourceID = "default"
	}
	if c.LibraryID == "" {
		c.LibraryID = "lib-books"
	}
	if c.AppliedSource == "" {
		c.AppliedSource = abs.MetadataSourceUpstream
	}
	if c.ResolutionStatus == "" {
		c.ResolutionStatus = "unresolved"
	}
	if err := conflicts.Upsert(context.Background(), c); err != nil {
		t.Fatalf("Upsert conflict: %v", err)
	}
	return c
}

func TestABSConflictCoverage_ResolveRejectsBadInput(t *testing.T) {
	_, h, conflicts, _, _ := absConflictFixture(t)
	c := covSySeedConflict(t, conflicts, &models.ABSMetadataConflict{
		ItemID: "li-1", EntityType: "book", LocalID: 999, FieldName: "description",
		ABSValue: "abs", UpstreamValue: "up",
	})
	cases := []struct {
		name, id, body string
		want           int
		wantErr        string
	}{
		{"non-numeric id", "abc", `{"source":"abs"}`, http.StatusBadRequest, "invalid id"},
		{"unknown id", "4242", `{"source":"abs"}`, http.StatusNotFound, "conflict not found"},
		{"malformed body", covSyID(c.ID), `{`, http.StatusBadRequest, "invalid request body"},
		{"unknown source", covSyID(c.ID), `{"source":"calibre"}`, http.StatusBadRequest, "source must be 'abs' or 'upstream'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.Resolve(rec, covSyChiReq(http.MethodPost, "/api/v1/abs/conflicts/x/resolve", tc.body, map[string]string{"id": tc.id}))
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.want, rec.Body.String())
			}
			if got := covSyErrorBody(t, rec); got != tc.wantErr {
				t.Fatalf("error = %q, want %q", got, tc.wantErr)
			}
		})
	}
	// None of the rejected requests may have claimed the conflict.
	stored, err := conflicts.GetByID(context.Background(), c.ID)
	if err != nil || stored == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if stored.ResolutionStatus != "unresolved" {
		t.Fatalf("status = %q after rejected requests, want unresolved", stored.ResolutionStatus)
	}
}

func covSyID(n int64) string { return strconv.FormatInt(n, 10) }

func TestABSConflictCoverage_ResolveWithoutStoreIs404(t *testing.T) {
	h := NewABSConflictHandler(nil, nil, nil)
	rec := httptest.NewRecorder()
	h.Resolve(rec, covSyChiReq(http.MethodPost, "/api/v1/abs/conflicts/1/resolve", `{"source":"abs"}`, map[string]string{"id": "1"}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/abs/conflicts?limit=7&offset=3", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("List status = %d, want 200", rec.Code)
	}
	var out absConflictListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Items == nil || len(out.Items) != 0 || out.Total != 0 || out.Limit != 7 || out.Offset != 3 {
		t.Fatalf("List without store = %+v, want empty page echoing limit/offset", out)
	}
}

// A conflict another caller already resolved must not be applied again: the
// handler returns the stored state and leaves the entity alone.
func TestABSConflictCoverage_ResolveAlreadyResolvedReturnsCurrentState(t *testing.T) {
	_, h, conflicts, authors, books := absConflictFixture(t)
	ctx := context.Background()
	author := &models.Author{ForeignID: "OL-COV-A", Name: "Cov Author", SortName: "Author, Cov", MetadataProvider: "openlibrary", Monitored: true}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{ForeignID: "OL-COV-B", AuthorID: author.ID, Title: "Cov Book", SortTitle: "Cov Book", Description: "kept", Status: models.BookStatusWanted, MetadataProvider: "openlibrary"}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	c := covSySeedConflict(t, conflicts, &models.ABSMetadataConflict{
		ItemID: "li-res", EntityType: "book", LocalID: book.ID, FieldName: "description",
		ABSValue: "abs text", UpstreamValue: "kept",
		AppliedSource: abs.MetadataSourceUpstream, PreferredSource: abs.MetadataSourceUpstream,
		ResolutionStatus: "resolved",
	})

	rec := httptest.NewRecorder()
	h.Resolve(rec, covSyChiReq(http.MethodPost, "/x", `{"source":"abs"}`, map[string]string{"id": covSyID(c.ID)}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got absConflictResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ResolutionStatus != "resolved" || got.AppliedSource != abs.MetadataSourceUpstream || got.AppliedValue != "kept" || got.EntityName != "Cov Book" {
		t.Fatalf("response = %+v, want the existing upstream resolution", got)
	}
	reloaded, _ := books.GetByID(ctx, book.ID)
	if reloaded.Description != "kept" {
		t.Fatalf("description = %q, the losing resolve must not apply its value", reloaded.Description)
	}
}

// An apply failure (an unsupported field) must release the claim so the
// conflict can be resolved again, rather than stranding it in "resolving".
func TestABSConflictCoverage_ResolveApplyFailureUnclaims(t *testing.T) {
	_, h, conflicts, _, books := absConflictFixture(t)
	ctx := context.Background()
	authorRepo := h.authors
	author := &models.Author{ForeignID: "OL-COV-A2", Name: "Fail Author", SortName: "Author, Fail", MetadataProvider: "openlibrary"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{ForeignID: "OL-COV-B2", AuthorID: author.ID, Title: "Fail Book", SortTitle: "Fail Book", Status: models.BookStatusWanted, MetadataProvider: "openlibrary"}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	c := covSySeedConflict(t, conflicts, &models.ABSMetadataConflict{
		ItemID: "li-bad", EntityType: "book", LocalID: book.ID, FieldName: "no_such_field",
		ABSValue: "a", UpstreamValue: "b",
	})

	rec := httptest.NewRecorder()
	h.Resolve(rec, covSyChiReq(http.MethodPost, "/x", `{"source":"upstream"}`, map[string]string{"id": covSyID(c.ID)}))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	stored, err := conflicts.GetByID(ctx, c.ID)
	if err != nil || stored == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if stored.ResolutionStatus != "unresolved" {
		t.Fatalf("status = %q, want unresolved after a failed apply", stored.ResolutionStatus)
	}
}

func TestABSConflictCoverage_ResolveAuthorConflictAppliesValue(t *testing.T) {
	_, h, conflicts, authors, _ := absConflictFixture(t)
	ctx := context.Background()
	author := &models.Author{ForeignID: "OL-COV-A3", Name: "Sorted Author", SortName: "old sort", MetadataProvider: "openlibrary"}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	c := covSySeedConflict(t, conflicts, &models.ABSMetadataConflict{
		ItemID: "li-auth", EntityType: "author", LocalID: author.ID, FieldName: "sort_name",
		ABSValue: "  Author, Sorted  ", UpstreamValue: "old sort",
	})

	rec := httptest.NewRecorder()
	h.Resolve(rec, covSyChiReq(http.MethodPost, "/x", `{"source":"abs"}`, map[string]string{"id": covSyID(c.ID)}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got absConflictResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.EntityName != "Sorted Author" || got.AppliedSource != abs.MetadataSourceABS || got.ResolutionStatus != "resolved" {
		t.Fatalf("response = %+v", got)
	}
	reloaded, _ := authors.GetByID(ctx, author.ID)
	if reloaded.SortName != "Author, Sorted" {
		t.Fatalf("sort name = %q, want trimmed ABS value", reloaded.SortName)
	}
	// Choosing a value fetches nothing from a provider, so it is not a profile
	// refresh and must not hide the author from the staggered refresh (#2595).
	if reloaded.LastMetadataRefreshAt != nil {
		t.Fatalf("LastMetadataRefreshAt stamped %v, want nil", reloaded.LastMetadataRefreshAt)
	}
}

// A conflict whose local entity is gone resolves
// without writing anything, and the response falls back to the ABS item id.
func TestABSConflictCoverage_ResolveMissingEntityFallsBackToItemID(t *testing.T) {
	_, h, conflicts, _, _ := absConflictFixture(t)
	for _, entity := range []string{"author", "book"} {
		c := covSySeedConflict(t, conflicts, &models.ABSMetadataConflict{
			ItemID: "li-gone-" + entity, EntityType: entity, LocalID: 9999, FieldName: "description",
			ABSValue: "a", UpstreamValue: "b",
		})
		rec := httptest.NewRecorder()
		h.Resolve(rec, covSyChiReq(http.MethodPost, "/x", `{"source":"abs"}`, map[string]string{"id": covSyID(c.ID)}))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s", entity, rec.Code, rec.Body.String())
		}
		var got absConflictResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.EntityName != "li-gone-"+entity || got.ResolutionStatus != "resolved" || got.AppliedValue != "a" {
			t.Fatalf("%s: response = %+v", entity, got)
		}
	}
}
