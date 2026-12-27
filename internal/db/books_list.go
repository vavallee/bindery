package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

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
	// NoAudioEdition narrows by the audiobook-edition note. NoAudioEditionOnly
	// lists books whose latest successful Hardcover edition fetch found
	// editions and no audiobook, and that still have no audio of their own;
	// NoAudioEditionHide lists the rest. Empty does not narrow. The scheduled
	// search does not read this.
	NoAudioEdition string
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

// Values of BookListFilter.NoAudioEdition. Anything else, including empty,
// does not narrow: a value the Wanted page does not send must not hide books.
const (
	NoAudioEditionOnly = "only"
	NoAudioEditionHide = "hide"
)

// noAudiobookEditionPredicate is the Wanted note. One string, so the list
// filter and the id stamp cannot drift. editions.format is a collapsed
// string and IsAudiobook is not stored, so the note trusts the word written
// at fetch time and then refuses a book that has since gained audio of its
// own, including a file that exists only as a book_files row. COALESCE makes
// an unknown column a definite false, so the hide list still includes that row.
const noAudiobookEditionPredicate = `COALESCE(books.audiobook_edition, '') = '` + models.AudiobookEditionNone + `'
	AND (lower(books.metadata_provider) = 'hardcover' OR books.foreign_id LIKE 'hc:%')
	AND books.media_type IN ('audiobook','both')
	AND ` + audiobookFilePathSQL + ` = ''
	AND trim(coalesce(books.asin, '')) = ''
	AND books.duration_seconds <= 0
	AND trim(coalesce(books.narrator, '')) = ''
	AND lower(books.metadata_provider) NOT IN ('audible', 'audnex')
	AND books.foreign_id NOT LIKE 'audible:%'
	AND books.foreign_id NOT LIKE 'audnex:%'
	AND NOT EXISTS (
		SELECT 1 FROM book_identifiers bi
		WHERE bi.book_id = books.id AND lower(bi.provider) IN ('audible', 'audnex')
	)`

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
	switch f.NoAudioEdition {
	case NoAudioEditionOnly:
		where += " AND (" + noAudiobookEditionPredicate + ")"
	case NoAudioEditionHide:
		where += " AND NOT (" + noAudiobookEditionPredicate + ")"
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
	// search key). The audiobook-edition note correlates book_files and
	// book_identifiers from the WHERE, so it does not need those joins either.
	// Without a search the count skips the joins and the two book_files CTEs,
	// which otherwise build over the whole table to count rows they never read.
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

// IDsWithNoAudiobookEdition reports which of ids the Wanted note applies to.
// It uses noAudiobookEditionPredicate, the same text ListPageFiltered adds,
// so the stamp and the page total cannot disagree. An empty ids does not
// query. Ids that do not match are absent from the map.
func (r *BookRepo) IDsWithNoAudiobookEdition(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool)
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := r.exec.QueryContext(ctx,
		`SELECT books.id FROM books WHERE books.id IN (`+strings.Join(placeholders, ",")+`) AND (`+noAudiobookEditionPredicate+`)`,
		args...)
	if err != nil {
		return nil, fmt.Errorf("audiobook edition note: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("audiobook edition note: %w", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("audiobook edition note: %w", err)
	}
	return out, nil
}
