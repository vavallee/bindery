package db

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func TestListFilelessSeriesPositions(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx := context.Background()
	authorRepo := NewAuthorRepo(database)
	bookRepo := NewBookRepo(database)
	seriesRepo := NewSeriesRepo(database)

	author := &models.Author{ForeignID: "ol:marc-cameron", Name: "Marc Cameron", SortName: "Cameron, Marc"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	newBook := func(foreignID, title string) *models.Book {
		t.Helper()
		b := &models.Book{
			ForeignID: foreignID, AuthorID: author.ID, Title: title, SortTitle: title,
			Status: models.BookStatusWanted, Genres: []string{},
		}
		if err := bookRepo.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	novel := newBook("ol:brute-force", "Brute Force")
	novella := newBook("ol:dead-drop", "Dead Drop")
	outside := newBook("ol:open-carry", "Open Carry")
	tracked := newBook("ol:dead-ground", "Dead Ground")
	legacy := newBook("ol:triple-frontier", "The Triple Frontier")

	main := &models.Series{ForeignID: "hc-series:jericho-quinn", Title: "Jericho Quinn"}
	if err := seriesRepo.Create(ctx, main); err != nil {
		t.Fatal(err)
	}
	novellas := &models.Series{ForeignID: "hc-series:jericho-quinn-novellas", Title: "Jericho Quinn Novellas"}
	if err := seriesRepo.Create(ctx, novellas); err != nil {
		t.Fatal(err)
	}
	other := &models.Series{ForeignID: "hc-series:arliss-cutter", Title: "Arliss Cutter"}
	if err := seriesRepo.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, link := range []struct {
		seriesID, bookID int64
		position         string
		primary          bool
	}{
		{main.ID, novel.ID, "7", true},
		{main.ID, novella.ID, "7.5", true},
		{novellas.ID, novella.ID, "1", false},
		{other.ID, outside.ID, "1", true},
		{main.ID, tracked.ID, "7.6", true},
		{main.ID, legacy.ID, "7.7", true},
	} {
		if err := seriesRepo.LinkBook(ctx, link.seriesID, link.bookID, link.position, link.primary); err != nil {
			t.Fatal(err)
		}
	}

	if err := bookRepo.UpsertBookIdentifier(ctx, novella.ID, "hc:dead-drop"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBookFileRepo(database).Track(ctx, tracked.ID, models.MediaTypeEbook, "/books/dead-ground.epub"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE books SET file_path = '/books/triple-frontier.epub' WHERE id = ?`, legacy.ID); err != nil {
		t.Fatal(err)
	}

	got, err := seriesRepo.ListFilelessSeriesPositions(ctx, main.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got positions for %d books, want the two fileless books in the series: %+v", len(got), got)
	}
	if positions := got[novel.ID].Positions; !slices.Equal(positions, []string{"7"}) {
		t.Errorf("novel positions = %v, want [7]", positions)
	}
	novellaEvidence := got[novella.ID]
	slices.Sort(novellaEvidence.Positions)
	if !slices.Equal(novellaEvidence.Positions, []string{"1", "7.5"}) {
		t.Errorf("novella positions = %v, want [1 7.5]", novellaEvidence.Positions)
	}
	if !slices.Equal(novellaEvidence.Aliases, []string{"hc:dead-drop"}) {
		t.Errorf("novella aliases = %v, want [hc:dead-drop]", novellaEvidence.Aliases)
	}
}

func TestListFilelessSeriesPositionsReturnsQueryError(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	positions, err := NewSeriesRepo(database).ListFilelessSeriesPositions(ctx, 1)
	if !errors.Is(err, context.Canceled) || positions != nil {
		t.Fatalf("positions = %v, error = %v, want nil positions and context.Canceled", positions, err)
	}
}
