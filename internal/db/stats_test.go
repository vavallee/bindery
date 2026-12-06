package db

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

type statsFixture struct {
	t        *testing.T
	ctx      context.Context
	database *sql.DB
	authors  *AuthorRepo
	books    *BookRepo
	series   *SeriesRepo
	stats    *StatsRepo
	n        int
}

func newStatsFixture(t *testing.T) *statsFixture {
	t.Helper()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return &statsFixture{t: t, ctx: context.Background(), database: database,
		authors: NewAuthorRepo(database), books: NewBookRepo(database), series: NewSeriesRepo(database),
		stats: NewStatsRepo(database)}
}

func (f *statsFixture) author(name string, monitored bool, owner int64) *models.Author {
	f.t.Helper()
	a := &models.Author{ForeignID: "OL-" + name, Name: name, SortName: name, Monitored: monitored}
	var err error
	if owner != 0 {
		err = f.authors.CreateForUser(f.ctx, a, owner)
	} else {
		err = f.authors.Create(f.ctx, a)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

type statsBook struct {
	title     string
	status    string
	monitored bool
	excluded  bool
	owner     int64
	media     string
}

func (f *statsFixture) book(authorID int64, b statsBook) int64 {
	f.t.Helper()
	f.n++
	media := b.media
	if media == "" {
		media = models.MediaTypeEbook
	}
	title := b.title
	if title == "" {
		title = fmt.Sprintf("Book %d", f.n)
	}
	m := &models.Book{ForeignID: fmt.Sprintf("OL-B%d", f.n), AuthorID: authorID, Title: title, SortTitle: title,
		Status: b.status, Monitored: b.monitored, MediaType: media, Genres: []string{},
		MetadataProvider: "openlibrary", OwnerUserID: b.owner}
	if err := f.books.Create(f.ctx, m); err != nil {
		f.t.Fatal(err)
	}
	if b.excluded {
		if _, err := f.database.ExecContext(f.ctx, "UPDATE books SET excluded = 1 WHERE id = ?", m.ID); err != nil {
			f.t.Fatal(err)
		}
	}
	return m.ID
}

func (f *statsFixture) file(bookID int64, format, createdAt string) {
	f.t.Helper()
	f.n++
	if createdAt == "" {
		createdAt = "2026-11-10 12:00:00"
	}
	if _, err := f.database.ExecContext(f.ctx,
		`INSERT INTO book_files (book_id, format, path, created_at) VALUES (?, ?, ?, ?)`,
		bookID, format, fmt.Sprintf("/lib/%d-%d.%s", bookID, f.n, format), createdAt); err != nil {
		f.t.Fatal(err)
	}
}

func (f *statsFixture) newSeries(title string) int64 {
	f.t.Helper()
	s := &models.Series{ForeignID: "S-" + title, Title: title}
	if err := f.series.Create(f.ctx, s); err != nil {
		f.t.Fatal(err)
	}
	return s.ID
}

func (f *statsFixture) link(seriesID, bookID int64, pos string) {
	f.t.Helper()
	if err := f.series.LinkBook(f.ctx, seriesID, bookID, pos, true); err != nil {
		f.t.Fatal(err)
	}
}

func (f *statsFixture) collect(userID int64, opts CollectionStatsOptions) *CollectionStats {
	f.t.Helper()
	if opts.Now.IsZero() {
		opts.Now = time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	}
	got, err := f.stats.CollectionStats(f.ctx, userID, opts)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

var (
	imported = statsBook{status: models.BookStatusImported, monitored: true}
	wanted   = statsBook{status: models.BookStatusWanted, monitored: true}
)

func with(b statsBook, mod func(*statsBook)) statsBook { mod(&b); return b }

// TestCollectionStats_TotalsAndFormats pins every headline figure against the
// rules the list pages use: In Library is InLibraryPredicate, so a dual format
// book with only its ebook on disk is in the library and, like on the Wanted
// page, still wanted; a skipped book with a file is neither; excluded books
// count nowhere.
func TestCollectionStats_TotalsAndFormats(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("Monitored", true, 0)
	f.author("Unmonitored", false, 0)

	f.file(f.book(a.ID, imported), "ebook", "")
	f.file(f.book(a.ID, with(imported, func(b *statsBook) { b.media = models.MediaTypeAudiobook })), "audiobook", "")
	both := f.book(a.ID, with(imported, func(b *statsBook) { b.media = models.MediaTypeBoth }))
	f.file(both, "ebook", "")
	f.file(both, "audiobook", "")
	partial := f.book(a.ID, with(wanted, func(b *statsBook) { b.media = models.MediaTypeBoth }))
	f.file(partial, "ebook", "")
	f.book(a.ID, wanted)
	f.book(a.ID, with(wanted, func(b *statsBook) { b.monitored = false }))
	f.file(f.book(a.ID, statsBook{status: models.BookStatusSkipped, monitored: true}), "ebook", "")
	f.file(f.book(a.ID, with(imported, func(b *statsBook) { b.excluded = true })), "ebook", "")
	f.book(a.ID, with(wanted, func(b *statsBook) { b.excluded = true }))

	got := f.collect(0, CollectionStatsOptions{})
	wantTotals := CollectionTotals{Authors: 2, MonitoredAuthors: 1, BooksInLibrary: 4, Wanted: 2}
	if got.Totals != wantTotals {
		t.Errorf("totals = %+v, want %+v", got.Totals, wantTotals)
	}
	wantFormats := CollectionFormats{Ebook: 2, Audiobook: 1, Both: 1}
	if got.Formats != wantFormats {
		t.Errorf("formats = %+v, want %+v", got.Formats, wantFormats)
	}
	if len(got.Authors) != 1 || got.Authors[0].Owned != 4 || got.Authors[0].Total != 7 {
		t.Errorf("authors = %+v, want Monitored with 4 of 7", got.Authors)
	}
}

// TestCollectionStats_TilesMatchTheirLists keeps each tile equal to the list
// it links to: In Library to the Books page's In Library filter, Wanted to
// the Wanted page, Authors to the Authors list, for each scope.
func TestCollectionStats_TilesMatchTheirLists(t *testing.T) {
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
	own := f.author("Alice Own", false, alice.ID)
	f.author("Bob Own", true, bob.ID)
	for _, owner := range []int64{0, alice.ID, bob.ID} {
		for _, aid := range []int64{shared.ID, own.ID} {
			f.file(f.book(aid, with(imported, func(b *statsBook) { b.owner = owner })), "ebook", "")
			f.file(f.book(aid, with(wanted, func(b *statsBook) { b.owner = owner; b.media = models.MediaTypeBoth })), "audiobook", "")
			f.book(aid, with(wanted, func(b *statsBook) { b.owner = owner }))
			f.book(aid, with(wanted, func(b *statsBook) { b.owner = owner; b.monitored = false }))
			f.book(aid, with(imported, func(b *statsBook) { b.owner = owner; b.excluded = true }))
		}
	}
	for _, scope := range []int64{0, alice.ID} {
		got := f.collect(scope, CollectionStatsOptions{})
		_, inLib, err := f.books.ListPageFiltered(f.ctx, BookListFilter{UserID: scope, Status: models.BookStatusImported}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, want, err := f.books.ListPageFiltered(f.ctx, BookListFilter{UserID: scope, Status: models.BookStatusWanted}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, authors, err := f.authors.ListPageFiltered(f.ctx, AuthorListFilter{UserID: scope}, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got.Totals.BooksInLibrary != inLib || got.Totals.Wanted != want || got.Totals.Authors != authors {
			t.Errorf("scope %d: tiles in library %d wanted %d authors %d, lists %d %d %d",
				scope, got.Totals.BooksInLibrary, got.Totals.Wanted, got.Totals.Authors, inLib, want, authors)
		}
		if inLib == 0 || want == 0 || authors == 0 {
			t.Errorf("scope %d: fixture produced an empty list", scope)
		}
	}
}

// TestCollectionStats_Growth dates a book by its first file, in UTC calendar
// months, with every month of the window present and the oldest first.
func TestCollectionStats_Growth(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)
	add := func(b statsBook, at ...string) {
		id := f.book(a.ID, b)
		for _, ts := range at {
			f.file(id, "ebook", ts)
		}
	}
	add(imported, "2026-11-01 00:00:00")
	add(imported, "2026-10-31 23:59:59")
	// Go's time layout, as older versions stored it, at the window's first month.
	add(imported, "2024-12-01 00:00:00.5 +0000 UTC")
	// One month before the window.
	add(imported, "2024-11-30 23:59:59")
	// Two files: only the first dates the book.
	add(imported, "2026-03-02T10:00:00Z", "2026-11-05 10:00:00")
	// Excluded and skipped books do not count.
	add(with(imported, func(b *statsBook) { b.excluded = true }), "2026-11-02 10:00:00")
	add(statsBook{status: models.BookStatusSkipped}, "2026-11-02 10:00:00")
	// books.created_at is not acquisition time: a wanted row with no file is
	// not growth even though it was inserted this month.
	f.book(a.ID, wanted)

	got := f.collect(0, CollectionStatsOptions{})
	if len(got.Growth) != 24 {
		t.Fatalf("growth has %d months, want 24", len(got.Growth))
	}
	if got.Growth[0].Month != "2024-12" || got.Growth[23].Month != "2026-11" {
		t.Fatalf("window %s..%s, want 2024-12..2026-11", got.Growth[0].Month, got.Growth[23].Month)
	}
	want := map[string]int{"2024-12": 1, "2026-03": 1, "2026-10": 1, "2026-11": 1}
	for _, m := range got.Growth {
		if m.Count != want[m.Month] {
			t.Errorf("%s = %d, want %d", m.Month, m.Count, want[m.Month])
		}
	}
}

func (f *statsFixture) hardcoverCount(seriesID int64, n int) {
	f.t.Helper()
	if _, err := f.database.ExecContext(f.ctx,
		`INSERT INTO series_hardcover_links (series_id, hardcover_series_id, hardcover_book_count) VALUES (?, ?, ?)`,
		seriesID, fmt.Sprintf("hc-%d", seriesID), n); err != nil {
		f.t.Fatal(err)
	}
}

func seriesByTitle(s CollectionSeries, title string) *SeriesProgress {
	for i := range s.NearlyComplete {
		if s.NearlyComplete[i].Title == title {
			return &s.NearlyComplete[i]
		}
	}
	return nil
}

// TestCollectionStats_Series pins completeness under the Series page rule,
// excluded books out of the total, a series with nothing owned left out, and
// the nearly complete order (fewest missing, then the longer series).
func TestCollectionStats_Series(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)
	owned := func() int64 { id := f.book(a.ID, imported); f.file(id, "ebook", ""); return id }

	complete := f.newSeries("Complete")
	f.link(complete, owned(), "1")
	f.link(complete, owned(), "2")
	f.link(complete, f.book(a.ID, with(wanted, func(b *statsBook) { b.excluded = true })), "3")

	one := f.newSeries("One Missing Short")
	f.link(one, owned(), "1")
	f.link(one, f.book(a.ID, wanted), "2")

	long := f.newSeries("One Missing Long")
	partial := f.book(a.ID, with(wanted, func(b *statsBook) { b.media = models.MediaTypeBoth }))
	f.file(partial, "ebook", "")
	f.link(long, partial, "1")
	f.link(long, owned(), "2")
	f.link(long, owned(), "3")
	f.link(long, f.book(a.ID, wanted), "4")

	two := f.newSeries("Two Missing")
	f.link(two, owned(), "1")
	f.link(two, f.book(a.ID, wanted), "2")
	f.link(two, f.book(a.ID, wanted), "3")

	none := f.newSeries("Nothing Owned")
	f.link(none, f.book(a.ID, wanted), "1")

	got := f.collect(0, CollectionStatsOptions{})
	if got.Series.Complete != 1 || got.Totals.SeriesTracked != 5 {
		t.Fatalf("complete %d of %d tracked, want 1 of 5", got.Series.Complete, got.Totals.SeriesTracked)
	}
	var order []string
	for _, s := range got.Series.NearlyComplete {
		order = append(order, fmt.Sprintf("%s %d/%d -%d", s.Title, s.Owned, s.Total, s.Missing))
	}
	// The partly owned dual format book is owned (#4217).
	want := []string{"One Missing Long 3/4 -1", "One Missing Short 1/2 -1", "Two Missing 1/3 -2"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("nearly complete = %v, want %v", order, want)
	}
}

// TestCollectionStats_SeriesHardcoverTotals uses a linked Hardcover count only
// when enhanced Hardcover is on, as the Series page does.
func TestCollectionStats_SeriesHardcoverTotals(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)
	s := f.newSeries("Linked")
	for i := 1; i <= 2; i++ {
		id := f.book(a.ID, imported)
		f.file(id, "ebook", "")
		f.link(s, id, fmt.Sprint(i))
	}
	f.hardcoverCount(s, 5)

	off := f.collect(0, CollectionStatsOptions{HardcoverTotals: false})
	if off.Series.Complete != 1 || len(off.Series.NearlyComplete) != 0 {
		t.Errorf("hardcover off: complete %d, nearly %+v; want complete from local books", off.Series.Complete, off.Series.NearlyComplete)
	}
	on := f.collect(0, CollectionStatsOptions{HardcoverTotals: true})
	p := seriesByTitle(on.Series, "Linked")
	if on.Series.Complete != 0 || p == nil || p.Owned != 2 || p.Total != 5 || p.Missing != 3 {
		t.Errorf("hardcover on: complete %d, linked %+v; want 2 of 5", on.Series.Complete, p)
	}
}

// TestCollectionStats_SplitEditionPartsAreNotGaps leaves a split edition part
// of a whole the library has (#3048) out of both owned and total, so the
// dashboard does not show a gap the Series page and Fill skip.
func TestCollectionStats_SplitEditionPartsAreNotGaps(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("Sanderson", true, 0)
	s := f.newSeries("The Stormlight Archive")
	whole := f.book(a.ID, with(imported, func(b *statsBook) { b.title = "The Way of Kings" }))
	f.file(whole, "ebook", "")
	f.link(s, whole, "1")
	f.link(s, f.book(a.ID, with(wanted, func(b *statsBook) { b.title = "The Way of Kings, Part 1" })), "1.1")

	parts, err := f.books.ListCoveredSplitEditionParts(f.ctx, 0)
	if err != nil || len(parts) != 1 {
		t.Fatalf("fixture: covered parts %v, %v; want the one part", parts, err)
	}
	got := f.collect(0, CollectionStatsOptions{})
	if got.Series.Complete != 1 || len(got.Series.NearlyComplete) != 0 {
		t.Fatalf("complete %d, nearly %+v; want the series complete", got.Series.Complete, got.Series.NearlyComplete)
	}
}

// TestCollectionStats_Scoped keeps another user's rows out of every figure
// and keeps unowned rows in, while userID 0 sees everything.
func TestCollectionStats_Scoped(t *testing.T) {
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
	s := f.newSeries("Mixed")
	for _, owner := range []int64{0, alice.ID, bob.ID} {
		id := f.book(shared.ID, with(imported, func(b *statsBook) { b.owner = owner }))
		f.file(id, "ebook", "")
		f.link(s, id, fmt.Sprint(owner))
	}
	f.file(f.book(bobA.ID, with(imported, func(b *statsBook) { b.owner = bob.ID })), "audiobook", "")
	f.book(bobA.ID, with(wanted, func(b *statsBook) { b.owner = bob.ID }))

	al := f.collect(alice.ID, CollectionStatsOptions{})
	if al.Totals != (CollectionTotals{Authors: 1, MonitoredAuthors: 1, BooksInLibrary: 2, Wanted: 0, SeriesTracked: 1}) {
		t.Errorf("alice totals %+v", al.Totals)
	}
	if al.Formats != (CollectionFormats{Ebook: 2}) {
		t.Errorf("alice formats %+v", al.Formats)
	}
	if len(al.Authors) != 1 || al.Authors[0].Name != "Shared" || al.Authors[0].Owned != 2 {
		t.Errorf("alice authors %+v", al.Authors)
	}
	if n := al.Growth[len(al.Growth)-1].Count; n != 2 {
		t.Errorf("alice growth this month %d, want 2", n)
	}

	all := f.collect(0, CollectionStatsOptions{})
	if all.Totals != (CollectionTotals{Authors: 2, MonitoredAuthors: 2, BooksInLibrary: 4, Wanted: 1, SeriesTracked: 1}) {
		t.Errorf("unscoped totals %+v", all.Totals)
	}
	if all.Formats != (CollectionFormats{Ebook: 3, Audiobook: 1}) {
		t.Errorf("unscoped formats %+v", all.Formats)
	}
}

// TestCollectionStamp_MovesOnNewFile is the cache's invalidation signal.
func TestCollectionStamp_MovesOnNewFile(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)
	id := f.book(a.ID, wanted)
	before, err := f.stats.CollectionStamp(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.file(id, "ebook", "")
	after, err := f.stats.CollectionStamp(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatalf("stamp %q did not move after a new file", before)
	}
	f.author("Another", true, 0)
	afterAuthor, err := f.stats.CollectionStamp(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterAuthor == after {
		t.Fatalf("stamp %q did not move after a new author", after)
	}
	// An author fold moves books without touching updated_at.
	b := f.author("Fold Target", true, 0)
	beforeFold, _ := f.stats.CollectionStamp(f.ctx)
	if _, err := f.database.ExecContext(f.ctx, "UPDATE books SET author_id = ? WHERE id = ?", b.ID, id); err != nil {
		t.Fatal(err)
	}
	afterFold, _ := f.stats.CollectionStamp(f.ctx)
	if beforeFold == afterFold {
		t.Fatalf("stamp %q did not move after an author fold", beforeFold)
	}
}

// TestCollectionStats_HardcoverEstimateCountsEveryRow mirrors the Series
// page's estimate: the Hardcover count less every listed row, excluded books
// and split edition parts included, so neither shows up as a phantom gap.
func TestCollectionStats_HardcoverEstimateCountsEveryRow(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)

	excl := f.newSeries("With Excluded")
	for i := 1; i <= 4; i++ {
		id := f.book(a.ID, imported)
		f.file(id, "ebook", "")
		f.link(excl, id, fmt.Sprint(i))
	}
	f.link(excl, f.book(a.ID, with(wanted, func(b *statsBook) { b.excluded = true })), "5")
	f.hardcoverCount(excl, 5)

	sa := f.author("Sanderson", true, 0)
	split := f.newSeries("With Split Part")
	whole := f.book(sa.ID, with(imported, func(b *statsBook) { b.title = "The Way of Kings" }))
	f.file(whole, "ebook", "")
	f.link(split, whole, "1")
	f.link(split, f.book(sa.ID, with(wanted, func(b *statsBook) { b.title = "The Way of Kings, Part 1" })), "1.1")
	f.hardcoverCount(split, 2)

	got := f.collect(0, CollectionStatsOptions{HardcoverTotals: true})
	if got.Series.Complete != 2 || len(got.Series.NearlyComplete) != 0 {
		t.Fatalf("complete %d, nearly %+v; want both series complete", got.Series.Complete, got.Series.NearlyComplete)
	}
}

// TestCollectionStats_SeriesCompleteMatchesSeriesPage ports the Series page's
// Complete filter (seriesMissingCounts, enhanced Hardcover off): a series is
// complete when it lists a book and none is a gap, a gap being a book that is
// not in the library, not excluded and not a split edition part. A partly
// owned dual format book is in the library there (#4217), so it is no gap
// here either.
func TestCollectionStats_SeriesCompleteMatchesSeriesPage(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)
	owned := func() int64 { id := f.book(a.ID, imported); f.file(id, "ebook", ""); return id }

	all := f.newSeries("All Imported")
	f.link(all, owned(), "1")
	f.link(all, owned(), "2")

	partial := f.newSeries("Partly Owned Dual")
	f.link(partial, owned(), "1")
	dual := f.book(a.ID, with(wanted, func(b *statsBook) { b.media = models.MediaTypeBoth }))
	f.file(dual, "ebook", "")
	f.link(partial, dual, "2")

	withExcluded := f.newSeries("Imported Plus Excluded")
	f.link(withExcluded, owned(), "1")
	f.link(withExcluded, f.book(a.ID, with(wanted, func(b *statsBook) { b.excluded = true })), "2")

	short := f.newSeries("Wanted Without A File")
	f.link(short, owned(), "1")
	f.link(short, f.book(a.ID, wanted), "2")

	// What /series?filter=complete lists for this fixture.
	seriesPageComplete := []string{"All Imported", "Partly Owned Dual", "Imported Plus Excluded"}

	got := f.collect(0, CollectionStatsOptions{})
	if got.Series.Complete != len(seriesPageComplete) {
		t.Fatalf("complete %d, the Series page lists %d (%v)", got.Series.Complete, len(seriesPageComplete), seriesPageComplete)
	}
	if p := seriesByTitle(got.Series, "Partly Owned Dual"); p != nil {
		t.Fatalf("partly owned series listed as nearly complete: %+v", p)
	}
	p := seriesByTitle(got.Series, "Wanted Without A File")
	if p == nil || p.Owned != 1 || p.Missing != 1 || p.Total != 2 {
		t.Fatalf("series with a fileless wanted book %+v, want 1 of 2 with 1 missing", p)
	}
}

// TestCollectionStats_OnlyExcludedSeriesStaysUnderItsDenominator: a series
// whose only book is excluded is complete on the Series page, so it counts
// as complete here, and it is tracked too, so the tile never reads more
// complete series than it is out of.
func TestCollectionStats_OnlyExcludedSeriesStaysUnderItsDenominator(t *testing.T) {
	f := newStatsFixture(t)
	a := f.author("A", true, 0)
	s := f.newSeries("Only Excluded")
	f.link(s, f.book(a.ID, with(wanted, func(b *statsBook) { b.excluded = true })), "1")

	got := f.collect(0, CollectionStatsOptions{})
	if got.Series.Complete != 1 || got.Totals.SeriesTracked != 1 {
		t.Fatalf("complete %d of %d tracked, want 1 of 1", got.Series.Complete, got.Totals.SeriesTracked)
	}
	if len(got.Series.NearlyComplete) != 0 {
		t.Fatalf("nearly complete %+v, want none", got.Series.NearlyComplete)
	}
}

// TestRecentlyAcquired_OrdersByFirstFile:the recent row is acquisition order,
// so a metadata refresh on an old book does not move it ahead of a newer
// import. Excluded books and other users' books stay out.
func TestRecentlyAcquired_OrdersByFirstFile(t *testing.T) {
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
	a := f.author("A", true, 0)
	old := f.book(a.ID, imported)
	f.file(old, "ebook", "2026-10-01 08:00:00")
	newer := f.book(a.ID, imported)
	f.file(newer, "ebook", "2026-11-20T09:00:00Z")
	mid := f.book(a.ID, with(imported, func(b *statsBook) { b.owner = alice.ID }))
	f.file(mid, "ebook", "2026-11-05 10:00:00.5 +0000 UTC")
	bobs := f.book(a.ID, with(imported, func(b *statsBook) { b.owner = bob.ID }))
	f.file(bobs, "ebook", "2026-11-25 10:00:00")
	excluded := f.book(a.ID, with(imported, func(b *statsBook) { b.excluded = true }))
	f.file(excluded, "ebook", "2026-11-28 10:00:00")
	f.book(a.ID, wanted) // no file: not acquired

	// A metadata refresh on the old book.
	if _, err := f.database.ExecContext(f.ctx, "UPDATE books SET title = 'Refreshed', updated_at = ? WHERE id = ?",
		time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano), old); err != nil {
		t.Fatal(err)
	}

	ids := func(userID int64) []int64 {
		t.Helper()
		got, err := f.stats.RecentlyAcquired(f.ctx, userID, 12)
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, b := range got {
			out = append(out, b.ID)
			if b.Author == nil || b.Author.Name != "A" {
				t.Errorf("book %d author %+v, want A", b.ID, b.Author)
			}
		}
		return out
	}
	if got, want := ids(alice.ID), []int64{newer, mid, old}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("alice recent %v, want %v", got, want)
	}
	if got, want := ids(0), []int64{bobs, newer, mid, old}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("unscoped recent %v, want %v", got, want)
	}
}
