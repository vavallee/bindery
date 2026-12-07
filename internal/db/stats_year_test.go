package db

import (
	"fmt"
	"testing"
)

func (f *statsFixture) year(userID int64, year int, hardcover bool) *YearCollection {
	f.t.Helper()
	base := f.collect(userID, CollectionStatsOptions{HardcoverTotals: hardcover})
	got, err := f.stats.YearStats(f.ctx, userID, year, base.Series)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

func (f *statsFixture) setImage(bookID int64, url string) {
	f.t.Helper()
	if _, err := f.database.ExecContext(f.ctx, "UPDATE books SET image_url = ? WHERE id = ?", url, bookID); err != nil {
		f.t.Fatal(err)
	}
}

// TestYearStats_Boundaries pins the UTC year edges in each stored layout: the
// last second of a year is that year's, the first second of the next is not.
func TestYearStats_Boundaries(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)
	for _, ts := range []string{
		"2025-12-31 23:59:59",
		"2025-12-31T23:59:59Z",
		"2026-01-01 00:00:00",
		"2026-01-01T00:00:00Z",
		"2026-01-01 00:00:00.5 +0000 UTC",
		"2026-12-31 23:59:59",
		"2027-01-01 00:00:00",
	} {
		f.file(f.book(a.ID, imported), "ebook", ts)
	}
	for year, want := range map[int]int{2025: 2, 2026: 4, 2027: 1} {
		got := f.year(0, year, false)
		if got.Acquired != want {
			t.Errorf("%d acquired %d, want %d", year, got.Acquired, want)
		}
	}
	y := f.year(0, 2026, false)
	if y.ByMonth[0].Month != "2026-01" || y.ByMonth[0].Count != 3 || y.ByMonth[11].Count != 1 {
		t.Errorf("by month %+v, want 3 in January and 1 in December", y.ByMonth)
	}
	if len(y.ByMonth) != 12 {
		t.Fatalf("by month has %d entries, want 12", len(y.ByMonth))
	}
	if y.FirstYear != 2025 {
		t.Errorf("first year %d, want 2025", y.FirstYear)
	}
	// Before the first acquisition: an empty block with every month present.
	if early := f.year(0, 1999, false); early.Acquired != 0 || early.FirstYear != 2025 || len(early.ByMonth) != 12 || early.Covers == nil {
		t.Errorf("1999 %+v, want an empty block that still names the first year", early)
	}
}

// TestYearStats_FirstFileDatesTheBook: a book first acquired in an earlier
// year that gains a file this year is not this year's acquisition, and its
// new format does not count either. A book that gained both formats in the
// year is acquired once and counts under each format.
func TestYearStats_FirstFileDatesTheBook(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)
	old := f.book(a.ID, imported)
	f.file(old, "ebook", "2025-06-01 10:00:00")
	f.file(old, "audiobook", "2026-03-01 10:00:00")
	both := f.book(a.ID, imported)
	f.file(both, "ebook", "2026-02-01 10:00:00")
	f.file(both, "audiobook", "2026-05-01 10:00:00")
	// Its audiobook comes the next year: only the ebook counts in 2026.
	later := f.book(a.ID, imported)
	f.file(later, "ebook", "2026-04-01 10:00:00")
	f.file(later, "audiobook", "2027-01-02 10:00:00")
	// Excluded and skipped books never count.
	f.file(f.book(a.ID, with(imported, func(b *statsBook) { b.excluded = true })), "ebook", "2026-04-01 10:00:00")
	f.file(f.book(a.ID, statsBook{status: "skipped"}), "ebook", "2026-04-01 10:00:00")

	got := f.year(0, 2026, false)
	if got.Acquired != 2 {
		t.Errorf("acquired %d, want 2", got.Acquired)
	}
	if got.ByFormat != (YearFormats{Ebook: 2, Audiobook: 1}) {
		t.Errorf("by format %+v, want ebook 2 audiobook 1", got.ByFormat)
	}
	if prev := f.year(0, 2025, false); prev.Acquired != 1 || prev.ByFormat != (YearFormats{Ebook: 1}) {
		t.Errorf("2025 %+v, want one ebook", prev)
	}
}

func TestYearStats_AuthorsCoversAndSeries(t *testing.T) {
	f := newStatsFixture(t)
	// Six authors with 6..1 books in 2026: the top five, most first.
	for i := 6; i >= 1; i-- {
		a := f.author(fmt.Sprintf("Author%d", i), true, 0)
		for j := 0; j < i; j++ {
			id := f.book(a.ID, imported)
			f.file(id, "ebook", fmt.Sprintf("2026-%02d-10 10:00:00", (j%12)+1))
			if i == 6 {
				f.setImage(id, fmt.Sprintf("https://covers.example/%d.jpg", j))
			}
		}
	}
	got := f.year(0, 2026, false)
	if got.Acquired != 21 {
		t.Fatalf("acquired %d, want 21", got.Acquired)
	}
	if len(got.TopAuthors) != 5 || got.TopAuthors[0].Name != "Author6" || got.TopAuthors[0].Count != 6 || got.TopAuthors[4].Name != "Author2" {
		t.Errorf("top authors %+v", got.TopAuthors)
	}
	// Six books have a cover; the rest are skipped. Oldest first.
	if len(got.Covers) != 6 || got.Covers[0].ImageURL != "https://covers.example/0.jpg" || got.Covers[5].ImageURL != "https://covers.example/5.jpg" {
		t.Errorf("covers %+v", got.Covers)
	}

	s := newStatsFixture(t)
	a := s.author("S", true, 0)
	// Done2026: last owned book first acquired in 2026.
	done := s.newSeries("Done2026")
	b1 := s.book(a.ID, imported)
	s.file(b1, "ebook", "2025-03-01 10:00:00")
	b2 := s.book(a.ID, imported)
	s.file(b2, "ebook", "2026-07-01 10:00:00")
	s.link(done, b1, "1")
	s.link(done, b2, "2")
	// Done2025: complete before the year.
	early := s.newSeries("Done2025")
	b3 := s.book(a.ID, imported)
	s.file(b3, "ebook", "2025-04-01 10:00:00")
	s.link(early, b3, "1")
	// Open: one book still wanted.
	open := s.newSeries("Open")
	b4 := s.book(a.ID, imported)
	s.file(b4, "ebook", "2026-08-01 10:00:00")
	s.link(open, b4, "1")
	s.link(open, s.book(a.ID, wanted), "2")
	// Done2027: its last book arrives the next year.
	next := s.newSeries("Done2027")
	b5 := s.book(a.ID, imported)
	s.file(b5, "ebook", "2026-09-01 10:00:00")
	b6 := s.book(a.ID, imported)
	s.file(b6, "ebook", "2027-01-05 10:00:00")
	s.link(next, b5, "1")
	s.link(next, b6, "2")

	y := s.year(0, 2026, false)
	if y.SeriesCompleted.Count != 1 || len(y.SeriesCompleted.Series) != 1 || y.SeriesCompleted.Series[0].Title != "Done2026" {
		t.Errorf("2026 completed %+v, want Done2026 only", y.SeriesCompleted)
	}
	if y5 := s.year(0, 2025, false); y5.SeriesCompleted.Count != 1 || y5.SeriesCompleted.Series[0].Title != "Done2025" {
		t.Errorf("2025 completed %+v, want Done2025 only", y5.SeriesCompleted)
	}
	// With Hardcover totals on, a linked count above the local rows leaves
	// Done2026 incomplete, as the Series page would.
	s.hardcoverCount(done, 3)
	if y := s.year(0, 2026, true); y.SeriesCompleted.Count != 0 {
		t.Errorf("hardcover on: completed %+v, want none", y.SeriesCompleted)
	}
}

func TestYearStats_Scoped(t *testing.T) {
	f := newStatsFixture(t)
	users := NewUserRepo(f.database)
	alice, err := users.Create(f.ctx, "alice", "h")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := users.Create(f.ctx, "bob", "h")
	if err != nil {
		t.Fatal(err)
	}
	shared := f.author("Shared", true, 0)
	bobA := f.author("Bob", true, bob.ID)
	for _, owner := range []int64{0, alice.ID, bob.ID} {
		f.file(f.book(shared.ID, with(imported, func(b *statsBook) { b.owner = owner })), "ebook", "2026-02-01 10:00:00")
	}
	f.file(f.book(bobA.ID, with(imported, func(b *statsBook) { b.owner = bob.ID })), "audiobook", "2024-02-01 10:00:00")

	al := f.year(alice.ID, 2026, false)
	if al.Acquired != 2 || len(al.TopAuthors) != 1 || al.TopAuthors[0].Count != 2 || al.FirstYear != 2026 {
		t.Errorf("alice %+v, want 2 by Shared from 2026", al)
	}
	all := f.year(0, 2026, false)
	if all.Acquired != 3 || all.FirstYear != 2024 {
		t.Errorf("unscoped acquired %d first year %d, want 3 and 2024", all.Acquired, all.FirstYear)
	}
}

func TestYearStats_EmptyYear(t *testing.T) {
	f := newStatsFixture(t)
	got := f.year(0, 2026, false)
	if got.Acquired != 0 || got.FirstYear != 0 || len(got.ByMonth) != 12 || got.TopAuthors == nil || got.Covers == nil || got.SeriesCompleted.Series == nil {
		t.Errorf("empty year %+v, want zeros and empty lists", got)
	}
}
