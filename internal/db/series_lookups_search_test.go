package db

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// TestSeriesLookupsAndSearch_Coverage covers SearchTitles ranking and owner
// scoping, the per-book membership readers, ClearGenreOverride and
// UpdateForeignID.
func TestSeriesLookupsAndSearch_Coverage(t *testing.T) {
	t.Parallel()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()

	alice := seedUser(t, ctx, database, "series-alice")
	bob := seedUser(t, ctx, database, "series-bob")
	authors := NewAuthorRepo(database)
	books := NewBookRepo(database)
	repo := NewSeriesRepo(database)
	author := mkAuthor(t, authors, ctx, "OL-SS-A")

	mkOwned := func(fid string, owner int64) *models.Book {
		t.Helper()
		b := &models.Book{ForeignID: fid, AuthorID: author.ID, Title: fid, SortTitle: fid, Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true, OwnerUserID: owner}
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	aliceBook := mkOwned("OL-SS-1", alice)
	bobBook := mkOwned("OL-SS-2", bob)

	mkSeries := func(fid, title string) *models.Series {
		t.Helper()
		s := &models.Series{ForeignID: fid, Title: title}
		if err := repo.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	exact := mkSeries("S1", "Dune")
	lead := mkSeries("S2", "Dune Chronicles")
	mid := mkSeries("S3", "The Dune Saga")
	prefix := mkSeries("S4", "Dunes of Arrakis")
	frag := mkSeries("S5", "Sand Dunesque")
	inner := mkSeries("S6", "Redunes")
	words := mkSeries("S7", "Saga of the Dune")
	bobOnly := mkSeries("S8", "Dune Bob Edition")
	for _, s := range []*models.Series{exact, lead, mid, prefix, frag, inner, words} {
		if err := repo.LinkBook(ctx, s.ID, aliceBook.ID, "1", s.ID == exact.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.LinkBook(ctx, bobOnly.ID, bobBook.ID, "1", true); err != nil {
		t.Fatal(err)
	}

	names := func(ss []models.Series) []string {
		out := []string{}
		for _, s := range ss {
			out = append(out, s.Title)
		}
		return out
	}
	got, err := repo.SearchTitles(ctx, "dune", alice, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Dune", "Dune Chronicles", "The Dune Saga", "Saga of the Dune", "Dunes of Arrakis", "Sand Dunesque", "Redunes"}
	if len(got) != len(want) {
		t.Fatalf("SearchTitles(dune, alice) = %v, want %v", names(got), want)
	}
	for i := range want {
		if got[i].Title != want[i] {
			t.Fatalf("SearchTitles(dune, alice) = %v, want %v", names(got), want)
		}
	}
	if got, _ := repo.SearchTitles(ctx, "dune", alice, 2); len(got) != 2 || got[0].ID != exact.ID {
		t.Fatalf("SearchTitles limit 2 = %v", names(got))
	}
	if got, _ := repo.SearchTitles(ctx, "bob edition", bob, 10); len(got) != 1 || got[0].ID != bobOnly.ID {
		t.Fatalf("SearchTitles(bob) = %v", names(got))
	}
	if got, _ := repo.SearchTitles(ctx, "bob edition", alice, 10); len(got) != 0 {
		t.Fatalf("SearchTitles leaked bob's series to alice: %v", names(got))
	}
	if got, _ := repo.SearchTitles(ctx, "bob edition", 0, 10); len(got) != 1 {
		t.Fatalf("SearchTitles unscoped = %v", names(got))
	}
	// Word-by-word match: every token present, but not as one phrase.
	if got, _ := repo.SearchTitles(ctx, "saga dune", alice, 10); len(got) != 2 {
		t.Fatalf("SearchTitles(saga dune) = %v; want both saga titles", names(got))
	}
	for _, q := range []string{"", "???"} {
		if got, err := repo.SearchTitles(ctx, q, alice, 10); err != nil || len(got) != 0 {
			t.Fatalf("SearchTitles(%q) = %v, %v", q, names(got), err)
		}
	}
	if got, _ := repo.SearchTitles(ctx, "dune", alice, 0); len(got) != 0 {
		t.Fatalf("SearchTitles limit 0 = %v", names(got))
	}

	ids, err := repo.GetSeriesIDsForBook(ctx, aliceBook.ID)
	if err != nil || len(ids) != 7 {
		t.Fatalf("GetSeriesIDsForBook = %v, %v", ids, err)
	}
	mems, err := repo.ListBookSeriesMembershipsForBook(ctx, aliceBook.ID)
	if err != nil || len(mems) != 7 {
		t.Fatalf("ListBookSeriesMembershipsForBook = %+v, %v", mems, err)
	}
	primaries := 0
	for _, m := range mems {
		if m.BookID != aliceBook.ID || m.Position != "1" {
			t.Fatalf("membership = %+v", m)
		}
		if m.Primary {
			primaries++
			if m.SeriesID != exact.ID || m.SeriesTitle != "Dune" || m.SeriesForeignID != "S1" {
				t.Fatalf("primary membership = %+v", m)
			}
		}
	}
	if primaries != 1 {
		t.Fatalf("primary memberships = %d, want 1", primaries)
	}
	if mems, err := repo.ListBookSeriesMembershipsForBook(ctx, 999999); err != nil || len(mems) != 0 {
		t.Fatalf("memberships for a missing book = %+v, %v", mems, err)
	}

	if err := repo.SetGenreOverride(ctx, exact.ID, []string{"sf"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.ClearGenreOverride(ctx, exact.ID); err != nil {
		t.Fatal(err)
	}
	if s, _ := repo.GetByID(ctx, exact.ID); s == nil || s.GenreOverrideSet {
		t.Fatalf("after ClearGenreOverride = %+v", s)
	}

	if err := repo.UpdateForeignID(ctx, 0, "ignored"); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateForeignID(ctx, lead.ID, "S2-new"); err != nil {
		t.Fatal(err)
	}
	if s, _ := repo.GetByForeignID(ctx, "S2-new"); s == nil || s.ID != lead.ID {
		t.Fatalf("GetByForeignID after UpdateForeignID = %+v", s)
	}
	if err := repo.UpdateForeignID(ctx, mid.ID, "S2-new"); err == nil {
		t.Error("UpdateForeignID onto an existing foreign id should fail the UNIQUE constraint")
	}
}
