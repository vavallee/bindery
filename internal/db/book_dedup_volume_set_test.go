package db

import (
	"context"
	"slices"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// The plain title and a numbered title of a set are never candidates for each
// other (#4500); every other one-sided subtitle still is.
func TestFindAllByAuthorAndDedupKey_NumberedSet(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	author := &models.Author{ForeignID: "OL1A", Name: "A", SortName: "A", MetadataProvider: "openlibrary"}
	if err := NewAuthorRepo(database).Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	repo := NewBookRepo(database)
	for i, title := range []string{
		"Super Powereds: Year 2", "Super Powereds: Year 3", "Super Powereds: Year 4",
		"The Stand", "The Stand: Volume 1",
		"Saga: Volume 1",
		"It: A Novel", "It: Part 1", "It: Part 2",
	} {
		b := &models.Book{
			ForeignID: "OL" + string(rune('a'+i)) + "W", AuthorID: author.ID, Title: title, SortTitle: title,
			Genres: []string{}, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
		}
		if err := repo.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
	}

	for query, want := range map[string][]string{
		"Super Powereds":         nil,                        // three numbered rows: a set
		"Super Powereds: Year 3": {"Super Powereds: Year 3"}, // exact
		"Super Powereds: Year 9": nil,                        // another volume
		"The Stand: Volume 2":    nil,                        // set by the query and one row; the plain row is not it
		"The Stand: Uncut":       {"The Stand"},              // descriptive subtitle inside a set
		"Saga":                   {"Saga: Volume 1"},         // one numbered row is not a set
		"It":                     {"It: A Novel"},            // descriptive row stays a candidate, the parts do not
		"The Stand":              {"The Stand"},              // exact
	} {
		books, err := repo.FindAllByAuthorAndDedupKey(ctx, author.ID, query)
		if err != nil {
			t.Fatalf("%q: %v", query, err)
		}
		var got []string
		for _, b := range books {
			got = append(got, b.Title)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("candidates for %q = %q, want %q", query, got, want)
		}
	}
}
