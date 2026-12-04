package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/models"
)

func TestApplyGenresAuthorCoverage(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	env := covAuSetup(t)
	h := NewAuthorHandler(env.authors, env.aliases, env.books, env.series, nil, nil, nil, nil)
	book := &models.Book{ForeignID: "OL-ALICE-BOOK", AuthorID: env.aliceA.ID, Title: "Alice's Book", Status: models.BookStatusWanted, Genres: []string{"Old"}, OwnerUserID: env.alice}
	if err := env.books.Create(env.ctx, book); err != nil {
		t.Fatal(err)
	}
	id := covAuID(env.aliceA.ID)

	cases := []struct {
		name, id, body string
		user           int64
		want           int
		errMsg         string
	}{
		{"bad id", "x", `{"genres":["A"]}`, env.alice, http.StatusBadRequest, "invalid id"},
		{"missing author", "9999", `{"genres":["A"]}`, env.alice, http.StatusNotFound, "author not found"},
		{"another user's author", id, `{"genres":["Hijacked"]}`, env.bob, http.StatusNotFound, "author not found"},
		{"bad body", id, `{`, env.alice, http.StatusBadRequest, "invalid request body"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ApplyGenres(rec, covAuRequest(http.MethodPut, "/", tc.body, map[string]string{"id": tc.id}, tc.user, "user"))
		if rec.Code != tc.want || covAuErrorBody(t, rec) != tc.errMsg {
			t.Fatalf("%s: got %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	got, _ := env.books.GetByID(env.ctx, book.ID)
	if got == nil || len(got.Genres) != 1 || got.Genres[0] != "Old" || got.IsFieldLocked(models.BookFieldGenres) {
		t.Fatalf("a rejected call changed the book: %+v", got)
	}

	rec := httptest.NewRecorder()
	h.ApplyGenres(rec, covAuRequest(http.MethodPut, "/", `{"genres":[" Fantasy ",""]}`, map[string]string{"id": id}, env.alice, "user"))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"updated":1}` {
		t.Fatalf("owner apply: got %d %s", rec.Code, rec.Body.String())
	}
	got, _ = env.books.GetByID(env.ctx, book.ID)
	if got == nil || len(got.Genres) != 1 || got.Genres[0] != "Fantasy" || !got.IsFieldLocked(models.BookFieldGenres) {
		t.Fatalf("genres not applied and locked: %+v", got)
	}
}

func TestApplyGenresSeriesCoverage(t *testing.T) {
	env := covAuSetup(t)
	h := NewSeriesHandler(env.series, env.books, env.authors, nil, nil)
	s, err := env.series.CreateManual(env.ctx, "Saga")
	if err != nil {
		t.Fatal(err)
	}
	book := &models.Book{ForeignID: "OL-SAGA-1", AuthorID: env.aliceA.ID, Title: "Saga One", Status: models.BookStatusWanted}
	if err := env.books.Create(env.ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := env.series.UpsertBookLink(env.ctx, s.ID, book.ID, "1", true); err != nil {
		t.Fatal(err)
	}
	id := covAuID(s.ID)

	for _, tc := range []struct {
		name, id, body string
		want           int
		errMsg         string
	}{
		{"bad id", "x", `{"genres":[]}`, http.StatusBadRequest, "invalid id"},
		{"missing series", "9999", `{"genres":[]}`, http.StatusNotFound, "series not found"},
		{"bad body", id, `{`, http.StatusBadRequest, "invalid request body"},
	} {
		rec := httptest.NewRecorder()
		h.ApplyGenres(rec, covAuRequest(http.MethodPut, "/", tc.body, map[string]string{"id": tc.id}, 0, ""))
		if rec.Code != tc.want || covAuErrorBody(t, rec) != tc.errMsg {
			t.Fatalf("apply %s: got %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	for _, tc := range []struct {
		name, id string
		want     int
	}{
		{"bad id", "x", http.StatusBadRequest},
		{"missing series", "9999", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		h.ClearGenres(rec, covAuRequest(http.MethodDelete, "/", "", map[string]string{"id": tc.id}, 0, ""))
		if rec.Code != tc.want {
			t.Fatalf("clear %s: got %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	h.ApplyGenres(rec, covAuRequest(http.MethodPut, "/", `{"genres":["Space Opera"]}`, map[string]string{"id": id}, 0, ""))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"updated":1}` {
		t.Fatalf("apply: got %d %s", rec.Code, rec.Body.String())
	}
	saved, _ := env.series.GetByID(env.ctx, s.ID)
	if saved == nil || !saved.GenreOverrideSet || len(saved.GenreOverride) != 1 || saved.GenreOverride[0] != "Space Opera" {
		t.Fatalf("override not stored: %+v", saved)
	}

	rec = httptest.NewRecorder()
	h.ClearGenres(rec, covAuRequest(http.MethodDelete, "/", "", map[string]string{"id": id}, 0, ""))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"cleared":true}` {
		t.Fatalf("clear: got %d %s", rec.Code, rec.Body.String())
	}
	saved, _ = env.series.GetByID(env.ctx, s.ID)
	if saved == nil || saved.GenreOverrideSet {
		t.Fatalf("override not cleared: %+v", saved)
	}
	// Clearing the policy leaves the book's applied genres alone (#1709).
	b, _ := env.books.GetByID(env.ctx, book.ID)
	if b == nil || len(b.Genres) != 1 || b.Genres[0] != "Space Opera" || !b.IsFieldLocked(models.BookFieldGenres) {
		t.Fatalf("book genres changed by clear: %+v", b)
	}

	_ = env.database.Close()
	rec = httptest.NewRecorder()
	h.ApplyGenres(rec, covAuRequest(http.MethodPut, "/", `{"genres":[]}`, map[string]string{"id": id}, 0, ""))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("closed db apply: got %d %s, want 500 (a store fault is not a missing series)", rec.Code, rec.Body.String())
	}
}
