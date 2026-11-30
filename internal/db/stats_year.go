package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The year recap on the dashboard ("my year in collecting"). Bindery has no
// reading data, so it recaps what the library acquired in one UTC calendar
// year, by the same acquisition rule the growth chart uses: a book is
// acquired when its first book_files row arrived, so a book first acquired
// in an earlier year that gains a file this year is not this year's.

const (
	yearTopAuthors = 5
	yearTopSeries  = 10
	yearCovers     = 24
)

// YearFormats splits a year's acquisitions by the formats whose first file
// arrived that year. A book is acquired once but can count in both: an
// ebook and an audiobook first added in the same year count it under each,
// so Ebook + Audiobook is at least Acquired and the excess is the books that
// gained both formats that year. A format the book already had before the
// year does not count; a format first added after it does not either.
type YearFormats struct {
	Ebook     int `json:"ebook"`
	Audiobook int `json:"audiobook"`
}

// YearAuthor is one of the authors the library acquired most books by.
type YearAuthor struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// YearSeries is one series completed in the year.
type YearSeries struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

// YearSeriesCompleted is how many series were completed in the year and the
// first of them in completion order.
type YearSeriesCompleted struct {
	Count  int          `json:"count"`
	Series []YearSeries `json:"series"`
}

// YearCover is one acquisition's cover for the recap mosaic. ImageURL is the
// stored URL; the handler proxies it.
type YearCover struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	ImageURL string `json:"imageUrl"`
}

// YearCollection is the year block of GET /stats/collection?year=YYYY.
type YearCollection struct {
	Year int `json:"year"`
	// FirstYear is the year of the library's earliest acquisition in the
	// caller's scope, 0 when it has none: the year picker's lower bound.
	FirstYear       int                 `json:"firstYear"`
	Acquired        int                 `json:"acquired"`
	ByFormat        YearFormats         `json:"byFormat"`
	ByMonth         []MonthCount        `json:"byMonth"`
	TopAuthors      []YearAuthor        `json:"topAuthors"`
	SeriesCompleted YearSeriesCompleted `json:"seriesCompleted"`
	Covers          []YearCover         `json:"covers"`
}

// acquiredAtExpr puts every layout Bindery has stored in
// book_files.created_at (RFC3339, Go's time.String, CURRENT_TIMESTAMP) on
// one comparable "YYYY-MM-DD HH:MM:SS" form in UTC, as statsRecentQuery does.
func acquiredAtExpr(col string) string {
	return "replace(substr(" + col + ", 1, 19), 'T', ' ')"
}

// statsYearQuery returns, for every book in the library whose first file
// arrived at or after from, when that was, when each format's first file
// arrived, and the book's author with a flag for whether the caller can see
// that author. The inner GROUP BY walks idx_book_files_book_id; books and
// authors are joined by primary key on the few rows that survive the filter.
func statsYearQuery(userID int64, from string) (string, []any) {
	bScope, bArgs := statsScope("b", userID)
	authorVisible := "a.id IS NOT NULL"
	var aArgs []any
	if userID != 0 {
		authorVisible = "a.id IS NOT NULL AND (a.owner_user_id = ? OR a.owner_user_id IS NULL)"
		aArgs = []any{userID}
	}
	at := acquiredAtExpr("bf.created_at")
	args := append(append(append([]any{}, aArgs...), bArgs...), from)
	//nolint:gosec // built from static fragments; values are bound
	return `SELECT t.book_id, t.first_at, COALESCE(t.first_e, ''), COALESCE(t.first_a, ''),
			bk.title, bk.image_url, bk.author_id, COALESCE(a.name, ''),
			CASE WHEN ` + authorVisible + ` THEN 1 ELSE 0 END
		FROM (
			SELECT bf.book_id AS book_id,
				MIN(` + at + `) AS first_at,
				MIN(CASE WHEN bf.format = 'ebook' THEN ` + at + ` END) AS first_e,
				MIN(CASE WHEN bf.format = 'audiobook' THEN ` + at + ` END) AS first_a
			FROM book_files bf JOIN books b ON b.id = bf.book_id
			WHERE b.excluded = 0 AND ` + InLibraryPredicate("b", "") + bScope + `
			GROUP BY bf.book_id
		) t
		JOIN books bk ON bk.id = t.book_id
		LEFT JOIN authors a ON a.id = bk.author_id
		WHERE t.first_at >= ?
		ORDER BY t.first_at, t.book_id`, args
}

func statsFirstAcquiredQuery(userID int64) (string, []any) {
	scope, args := statsScope("b", userID)
	//nolint:gosec // built from static fragments; the only value is bound
	return `SELECT COALESCE(MIN(` + acquiredAtExpr("bf.created_at") + `), '')
		FROM book_files bf JOIN books b ON b.id = bf.book_id
		WHERE b.excluded = 0 AND ` + InLibraryPredicate("b", "") + scope, args
}

type yearBook struct {
	id                      int64
	firstAt, firstE, firstA string
	title, image            string
	authorID                int64
	authorName              string
	authorVisible           bool
}

// YearStats computes the year recap for userID (0 is unscoped, otherwise
// the caller's own and unowned rows) and calendar year (UTC). series is the
// Series section CollectionStats computed for the same userID and options;
// its complete series are reused rather than walking series_books again,
// which is the most expensive query the dashboard runs.
//
// A series counts as completed in the year when it is complete now (the
// Series page rule, see series, so it agrees with the Series complete tile)
// and the last of its owned books to be acquired was first acquired in that
// year. Owned books with no tracked file have no acquisition time and do not
// move it.
func (r *StatsRepo) YearStats(ctx context.Context, userID int64, year int, series CollectionSeries) (*YearCollection, error) {
	start := fmt.Sprintf("%04d-01-01 00:00:00", year)
	end := fmt.Sprintf("%04d-01-01 00:00:00", year+1)
	out := &YearCollection{
		Year:            year,
		ByMonth:         make([]MonthCount, 12),
		TopAuthors:      []YearAuthor{},
		SeriesCompleted: YearSeriesCompleted{Series: []YearSeries{}},
		Covers:          []YearCover{},
	}
	for i := range out.ByMonth {
		out.ByMonth[i] = MonthCount{Month: fmt.Sprintf("%04d-%02d", year, i+1)}
	}

	var first string
	fq, fargs := statsFirstAcquiredQuery(userID)
	if err := r.db.QueryRowContext(ctx, fq, fargs...).Scan(&first); err != nil {
		return nil, fmt.Errorf("collection first acquired: %w", err)
	}
	if len(first) >= 4 {
		out.FirstYear, _ = strconv.Atoi(first[:4])
	}
	// Nothing can have been acquired before the first acquisition, so a year
	// picker walking back to 1970 costs one MIN query a year, not the scan.
	if out.FirstYear == 0 || year < out.FirstYear {
		return out, nil
	}

	books, err := r.yearBooks(ctx, userID, start)
	if err != nil {
		return nil, err
	}
	// firstAt holds every book first acquired in or after the year; a book
	// not in it was first acquired before the year, or has no file.
	firstAt := make(map[int64]string, len(books))
	authors := map[int64]*YearAuthor{}
	for i := range books {
		b := &books[i]
		firstAt[b.id] = b.firstAt
		if b.firstAt >= end {
			continue
		}
		out.Acquired++
		if b.firstE >= start && b.firstE < end {
			out.ByFormat.Ebook++
		}
		if b.firstA >= start && b.firstA < end {
			out.ByFormat.Audiobook++
		}
		// A layout Bindery does not write is counted, but in no month.
		if m := yearMonth(b.firstAt); m > 0 {
			out.ByMonth[m-1].Count++
		}
		if b.authorVisible {
			a := authors[b.authorID]
			if a == nil {
				a = &YearAuthor{ID: b.authorID, Name: b.authorName}
				authors[b.authorID] = a
			}
			a.Count++
		}
		// books is oldest first, so the mosaic is too.
		if b.image != "" && len(out.Covers) < yearCovers {
			out.Covers = append(out.Covers, YearCover{ID: b.id, Title: b.title, ImageURL: b.image})
		}
	}

	top := make([]YearAuthor, 0, len(authors))
	for _, a := range authors {
		top = append(top, *a)
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Count != top[j].Count {
			return top[i].Count > top[j].Count
		}
		if ni, nj := strings.ToLower(top[i].Name), strings.ToLower(top[j].Name); ni != nj {
			return ni < nj
		}
		return top[i].ID < top[j].ID
	})
	if len(top) > yearTopAuthors {
		top = top[:yearTopAuthors]
	}
	out.TopAuthors = top

	out.SeriesCompleted = seriesCompletedIn(series.complete, firstAt, start, end)
	return out, nil
}

func (r *StatsRepo) yearBooks(ctx context.Context, userID int64, start string) ([]yearBook, error) {
	q, args := statsYearQuery(userID, start)
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("collection year: %w", err)
	}
	defer rows.Close()
	var out []yearBook
	for rows.Next() {
		var b yearBook
		var image sql.NullString
		var visible int
		if err := rows.Scan(&b.id, &b.firstAt, &b.firstE, &b.firstA, &b.title, &image, &b.authorID, &b.authorName, &visible); err != nil {
			return nil, fmt.Errorf("scan collection year: %w", err)
		}
		b.image = image.String
		b.authorVisible = visible == 1
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate collection year: %w", err)
	}
	return out, nil
}

// seriesCompletedIn lists the series complete now whose last owned book was
// first acquired in [start, end), in completion order.
func seriesCompletedIn(complete []completeSeries, firstAt map[int64]string, start, end string) YearSeriesCompleted {
	res := YearSeriesCompleted{Series: []YearSeries{}}
	type done struct {
		YearSeries
		at string
	}
	var list []done
	for _, a := range complete {
		last := ""
		for _, id := range a.ownedIDs {
			if at := firstAt[id]; at > last {
				last = at
			}
		}
		if last >= start && last < end {
			list = append(list, done{YearSeries{ID: a.id, Title: a.title}, last})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].at != list[j].at {
			return list[i].at < list[j].at
		}
		return list[i].ID < list[j].ID
	})
	res.Count = len(list)
	for i := 0; i < len(list) && i < yearTopSeries; i++ {
		res.Series = append(res.Series, list[i].YearSeries)
	}
	return res
}

// yearMonth reads the month from a normalised acquisition time, 0 when it
// has none.
func yearMonth(at string) int {
	if len(at) < 7 {
		return 0
	}
	m, err := strconv.Atoi(at[5:7])
	if err != nil || m < 1 || m > 12 {
		return 0
	}
	return m
}
