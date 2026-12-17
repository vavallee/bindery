package calibre

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// A Calibre book with the plain title must not be bound by title to one book
// of a numbered set (#4500). The catalogue sync now keeps "Super Powereds:
// Year 2", ": Year 3" and ": Year 4" as three rows, and the title lookup used
// to hand the plain "Super Powereds" all three as one-sided subtitle matches:
// the importer took the lowest id, retitled it and gave it the Calibre file.
func TestImporter_PlainTitleDoesNotBindToANumberedVolume(t *testing.T) {
	imp, fr, authorRepo, bookRepo, _, _, _ := newImporterFixture(t)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL3086289A", Name: "Drew Hayes", SortName: "Hayes, Drew",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	rows := map[string]*models.Book{
		"Super Powereds: Year 2": seedBook(t, bookRepo, author.ID, "OL2W", "Super Powereds: Year 2", 0),
		"Super Powereds: Year 3": seedBook(t, bookRepo, author.ID, "OL3W", "Super Powereds: Year 3", 0),
		"Super Powereds: Year 4": seedBook(t, bookRepo, author.ID, "OL4W", "Super Powereds: Year 4", 0),
	}

	fr.books = []CalibreBook{
		sampleCalibreBook(1, "Super Powereds", "Drew Hayes"),
		sampleCalibreBook(2, "Super Powereds: Year 2", "Drew Hayes"),
		sampleCalibreBook(3, "Super Powereds: Year 3", "Drew Hayes"),
		sampleCalibreBook(4, "Super Powereds: Year 4", "Drew Hayes"),
	}
	if _, err := imp.Run(ctx, "/lib"); err != nil {
		t.Fatalf("run: %v", err)
	}

	wantCalibre := map[string]int64{"Super Powereds: Year 2": 2, "Super Powereds: Year 3": 3, "Super Powereds: Year 4": 4}
	for title, seeded := range rows {
		got, err := bookRepo.GetByID(ctx, seeded.ID)
		if err != nil || got == nil {
			t.Fatalf("read %q: %v", title, err)
		}
		if got.Title != title {
			t.Errorf("row %d was retitled %q, want %q", got.ID, got.Title, title)
		}
		if got.CalibreID == nil || *got.CalibreID != wantCalibre[title] {
			t.Errorf("%q is bound to the wrong Calibre book, want %d", title, wantCalibre[title])
		}
	}

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	var plain *models.Book
	for i := range books {
		if books[i].Title == "Super Powereds" {
			plain = &books[i]
		}
	}
	if len(books) != 4 || plain == nil {
		for _, b := range books {
			t.Logf("book %d: %q calibre=%v", b.ID, b.Title, b.CalibreID)
		}
		t.Fatalf("author has %d books, want the three volumes and a new plain one", len(books))
	}
	if plain.CalibreID == nil || *plain.CalibreID != 1 {
		t.Errorf("the plain book is bound to Calibre book %v, want 1", plain.CalibreID)
	}
}

// Outside a numbered set the one-sided subtitle still binds: one work whose
// subtitle one source dropped.
func TestImporter_PlainTitleStillBindsToADescriptiveSubtitle(t *testing.T) {
	imp, fr, authorRepo, bookRepo, _, _, _ := newImporterFixture(t)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL1A", Name: "Stephen King", SortName: "King, Stephen",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	uncut := seedBook(t, bookRepo, author.ID, "OL40W", "The Stand: The Complete and Uncut Edition", 0)
	seedBook(t, bookRepo, author.ID, "OL41W", "The Stand: Volume 1", 0)
	seedBook(t, bookRepo, author.ID, "OL42W", "The Stand: Volume 2", 0)
	lone := seedBook(t, bookRepo, author.ID, "OL43W", "Saga: Volume 1", 0)

	fr.books = []CalibreBook{
		sampleCalibreBook(1, "The Stand", "Stephen King"),
		sampleCalibreBook(2, "Saga", "Stephen King"),
	}
	if _, err := imp.Run(ctx, "/lib"); err != nil {
		t.Fatalf("run: %v", err)
	}
	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 4 {
		t.Errorf("author has %d books, want 4: no new row", len(books))
	}
	for id, want := range map[int64]int64{uncut.ID: 1, lone.ID: 2} {
		got, err := bookRepo.GetByID(ctx, id)
		if err != nil || got == nil {
			t.Fatal(err)
		}
		if got.CalibreID == nil || *got.CalibreID != want {
			t.Errorf("row %d (%q) is bound to Calibre book %v, want %d", id, got.Title, got.CalibreID, want)
		}
	}
}
