package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// StatsRepo answers the collection dashboard's aggregate questions: how big
// the library is, how it splits by format, when it grew, which series are
// close to complete and which authors it holds most of.
//
// Every figure follows the rules the list pages use, so a dashboard number
// matches the page it links to:
//
//   - "in the library" is InLibraryPredicate, the Books page's In Library
//     filter, so a dual format book with one format on disk counts and a
//     skipped book never does;
//   - "wanted" is the Wanted page's rule (status wanted and monitored, see
//     BookRepo.ListPageFiltered), which keeps a partly owned dual format book
//     on the list until its second format arrives;
//   - excluded books count nowhere;
//   - userID 0 is unscoped, otherwise the caller's own rows and unowned ones,
//     as QueryScopeForIncludingNull scopes the lists. series, series_books and
//     book_files carry no owner and are scoped through their book.
type StatsRepo struct {
	db    *sql.DB
	books *BookRepo
}

// NewStatsRepo builds a StatsRepo over database.
func NewStatsRepo(database *sql.DB) *StatsRepo {
	return &StatsRepo{db: database, books: NewBookRepo(database)}
}

// CollectionStatsOptions tunes what CollectionStats counts.
type CollectionStatsOptions struct {
	// HardcoverTotals lets a linked Hardcover series' book count raise a
	// series' total, as the Series page does when enhanced Hardcover is on.
	// Off, a series' total is the books the library lists in it.
	HardcoverTotals bool
	// Months is how many calendar months the growth series covers, ending
	// with the current one. 0 means 24.
	Months int
	// TopSeries and TopAuthors cap those two lists. 0 means 10.
	TopSeries  int
	TopAuthors int
	// Now is the clock for the growth window; zero means time.Now.
	Now time.Time
}

// CollectionTotals is the headline row of the dashboard.
type CollectionTotals struct {
	Authors          int `json:"authors"`
	MonitoredAuthors int `json:"monitoredAuthors"`
	BooksInLibrary   int `json:"booksInLibrary"`
	Wanted           int `json:"wanted"`
	// SeriesTracked is every series that lists a book the caller can see,
	// the series the Series page lists. Series.Complete is a subset of it.
	SeriesTracked int `json:"seriesTracked"`
}

// CollectionFormats splits the books in the library by the formats they have
// on disk. The three are exclusive: Ebook is ebook only, Audiobook audiobook
// only, Both has a file of each. A book the library holds with no tracked
// file (a legacy imported row) is in none of them.
type CollectionFormats struct {
	Ebook     int `json:"ebook"`
	Audiobook int `json:"audiobook"`
	Both      int `json:"both"`
}

// MonthCount is how many books arrived in one calendar month (UTC, "YYYY-MM").
type MonthCount struct {
	Month string `json:"month"`
	Count int    `json:"count"`
}

// SeriesProgress is one series and how much of it the library holds.
type SeriesProgress struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Owned    int    `json:"owned"`
	Total    int    `json:"total"`
	Missing  int    `json:"missing"`
	CoverURL string `json:"coverUrl"`
}

// CollectionSeries is the series section: how many are complete and the ones
// closest to it.
type CollectionSeries struct {
	Complete       int              `json:"complete"`
	NearlyComplete []SeriesProgress `json:"nearlyComplete"`
	// complete is every complete series with its owned books, kept (not
	// serialised) so YearStats can date each completion without walking
	// the series again.
	complete []completeSeries
}

// completeSeries is one complete series and the books it owns.
type completeSeries struct {
	id       int64
	title    string
	ownedIDs []int64
}

// AuthorProgress is one author and how many of their books the library holds.
type AuthorProgress struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Owned    int    `json:"owned"`
	Total    int    `json:"total"`
	ImageURL string `json:"imageUrl"`
}

// CollectionStats is everything the dashboard shows apart from the recently
// added row, which comes from StatsRepo.RecentlyAcquired.
type CollectionStats struct {
	Totals  CollectionTotals  `json:"totals"`
	Formats CollectionFormats `json:"formats"`
	Growth  []MonthCount      `json:"growth"`
	Series  CollectionSeries  `json:"series"`
	Authors []AuthorProgress  `json:"authors"`
}

// statsScope returns the owner predicate for alias ("" when unscoped) and its
// bind argument. It is QueryScopeForIncludingNull's predicate in a form that
// can be repeated inside one statement.
func statsScope(alias string, userID int64) (string, []any) {
	if userID == 0 {
		return "", nil
	}
	return " AND (" + alias + ".owner_user_id = ? OR " + alias + ".owner_user_id IS NULL)", []any{userID}
}

// CollectionStats computes the dashboard figures for userID. The queries run
// one after another on the single connection, each closing its rows first.
func (r *StatsRepo) CollectionStats(ctx context.Context, userID int64, opts CollectionStatsOptions) (*CollectionStats, error) {
	if opts.Months <= 0 {
		opts.Months = 24
	}
	if opts.TopSeries <= 0 {
		opts.TopSeries = 10
	}
	if opts.TopAuthors <= 0 {
		opts.TopAuthors = 10
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	out := &CollectionStats{}
	var err error
	if err = r.bookTotals(ctx, userID, &out.Totals); err != nil {
		return nil, err
	}
	if err = r.authorTotals(ctx, userID, &out.Totals); err != nil {
		return nil, err
	}
	if out.Formats, err = r.formats(ctx, userID); err != nil {
		return nil, err
	}
	if out.Growth, err = r.growth(ctx, userID, opts.Months, opts.Now); err != nil {
		return nil, err
	}
	if out.Series, out.Totals.SeriesTracked, err = r.series(ctx, userID, opts); err != nil {
		return nil, err
	}
	if out.Authors, err = r.topAuthors(ctx, userID, opts.TopAuthors); err != nil {
		return nil, err
	}
	return out, nil
}

// CollectionStamp is a cheap fingerprint of the tables the dashboard reads.
// It covers:
//
//   - books: count, latest updated_at, and TOTAL(author_id) as a checksum of
//     which author each book belongs to;
//   - authors: count and latest updated_at;
//   - book_files: count and highest id (BookFileRepo.Fingerprint);
//   - series_books: count, and series_hardcover_links: the sum of the linked
//     book counts.
//
// A cache keyed on it rebuilds after an import, a new or removed book or
// author, an exclusion, a status change, a series link or a refreshed
// Hardcover count. An author fold rewrites books.author_id without touching
// updated_at; the author_id checksum catches that in all but contrived
// cases. Edits it still cannot see (a series renamed, a position changed)
// are bounded by the cache's 2 minute TTL.
func (r *StatsRepo) CollectionStamp(ctx context.Context) (string, error) {
	var stamp string
	if err := r.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) || ':' || COALESCE(MAX(updated_at), '') || ':' || TOTAL(author_id) FROM books)
		|| '|' || (SELECT COUNT(*) || ':' || COALESCE(MAX(updated_at), '') FROM authors)
		|| '|' || (SELECT COUNT(*) FROM series_books)
		|| '|' || (SELECT TOTAL(hardcover_book_count) FROM series_hardcover_links)`).Scan(&stamp); err != nil {
		return "", fmt.Errorf("collection stamp: %w", err)
	}
	n, maxID, err := r.books.files.Fingerprint(ctx)
	if err != nil {
		return "", err
	}
	return stamp + "|" + strconv.FormatInt(n, 10) + ":" + strconv.FormatInt(maxID, 10), nil
}

func statsBookTotalsQuery(userID int64) (string, []any) {
	scope, args := statsScope("books", userID)
	//nolint:gosec // built from static fragments; the only value is bound
	return `SELECT
		COALESCE(SUM(CASE WHEN ` + InLibraryPredicate("books", "") + ` THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN books.status = 'wanted' AND books.monitored = 1 THEN 1 ELSE 0 END), 0)
		FROM books WHERE books.excluded = 0` + scope, args
}

func (r *StatsRepo) bookTotals(ctx context.Context, userID int64, t *CollectionTotals) error {
	q, args := statsBookTotalsQuery(userID)
	if err := r.db.QueryRowContext(ctx, q, args...).Scan(&t.BooksInLibrary, &t.Wanted); err != nil {
		return fmt.Errorf("collection book totals: %w", err)
	}
	return nil
}

func (r *StatsRepo) authorTotals(ctx context.Context, userID int64, t *CollectionTotals) error {
	scope, args := statsScope("authors", userID)
	q := `SELECT COUNT(*), COALESCE(SUM(CASE WHEN authors.monitored = 1 THEN 1 ELSE 0 END), 0)
		FROM authors WHERE 1 = 1` + scope
	if err := r.db.QueryRowContext(ctx, q, args...).Scan(&t.Authors, &t.MonitoredAuthors); err != nil {
		return fmt.Errorf("collection author totals: %w", err)
	}
	return nil
}

func statsFormatsQuery(userID int64) (string, []any) {
	scope, args := statsScope("b", userID)
	// One row per book with a file, then folded into the three buckets. The
	// inner GROUP BY walks idx_book_files_book_id in book order.
	//nolint:gosec // built from static fragments; the only value is bound
	return `SELECT
		COALESCE(SUM(CASE WHEN has_e = 1 AND has_a = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN has_e = 0 AND has_a = 1 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN has_e = 1 AND has_a = 1 THEN 1 ELSE 0 END), 0)
		FROM (
			SELECT MAX(bf.format = 'ebook') AS has_e, MAX(bf.format = 'audiobook') AS has_a
			FROM books b JOIN book_files bf ON bf.book_id = b.id
			WHERE b.excluded = 0 AND ` + InLibraryPredicate("b", "") + scope + `
			GROUP BY b.id
		)`, args
}

func (r *StatsRepo) formats(ctx context.Context, userID int64) (CollectionFormats, error) {
	q, args := statsFormatsQuery(userID)
	var f CollectionFormats
	if err := r.db.QueryRowContext(ctx, q, args...).Scan(&f.Ebook, &f.Audiobook, &f.Both); err != nil {
		return f, fmt.Errorf("collection formats: %w", err)
	}
	return f, nil
}

// growth counts books by the month their first file arrived. books.created_at
// is not used: fetching an author inserts a catalogue row for every book it
// has written, so it dates the catalogue, not the collection. Every layout
// Bindery has stored in book_files.created_at starts with YYYY-MM-DD in UTC,
// so the first seven characters are the month and text order is time order.
func (r *StatsRepo) growth(ctx context.Context, userID int64, months int, now time.Time) ([]MonthCount, error) {
	now = now.UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -(months - 1), 0)
	out := make([]MonthCount, months)
	index := make(map[string]int, months)
	for i := range out {
		m := first.AddDate(0, i, 0).Format("2006-01")
		out[i] = MonthCount{Month: m}
		index[m] = i
	}
	q, args := statsGrowthQuery(userID, first.Format("2006-01"))
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("collection growth: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m string
		var n int
		if err := rows.Scan(&m, &n); err != nil {
			return nil, fmt.Errorf("scan collection growth: %w", err)
		}
		if i, ok := index[m]; ok {
			out[i].Count += n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate collection growth: %w", err)
	}
	return out, nil
}

func statsGrowthQuery(userID int64, fromMonth string) (string, []any) {
	scope, scopeArgs := statsScope("b", userID)
	//nolint:gosec // built from static fragments; values are bound
	return `SELECT substr(first_at, 1, 7) AS month, COUNT(*) FROM (
			SELECT MIN(bf.created_at) AS first_at
			FROM book_files bf JOIN books b ON b.id = bf.book_id
			WHERE b.excluded = 0 AND ` + InLibraryPredicate("b", "") + scope + `
			GROUP BY bf.book_id
		) WHERE first_at >= ? GROUP BY month`, append(append([]any{}, scopeArgs...), fromMonth)
}

type seriesAgg struct {
	id    int64
	title string
	// rows is every visible membership, excluded books and split edition
	// parts included, as the Series page's series.books holds them.
	rows int
	// owned is an imported book; gaps is a book that is not imported, not
	// excluded and not a split edition part.
	owned     int
	gaps      int
	coverPos  float64
	cover     string
	hardcover int
	// ownedIDs are the owned books, for the year recap's "completed this
	// year" rule.
	ownedIDs []int64
}

// series reads every visible series membership and folds it per series in
// Go, so the split edition rule can drop rows the SQL cannot recognise.
//
// The series figures follow the Series page rule (seriesMissingCounts in
// web/src/pages/SeriesPage.tsx), not InLibraryPredicate, so the Series
// complete tile equals what /series?filter=complete lists. Until #4217
// unifies the two, a gap is a book that is not imported, not excluded and
// not a split edition part of a whole the library has (#3048), so a dual
// format book with one format on disk is a gap here while it counts as in
// the library everywhere else on the dashboard. With Hardcover totals on,
// the Hardcover estimate is the linked book count less every listed row
// (excluded and split rows included), and missing is the larger of that and
// the local gaps. total is owned plus missing. A series is complete when it
// lists a book and misses none, as the page's Complete filter decides.
func (r *StatsRepo) series(ctx context.Context, userID int64, opts CollectionStatsOptions) (CollectionSeries, int, error) {
	res := CollectionSeries{NearlyComplete: []SeriesProgress{}}
	aggs, err := r.seriesAggregates(ctx, userID, opts.HardcoverTotals)
	if err != nil {
		return res, 0, err
	}

	tracked := 0
	var near []SeriesProgress
	for _, a := range aggs {
		// Every series that lists a visible book, which is what the Series
		// page lists. Complete counts a subset of these (a series whose only
		// book is excluded is complete there too), so the tile's "of N" is
		// never smaller than its figure.
		if a.rows > 0 {
			tracked++
		}
		missing := a.missing(opts.HardcoverTotals)
		if missing == 0 {
			if a.rows > 0 {
				res.Complete++
				res.complete = append(res.complete, completeSeries{id: a.id, title: a.title, ownedIDs: a.ownedIDs})
			}
			continue
		}
		if a.owned == 0 {
			// Nothing owned yet: not "nearly" complete.
			continue
		}
		total := a.owned + missing
		near = append(near, SeriesProgress{ID: a.id, Title: a.title, Owned: a.owned, Total: total, Missing: missing, CoverURL: a.cover})
	}
	sort.Slice(near, func(i, j int) bool {
		if near[i].Missing != near[j].Missing {
			return near[i].Missing < near[j].Missing
		}
		if near[i].Total != near[j].Total {
			return near[i].Total > near[j].Total
		}
		if ti, tj := strings.ToLower(near[i].Title), strings.ToLower(near[j].Title); ti != tj {
			return ti < tj
		}
		return near[i].ID < near[j].ID
	})
	if len(near) > opts.TopSeries {
		near = near[:opts.TopSeries]
	}
	if near != nil {
		res.NearlyComplete = near
	}
	return res, tracked, nil
}

type seriesBookKey struct{ series, book int64 }

// missing is how many books the series lacks: the local gaps, or with
// Hardcover totals on the larger of those and the Hardcover estimate.
func (a *seriesAgg) missing(hardcoverTotals bool) int {
	if hardcoverTotals {
		return max(a.gaps, a.hardcover-a.rows)
	}
	return a.gaps
}

// seriesAggregates folds every visible series membership into one aggregate
// per series, split edition parts recognised and, with hardcoverTotals, each
// linked Hardcover count applied.
func (r *StatsRepo) seriesAggregates(ctx context.Context, userID int64, hardcoverTotals bool) (map[int64]*seriesAgg, error) {
	parts, err := r.books.ListCoveredSplitEditionParts(ctx, 0)
	if err != nil {
		return nil, err
	}
	split := make(map[seriesBookKey]struct{}, len(parts))
	for _, p := range parts {
		split[seriesBookKey{p.SeriesID, p.BookID}] = struct{}{}
	}
	aggs, err := r.seriesMembership(ctx, userID, split)
	if err != nil {
		return nil, err
	}
	if hardcoverTotals && len(aggs) > 0 {
		if err := r.applyHardcoverCounts(ctx, aggs); err != nil {
			return nil, err
		}
	}
	return aggs, nil
}

// seriesMembership folds the visible series memberships into one aggregate
// per series, skipping split edition parts. Its rows are closed on return,
// before the next query runs on the single connection.
func (r *StatsRepo) seriesMembership(ctx context.Context, userID int64, split map[seriesBookKey]struct{}) (map[int64]*seriesAgg, error) {
	q, args := statsSeriesQuery(userID)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("collection series: %w", err)
	}
	defer rows.Close()
	aggs := map[int64]*seriesAgg{}
	for rows.Next() {
		var sid, bid int64
		var title, pos, img string
		var imported, excluded int
		if err := rows.Scan(&sid, &title, &bid, &pos, &img, &imported, &excluded); err != nil {
			return nil, fmt.Errorf("scan collection series: %w", err)
		}
		a := aggs[sid]
		if a == nil {
			a = &seriesAgg{id: sid, title: title}
			aggs[sid] = a
		}
		if _, isPart := split[seriesBookKey{sid, bid}]; isPart {
			a.rows++
			continue
		}
		a.rows++
		if excluded == 1 {
			continue
		}
		if imported == 0 {
			a.gaps++
			continue
		}
		a.owned++
		a.ownedIDs = append(a.ownedIDs, bid)
		// The cover is the earliest owned volume's.
		if p := seriesPosition(pos); img != "" && (a.cover == "" || p < a.coverPos) {
			a.cover, a.coverPos = img, p
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate collection series: %w", err)
	}
	return aggs, nil
}

// applyHardcoverCounts sets each aggregate's linked Hardcover book count.
func (r *StatsRepo) applyHardcoverCounts(ctx context.Context, aggs map[int64]*seriesAgg) error {
	rows, err := r.db.QueryContext(ctx, `SELECT series_id, hardcover_book_count FROM series_hardcover_links`)
	if err != nil {
		return fmt.Errorf("collection series hardcover counts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sid int64
		var n int
		if err := rows.Scan(&sid, &n); err != nil {
			return fmt.Errorf("scan collection series hardcover count: %w", err)
		}
		if a := aggs[sid]; a != nil {
			a.hardcover = n
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate collection series hardcover counts: %w", err)
	}
	return nil
}

func statsSeriesQuery(userID int64) (string, []any) {
	scope, args := statsScope("b", userID)
	//nolint:gosec // built from static fragments; the only value is bound
	return `SELECT sb.series_id, s.title, sb.book_id, sb.position_in_series, b.image_url,
			CASE WHEN b.status = 'imported' THEN 1 ELSE 0 END, b.excluded
		FROM series_books sb
		JOIN books b ON b.id = sb.book_id
		JOIN series s ON s.id = sb.series_id
		WHERE 1 = 1` + scope, args
}

// seriesPosition reads a position_in_series for ordering; a blank or
// non-numeric position sorts last.
func seriesPosition(pos string) float64 {
	if f, err := strconv.ParseFloat(strings.TrimSpace(pos), 64); err == nil {
		return f
	}
	return 1e9
}

func statsTopAuthorsQuery(userID int64, limit int) (string, []any) {
	bScope, bArgs := statsScope("b", userID)
	aScope, aArgs := statsScope("a", userID)
	args := append(append(append([]any{}, bArgs...), aArgs...), limit)
	//nolint:gosec // built from static fragments; values are bound
	return `SELECT a.id, a.name, a.image_url, owned, total FROM (
			SELECT b.author_id AS author_id,
				SUM(CASE WHEN ` + InLibraryPredicate("b", "") + ` THEN 1 ELSE 0 END) AS owned,
				COUNT(*) AS total
			FROM books b
			WHERE b.excluded = 0` + bScope + `
			GROUP BY b.author_id
		) t JOIN authors a ON a.id = t.author_id
		WHERE owned > 0` + aScope + `
		ORDER BY owned DESC, total DESC, a.name COLLATE NOCASE, a.id
		LIMIT ?`, args
}

func (r *StatsRepo) topAuthors(ctx context.Context, userID int64, limit int) ([]AuthorProgress, error) {
	q, args := statsTopAuthorsQuery(userID, limit)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("collection top authors: %w", err)
	}
	defer rows.Close()
	out := []AuthorProgress{}
	for rows.Next() {
		var a AuthorProgress
		if err := rows.Scan(&a.ID, &a.Name, &a.ImageURL, &a.Owned, &a.Total); err != nil {
			return nil, fmt.Errorf("scan collection top author: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate collection top authors: %w", err)
	}
	return out, nil
}

// statsRecentQuery picks the limit books the library acquired most recently:
// those in the library (InLibraryPredicate), not excluded, ordered by their
// newest book_files.created_at. books.updated_at is not used, because a
// metadata refresh rewrites it and would move an old book to the front. The
// first 19 characters with the T folded to a space put every stored layout
// (RFC3339, Go's time.String, CURRENT_TIMESTAMP) on one comparable form, to
// the second; ties go to the higher book id.
func statsRecentQuery(userID int64, limit int) (string, []any) {
	scope, args := statsScope("b", userID)
	//nolint:gosec // built from static fragments; values are bound
	return `SELECT bf.book_id, MAX(replace(substr(bf.created_at, 1, 19), 'T', ' ')) AS acquired
		FROM book_files bf JOIN books b ON b.id = bf.book_id
		WHERE b.excluded = 0 AND ` + InLibraryPredicate("b", "") + scope + `
		GROUP BY bf.book_id
		ORDER BY acquired DESC, bf.book_id DESC
		LIMIT ?`, append(args, limit)
}

// RecentlyAcquired returns up to limit books in acquisition order, newest
// first, each with the minimal author projection GetByIDs loads. userID 0 is
// unscoped, otherwise the caller's own and unowned books.
func (r *StatsRepo) RecentlyAcquired(ctx context.Context, userID int64, limit int) ([]models.Book, error) {
	if limit <= 0 {
		return []models.Book{}, nil
	}
	ids, err := r.recentIDs(ctx, userID, limit)
	if err != nil {
		return nil, err
	}
	byID, err := r.books.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]models.Book, 0, len(ids))
	for _, id := range ids {
		if b := byID[id]; b != nil {
			out = append(out, *b)
		}
	}
	return out, nil
}

func (r *StatsRepo) recentIDs(ctx context.Context, userID int64, limit int) ([]int64, error) {
	q, args := statsRecentQuery(userID, limit)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("collection recent: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		var acquired sql.NullString
		if err := rows.Scan(&id, &acquired); err != nil {
			return nil, fmt.Errorf("scan collection recent: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate collection recent: %w", err)
	}
	return ids, nil
}
