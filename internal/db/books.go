package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// timeArg formats a *time.Time argument for SQLite as RFC3339Nano (in UTC).
// The modernc.org/sqlite driver round-trips that shape cleanly back into
// time.Time on Scan. Passing the raw *time.Time would make database/sql
// fall through to time.Time.String(), which produces
// `2006-01-02 15:04:05 +0000 UTC`; that shape fails to Scan back, which is
// the root cause of #914 (book list 500s after Calibre imports).
//
// Nil and zero values are returned as nil so the column is stored as NULL.
func timeArg(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// timeValueArg is the non-pointer sibling of timeArg, used for columns that
// are always populated (created_at, updated_at).
func timeValueArg(t time.Time) any {
	return timeValueText(t)
}

// timeValueText is timeValueArg's string form, for callers that must record
// the exact text they stored.
func timeValueText(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// timeParseLayouts is the ordered set of layouts parseFlexibleTime walks
// when decoding a time string from SQLite. The list covers every shape
// Bindery has historically written into time columns plus the formats
// Calibre's own metadata.db has shipped over the years:
//
//   - RFC3339Nano / RFC3339: the canonical shape (what timeArg now writes).
//   - Go's default time.String() output, with and without sub-second
//     precision: written by older Bindery versions that handed a raw
//     time.Time to ExecContext, which is the #914 corruption.
//   - Calibre's pubdate shape with a `+00:00` offset and no `T` separator.
//   - SQLite's CURRENT_TIMESTAMP shape (no zone).
var timeParseLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999 -0700 MST",
	"2006-01-02 15:04:05 -0700 MST",
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05-07:00",
	"2006-01-02 15:04:05+00:00",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

// parseFlexibleTime parses a time string scanned out of SQLite, tolerating
// every layout Bindery or Calibre has ever written into a time column.
// Returns (nil, nil) for the empty / NULL case and a UTC-normalised
// *time.Time on a successful parse.
//
// The fallback shields the Books page (#914) from rows whose release_date
// or last_metadata_refresh_at were written by an older Bindery build that
// stored `2006-01-02 15:04:05 +0000 UTC` (Go's default time.String shape),
// which the modernc.org/sqlite driver refuses to Scan back into time.Time.
func parseFlexibleTime(s sql.NullString) (*time.Time, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	for _, layout := range timeParseLayouts {
		if t, err := time.Parse(layout, s.String); err == nil {
			u := t.UTC()
			return &u, nil
		}
	}
	return nil, fmt.Errorf("cannot parse time %q", s.String)
}

// parseFlexibleTimeValue is the non-pointer flavour, used for columns
// that are always populated (created_at, updated_at). A failed parse or
// a NULL row produces the zero time.Time rather than an error so a single
// corrupt row does not kill the entire list query.
func parseFlexibleTimeValue(s sql.NullString, columnHint string) time.Time {
	t, err := parseFlexibleTime(s)
	if err != nil {
		slog.Warn("unparseable time value, substituting zero", "column", columnHint, "value", s.String, "error", err)
		return time.Time{}
	}
	if t == nil {
		return time.Time{}
	}
	return *t
}

type BookRepo struct {
	db    *sql.DB
	exec  dbExecutor
	files *BookFileRepo
}

func NewBookRepo(db *sql.DB) *BookRepo {
	r := &BookRepo{db: db, files: NewBookFileRepo(db)}
	r.exec = db
	return r
}

// WithTx returns a clone of this repo whose tx-aware methods (the ones
// rolled into calibre.Rollback's single transaction) route through tx
// instead of the bare *sql.DB. Methods outside that set keep using *sql.DB
// — those repos are not currently exercised inside multi-repo transactions.
func (r *BookRepo) WithTx(tx *sql.Tx) *BookRepo {
	clone := *r
	clone.exec = tx
	return &clone
}

// bookCTE is the WITH clause that used to materialise the first book_files row
// per format for every book. It is now empty: the CTE was built over the whole
// book_files table on every query, so a single GetByID paid for the whole
// table (about 50 ms at 30k files) and a 50 row list page for every row of
// every book. The first file paths are now looked up per book, only when the
// stored books.ebook_file_path / audiobook_file_path column is empty (see
// bookColumns), by correlated subqueries bound to book_id on index
// idx_book_files_format_book (format, book_id, id). The constant stays so the
// call sites that concatenate it keep compiling.
const bookCTE = ""

// bookColumns is the canonical column list for book SELECT queries.
//
// ebook_file_path and audiobook_file_path read the stored column first and
// fall back to the first book_files row of that format. That order is load
// bearing (#2186). The column is not user-writable and is not stale: every
// mutation of book_files goes through refreshBookStatus, which recomputes it
// from the rows and writes it back. The file rows cannot do the same job,
// because choosing the right row means asking the filesystem which paths
// still resolve and SQL cannot stat. Reading the file rows first therefore overrode the
// answer refreshBookStatus had already worked out, and a book whose file had
// moved kept rendering the dead path.
//
// The correlated subqueries remain the fallback for the shape migration 028
// leaves behind: a book backfilled from the legacy untyped file_path column got an 'ebook'
// book_files row while books.ebook_file_path stayed empty, and it also covers
// any book whose column was never written.
//
// The trailing author columns hydrate book.Author for List/Get responses
// (#882): the frontend's Books page and Book detail page read
// book.author.authorName and were rendering empty for every row when the
// join was missing. LEFT JOIN so an orphan author_id (author row deleted
// but book still references it) returns NULL columns rather than dropping
// the book from the result; the scan loop handles the NULLs.
const bookColumns = `books.id, books.foreign_id, books.author_id, books.title, books.sort_title,
	books.original_title, books.description, books.image_url, books.release_date,
	books.genres, books.average_rating, books.ratings_count, books.monitored, books.status,
	books.any_edition_ok, books.selected_edition_id, books.file_path, books.language,
	books.media_type, books.narrator, books.duration_seconds, books.asin,
	books.calibre_id, books.metadata_provider, books.last_metadata_refresh_at,
	books.created_at, books.updated_at, CAST(books.updated_at AS TEXT),
	COALESCE(NULLIF(books.ebook_file_path, ''),
		(SELECT bf.path FROM book_files bf WHERE bf.format = 'ebook' AND bf.book_id = books.id ORDER BY bf.id LIMIT 1), ''),
	COALESCE(NULLIF(books.audiobook_file_path, ''),
		(SELECT bf.path FROM book_files bf WHERE bf.format = 'audiobook' AND bf.book_id = books.id ORDER BY bf.id LIMIT 1), ''),
	books.excluded, COALESCE(books.dedup_key, ''),
	au.id, au.foreign_id, au.name, au.sort_name,
	COALESCE(books.owner_user_id, 0),
	COALESCE(books.locked_fields, '[]')`

// bookJoins is the LEFT JOIN that attaches the author row to the books table.
// Must follow the FROM books clause.
const bookJoins = `LEFT JOIN authors au ON au.id = books.author_id`

func (r *BookRepo) List(ctx context.Context) ([]models.Book, error) {
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE excluded = 0 ORDER BY books.sort_key, sort_title", nil)
}

func (r *BookRepo) ListByUser(ctx context.Context, userID int64) ([]models.Book, error) {
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "WHERE excluded = 0", userID)
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where+" ORDER BY books.sort_key, sort_title", args)
}

// ListPage returns one page of the visible-books list in bookTitleOrder,
// alongside the total row count that matches the same filter. limit must be
// positive; offset is clamped at 0. When userID is 0 the query is unscoped
// (matches List); otherwise it matches ListByUser's scope predicate.
//
// The order is backed by idx_books_sort_key (migration 083) so large libraries
// no longer pay a full in-memory sort per page request. It used to order on
// the raw sort_title, backed by idx_books_sort_title (048); that index is
// still the tiebreaker's support.
func (r *BookRepo) ListPage(ctx context.Context, userID int64, limit, offset int) ([]models.Book, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "WHERE excluded = 0", userID)
	total, err := r.count(ctx, "SELECT COUNT(*) FROM books "+where, args)
	if err != nil {
		return nil, 0, err
	}
	q := bookCTE + " SELECT " + bookColumns + " FROM books " + bookJoins + " " + where +
		" ORDER BY books.sort_key, sort_title LIMIT ? OFFSET ?"
	pageArgs := append([]any{}, args...)
	pageArgs = append(pageArgs, limit, offset)
	books, err := r.query(ctx, q, pageArgs)
	if err != nil {
		return nil, 0, err
	}
	return books, total, nil
}

// BookListFilter narrows ListPageFiltered. The zero value (with UserID 0)
// selects every non-excluded book in bookTitleOrder — identical to ListPage.
type BookListFilter struct {
	UserID int64 // 0 = unscoped; otherwise owner_user_id = UserID OR owner_user_id IS NULL
	// Search is a case-insensitive substring match on the book title OR its
	// author's name. Empty disables the filter.
	Search string
	// Status restricts to books with that status. As a special case, "wanted"
	// additionally requires monitored = 1 (an unmonitored book is not wanted),
	// matching the old client-side filter. "imported" (In Library) also matches a
	// wanted book that has at least one tracked file, so a partially owned dual
	// format book shows under both (#3132). Empty disables the filter.
	Status string
	// MediaType is "ebook" (matches ebook/both/unset, mirroring the UI default)
	// or "audiobook" (matches audiobook/both). Any other value disables it.
	MediaType string
	// Monitored, when non-nil, restricts to books with that monitored flag. This
	// is orthogonal to Status: a book can be any status while monitored or not.
	// Lets the Books page surface unmonitored/unwanted books (#1349).
	Monitored *bool
	// Sort is one of "title-az" (default), "title-za", "date-new", "date-old",
	// "added-new", "added-old", "author-az", "author-za", "type-az", "type-za",
	// "status-az", "status-za", "rating-asc", "rating-desc".
	Sort string
	// ReleaseFrom / ReleaseBefore bound release_date to [ReleaseFrom, ReleaseBefore)
	// (ISO date strings; lexical compare works for ISO-8601). Used by the
	// calendar to fetch a single month instead of the whole library. Empty
	// disables each bound; rows with a NULL release_date are excluded when either
	// bound is set.
	ReleaseFrom   string
	ReleaseBefore string
	// IncludeExcluded lists books flagged excluded as well. The default
	// (false) drops them, which is what every list but the Wanted page's
	// "show excluded" toggle wants.
	IncludeExcluded bool
	// DownloadableOnly restricts to books with status imported and a file path,
	// which is what a download catalogue can serve. Unlike Status "imported" it
	// does not admit a wanted book that owns some file, so a list and its total
	// agree with a caller that drops anything it cannot link to.
	DownloadableOnly bool
	// Upcoming narrows by the Upcoming hold (#2523): UpcomingOnly lists only
	// books held out of the scheduled search until a future date, and
	// UpcomingHide lists everything else. Empty means no narrowing.
	Upcoming string
	// Language restricts to books in one language (#1160). Any spelling
	// NormalizeLanguageCode knows is accepted ("it", "it-IT", "ita"), since
	// books.language holds the normalised code. LanguageUnknown lists books
	// with no language. Empty disables the filter.
	Language string
}

// LanguageUnknown is the BookListFilter.Language value that lists books with
// no language recorded.
const LanguageUnknown = "unknown"

// Values of BookListFilter.Upcoming.
const (
	UpcomingOnly = "only"
	UpcomingHide = "hide"
)

// bookSearchRank returns the ORDER BY prefix that ranks a search result set,
// and the values its placeholders bind. See searchrank.go for the tiers.
//
// A book is ranked by its title or its author, whichever scores better, so
// searching an author's name lists their books ahead of a book that merely
// mentions the name in its title. Within a tier the shorter title wins, which
// is what BM25's length normalisation does and for the same reason: "Dune"
// should beat "Dune: The Graphic Novel" for the query "dune". The caller's
// chosen sort decides after that, so the column-header sorts still work while a
// search is active.
func bookSearchRank(folded string) (string, []any) {
	return searchRankClause("books.search_key", "COALESCE(au.search_key, '')") + "length(books.search_key), ",
		searchRankArgs(folded, 2)
}

// bookTitleOrder is the A–Z ordering for every book list: the accent-folded
// books.sort_key (migration 083) with sort_title as a stable tiebreaker when
// two folded keys collide.
//
// Ordering on the raw sort_title left any title beginning with a non-ASCII
// letter — "Ödland", "Ångström", "Łódź" — after "Z", because SQLite folds ASCII
// and nothing else. That is #1347, which was fixed for the Authors list in
// migration 058 and left standing here.
const (
	bookTitleOrder     = "books.sort_key ASC, sort_title ASC"
	bookTitleOrderDesc = "books.sort_key DESC, sort_title DESC"
)

// bookSortOrder maps a whitelisted sort key to a fixed ORDER BY clause. Never
// contains user input, so safe to interpolate. NULL release dates / author
// names sort last in every order (matching the old client-side comparator).
// sort_title is the stable tiebreaker for the non-title sorts so equal keys
// (same author, media type, or status) keep a deterministic page order.
func bookSortOrder(sort string) string {
	switch sort {
	case "title-za":
		return bookTitleOrderDesc
	case "date-new":
		return "release_date IS NULL, release_date DESC"
	case "date-old":
		return "release_date IS NULL, release_date ASC"
	// "When Bindery first saw the book" (#4211). books.id is AUTOINCREMENT,
	// assigned only by BookRepo.Create (no path inserts an explicit id, the
	// books table has never been rebuilt, and a restore swaps the whole file),
	// so it is the exact insertion order. created_at would mean the same thing
	// but sorts wrong as text: RFC3339Nano drops trailing zeros, so a whole
	// second sorts after its own fractions, and rows written before v1.16.0
	// use time.String's layout.
	case "added-new":
		return "books.id DESC"
	case "added-old":
		return "books.id ASC"
	case "author-az":
		return "au.sort_name IS NULL, au.sort_key ASC, " + bookTitleOrder
	case "author-za":
		return "au.sort_name IS NULL, au.sort_key DESC, " + bookTitleOrder
	case "type-az":
		return "books.media_type COLLATE NOCASE ASC, " + bookTitleOrder
	case "type-za":
		return "books.media_type COLLATE NOCASE DESC, " + bookTitleOrder
	case "status-az":
		return "books.status COLLATE NOCASE ASC, " + bookTitleOrder
	case "status-za":
		return "books.status COLLATE NOCASE DESC, " + bookTitleOrder
	// Unrated books sort last in both directions, like NULL release dates.
	case "rating-asc":
		return "books.average_rating <= 0, books.average_rating ASC, " + bookTitleOrder
	case "rating-desc":
		return "books.average_rating <= 0, books.average_rating DESC, books.ratings_count DESC, " + bookTitleOrder
	default:
		return bookTitleOrder
	}
}

// ListPageFiltered returns one page of non-excluded books matching f, ordered
// per f.Sort, alongside the total row count for the same filter (count ignores
// limit/offset so the UI can paginate). limit must be positive; offset clamped
// at 0. Replaces the per-filter client-side slicing the Books page used to do,
// so libraries with >100 books are fully reachable (issue #1010).
func (r *BookRepo) ListPageFiltered(ctx context.Context, f BookListFilter, limit, offset int) ([]models.Book, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	base := "WHERE excluded = 0"
	if f.IncludeExcluded {
		base = "WHERE 1 = 1"
	}
	where, args := QueryScopeForIncludingNull("books.owner_user_id", base, f.UserID)
	searchOrder, rankArgs := "", []any(nil)
	if folded := textutil.FoldForSearch(f.Search); folded != "" {
		// A query that folds to nothing (all punctuation, or an emoji) leaves
		// the filter off and returns the whole list, where matching the raw
		// text used to return nothing. That is the honest answer: the fold is
		// what defines a searchable character here, so "???" carries no search
		// terms at all rather than being a term that matches no row.
		// Match the folded key, not the raw text. `LIKE ? COLLATE NOCASE`
		// against books.title folded the 26 ASCII letters and nothing else, so
		// "muller" never found "Müller" and a decomposed query never found a
		// composed row (#1660). Both sides now pass through FoldForSearch.
		//
		// Every token must appear somewhere in the title, the author or the
		// name of a series the book is in (#3462), which is the "words" rule
		// Algolia and Meilisearch both use: it lets "hobbit tolkien" find the
		// book without the two words being adjacent, while still requiring
		// evidence for each word the user typed. A series-only match ranks
		// below every title or author match (bookSearchRank). Capped
		// at maxSearchTokens (searchrank.go) so the statement's size is
		// bounded by that constant, not by the input.
		for _, tok := range searchTokens(folded) {
			like := "%" + escapeLike(tok) + "%"
			where += " AND (books.search_key LIKE ? ESCAPE '\\' OR COALESCE(au.search_key, '') LIKE ? ESCAPE '\\'" +
				" OR EXISTS (SELECT 1 FROM series_books sb JOIN series s ON s.id = sb.series_id" +
				" WHERE sb.book_id = books.id AND s.search_key LIKE ? ESCAPE '\\'))"
			args = append(args, like, like, like)
		}
		searchOrder, rankArgs = bookSearchRank(folded)
	}
	switch f.Upcoming {
	case UpcomingOnly:
		where += " AND books.id IN (SELECT book_id FROM book_search_holds WHERE until_at > ?)"
		args = append(args, time.Now().UTC().Format(discoveryTimeLayout))
	case UpcomingHide:
		where += " AND books.id NOT IN (SELECT book_id FROM book_search_holds WHERE until_at > ?)"
		args = append(args, time.Now().UTC().Format(discoveryTimeLayout))
	}
	if f.DownloadableOnly {
		where += " AND books.status = '" + models.BookStatusImported + "' AND COALESCE(books.file_path, '') <> ''"
	}
	switch f.Status {
	case "":
	case models.BookStatusImported:
		// In Library means "owns at least one format", not "owns every format
		// it wants" (#3132). See InLibraryPredicate for the rule. With a format
		// chip active the wanted branch must own that format, so Audiobook plus
		// In Library does not list a book that only has an ebook.
		where += " AND " + InLibraryPredicate("books", f.MediaType)
	case models.BookStatusWanted:
		where += " AND books.status = ? AND books.monitored = 1"
		args = append(args, f.Status)
	default:
		where += " AND books.status = ?"
		args = append(args, f.Status)
	}
	switch f.MediaType {
	case "ebook":
		where += " AND (books.media_type IN ('ebook','both') OR books.media_type IS NULL OR books.media_type = '')"
	case "audiobook":
		where += " AND books.media_type IN ('audiobook','both')"
	case "both":
		// Exact match, unlike the two cases above: those deliberately include
		// dual-format books ("show me everything with an ebook"), whereas
		// filtering *for* 'both' is only useful if it isolates them.
		where += " AND books.media_type = 'both'"
	}
	// Monitored is a separate column from status; the parameterised equality is a
	// cheap scan (no dedicated index — the WHERE is already narrowed by excluded=0
	// and the owner scope, so a boolean filter over the remainder is inexpensive).
	if f.Monitored != nil {
		where += " AND books.monitored = ?"
		args = append(args, boolToInt(*f.Monitored))
	}
	if rf := strings.TrimSpace(f.ReleaseFrom); rf != "" {
		where += " AND books.release_date >= ?"
		args = append(args, rf)
	}
	if rb := strings.TrimSpace(f.ReleaseBefore); rb != "" {
		where += " AND books.release_date < ?"
		args = append(args, rb)
	}
	if lang := strings.TrimSpace(f.Language); strings.EqualFold(lang, LanguageUnknown) ||
		(lang != "" && models.IsUndeterminedLanguage(models.NormalizeLanguageCode(lang))) {
		// "und", "mis" and "zxx" name no language, so they count as none.
		pred, predArgs := undeterminedLanguageSQL()
		where += " AND " + pred
		args = append(args, predArgs...)
	} else if code := models.NormalizeLanguageCode(lang); code != "" {
		where += " AND books.language = ?"
		args = append(args, code)
	}

	// The count needs the author join only for a search (it matches the author's
	// search key); every other predicate reads books alone. Without a search it
	// skips the joins and the two book_files CTEs, which otherwise build over the
	// whole table to count rows they never read.
	countSQL := "SELECT COUNT(*) FROM books " + where
	if searchOrder != "" {
		countSQL = bookCTE + " SELECT COUNT(*) FROM books " + bookJoins + " " + where
	}
	total, err := r.count(ctx, countSQL, args)
	if err != nil {
		return nil, 0, err
	}
	// With a search, relevance leads only under the default sort: none,
	// title-az (which every list starts on), or a value bookSortOrder does
	// not know and reads as title order. A sort the reader picked, such as
	// Newest, leads and relevance breaks its ties: ranked first, the chosen
	// sort only reordered books within one rank tier and looked ignored while
	// the control still said Newest.
	sortOrder := bookSortOrder(f.Sort)
	orderBy := searchOrder + sortOrder
	if searchOrder != "" && sortOrder != bookTitleOrder {
		orderBy = sortOrder + ", " + strings.TrimSuffix(searchOrder, ", ")
	}
	q := bookCTE + " SELECT " + bookColumns + " FROM books " + bookJoins + " " + where +
		" ORDER BY " + orderBy + " LIMIT ? OFFSET ?"
	// The rank placeholders live in ORDER BY, which the parser reaches after
	// WHERE, so their values follow the filter's. The count query above has no
	// ORDER BY and therefore takes args alone. Moving the rank after the sort
	// keeps the order of the placeholders: the sort clauses bind none.
	pageArgs := append(append(append([]any{}, args...), rankArgs...), limit, offset)
	books, err := r.query(ctx, q, pageArgs)
	if err != nil {
		return nil, 0, err
	}
	return books, total, nil
}

// undeterminedLanguageSQL is the predicate for a book with no language: blank,
// or one of models.UndeterminedLanguageCodes.
func undeterminedLanguageSQL() (string, []any) {
	codes := models.UndeterminedLanguageCodes
	args := make([]any, 0, len(codes))
	for _, c := range codes {
		args = append(args, c)
	}
	return "LOWER(TRIM(books.language)) IN (''" + strings.Repeat(", ?", len(codes)) + ")", args
}

// LanguageCount is one language and how many books are in it. An empty Code
// counts the books with no language.
type LanguageCount struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

// LanguageCounts lists the languages of the books userID can see (0 =
// unscoped, otherwise their own and unowned books, as ListPageFiltered
// scopes), excluded books left out, most common first. It is what the Books
// page offers in its language filter (#1160), so only languages that would
// match something are listed. Books in an undetermined language ("und",
// "mis", "zxx") count under the empty code with the books that have none.
func (r *BookRepo) LanguageCounts(ctx context.Context, userID int64) ([]LanguageCount, error) {
	pred, predArgs := undeterminedLanguageSQL()
	where, scopeArgs := QueryScopeForIncludingNull("books.owner_user_id", "WHERE excluded = 0", userID)
	// The CASE placeholders come before the WHERE ones in the statement.
	args := append(append([]any{}, predArgs...), scopeArgs...)
	rows, err := r.exec.QueryContext(ctx,
		"SELECT CASE WHEN "+pred+" THEN '' ELSE TRIM(books.language) END AS lang, COUNT(*) FROM books "+where+
			" GROUP BY lang ORDER BY COUNT(*) DESC, lang", args...)
	if err != nil {
		return nil, fmt.Errorf("count book languages: %w", err)
	}
	defer rows.Close()
	out := []LanguageCount{}
	for rows.Next() {
		var c LanguageCount
		if err := rows.Scan(&c.Code, &c.Count); err != nil {
			return nil, fmt.Errorf("scan book language count: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate book language counts: %w", err)
	}
	return out, nil
}

func (r *BookRepo) count(ctx context.Context, query string, args []any) (int, error) {
	var total int
	var row *sql.Row
	if args != nil {
		row = r.exec.QueryRowContext(ctx, query, args...)
	} else {
		row = r.exec.QueryRowContext(ctx, query)
	}
	if err := row.Scan(&total); err != nil {
		return 0, fmt.Errorf("count books: %w", err)
	}
	return total, nil
}

// SearchImported runs the same library search the Books page uses (title or
// author, accent and case folded, every word must match) over the books the
// caller owns that can be downloaded (imported, with a file; a wanted book that owns some file is excluded and not counted). userID 0 is unscoped; otherwise rows
// with owner_user_id = userID or NULL are searched, as everywhere else. A query
// that carries no searchable characters returns nothing rather than the whole
// library, since this feeds a client's search box. The total is the full match
// count for paging.
func (r *BookRepo) SearchImported(ctx context.Context, query string, userID int64, limit, offset int) ([]models.Book, int, error) {
	if textutil.FoldForSearch(query) == "" {
		return nil, 0, nil
	}
	return r.ListPageFiltered(ctx, BookListFilter{
		UserID: userID,
		Search: query,
		Sort:   "title-az",

		DownloadableOnly: true,
	}, limit, offset)
}

// ListIncludingExcluded returns all books regardless of their excluded flag.
func (r *BookRepo) ListIncludingExcluded(ctx context.Context) ([]models.Book, error) {
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" ORDER BY books.sort_key, sort_title", nil)
}

// ListIncludingExcludedAndUser is ListIncludingExcluded scoped to a user's own
// + unowned books (userID 0 leaves it unscoped, for admins and single-tenant
// deployments).
func (r *BookRepo) ListIncludingExcludedAndUser(ctx context.Context, userID int64) ([]models.Book, error) {
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "", userID)
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where+" ORDER BY books.sort_key, sort_title", args)
}

func (r *BookRepo) ListByAuthor(ctx context.Context, authorID int64) ([]models.Book, error) {
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE author_id = ? AND excluded = 0 ORDER BY release_date", []any{authorID})
}

func (r *BookRepo) ListByAuthorAndUser(ctx context.Context, authorID, userID int64) ([]models.Book, error) {
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "WHERE author_id = ? AND excluded = 0", userID, authorID)
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where+" ORDER BY release_date", args)
}

// ListByAuthorIncludingExcluded returns all books for an author regardless of excluded flag.
func (r *BookRepo) ListByAuthorIncludingExcluded(ctx context.Context, authorID int64) ([]models.Book, error) {
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE author_id = ? ORDER BY release_date", []any{authorID})
}

// ListByAuthorIncludingExcludedAndUser is ListByAuthorIncludingExcluded scoped
// to a user's own + unowned books (userID 0 leaves it unscoped). Use it for any
// read that answers an HTTP caller: a shared author can hold other accounts'
// books.
func (r *BookRepo) ListByAuthorIncludingExcludedAndUser(ctx context.Context, authorID, userID int64) ([]models.Book, error) {
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "WHERE author_id = ?", userID, authorID)
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where+" ORDER BY release_date", args)
}

func (r *BookRepo) ListByStatus(ctx context.Context, status string) ([]models.Book, error) {
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE status = ? AND books.monitored = 1 AND excluded = 0 ORDER BY books.sort_key, sort_title", []any{status})
}

// ListByStatusLeastRecentlySearched is ListByStatus in the order the scheduled
// wanted sweep works through it: books no automatic search has reached yet
// first, then the least recently searched (last_auto_search_at, migration
// 139). Ties, which is every never searched book and so the whole list on the
// first sweep after an upgrade, fall back to ListByStatus's title order and
// then the id, so the order is total and repeatable.
//
// The sweep is the only caller. Every list a person or a client reads
// (the Wanted page, OPDS, the Calibre and Grimmory pushes) keeps ListByStatus
// and its title order.
func (r *BookRepo) ListByStatusLeastRecentlySearched(ctx context.Context, status string) ([]models.Book, error) {
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+
		" WHERE status = ? AND books.monitored = 1 AND excluded = 0"+
		" ORDER BY books.last_auto_search_at IS NOT NULL, books.last_auto_search_at, books.sort_key, sort_title, books.id", []any{status})
}

// MarkAutoSearched records that an automatic search for the book reached an
// indexer at the given time. It moves the book to the back of the wanted
// sweep's queue; see ListByStatusLeastRecentlySearched.
func (r *BookRepo) MarkAutoSearched(ctx context.Context, id int64, at time.Time) error {
	_, err := r.db.ExecContext(ctx, "UPDATE books SET last_auto_search_at=? WHERE id=?",
		at.UTC().Format(autoSearchedLayout), id)
	return err
}

// autoSearchedLayout is RFC3339 with all nine fractional digits always
// written. The sweep sorts the column as text, and time.RFC3339Nano drops
// trailing zeros, which would sort "05Z" after "05.5Z".
const autoSearchedLayout = "2006-01-02T15:04:05.000000000Z07:00"

// LastAutoSearchedAt returns when an automatic search for the book last
// reached an indexer, or nil when none has.
func (r *BookRepo) LastAutoSearchedAt(ctx context.Context, id int64) (*time.Time, error) {
	var at sql.NullString
	if err := r.db.QueryRowContext(ctx, "SELECT CAST(last_auto_search_at AS TEXT) FROM books WHERE id=?", id).Scan(&at); err != nil {
		return nil, err
	}
	return parseFlexibleTime(at)
}

func (r *BookRepo) ListByStatusAndUser(ctx context.Context, status string, userID int64) ([]models.Book, error) {
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "WHERE status = ? AND books.monitored = 1 AND excluded = 0", userID, status)
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where+" ORDER BY books.sort_key, sort_title", args)
}

// recentDownloadableWhere selects the books a reader can download and that
// ListByStatus(imported) returns. It must stay identical, term for term, to the
// WHERE clause of idx_books_recently_imported (migration 138): SQLite uses a
// partial index only for a query that repeats its predicate.
const recentDownloadableWhere = `%[1]s.status = 'imported' AND %[1]s.monitored = 1 AND %[1]s.excluded = 0 AND %[1]s.file_path != ''`

// ListRecentDownloadable returns the limit most recently updated books a reader
// can download (imported, monitored, not excluded, with a file), newest first,
// ties broken by the higher id. It is the OPDS "Recently Added" feed's source.
// userID 0 is unscoped; otherwise only the caller's and unowned books count, as
// in ListByStatusAndUser.
//
// The feed used to load every imported book and sort in Go. This reads the top
// of idx_books_recently_imported instead, so the cost follows limit and not the
// library.
//
// updated_at is RFC3339Nano text with trailing zeros dropped, so comparing two
// stored values as text is right down to the second and no further
// ("…43.5Z" sorts above "…43.55Z"). The query therefore finds the stored
// second of the limit-th row and returns every book from that second on, and
// the exact order is settled here on the parsed times. That is limit rows plus
// however many books share one second, which a bulk import can make a few
// hundred. Rows in a legacy layout (a space where the T is, see
// timeParseLayouts) compare below RFC3339 rows of the same day.
func (r *BookRepo) ListRecentDownloadable(ctx context.Context, userID int64, limit int) ([]models.Book, error) {
	if limit <= 0 {
		return nil, nil
	}
	q, args := recentDownloadableQuery(userID, limit)
	books, err := r.query(ctx, q, args)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(books, func(i, j int) bool {
		if books[i].UpdatedAt.Equal(books[j].UpdatedAt) {
			return books[i].ID > books[j].ID
		}
		return books[i].UpdatedAt.After(books[j].UpdatedAt)
	})
	if len(books) > limit {
		books = books[:limit]
	}
	return books, nil
}

// recentDownloadableQuery is ListRecentDownloadable's statement: every
// downloadable book from the stored second of the limit-th newest one onwards.
func recentDownloadableQuery(userID int64, limit int) (string, []any) {
	outer := fmt.Sprintf(recentDownloadableWhere, "books")
	inner := fmt.Sprintf(recentDownloadableWhere, "b2")
	var args []any
	if userID != 0 {
		outer += " AND (books.owner_user_id = ? OR books.owner_user_id IS NULL)"
		inner += " AND (b2.owner_user_id = ? OR b2.owner_user_id IS NULL)"
		args = append(args, userID, userID)
	}
	args = append(args, limit-1)
	return "SELECT " + bookColumns + " FROM books INDEXED BY idx_books_recently_imported " + bookJoins + `
		WHERE ` + outer + `
		  AND books.updated_at >= COALESCE((
			SELECT substr(b2.updated_at, 1, 19)
			FROM books b2 INDEXED BY idx_books_recently_imported
			WHERE ` + inner + `
			ORDER BY b2.updated_at DESC, b2.id DESC
			LIMIT 1 OFFSET ?), '')
		ORDER BY books.updated_at DESC, books.id DESC`, args
}

// ListByStatusIncludingExcludedAndUser is ListByStatusIncludingExcluded scoped
// to a user's own + unowned books (userID 0 leaves it unscoped, for admins and
// single-tenant deployments). The excluded-aware counterpart to
// ListByStatusAndUser.
func (r *BookRepo) ListByStatusIncludingExcludedAndUser(ctx context.Context, status string, userID int64) ([]models.Book, error) {
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "WHERE status = ? AND books.monitored = 1", userID, status)
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where+" ORDER BY books.sort_key, sort_title", args)
}

func (r *BookRepo) GetByID(ctx context.Context, id int64) (*models.Book, error) {
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE books.id = ?", []any{id})
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// GetByIDs loads multiple books in a single query, each with its minimal
// Author projection populated the same way GetByID does (id, foreignId, name,
// sortName — see the scan loop). Returns a map keyed by book id; ids with no
// matching row are simply absent and order is not significant. Used to enrich
// queue/pending/history items with linkable book + author info without an
// N+1 of GetByID.
func (r *BookRepo) GetByIDs(ctx context.Context, ids []int64) (map[int64]*models.Book, error) {
	if len(ids) == 0 {
		return map[int64]*models.Book{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+
		" WHERE books.id IN ("+strings.Join(placeholders, ",")+")", args)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*models.Book, len(books))
	for i := range books {
		out[books[i].ID] = &books[i]
	}
	return out, nil
}

// BookRef is the part of a book a list row links to: its id and title and its
// author's id and name. See BookRepo.RefsByIDs.
type BookRef struct {
	ID         int64
	Title      string
	AuthorID   int64
	AuthorName string
}

// bookRefsChunk is how many ids one RefsByIDs statement names, well under
// SQLite's bound parameter limit.
const bookRefsChunk = 500

// RefsByIDs returns the title and author of each book in ids, keyed by book
// id. It is GetByIDs for a caller that only links to the book: four columns
// instead of the whole row, and none of the file path subqueries bookColumns
// runs per book. The queue endpoint asks for one ref per listed download on
// every 5 second poll, and loading whole books for that was half its cost.
//
// Unscoped like GetByIDs. An id with no row is absent from the map, repeated
// ids are answered once, and a book whose author row is gone keeps its
// author_id with an empty name, which is what GetByIDs yields for it.
func (r *BookRepo) RefsByIDs(ctx context.Context, ids []int64) (map[int64]BookRef, error) {
	out := make(map[int64]BookRef, len(ids))
	for start := 0; start < len(ids); start += bookRefsChunk {
		chunk := ids[start:min(start+bookRefsChunk, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		if err := r.refsChunk(ctx, args, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *BookRepo) refsChunk(ctx context.Context, args []any, out map[int64]BookRef) error {
	//nolint:gosec // G202: the statement is fixed text plus generated ? placeholders; every id is bound via args
	q := "SELECT books.id, books.title, books.author_id, COALESCE(au.name, '') FROM books " + bookJoins +
		" WHERE books.id IN (?" + strings.Repeat(",?", len(args)-1) + ")"
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("book refs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref BookRef
		if err := rows.Scan(&ref.ID, &ref.Title, &ref.AuthorID, &ref.AuthorName); err != nil {
			return fmt.Errorf("scan book ref: %w", err)
		}
		out[ref.ID] = ref
	}
	return rows.Err()
}

// GetByForeignIDs loads the books with the given foreign ids in one query,
// unscoped like GetByForeignID, keyed by foreign id. Blank and repeated ids are
// ignored and ids with no row are absent. It lets a page of requests be checked
// against the library without a lookup per row (#3835).
func (r *BookRepo) GetByForeignIDs(ctx context.Context, foreignIDs []string) (map[string]*models.Book, error) {
	out := make(map[string]*models.Book, len(foreignIDs))
	seen := make(map[string]bool, len(foreignIDs))
	var placeholders []string
	var args []any
	for _, id := range foreignIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	if len(args) == 0 {
		return out, nil
	}
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+
		" WHERE books.foreign_id IN ("+strings.Join(placeholders, ",")+")", args)
	if err != nil {
		return nil, err
	}
	for i := range books {
		out[books[i].ForeignID] = &books[i]
	}
	return out, nil
}

func (r *BookRepo) GetByForeignID(ctx context.Context, foreignID string) (*models.Book, error) {
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE books.foreign_id = ?", []any{foreignID})
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// GetByForeignIDForUser is GetByForeignID constrained to books the given user
// owns. Unlike GetByForeignID (global, used on the add/write path where the
// caller already controls ownership), this is the lookup used to enrich a
// series-diff view with a link to an *existing* library book, so it should not
// surface another user's book into one tenant's series page (#1210).
//
// Scoping is conditional, matching every other ownership-scoped read in this
// package: when userID > 0 (a per-user cookie identity under EnforceTenancy)
// the owner_user_id predicate is applied; when userID is 0 — the admin-
// equivalent modes (auth disabled, local-only, or API-key) — the predicate is
// omitted via QueryScopeFor and behaviour matches the global GetByForeignID.
// It is not an absolute cross-tenant guard; it is exactly as strong as the
// rest of the library reads in those modes.
func (r *BookRepo) GetByForeignIDForUser(ctx context.Context, foreignID string, userID int64) (*models.Book, error) {
	where, args := QueryScopeFor("books.owner_user_id", "WHERE books.foreign_id = ?", userID, foreignID)
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where, args)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// GetByForeignIDVisibleTo is GetByForeignID constrained to books the user can
// see in their library list: owned by userID or with a NULL owner, via
// QueryScopeForIncludingNull (userID 0 is unscoped). It backs the Add Book
// conflict gate (#1227), which has to agree with the list the user is looking
// at: a NULL owned row (anything created by a local only or API key request)
// is in that list, so re-adding it must be a conflict too. GetByForeignIDForUser
// stays deliberately strict for its own callers.
func (r *BookRepo) GetByForeignIDVisibleTo(ctx context.Context, foreignID string, userID int64) (*models.Book, error) {
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "WHERE books.foreign_id = ?", userID, foreignID)
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where, args)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// LibraryIDsByForeignIDsForUser maps each of the given foreign ids that is in
// the user's library to its book id, in one query. It exists so a metadata
// search response can say "this result is already in your library" without a
// lookup per row (#1227). Scoping matches the library list and
// GetByForeignIDVisibleTo: owner equal to userID or NULL when userID > 0,
// global otherwise. Ids with no visible row are simply absent from the map.
func (r *BookRepo) LibraryIDsByForeignIDsForUser(ctx context.Context, foreignIDs []string, userID int64) (map[string]int64, error) {
	out := make(map[string]int64, len(foreignIDs))
	ids := make([]string, 0, len(foreignIDs))
	seen := make(map[string]bool, len(foreignIDs))
	for _, id := range foreignIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(ids))
	inArgs := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		inArgs[i] = id
	}
	where, args := QueryScopeForIncludingNull("books.owner_user_id",
		"WHERE books.foreign_id IN ("+strings.Join(placeholders, ",")+")", userID, inArgs...)
	//nolint:gosec // G202: where is generated ? placeholders plus the fixed QueryScopeForIncludingNull predicate; every foreign id and the user id are bound via args
	rows, err := r.db.QueryContext(ctx, "SELECT books.foreign_id, books.id FROM books "+where, args...)
	if err != nil {
		return nil, fmt.Errorf("library ids by foreign id: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var foreignID string
		var id int64
		if err := rows.Scan(&foreignID, &id); err != nil {
			return nil, fmt.Errorf("scan library id: %w", err)
		}
		out[foreignID] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library ids by foreign id: %w", err)
	}
	return out, nil
}

// lockedOrEmpty normalises a nil LockedFields slice to an empty one so the
// persisted JSON is always an array ("[]"), never "null".
func lockedOrEmpty(fields []string) []string {
	if fields == nil {
		return []string{}
	}
	return fields
}

func (r *BookRepo) Create(ctx context.Context, b *models.Book) error {
	now := time.Now().UTC()
	genresJSON, err := json.Marshal(b.Genres)
	if err != nil {
		return fmt.Errorf("marshal book genres: %w", err)
	}

	mediaType := b.MediaType
	if mediaType == "" {
		mediaType = models.MediaTypeEbook
	}

	// Centralized dedup-key computation (#940): every book-creation path flows
	// through Create, so deriving dedup_key here from the title with the single
	// canonical normalizer guarantees Calibre, ABS, CWA and manual creates all
	// write byte-identical keys for the same work.
	//
	// sort_key and search_key are derived at the same chokepoint and for the
	// same reason (#1660). They are not caller-supplied: a row whose search_key
	// was written by anything other than textutil.FoldForSearch is a row the
	// search box cannot find, and it would fail silently.
	b.DedupKey = indexer.CanonicalDedupKey(b.Title)
	// The language is canonicalised here, at the one place every write passes
	// through, so a provider or copy site that hands over a raw code ("nob",
	// "deu", "en") cannot undo the startup backfill (#3086).
	b.Language = models.NormalizeLanguageCode(b.Language)

	lockedJSON, err := json.Marshal(lockedOrEmpty(b.LockedFields))
	if err != nil {
		return fmt.Errorf("marshal book locked_fields: %w", err)
	}

	// owner_user_id: NULL when unowned (#1457), matching CreateForUser's
	// ownerArg idiom in authors.go. Callers stamp b.OwnerUserID before Create
	// (HTTP paths from the request identity, background paths by inheriting
	// the author row's owner).
	var ownerArg any
	if b.OwnerUserID != 0 {
		ownerArg = b.OwnerUserID
	}

	// A book created Upcoming (SearchHeldUntil set) gets its search hold in the
	// same transaction as the row, so the wanted sweep can never see it
	// unheld (#2523).
	var ins interface {
		ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	} = r.db
	var holdTx *sql.Tx
	if b.SearchHeldUntil != nil {
		holdTx, err = r.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("create book: %w", err)
		}
		defer func() { _ = holdTx.Rollback() }()
		ins = holdTx
	}
	result, err := ins.ExecContext(ctx, `
		INSERT INTO books (foreign_id, author_id, title, sort_title, original_title, description,
		                   image_url, release_date, genres, average_rating, ratings_count,
		                   monitored, status, any_edition_ok, selected_edition_id,
		                   language, media_type, narrator, duration_seconds, asin,
		                   metadata_provider, dedup_key, sort_key, search_key, locked_fields,
		                   owner_user_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ForeignID, b.AuthorID, b.Title, b.SortTitle, b.OriginalTitle, b.Description,
		b.ImageURL, timeArg(b.ReleaseDate), string(genresJSON), b.AverageRating, b.RatingsCount,
		b.Monitored, b.Status, b.AnyEditionOK, b.SelectedEditionID,
		b.Language, mediaType, b.Narrator, b.DurationSeconds, b.ASIN,
		b.MetadataProvider, b.DedupKey, bookSortKey(b.SortTitle, b.Title), textutil.FoldForSearch(b.Title),
		string(lockedJSON), ownerArg, timeValueArg(now), timeValueArg(now))
	if err != nil {
		return fmt.Errorf("create book: %w", err)
	}

	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("get book id: %w", err)
	}
	if holdTx != nil {
		if _, err := holdTx.ExecContext(ctx,
			`INSERT INTO book_search_holds (book_id, until_at) VALUES (?, ?)`,
			id, b.SearchHeldUntil.UTC().Format(discoveryTimeLayout)); err != nil {
			return fmt.Errorf("create book: set search hold: %w", err)
		}
		if err := holdTx.Commit(); err != nil {
			return fmt.Errorf("create book: %w", err)
		}
	}
	b.ID = id
	b.CreatedAt = now
	b.UpdatedAt = now
	b.UpdatedAtRaw = timeValueText(now)

	// Record the identities this book is known by (#1705). The primary id is
	// always attached; HardcoverForeignID is attached too when the aggregator
	// matched this work against a Hardcover book, which is the case that
	// otherwise gets minted a second time when the author is later relinked to
	// a different provider.
	//
	// Hung off Create for the same reason dedup_key and the catalogue marker
	// are: every book-creation path flows through here, so an importer, a list
	// sync and a manual add all record identity the same way.
	//
	// Best effort. A book that exists matters more than its identity map, and
	// a conflict means another row already claims that id, which is a real
	// condition to surface rather than resolve by force.
	for _, identity := range []string{b.ForeignID, b.HardcoverForeignID} {
		if strings.TrimSpace(identity) == "" {
			continue
		}
		if ierr := r.upsertBookIdentifierTx(ctx, r.db, b.ID, identity, now); ierr != nil {
			slog.Warn("could not record book identifier on create",
				"bookId", b.ID, "foreignId", identity, "error", ierr)
		}
	}

	// Record that this author has had a catalogue, for the refresh discovery
	// policy (#1815, migration 075). Hung off Create for the same reason
	// dedup_key is: every book-creation path flows through here, so the marker
	// is true for books an importer, a Hardcover list or a manual add created,
	// not only for ones a catalogue sync created. Without that, an author
	// populated by an ABS import and then emptied by hand still reads as
	// "never populated" and the next refresh re-imports the bibliography.
	//
	// Write-once (the WHERE clause), so it costs one no-op UPDATE per insert
	// after the first, and best-effort: a book that exists matters more than
	// the marker, which at worst allows one extra repair pass.
	if b.AuthorID != 0 {
		if _, merr := r.db.ExecContext(ctx,
			`UPDATE authors SET catalogue_populated_at = ? WHERE id = ? AND catalogue_populated_at IS NULL`,
			timeValueArg(now), b.AuthorID); merr != nil {
			slog.Warn("could not mark author catalogue populated on book create",
				"author_id", b.AuthorID, "book_id", id, "error", merr)
		}
	}
	return nil
}

func (r *BookRepo) Update(ctx context.Context, b *models.Book) error {
	_, err := r.update(ctx, b, "")
	return err
}

// UpdateIfUnchanged is Update guarded on the row not having changed since b
// was read: expectedUpdatedAt is the snapshot's UpdatedAtRaw, compared as
// stored text like UpdateHydratedMetadata. It reports false, without writing
// or reloading b, when a concurrent write got there first. For callers that must
// write the whole row after a provider call, such as an ASIN metadata map
// that changes the book's identity (#2926).
func (r *BookRepo) UpdateIfUnchanged(ctx context.Context, b *models.Book, expectedUpdatedAt string) (bool, error) {
	if b == nil || b.ID == 0 || expectedUpdatedAt == "" {
		return false, fmt.Errorf("update book: invalid book snapshot")
	}
	return r.update(ctx, b, expectedUpdatedAt)
}

// ErrBookKeptChanging is returned by UpdateKeepingLocks when the row changed
// before every write it tried; nothing was written.
var ErrBookKeptChanging = errors.New("kept changing while it was being written, nothing was written")

// UpdateKeepingLocks applies apply to b and writes it with the updated_at
// guard, so a lock the user set between the caller's read and this write is
// not overwritten by the caller's snapshot. When the row moved, b is
// reloaded, apply runs again against the current locks, and the write is
// tried again, three writes in all; after that it returns
// ErrBookKeptChanging and the caller decides whether that is a skip or a
// failure. A book with no updated_at, such as one created earlier in the
// same run, is written directly.
func (r *BookRepo) UpdateKeepingLocks(ctx context.Context, b *models.Book, apply func(*models.Book)) error {
	apply(b)
	if b.UpdatedAtRaw == "" {
		return r.Update(ctx, b)
	}
	for attempt := 1; ; attempt++ {
		written, err := r.UpdateIfUnchanged(ctx, b, b.UpdatedAtRaw)
		if err != nil || written {
			return err
		}
		if err := r.ReloadHydratedBook(ctx, b); err != nil {
			return err
		}
		if attempt >= 3 {
			return fmt.Errorf("book %d: %w", b.ID, ErrBookKeptChanging)
		}
		apply(b)
	}
}

// update writes every column of b. A non-empty expectedUpdatedAt adds the
// stored-text updated_at precondition.
func (r *BookRepo) update(ctx context.Context, b *models.Book, expectedUpdatedAt string) (bool, error) {
	now := time.Now().UTC()
	genresJSON, err := json.Marshal(b.Genres)
	if err != nil {
		return false, fmt.Errorf("marshal book genres: %w", err)
	}

	mediaType := b.MediaType
	if mediaType == "" {
		mediaType = models.MediaTypeEbook
	}

	// Keep dedup_key in lockstep with the title (#940). applyBookFields in both
	// importers rewrites Title on every update, so recomputing here prevents a
	// stale key after a title edit/refresh from silently breaking future binds.
	b.DedupKey = indexer.CanonicalDedupKey(b.Title)
	// The language is canonicalised here, at the one place every write passes
	// through, so a provider or copy site that hands over a raw code ("nob",
	// "deu", "en") cannot undo the startup backfill (#3086).
	b.Language = models.NormalizeLanguageCode(b.Language)

	lockedJSON, err := json.Marshal(lockedOrEmpty(b.LockedFields))
	if err != nil {
		return false, fmt.Errorf("marshal book locked_fields: %w", err)
	}

	query := `
		UPDATE books SET foreign_id=?, author_id=?, title=?, sort_title=?, original_title=?, description=?, image_url=?,
		                 release_date=?, genres=?, average_rating=?, ratings_count=?,
		                 monitored=?, status=?, any_edition_ok=?, selected_edition_id=?,
		                 file_path=?, language=?, media_type=?, narrator=?, duration_seconds=?, asin=?,
		                 metadata_provider=?, dedup_key=?, sort_key=?, search_key=?,
		                 locked_fields=?, last_metadata_refresh_at=?, updated_at=?,
		                 ebook_file_path=?, audiobook_file_path=?
		WHERE id=?`
	args := []any{
		b.ForeignID, b.AuthorID, b.Title, b.SortTitle, b.OriginalTitle, b.Description, b.ImageURL,
		timeArg(b.ReleaseDate), string(genresJSON), b.AverageRating, b.RatingsCount,
		b.Monitored, b.Status, b.AnyEditionOK, b.SelectedEditionID,
		b.FilePath, b.Language, mediaType, b.Narrator, b.DurationSeconds, b.ASIN,
		b.MetadataProvider, b.DedupKey, bookSortKey(b.SortTitle, b.Title), textutil.FoldForSearch(b.Title),
		string(lockedJSON), timeArg(b.LastMetadataRefreshAt), timeValueArg(now),
		b.EbookFilePath, b.AudiobookFilePath, b.ID,
	}
	if expectedUpdatedAt != "" {
		query += ` AND CAST(updated_at AS TEXT)=?`
		args = append(args, expectedUpdatedAt)
	}
	res, err := r.exec.ExecContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("update book %d: %w", b.ID, err)
	}
	if expectedUpdatedAt != "" {
		n, err := res.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("check update for book %d: %w", b.ID, err)
		}
		if n == 0 {
			return false, nil
		}
	}
	b.UpdatedAt = now
	b.UpdatedAtRaw = timeValueText(now)
	return true, nil
}

// UpdateHydratedMetadata persists only the fields written by edition hydration
// and audiobook enrichment, provided the book has not changed since fetching
// began. A concurrent edit wins the entire write; b is reloaded in that case so
// callers cannot act on discarded ASINs, metadata, or locks.
//
// expectedUpdatedAt is the snapshot's UpdatedAtRaw. It is compared as stored
// text because legacy rows hold shapes a reformatted time.Time never matches.
func (r *BookRepo) UpdateHydratedMetadata(ctx context.Context, b *models.Book, expectedUpdatedAt string) (bool, error) {
	if b == nil || b.ID == 0 || expectedUpdatedAt == "" {
		return false, fmt.Errorf("update hydrated metadata: invalid book snapshot")
	}
	mediaType := b.MediaType
	if mediaType == "" {
		mediaType = models.MediaTypeEbook
	}
	b.Language = models.NormalizeLanguageCode(b.Language)
	now := time.Now().UTC()
	res, err := r.exec.ExecContext(ctx, `
		UPDATE books SET language=?, image_url=?, media_type=?, status=?, asin=?,
		                 narrator=?, duration_seconds=?, description=?, updated_at=?
		WHERE id=? AND CAST(updated_at AS TEXT)=?`,
		b.Language, b.ImageURL, mediaType, b.Status, b.ASIN,
		b.Narrator, b.DurationSeconds, b.Description, timeValueArg(now),
		b.ID, expectedUpdatedAt)
	if err != nil {
		return false, fmt.Errorf("update hydrated metadata for book %d: %w", b.ID, err)
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check hydrated metadata update for book %d: %w", b.ID, err)
	}
	if updated > 0 {
		b.UpdatedAt = now
		b.UpdatedAtRaw = timeValueText(now)
		return true, nil
	}
	return false, r.ReloadHydratedBook(ctx, b)
}

// ReloadHydratedBook refreshes persisted state without dropping the provider
// context that ingestion still needs after hydration.
func (r *BookRepo) ReloadHydratedBook(ctx context.Context, b *models.Book) error {
	current, err := r.GetByID(ctx, b.ID)
	if err != nil {
		return fmt.Errorf("reload book %d after hydration: %w", b.ID, err)
	}
	if current == nil {
		return fmt.Errorf("reload book %d after hydration: %w", b.ID, sql.ErrNoRows)
	}
	// A concurrent rebind makes the old work's provider context invalid.
	if current.ForeignID == b.ForeignID && current.MetadataProvider == b.MetadataProvider {
		current.SeriesRefs = b.SeriesRefs
		current.ProviderISBNs = b.ProviderISBNs
		current.CreditedAuthorForeignIDs = b.CreditedAuthorForeignIDs
		current.HardcoverForeignID = b.HardcoverForeignID
		current.IsCompilation = b.IsCompilation
		current.EditionCount = b.EditionCount
		current.AuthorUnmonitored = b.AuthorUnmonitored
	}
	*b = *current
	return nil
}

// FillMissingAudiobookDuration persists a duration derived from edition metadata
// without rewriting a book that may have changed during the provider fetch.
// The lock is tested on the stored row, so a duration the user locked empty
// after the fetch began stays empty.
// After either a successful write or a guarded-write miss, b is refreshed so
// callers use the current identity, duration, and monitoring state together.
func (r *BookRepo) FillMissingAudiobookDuration(ctx context.Context, b *models.Book) (bool, error) {
	if b == nil || b.ID == 0 || b.DurationSeconds <= 0 {
		return false, fmt.Errorf("fill missing audiobook duration: invalid book")
	}
	if b.MediaType != models.MediaTypeAudiobook && b.MediaType != models.MediaTypeBoth {
		return false, nil
	}
	now := time.Now().UTC()
	res, err := r.exec.ExecContext(ctx, `
		UPDATE books SET duration_seconds = ?, updated_at = ?
		WHERE id = ? AND foreign_id = ? AND metadata_provider = ? AND media_type = ?
		  AND asin = ? AND duration_seconds <= 0
		  AND NOT EXISTS (SELECT 1 FROM json_each(COALESCE(books.locked_fields, '[]')) WHERE value = ?)`,
		b.DurationSeconds, timeValueArg(now), b.ID, b.ForeignID, b.MetadataProvider, b.MediaType, b.ASIN,
		models.BookFieldDurationSeconds)
	if err != nil {
		return false, fmt.Errorf("fill missing audiobook duration for book %d: %w", b.ID, err)
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check audiobook duration update for book %d: %w", b.ID, err)
	}
	return updated > 0, r.ReloadHydratedBook(ctx, b)
}

// MarkWantedMonitored updates only the fields needed to queue a book for
// searching, preserving metadata that may not be present on sparse callers.
func (r *BookRepo) MarkWantedMonitored(ctx context.Context, id int64) error {
	now := time.Now().UTC()
	_, err := r.db.ExecContext(ctx,
		`UPDATE books SET status = ?, monitored = 1, updated_at = ? WHERE id = ?`,
		models.BookStatusWanted, timeValueArg(now), id)
	if err != nil {
		return fmt.Errorf("mark book %d wanted: %w", id, err)
	}
	return nil
}

// AddBookFile records a new on-disk file in book_files and refreshes the
// book's aggregate status. Multiple files for the same format are all tracked
// (e.g. epub + mobi + pdf from a multi-file download).
//
// Re-adding a path the book already tracks is a no-op success. A path another
// existing book tracks returns *PathOwnedError (match it with errors.As) and
// records nothing, so a caller can never report an import that tracked
// nothing as a success (#2937). A row left by a deleted book is taken over.
func (r *BookRepo) AddBookFile(ctx context.Context, bookID int64, format, path string) error {
	if _, err := r.trackBookFile(ctx, bookID, format, path); err != nil {
		return err
	}
	return r.refreshBookStatus(ctx, bookID)
}

// AddBookFileIfMissing records a new on-disk file and reports whether this call
// made the row the book's, refreshing the book's aggregate status either way.
// See BookFileRepo.AddIfMissing for why the caller needs to know (#1635). A
// path another book owns returns *PathOwnedError, as AddBookFile does.
func (r *BookRepo) AddBookFileIfMissing(ctx context.Context, bookID int64, format, path string) (bool, error) {
	res, err := r.trackBookFile(ctx, bookID, format, path)
	if err != nil {
		return false, err
	}
	return res.Created(), r.refreshBookStatus(ctx, bookID)
}

// trackBookFile is BookFileRepo.Track with the orphan takeover logged, since
// it changes a row the caller did not create.
func (r *BookRepo) trackBookFile(ctx context.Context, bookID int64, format, path string) (TrackResult, error) {
	res, err := r.files.Track(ctx, bookID, format, path)
	if err == nil && res.Outcome == TrackReclaimedOrphan {
		slog.Warn("book_files: took over a row left by a deleted book",
			"path", path, "bookID", bookID, "deletedBookID", res.PreviousBookID)
	}
	return res, err
}

// MoveBookFile makes toBookID the owner of path and refreshes the status of
// both books, returning the previous owner (0 when the path was untracked).
// Only an explicit user action that says the file belongs to toBookID (Fix
// match) may call this; an import must use AddBookFile, which refuses (#2937).
func (r *BookRepo) MoveBookFile(ctx context.Context, path string, toBookID int64, format string) (int64, error) {
	prev, err := r.files.MoveToBook(ctx, toBookID, format, path)
	if err != nil {
		return 0, err
	}
	if prev != 0 && prev != toBookID {
		if err := r.refreshBookStatus(ctx, prev); err != nil {
			return prev, err
		}
	}
	return prev, r.refreshBookStatus(ctx, toBookID)
}

// ListFiles returns all book_files rows for the given book.
func (r *BookRepo) ListFiles(ctx context.Context, bookID int64) ([]models.BookFile, error) {
	return r.files.ListByBook(ctx, bookID)
}

// RemoveBookFile deletes the book_files row for the given on-disk path and
// refreshes the book's aggregate status. Returns the updated book, or nil if
// the path was not in book_files.
func (r *BookRepo) RemoveBookFile(ctx context.Context, path string) (*models.Book, error) {
	bookID, err := r.files.DeleteByPath(ctx, path)
	if err != nil {
		return nil, err
	}
	if bookID == 0 {
		return nil, nil // not tracked
	}
	b, err := r.GetByID(ctx, bookID)
	if err != nil || b == nil {
		return nil, err
	}
	if err := r.refreshBookStatus(ctx, bookID); err != nil {
		return nil, err
	}
	return r.GetByID(ctx, bookID)
}

// UntrackFilePath removes the book_files row for an on-disk path and refreshes
// the owning book's aggregate status, returning the book id (0 when the path
// was not tracked). The file on disk is never touched.
//
// Unlike RemoveBookFile this routes the delete through r.exec, so it is safe
// inside calibre.Rollback's transaction. Rollback needs it to unwind a file row
// a Calibre run inserted against a book that already existed, where the
// book_files FK cascade does not apply because the book itself survives
// (#1635). Refreshing the status matters: dropping the row can leave a
// monitored format with nothing behind it.
func (r *BookRepo) UntrackFilePath(ctx context.Context, path string) (int64, error) {
	var bookID int64
	err := r.exec.QueryRowContext(ctx, `SELECT book_id FROM book_files WHERE path = ?`, path).Scan(&bookID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("untrack file path lookup: %w", err)
	}
	if _, err := r.exec.ExecContext(ctx, `DELETE FROM book_files WHERE path = ?`, path); err != nil {
		return 0, fmt.Errorf("untrack file path delete: %w", err)
	}
	if err := r.refreshBookStatus(ctx, bookID); err != nil {
		return bookID, err
	}
	return bookID, nil
}

// PathOwnedByOtherBook reports whether an on-disk path is still registered in
// book_files under a book other than excludeBookID. See
// BookFileRepo.PathOwnedByOtherBook (#1368).
func (r *BookRepo) PathOwnedByOtherBook(ctx context.Context, path string, excludeBookID int64) (bool, error) {
	return r.files.PathOwnedByOtherBook(ctx, path, excludeBookID)
}

// EbookFileTrackedByBook reports whether bookID's own ebook row names exactly
// path. See BookFileRepo.EbookFileTrackedByBook (#3561).
func (r *BookRepo) EbookFileTrackedByBook(ctx context.Context, path string, bookID int64) (bool, error) {
	return r.files.EbookFileTrackedByBook(ctx, path, bookID)
}

// PathUnderLiveOtherBookDir is PathUnderOtherBookDir ignoring rows left by
// deleted books. For import pre-checks, never for a delete guard. See
// BookFileRepo.PathUnderLiveOtherBookDir.
func (r *BookRepo) PathUnderLiveOtherBookDir(ctx context.Context, path string, excludeBookID int64) (bool, error) {
	return r.files.PathUnderLiveOtherBookDir(ctx, path, excludeBookID)
}

// PathUnderOtherBookDir reports whether a book other than
// excludeBookID tracks a folder that contains path. See
// BookFileRepo.PathUnderOtherBookDir (#3336).
func (r *BookRepo) PathUnderOtherBookDir(ctx context.Context, path string, excludeBookID int64) (bool, error) {
	return r.files.PathUnderOtherBookDir(ctx, path, excludeBookID)
}

// PathsUnderForOtherBooks returns the book_files paths below dir that other
// books track, matched without regard to ASCII case. See
// BookFileRepo.PathsUnderForOtherBooks.
func (r *BookRepo) PathsUnderForOtherBooks(ctx context.Context, dir string, excludeBookID int64) ([]string, error) {
	return r.files.PathsUnderForOtherBooks(ctx, dir, excludeBookID)
}

// LivePathsUnderForOtherBooks is PathsUnderForOtherBooks ignoring rows left by
// deleted books. For guarding a folder move or merge, never a delete. See
// BookFileRepo.LivePathsUnderForOtherBooks.
func (r *BookRepo) LivePathsUnderForOtherBooks(ctx context.Context, dir string, excludeBookID int64) ([]string, error) {
	return r.files.LivePathsUnderForOtherBooks(ctx, dir, excludeBookID)
}

// PathOwnedByLiveOtherBook is PathOwnedByOtherBook ignoring a row left by a
// deleted book. For pre-checks of a write that takes such a row over, never
// for a delete guard. See BookFileRepo.PathOwnedByLiveOtherBook.
func (r *BookRepo) PathOwnedByLiveOtherBook(ctx context.Context, path string, excludeBookID int64) (bool, error) {
	return r.files.PathOwnedByLiveOtherBook(ctx, path, excludeBookID)
}

// ListLiveFileOwners returns the (book, path, format) of every tracked file of
// an existing book. See BookFileRepo.ListLiveFileOwners.
func (r *BookRepo) ListLiveFileOwners(ctx context.Context) ([]FileOwner, error) {
	return r.files.ListLiveFileOwners(ctx)
}

// ListAllBookFilePaths returns every path in book_files.
// Used by ScanLibrary to build the set of already-tracked files efficiently.
func (r *BookRepo) ListAllBookFilePaths(ctx context.Context) ([]string, error) {
	return r.files.ListAllPaths(ctx)
}

// BookFilesFingerprint returns a (count, maxID) snapshot read directly from
// book_files, so a cache derived from it (the manual-import scan's
// tracked-file index, #2480) can tell whether it needs to rebuild. See
// BookFileRepo.Fingerprint for why this reads the table instead of an
// in-process counter.
func (r *BookRepo) BookFilesFingerprint(ctx context.Context) (int64, int64, error) {
	return r.files.Fingerprint(ctx)
}

// BookFilesPathEpoch returns the in place path rewrite counter for book_files
// (see BookFileRepo.PathEpoch). Fingerprint alone misses the reorganize
// action's UpdatePath, which changes neither the row count nor the max id.
func (r *BookRepo) BookFilesPathEpoch() uint64 {
	return r.files.PathEpoch()
}

// ListFilesForBooks returns every book_files row for the given book IDs in a
// single query, grouped by book_id. Replaces an N+1 ListFiles-per-book call
// (the manual-import scan's confident-match format check, #2480).
func (r *BookRepo) ListFilesForBooks(ctx context.Context, bookIDs []int64) (map[int64][]models.BookFile, error) {
	return r.files.ListByBooks(ctx, bookIDs)
}

// FileByPath returns the book_files row recorded at path, or nil when the path
// is not tracked. Used by Fix match's correct-match-only mode (#2055) to find
// the row it relinks and the format it was recorded as.
func (r *BookRepo) FileByPath(ctx context.Context, path string) (*models.BookFile, error) {
	return r.files.GetByPath(ctx, path)
}

// GetByTrackedPath returns the existing book whose book_files hold path, or
// nil when no live book tracks it. The path is compared exactly; callers pass
// it cleaned, the way it was recorded.
func (r *BookRepo) GetByTrackedPath(ctx context.Context, path string) (*models.Book, error) {
	id, err := r.files.LiveOwnerOfPath(ctx, path)
	if err != nil || id == 0 {
		return nil, err
	}
	return r.GetByID(ctx, id)
}

// ListBookFiles returns the book_files rows for a single book.
func (r *BookRepo) ListBookFiles(ctx context.Context, bookID int64) ([]models.BookFile, error) {
	return r.files.ListByBook(ctx, bookID)
}

// BookIDForFile returns the owning book id for a book_files row id (0 if none).
func (r *BookRepo) BookIDForFile(ctx context.Context, fileID int64) (int64, error) {
	return r.files.BookIDForFile(ctx, fileID)
}

// UpdateBookFilePath repoints a tracked book_files row at newPath (after the
// library reorganize action moved the file on disk, #1181) and refreshes the
// owning book's aggregate status so the computed ebook/audiobook path views
// track the new location.
func (r *BookRepo) UpdateBookFilePath(ctx context.Context, fileID, bookID int64, newPath string) error {
	if err := r.files.UpdatePath(ctx, fileID, newPath); err != nil {
		return err
	}
	return r.refreshBookStatus(ctx, bookID)
}

// legacyFilePathFor picks the value for the legacy books.file_path column,
// preferring the path that matches the book's own media type. An
// audiobook-only book whose file_path pointed at a stray ebook is what made
// the formatless download endpoint serve the wrong format.
//
// Callers coming from refreshBookStatus can no longer reach the first arm
// (inventory widening turns any book holding both paths into 'both' before
// this runs, and with one path every arm agrees), so it is pinned by its own
// unit test rather than through refreshBookStatus. It is kept because the
// column's contract is "the path this book's media type describes", and that
// should not silently depend on the widening staying unconditional.
func legacyFilePathFor(mediaType, ebookPath, audiobookPath string) string {
	switch {
	case mediaType == models.MediaTypeAudiobook && audiobookPath != "":
		return audiobookPath
	case ebookPath != "":
		return ebookPath
	case audiobookPath != "":
		return audiobookPath
	default:
		return ""
	}
}

// refreshBookStatus recomputes the aggregate status for a book from its
// current book_files rows and updates both the status and legacy columns.
// It queries book_files directly so the result is always authoritative,
// bypassing the legacy-column fallback in bookColumns.
//
// It writes only the five columns it derives, guarded on the two it derives
// them from (#2375). It used to write the whole row back through Update from
// the snapshot it read at the top, so a user edit that landed in between (an
// unmonitor, a rename, a media type change) was silently reverted by an
// import recording its file. When media_type or status changed under it, the
// guard misses and the derivation runs again against the new values.
func (r *BookRepo) refreshBookStatus(ctx context.Context, bookID int64) error {
	const attempts = 5
	for range attempts {
		written, err := r.refreshBookStatusOnce(ctx, bookID)
		if err != nil || written {
			return err
		}
	}
	return fmt.Errorf("refreshBookStatus: book %d kept changing under the status refresh", bookID)
}

// refreshBookStatusLoaded is a test seam: when set, it runs after
// refreshBookStatus has read the book and before it writes, which is the
// window a concurrent edit has to land in (#2375).
var refreshBookStatusLoaded func(bookID int64)

// refreshBookStatusDerived is the same kind of seam, run once the paths have
// been derived from book_files and before the write.
var refreshBookStatusDerived func(bookID int64)

// refreshBookStatusOnce is one guarded attempt. It reports false, having
// written nothing, when media_type or status changed since it read the book.
// A book that no longer exists counts as written: there is nothing to refresh.
func (r *BookRepo) refreshBookStatusOnce(ctx context.Context, bookID int64) (bool, error) {
	b, err := r.GetByID(ctx, bookID)
	if err != nil {
		return false, fmt.Errorf("refreshBookStatus: load book: %w", err)
	}
	if b == nil {
		return true, nil
	}
	readMediaType, readStatus := b.MediaType, b.Status
	// The stored path columns are guarded too, read raw: GetByID renders
	// them through bookColumns' book_files view, which is not what the guard
	// compares against. A concurrent refresh that moved a path (a reorganize
	// running UpdateBookFilePath) changes only these, and writing back this
	// attempt's older derivation would put the old path back.
	var readEbookPath, readAudiobookPath sql.NullString
	if err := r.exec.QueryRowContext(ctx,
		`SELECT ebook_file_path, audiobook_file_path FROM books WHERE id=?`, bookID).
		Scan(&readEbookPath, &readAudiobookPath); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return false, fmt.Errorf("refreshBookStatus: read stored paths: %w", err)
	}
	if refreshBookStatusLoaded != nil {
		refreshBookStatusLoaded(bookID)
	}

	// Query book_files directly to get the path each format should render.
	// Reading the rows rather than the book we just loaded is what lets
	// removing the last book_files entry correctly clear the field, and it is
	// the value bookColumns now reads back (see its comment).
	ebookPath, err := r.derivedFormatPath(ctx, bookID, models.MediaTypeEbook)
	if err != nil {
		return false, fmt.Errorf("refreshBookStatus: read ebook path: %w", err)
	}
	audiobookPath, err := r.derivedFormatPath(ctx, bookID, models.MediaTypeAudiobook)
	if err != nil {
		return false, fmt.Errorf("refreshBookStatus: read audiobook path: %w", err)
	}

	b.EbookFilePath = ebookPath
	b.AudiobookFilePath = audiobookPath
	if refreshBookStatusDerived != nil {
		refreshBookStatusDerived(bookID)
	}

	// Inventory-driven widening: media_type records acquisition intent, but a
	// file on disk makes that intent moot. Without this, a book carrying both
	// formats in book_files while declaring one of them renders every file
	// through the declared type — the wrong badge, the wrong download, and a
	// delete dialog naming one path while the handler removes both.
	//
	// Deliberately NOT gated on the #1732 media-type pin: that pin guards
	// Hardcover *hydration* (bookhydrate.Options.MediaTypePinned), which
	// widened books from metadata alone — "this work has an audio edition
	// somewhere". Here the audiobook is already imported.
	widened := false
	if ebookPath != "" && audiobookPath != "" && b.MediaType != models.MediaTypeBoth {
		widened = true
		b.MediaType = models.MediaTypeBoth
	}

	// Derive status from which formats still need files.
	if !b.NeedsEbook() && !b.NeedsAudiobook() {
		b.Status = models.BookStatusImported
	} else if b.Status == models.BookStatusImported {
		b.Status = models.BookStatusWanted
	}

	// Keep legacy file_path column in sync.
	b.FilePath = legacyFilePathFor(b.MediaType, ebookPath, audiobookPath)

	mediaType := b.MediaType
	if mediaType == "" {
		mediaType = models.MediaTypeEbook
	}
	// The guard compares against what was read, so a NULL or empty column
	// still matches: COALESCE on both sides keeps the comparison honest for
	// legacy rows. The path columns compare with IS, which matches a NULL
	// read as NULL.
	res, err := r.exec.ExecContext(ctx, `
		UPDATE books SET ebook_file_path=?, audiobook_file_path=?, media_type=?, status=?,
		                 file_path=?, updated_at=?
		WHERE id=? AND COALESCE(media_type,'')=? AND COALESCE(status,'')=?
		  AND ebook_file_path IS ? AND audiobook_file_path IS ?`,
		b.EbookFilePath, b.AudiobookFilePath, mediaType, b.Status,
		b.FilePath, timeValueArg(time.Now().UTC()),
		bookID, readMediaType, readStatus, readEbookPath, readAudiobookPath)
	if err != nil {
		return false, fmt.Errorf("update book %d: %w", bookID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check status refresh for book %d: %w", bookID, err)
	}
	if n == 0 {
		return false, nil
	}
	if widened {
		// Log it: this changes a user-visible field the user may have set
		// themselves, and a silent flip has no answer to "why did my book
		// become dual-format".
		slog.Info("widened media_type from on-disk inventory",
			"book_id", b.ID, "title", b.Title, "from", readMediaType, "to", models.MediaTypeBoth)
	}
	return true, nil
}

// BookFilePathResolves reports whether a tracked book file path still points
// at something on disk. Exported so the library scan's stale-path sweep
// decides with exactly the same test refreshBookStatus will apply.
//
// It is deliberately asymmetric: only a definite "does not exist" counts as
// gone. A permission error, an I/O error or a stalled network mount all leave
// the row trusted, because those say "we cannot read this right now", not
// "this file moved". That is the same rule the ABS importer's prune uses
// (pruneVanishedFormatPaths, #1692), and it is what keeps a flaky share from
// changing which row a whole library renders.
func BookFilePathResolves(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return !os.IsNotExist(err)
}

// derivedFormatPath picks the path a book renders for one format: the
// lowest-id book_files row whose file still resolves on disk. For ebooks a
// book holding several formats renders the most preferred one (EbookFormatRank:
// EPUB, KEPUB, AZW3, MOBI, PDF, the rest), lowest id breaking a tie, so the
// result does not depend on which format happened to be imported first
// (#3467). Nothing is deleted or demoted: every file stays in book_files.
//
// The plain "lowest id wins" rule this replaces is what made #2186 visible.
// BookFileRepo.Add is INSERT OR IGNORE, so registering a file at a new
// location appends a row instead of replacing the old one; the older row kept
// the lower id, so a book whose folder had been renamed rendered the dead path
// forever while still reporting Imported.
//
// When no row resolves the lowest-id row is returned unchanged, which is the
// pre-#2186 answer. That fallback is the whole reason this is safe to run on
// the write path: an unmounted volume makes every path under it vanish at
// once, and the right response to "all of this book's files are missing" is to
// keep rendering what we always rendered, not to blank the field and flip a
// library back to Wanted. Nothing is deleted either way — a row whose file is
// gone stays in book_files, listed on the book's Files tab, where the
// DB-only deregister action (#1692) can remove it.
//
// Cost: one os.Stat per format for the single-file books that are the norm,
// and it runs only from refreshBookStatus (AddBookFile, RemoveBookFile,
// UpdateBookFilePath), never on a read.
func (r *BookRepo) derivedFormatPath(ctx context.Context, bookID int64, format string) (string, error) {
	// r.exec, not r.db: refreshBookStatus runs inside calibre.Rollback's single
	// transaction when a book file is untracked, and MaxOpenConns is 1, so a
	// read on the bare pool would deadlock against the open writer (#1635).
	rows, err := r.exec.QueryContext(ctx,
		`SELECT COALESCE(path,'') FROM book_files WHERE book_id=? AND format=? ORDER BY id`,
		bookID, format)
	if err != nil {
		return "", fmt.Errorf("derivedFormatPath: query %s files: %w", format, err)
	}
	defer rows.Close()

	var first string
	var vanished []string
	live := ""
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return "", fmt.Errorf("derivedFormatPath: scan %s path: %w", format, err)
		}
		if first == "" {
			first = path
		}
		if BookFilePathResolves(path) {
			if live == "" || (format == models.MediaTypeEbook && EbookFormatLess(path, live)) {
				live = path
			}
			continue
		}
		vanished = append(vanished, path)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("derivedFormatPath: read %s files: %w", format, err)
	}

	if live == "" {
		// Either the book has no rows for this format, or none of them
		// resolve. Both cases keep the old answer.
		return first, nil
	}
	for _, stale := range vanished {
		// Warn, not Debug: this is a row the user has to deregister by hand,
		// and the in-app log view is where they will find out it exists.
		slog.Warn("book file row points at a path that no longer exists",
			"book_id", bookID, "format", format, "missing", stale, "rendering", live)
	}
	return live, nil
}

// DerivedEbookPath is the ebook path the book would render right now, without
// writing it. The library scan's sweep compares it with the stored column to
// find books still rendering a less preferred format (#3467).
func (r *BookRepo) DerivedEbookPath(ctx context.Context, bookID int64) (string, error) {
	return r.derivedFormatPath(ctx, bookID, models.MediaTypeEbook)
}

// RefreshBookStatus recomputes a book's aggregate status and the file paths it
// renders from its current book_files rows. Exported for the library scan's
// stale-path sweep (#2186): a book that broke before this fix shipped has no
// pending AddBookFile to trigger the recompute, so the scan re-derives it.
func (r *BookRepo) RefreshBookStatus(ctx context.Context, bookID int64) error {
	return r.refreshBookStatus(ctx, bookID)
}

// MultiFileBookPaths returns, for every book that tracks more than one file of
// the same format, the paths that book currently renders. Used by the library
// scan's stale-path sweep (#2186) to find the books worth re-deriving without
// writing to every book in the library: only a book with a same-format sibling
// can have had a live row outranked by a dead one.
func (r *BookRepo) MultiFileBookPaths(ctx context.Context) ([]BookRenderedPaths, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT b.id, COALESCE(b.ebook_file_path, ''), COALESCE(b.audiobook_file_path, '')
		 FROM books b
		 WHERE b.id IN (
		     SELECT book_id FROM book_files GROUP BY book_id, format HAVING COUNT(*) > 1
		 )`)
	if err != nil {
		return nil, fmt.Errorf("multi-file book paths: %w", err)
	}
	defer rows.Close()

	var out []BookRenderedPaths
	for rows.Next() {
		var p BookRenderedPaths
		if err := rows.Scan(&p.BookID, &p.EbookPath, &p.AudiobookPath); err != nil {
			return nil, fmt.Errorf("multi-file book paths scan: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("multi-file book paths rows: %w", err)
	}
	return out, nil
}

// BookRenderedPaths is one row of MultiFileBookPaths: the paths a book
// currently renders for each format.
type BookRenderedPaths struct {
	BookID        int64
	EbookPath     string
	AudiobookPath string
}

// SetFormatFilePath records the on-disk path for a specific format and
// recomputes the book's aggregate status. It now writes to book_files
// (allowing multiple files per format) rather than overwriting a single column.
// Callers processing multiple files should call AddBookFile for each file.
// SetFormatFilePath is retained for single-canonical-path callers (e.g.
// audiobook folder imports, rescan).
func (r *BookRepo) SetFormatFilePath(ctx context.Context, id int64, mediaType, filePath string) error {
	return r.AddBookFile(ctx, id, mediaType, filePath)
}

// SetFilePath is a backward-compatible wrapper around SetFormatFilePath that
// infers the format from the book's current media_type. Callers that know the
// explicit format should use SetFormatFilePath directly.
func (r *BookRepo) SetFilePath(ctx context.Context, id int64, filePath string) error {
	// No fallback write when the book can't be loaded: a bare UPDATE of
	// books.file_path would skip book_files and refreshBookStatus, and for a
	// missing row it matched nothing yet still reported success (#2819).
	b, err := r.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("load book %d: %w", id, err)
	}
	if b == nil {
		return fmt.Errorf("book %d not found", id)
	}
	mediaType := b.MediaType
	if mediaType == models.MediaTypeBoth {
		mediaType = models.MediaTypeEbook // shouldn't happen; default to ebook
	}
	return r.SetFormatFilePath(ctx, id, mediaType, filePath)
}

// SetLanguage persists a book's language code. Used by the importer to fill an
// empty language from an embedded EPUB dc:language at import time (#1160); the
// caller is responsible for gating on an empty existing value and an unlocked
// language field. Advance updated_at so pending hydration sees the change.
func (r *BookRepo) SetLanguage(ctx context.Context, id int64, language string) error {
	language = models.NormalizeLanguageCode(language)
	_, err := r.exec.ExecContext(ctx, "UPDATE books SET language=?, updated_at=? WHERE id=?",
		language, timeValueArg(time.Now().UTC()), id)
	return err
}

// SetImageURL replaces one book's image_url without touching any other
// column. Used by the Calibre importer to give a book its library cover
// (#2564) when no metadata provider has supplied one.
func (r *BookRepo) SetImageURL(ctx context.Context, id int64, imageURL string) error {
	_, err := r.exec.ExecContext(ctx, "UPDATE books SET image_url=?, updated_at=? WHERE id=?",
		imageURL, timeValueArg(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("set book %d image_url: %w", id, err)
	}
	return nil
}

// FillImageURL sets a book's cover only while it has none, and reports
// whether it did. Covers read from a book's own file use it, so a provider
// cover that lands between reading the book and writing the cover is kept.
func (r *BookRepo) FillImageURL(ctx context.Context, id int64, imageURL string) (bool, error) {
	res, err := r.exec.ExecContext(ctx, "UPDATE books SET image_url=?, updated_at=? WHERE id=? AND image_url=''",
		imageURL, timeValueArg(time.Now().UTC()), id)
	if err != nil {
		return false, fmt.Errorf("fill book %d image_url: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("fill book %d image_url: %w", id, err)
	}
	return n > 0, nil
}

// FillLanguage sets a book's language only while it has none and the field is
// not locked, and reports whether it did. The language read from a book's own
// file uses it (#1160): the library scan works from rows listed when it
// started, so a language a provider or the user set, or a lock added, between
// that list and this write must win over the file.
func (r *BookRepo) FillLanguage(ctx context.Context, id int64, language string) (bool, error) {
	language = models.NormalizeLanguageCode(language)
	if language == "" {
		return false, nil
	}
	res, err := r.exec.ExecContext(ctx, `UPDATE books SET language=?, updated_at=?
		WHERE id=? AND TRIM(language)=''
		  AND ? NOT IN (SELECT value FROM json_each(COALESCE(locked_fields, '[]')))`,
		language, timeValueArg(time.Now().UTC()), id, models.BookFieldLanguage)
	if err != nil {
		return false, fmt.Errorf("fill book %d language: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("fill book %d language: %w", id, err)
	}
	return n > 0, nil
}

// ListWithLocalImagePath returns books whose image_url is an absolute
// filesystem path rather than a URL, including excluded ones, so the #2564
// startup repair can rewrite them. Nothing in Bindery wrote such a value to
// books deliberately, but a tampered or hand-edited row is cheap to sweep
// alongside the editions that did hold one.
func (r *BookRepo) ListWithLocalImagePath(ctx context.Context) ([]models.Book, error) {
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE (books.image_url LIKE '/%' OR books.image_url LIKE '_:\\%') ORDER BY books.id", nil)
}

// ListWithFilesWithoutCover returns books that have at least one file on disk
// but no cover, so the library scan can fill the cover from the file (see
// importer.Scanner.WithCoverStore).
func (r *BookRepo) ListWithFilesWithoutCover(ctx context.Context) ([]models.Book, error) {
	return r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE books.image_url = '' AND EXISTS (SELECT 1 FROM book_files bf WHERE bf.book_id = books.id) ORDER BY books.id", nil)
}

// SetCalibreID stores the Calibre-assigned book id for the given Bindery
// book row. Called from the importer after a successful `calibredb add`.
func (r *BookRepo) SetCalibreID(ctx context.Context, id, calibreID int64) error {
	_, err := r.db.ExecContext(ctx, "UPDATE books SET calibre_id=? WHERE id=?", calibreID, id)
	return err
}

// SetCalibreIDIfUnset stores calibreID only when the book has none yet, and
// reports whether it did. The Calibre delivery worker (#2832) uses it: it may
// fill books.calibre_id from a delivery into the source library, but it never
// replaces an id something else already recorded.
func (r *BookRepo) SetCalibreIDIfUnset(ctx context.Context, id, calibreID int64) (bool, error) {
	res, err := r.db.ExecContext(ctx, "UPDATE books SET calibre_id=? WHERE id=? AND calibre_id IS NULL", calibreID, id)
	if err != nil {
		return false, fmt.Errorf("set calibre_id if unset for book %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("set calibre_id if unset rows for book %d: %w", id, err)
	}
	return n > 0, nil
}

// GetByCalibreID returns the Bindery book row that currently points at the
// given Calibre book id, or nil if none. The library import flow uses this
// as its primary idempotency key — a second import pass sees the existing
// row and updates in place instead of duplicating.
func (r *BookRepo) GetByCalibreID(ctx context.Context, calibreID int64) (*models.Book, error) {
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE calibre_id = ?", []any{calibreID})
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// FindByAuthorAndDedupKey locates a book under authorID whose stored canonical
// dedup_key equals the key computed for `title` by indexer.CanonicalDedupKey.
// It is the unscoped form of FindByAuthorAndDedupKeyVisibleTo, which the add
// and list-sync paths call (#940): because every writer computes the key with
// the same function and the key is persisted at create time, a book added
// from one source binds to the existing row from another regardless of order,
// subtitle, case, bracketed qualifier, or umlaut form.
//
// An empty computed key (blank/whitespace title) never matches: the early
// return avoids a query that would otherwise collapse every untitled row under
// an author into one. A row whose stored dedup_key is still NULL/empty
// (pre-backfill) likewise cannot match a non-empty computed key, so it is never
// falsely merged.
//
// When several rows qualify, an exact-key match is returned in preference to a
// subtitle-divergent one; see dedupCandidates.
func (r *BookRepo) FindByAuthorAndDedupKey(ctx context.Context, authorID int64, title string) (*models.Book, error) {
	return r.FindByAuthorAndDedupKeyVisibleTo(ctx, authorID, title, 0)
}

// FindByAuthorAndDedupKeyVisibleTo is FindByAuthorAndDedupKey restricted to the
// books userID can see: owned by that user or with a NULL owner, via
// QueryScopeForIncludingNull. userID 0 is unscoped and behaves exactly like
// FindByAuthorAndDedupKey.
//
// Scoping by author alone is not enough for a caller that is about to create a
// row on one user's behalf: an author can legitimately be shared (NULL owner),
// and the books hanging off it are not. The Hardcover list syncer uses this so
// one user's library row cannot silently cancel another user's import (#2766).
// It matches GetByForeignIDVisibleTo rather than the stricter
// GetByForeignIDForUser because an unowned book is in everybody's library list,
// so deduping against it is right for every caller.
func (r *BookRepo) FindByAuthorAndDedupKeyVisibleTo(ctx context.Context, authorID int64, title string, userID int64) (*models.Book, error) {
	books, err := r.dedupCandidates(ctx, authorID, title, userID)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// FindAllByAuthorAndDedupKeyVisibleTo is FindByAuthorAndDedupKeyVisibleTo
// returning every candidate, for a caller that wants to pick among them (the
// hand-made add accepts only an exact key match, #3840).
func (r *BookRepo) FindAllByAuthorAndDedupKeyVisibleTo(ctx context.Context, authorID int64, title string, userID int64) ([]models.Book, error) {
	return r.dedupCandidates(ctx, authorID, title, userID)
}

// FindAllByAuthorAndDedupKey returns every book under authorID that describes
// the same work as `title`. The ABS importer uses it to detect the *ambiguous*
// case (more than one local row qualifies) and route to review instead of
// guessing which row to bind.
func (r *BookRepo) FindAllByAuthorAndDedupKey(ctx context.Context, authorID int64, title string) ([]models.Book, error) {
	return r.dedupCandidates(ctx, authorID, title, 0)
}

// dedupCandidates is the shared two-tier work-identity lookup behind both
// FindByAuthorAndDedupKey and FindAllByAuthorAndDedupKey (#2042).
//
// The stored dedup_key is lossless — it never truncates a subtitle — so an
// equality probe alone would miss the very real case where one source spells
// out a subtitle the other drops ("Mistborn: The Final Empire" from Calibre vs
// "Mistborn" from an audiobook shelf). Candidates are therefore gathered on
// three index-friendly predicates against books(author_id, dedup_key):
//
//  1. dedup_key = <canonical key>   — the same work, spelled the same way;
//  2. dedup_key = <main-title key>  — the stored row dropped the subtitle;
//  3. dedup_key in [main+" ", main+"!") — the stored row carries a subtitle
//     this title omits. The bound is a prefix range rather than a LIKE so
//     SQLite uses the index; '!' is the byte after ' ', and keys are
//     space-normalized, so the range is exactly "main followed by more words".
//
// Predicates 2 and 3 are deliberately over-inclusive — "The Eye of the World"
// prefix-matches "The Eye of the World War". Every candidate is therefore
// re-adjudicated in Go by indexer.CompareTitles against the stored title, and
// anything it calls TitlesDifferent is dropped. That is what stops the old
// truncating key from merging "Star Wars: A New Hope" onto "Star Wars: The
// Empire Strikes Back".
//
// Exact (TitlesSame) matches shadow TitlesNeedCorroboration ones: if any row is
// an unambiguous match, the weaker candidates are not returned at all. This
// keeps the ABS ambiguity check honest — one exact match plus one
// subtitle-divergent near-miss is not an ambiguous pair.
//
// Callers that reach the TitlesNeedCorroboration tier are choosing to bind on a
// one-sided subtitle. The ABS importer corroborates with series name and
// sequence before accepting (see findBookByNormalizedTitle); callers without a
// corroborating signal (Calibre, the API add-book path) accept it, which
// preserves the pre-#2042 behaviour for that case — it is overwhelmingly one
// work whose publisher subtitle one source omitted.
// userID scopes the candidate set to the books that user can see (owned or
// NULL owner); 0 leaves it unscoped, which is what every caller but the
// Hardcover list syncer passes.
func (r *BookRepo) dedupCandidates(ctx context.Context, authorID int64, title string, userID int64) ([]models.Book, error) {
	key := indexer.CanonicalDedupKey(title)
	if key == "" {
		return nil, nil
	}
	mainKey := indexer.MainTitleKey(title)
	if mainKey == "" {
		mainKey = key
	}
	where, args := QueryScopeForIncludingNull("books.owner_user_id",
		"WHERE author_id = ? AND (books.dedup_key = ? OR books.dedup_key = ?"+
			" OR (books.dedup_key >= ? AND books.dedup_key < ?))",
		userID, authorID, key, mainKey, mainKey+" ", mainKey+"!")
	books, err := r.query(ctx,
		bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where, args)
	if err != nil {
		return nil, err
	}
	var exact, corroborate []models.Book
	for i := range books {
		switch indexer.CompareTitles(title, books[i].Title) {
		case indexer.TitlesSame:
			exact = append(exact, books[i])
		case indexer.TitlesNeedCorroboration:
			corroborate = append(corroborate, books[i])
		}
	}
	if len(exact) > 0 {
		return exact, nil
	}
	return corroborate, nil
}

// SetExcluded toggles the excluded flag on a book.
func (r *BookRepo) SetExcluded(ctx context.Context, id int64, excluded bool) error {
	v := 0
	if excluded {
		v = 1
	}
	_, err := r.db.ExecContext(ctx, "UPDATE books SET excluded=?, updated_at=? WHERE id=?", v, timeValueArg(time.Now().UTC()), id)
	return err
}

// ExcludeIfNoFiles sets the excluded flag only while the book has no file:
// no book_files row and no legacy file_path, ebook_file_path or
// audiobook_file_path. It reports whether the row was excluded. The check
// and the write are one UPDATE, so an import that lands between a caller's
// read and this call can never be excluded on a stale "no files" (#2999).
// An already excluded book with no files reports true.
func (r *BookRepo) ExcludeIfNoFiles(ctx context.Context, id int64) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE books SET excluded = 1, updated_at = ?
		WHERE id = ?
		  AND COALESCE(file_path, '') = ''
		  AND COALESCE(ebook_file_path, '') = ''
		  AND COALESCE(audiobook_file_path, '') = ''
		  AND NOT EXISTS (SELECT 1 FROM book_files WHERE book_id = books.id)`,
		timeValueArg(time.Now().UTC()), id)
	if err != nil {
		return false, fmt.Errorf("exclude book %d if no files: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (r *BookRepo) Delete(ctx context.Context, id int64) error {
	// book_files rows are removed via ON DELETE CASCADE on the FK.
	_, err := r.exec.ExecContext(ctx, "DELETE FROM books WHERE id=?", id)
	return err
}

// DeleteMetadataOnlyWantedByIDs removes the requested books only while they
// are still safe catalogue-only Wanted rows for authorID. The predicates are
// intentionally repeated at deletion time so an import or scanner that adds a
// file after a reconciliation preview wins the race and protects the row.
func (r *BookRepo) DeleteMetadataOnlyWantedByIDs(ctx context.Context, authorID int64, ids []int64) (int64, error) {
	if authorID <= 0 || len(ids) == 0 {
		return 0, nil
	}
	placeholders := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, authorID)
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	if len(placeholders) == 0 {
		return 0, nil
	}
	result, err := r.exec.ExecContext(ctx, `
		DELETE FROM books
		WHERE author_id = ?
		  AND id IN (`+strings.Join(placeholders, ",")+`)
		  AND status = ?
		  AND excluded = 0
		  AND COALESCE(file_path, '') = ''
		  AND COALESCE(ebook_file_path, '') = ''
		  AND COALESCE(audiobook_file_path, '') = ''
		  AND NOT EXISTS (SELECT 1 FROM book_files bf WHERE bf.book_id = books.id)`,
		append(args, models.BookStatusWanted)...)
	if err != nil {
		return 0, fmt.Errorf("delete metadata-only wanted books: %w", err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count deleted metadata-only wanted books: %w", err)
	}
	return deleted, nil
}

func (r *BookRepo) query(ctx context.Context, q string, args []any) ([]models.Book, error) {
	var rows *sql.Rows
	var err error
	if args != nil {
		rows, err = r.exec.QueryContext(ctx, q, args...)
	} else {
		rows, err = r.exec.QueryContext(ctx, q)
	}
	if err != nil {
		return nil, fmt.Errorf("query books: %w", err)
	}
	defer rows.Close()

	var books []models.Book
	for rows.Next() {
		var b models.Book
		var monitored, anyEditionOK, excluded int
		var genresStr string
		// Time columns are scanned as strings and parsed via
		// parseFlexibleTime so legacy rows written by Go's default
		// time.String() shape (the #914 corruption) still load.
		var releaseDateStr, lastMetadataRefreshAtStr sql.NullString
		var createdAtStr, updatedAtStr sql.NullString
		// Author columns from the LEFT JOIN. Nullable since the join may not
		// match when author_id points at a deleted author row.
		var authorID sql.NullInt64
		var authorForeignID, authorName, authorSortName sql.NullString
		var lockedFieldsStr string
		err := rows.Scan(
			&b.ID, &b.ForeignID, &b.AuthorID, &b.Title, &b.SortTitle,
			&b.OriginalTitle, &b.Description, &b.ImageURL, &releaseDateStr,
			&genresStr, &b.AverageRating, &b.RatingsCount,
			&monitored, &b.Status, &anyEditionOK, &b.SelectedEditionID,
			&b.FilePath, &b.Language, &b.MediaType,
			&b.Narrator, &b.DurationSeconds, &b.ASIN,
			&b.CalibreID, &b.MetadataProvider, &lastMetadataRefreshAtStr,
			&createdAtStr, &updatedAtStr, &b.UpdatedAtRaw,
			&b.EbookFilePath, &b.AudiobookFilePath,
			&excluded, &b.DedupKey,
			&authorID, &authorForeignID, &authorName, &authorSortName,
			&b.OwnerUserID,
			&lockedFieldsStr,
		)
		if err != nil {
			return nil, fmt.Errorf("scan book: %w", err)
		}
		_ = json.Unmarshal([]byte(lockedFieldsStr), &b.LockedFields)
		// parseFlexibleTime tolerates the Calibre and legacy-Go date
		// shapes (#914). On a truly garbage value we log and substitute
		// nil / zero so a single corrupt row does not blank out the
		// entire Books page.
		if rd, perr := parseFlexibleTime(releaseDateStr); perr != nil {
			slog.Warn("unparseable book.release_date, leaving nil", "book_id", b.ID, "value", releaseDateStr.String, "error", perr)
		} else {
			b.ReleaseDate = rd
		}
		if lm, perr := parseFlexibleTime(lastMetadataRefreshAtStr); perr != nil {
			slog.Warn("unparseable book.last_metadata_refresh_at, leaving nil", "book_id", b.ID, "value", lastMetadataRefreshAtStr.String, "error", perr)
		} else {
			b.LastMetadataRefreshAt = lm
		}
		b.CreatedAt = parseFlexibleTimeValue(createdAtStr, "books.created_at")
		b.UpdatedAt = parseFlexibleTimeValue(updatedAtStr, "books.updated_at")
		b.Monitored = monitored == 1
		b.AnyEditionOK = anyEditionOK == 1
		b.Excluded = excluded == 1
		_ = json.Unmarshal([]byte(genresStr), &b.Genres)
		// OpenLibrary machine tags ("nyt:...=2015-01-25") stored before
		// ingest dropped them are hidden on read; the next save stores the
		// clean list. Genres the user locked are theirs and are left alone,
		// and the narrow rule only matches OpenLibrary's own "key:value"
		// shape, so an unlocked genre from an Audiobookshelf import such as
		// "Time: Future" or "E=mc2" is kept too.
		if !b.IsFieldLocked(models.BookFieldGenres) {
			b.Genres = textutil.DropOpenLibraryMachineTags(b.Genres)
		}
		if b.Genres == nil {
			b.Genres = []string{}
		}
		// Populate the joined-author projection (ID + foreign ID + name +
		// sort name) when the LEFT JOIN found a row. Other Author fields
		// stay zero; the frontend reads authorName and the URL builder
		// uses book.authorId, so a minimal projection is enough. Callers
		// that need the full Author (description, image, ratings, etc.)
		// should still go through AuthorRepo.GetByID.
		if authorID.Valid {
			b.Author = &models.Author{
				ID:        authorID.Int64,
				ForeignID: authorForeignID.String,
				Name:      authorName.String,
				SortName:  authorSortName.String,
			}
		}
		books = append(books, b)
	}
	return books, rows.Err()
}

// HasABSConflictFor reports whether an Audiobookshelf metadata conflict is
// recorded for the book's field (any status). The user's choice there is a
// per-field source preference that a provider refresh must not override (#3105).
func (r *BookRepo) HasABSConflictFor(ctx context.Context, bookID int64, field string) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM abs_metadata_conflicts
		WHERE entity_type = 'book' AND local_id = ? AND field_name = ?`, bookID, field).Scan(&n)
	return n > 0, err
}
