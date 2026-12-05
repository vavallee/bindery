package db

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// TestBookListSortOrders drives ListPageFiltered through every whitelisted
// sort key and checks the resulting order, so a typo in bookSortOrder shows
// up as a wrong page rather than only as a coverage gap.
func TestBookListSortOrders(t *testing.T) {
	t.Parallel()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	authors := NewAuthorRepo(database)
	books := NewBookRepo(database)

	zed := &models.Author{ForeignID: "OL-SORT-Z", Name: "Zed Zulu", SortName: "Zulu, Zed", MetadataProvider: "openlibrary"}
	amy := &models.Author{ForeignID: "OL-SORT-A", Name: "Amy Alpha", SortName: "Alpha, Amy", MetadataProvider: "openlibrary"}
	for _, a := range []*models.Author{zed, amy} {
		if err := authors.Create(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(authorID int64, fid, title, media, status, release string) {
		t.Helper()
		b := &models.Book{ForeignID: fid, AuthorID: authorID, Title: title, SortTitle: title, Status: status,
			MediaType: media, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		if _, err := database.ExecContext(ctx, `UPDATE books SET release_date = ? WHERE id = ?`, release, b.ID); err != nil {
			t.Fatal(err)
		}
	}
	// Inserted Cherry, Apple, Banana: neither added-* order matches a title
	// order, so a sort that falls through to the default cannot pass (#4211).
	mk(amy.ID, "OL-SORT-3", "Cherry", models.MediaTypeEbook, models.BookStatusImported, "2002-01-01")
	mk(zed.ID, "OL-SORT-1", "Apple", models.MediaTypeAudiobook, models.BookStatusWanted, "2001-01-01")
	mk(amy.ID, "OL-SORT-2", "Banana", models.MediaTypeEbook, models.BookStatusSkipped, "2003-01-01")
	// The same insertion order inside one second, as a bulk import writes it.
	// RFC3339Nano drops trailing zeros, so as text the whole second (Cherry)
	// sorts after its own fractions and a created_at sort would read
	// Apple, Banana, Cherry. The added-* sorts must follow books.id instead.
	for fid, ts := range map[string]string{"OL-SORT-3": "2024-01-01T00:00:00Z", "OL-SORT-1": "2024-01-01T00:00:00.1Z", "OL-SORT-2": "2024-01-01T00:00:00.25Z"} {
		if _, err := database.ExecContext(ctx, `UPDATE books SET created_at = ? WHERE foreign_id = ?`, ts, fid); err != nil {
			t.Fatal(err)
		}
	}
	// Apple stays unrated, so it sorts last in both rating orders.
	for fid, rating := range map[string]float64{"OL-SORT-2": 4.5, "OL-SORT-3": 3.2} {
		if _, err := database.ExecContext(ctx, `UPDATE books SET average_rating = ?, ratings_count = 10 WHERE foreign_id = ?`, rating, fid); err != nil {
			t.Fatal(err)
		}
	}

	cases := map[string][]string{
		"":            {"Apple", "Banana", "Cherry"},
		"title-za":    {"Cherry", "Banana", "Apple"},
		"date-new":    {"Banana", "Cherry", "Apple"},
		"date-old":    {"Apple", "Cherry", "Banana"},
		"author-az":   {"Banana", "Cherry", "Apple"},
		"author-za":   {"Apple", "Banana", "Cherry"},
		"type-az":     {"Apple", "Banana", "Cherry"},
		"type-za":     {"Banana", "Cherry", "Apple"},
		"status-az":   {"Cherry", "Banana", "Apple"},
		"status-za":   {"Apple", "Banana", "Cherry"},
		"rating-asc":  {"Cherry", "Banana", "Apple"},
		"rating-desc": {"Banana", "Cherry", "Apple"},
		"added-new":   {"Banana", "Apple", "Cherry"},
		"added-old":   {"Cherry", "Apple", "Banana"},
		"bogus":       {"Apple", "Banana", "Cherry"},
	}
	for sort, want := range cases {
		got, total, err := books.ListPageFiltered(ctx, BookListFilter{Sort: sort}, 10, 0)
		if err != nil || total != 3 {
			t.Fatalf("sort %q: total=%d err=%v", sort, total, err)
		}
		for i := range want {
			if got[i].Title != want[i] {
				var titles []string
				for _, b := range got {
					titles = append(titles, b.Title)
				}
				t.Errorf("sort %q = %v, want %v", sort, titles, want)
				break
			}
		}
	}
}
