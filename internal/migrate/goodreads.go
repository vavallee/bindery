package migrate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// goodreadsResolvePacing is the minimum gap between provider lookups during a
// Goodreads import. A typical export is hundreds of rows and every row makes
// at least one OpenLibrary call (ISBN lookup, then a title+author search on a
// miss); OpenLibrary throttles aggressive callers. ~400ms ≈ 150 rows/minute
// keeps Bindery a polite client without making a 300-book import feel stalled.
const goodreadsResolvePacing = 400 * time.Millisecond

// GoodreadsOutcome classifies what happened to one row during resolution.
type GoodreadsOutcome string

const (
	// outcomeResolved: a book was matched and is ready to import.
	outcomeResolved GoodreadsOutcome = "resolved"
	// outcomeSkippedShelf: the row's Exclusive Shelf was excluded by the filter.
	outcomeSkippedShelf GoodreadsOutcome = "skipped_shelf"
	// outcomeSkippedExisting: a book with this foreign ID is already tracked.
	outcomeSkippedExisting GoodreadsOutcome = "skipped_existing"
	// outcomeUnresolved: no provider could match the row by ISBN or title+author.
	outcomeUnresolved GoodreadsOutcome = "unresolved"
)

// GoodreadsResolvedRow is the per-row result of the dry-run resolution pass.
// On a successful resolve, Book holds the metadata-provider book (not yet
// persisted); on a failure, Reason explains why.
type GoodreadsResolvedRow struct {
	Row     GoodreadsRow     `json:"row"`
	Outcome GoodreadsOutcome `json:"outcome"`
	Reason  string           `json:"reason,omitempty"`
	// MatchedBy records which path produced the match: "isbn13", "isbn10",
	// or "title+author". Empty for non-resolved rows.
	MatchedBy string `json:"matchedBy,omitempty"`

	// book is the resolved metadata-provider record. Not serialized — it is
	// held server-side between the preview and commit steps. Title/Author are
	// echoed back to the UI via the embedded Row.
	book *models.Book `json:"-"`
}

// GoodreadsPreview is the dry-run result returned before the user commits.
type GoodreadsPreview struct {
	// Token identifies this preview so a follow-up commit reuses the already
	// resolved books instead of re-hitting every metadata provider.
	Token string `json:"token"`

	TotalRows       int `json:"totalRows"`       // data rows in the uploaded CSV
	Resolved        int `json:"resolved"`        // rows ready to be added
	SkippedShelf    int `json:"skippedShelf"`    // filtered out by the shelf filter
	SkippedExisting int `json:"skippedExisting"` // already tracked in Bindery
	Unresolved      int `json:"unresolved"`      // no metadata match

	// ShelfFilter echoes the shelves that were imported, for the UI summary.
	ShelfFilter []string `json:"shelfFilter"`

	// Rows is the full per-row breakdown, ordered by the CSV row number.
	Rows []GoodreadsResolvedRow `json:"rows"`
}

// GoodreadsCommitResult is returned after the resolved books are persisted.
type GoodreadsCommitResult struct {
	Added   int `json:"added"`
	Skipped int `json:"skipped"` // resolved rows that turned out to already exist
	Failed  int `json:"failed"`  // resolved rows that errored on insert

	// Failures lists rows that could not be persisted, "title" → reason.
	Failures map[string]string `json:"failures,omitempty"`
}

// GoodreadsImportOptions controls a Goodreads import run.
type GoodreadsImportOptions struct {
	// Shelves is the set of Exclusive Shelf values to import. Empty means
	// the default: to-read only.
	Shelves []string

	// progress, when set, is told how many in-scope rows are finished,
	// before each further one is resolved.
	progress func(done int)
}

// inScope counts the rows the shelf filter selects.
func (o GoodreadsImportOptions) inScope(rows []GoodreadsRow) int {
	shelves := o.shelfSet()
	n := 0
	for _, row := range rows {
		if shelves[rowShelf(row)] {
			n++
		}
	}
	return n
}

// rowShelf is the row's Exclusive Shelf; exports occasionally omit it.
func rowShelf(row GoodreadsRow) string {
	if row.ExclusiveShelf == "" {
		return GoodreadsShelfToRead
	}
	return row.ExclusiveShelf
}

// shelfSet returns the effective shelf filter as a lookup set. An empty
// option defaults to {to-read}.
func (o GoodreadsImportOptions) shelfSet() map[string]bool {
	set := map[string]bool{}
	for _, s := range o.Shelves {
		s = normalizeGoodreadsShelf(s)
		if s != "" {
			set[s] = true
		}
	}
	if len(set) == 0 {
		set[GoodreadsShelfToRead] = true
	}
	return set
}

// shelfList returns the effective shelf filter as a sorted-ish slice for the
// preview summary.
func (o GoodreadsImportOptions) shelfList() []string {
	set := o.shelfSet()
	out := make([]string, 0, len(set))
	for _, s := range []string{GoodreadsShelfToRead, GoodreadsShelfCurrentlyReading, GoodreadsShelfRead} {
		if set[s] {
			out = append(out, s)
		}
	}
	return out
}

// goodreadsResolver is the metadata capability the importer needs. The
// concrete *metadata.Aggregator satisfies it; tests use a fake. Both lookups
// report which providers failed, because a resolved row's author becomes a
// permanent provider link on commit and must pass SearchOutcome.SafeToBind
// first (#2332).
type goodreadsResolver interface {
	ResolveBookByISBNWithOutcome(ctx context.Context, isbn string) (*models.Book, metadata.SearchOutcome, error)
	SearchBooksWithOutcome(ctx context.Context, query string) ([]models.Book, metadata.SearchOutcome, error)
}

// ResolveGoodreadsRows runs the dry-run resolution pass: each in-scope row is
// matched against the metadata providers (ISBN-13 → ISBN-10 → title+author)
// and classified. No data is written. The returned GoodreadsResolvedRow
// values carry the resolved (un-persisted) books so CommitGoodreadsImport can
// reuse them without a second round of provider calls.
//
// pacing is the minimum gap between provider lookups; pass 0 in tests to run
// without delay. Rows skipped by the shelf filter or already-tracked rows
// cost no provider call. Once the primary provider has failed
// primaryOutageThreshold lookups in a row, the remaining in-scope rows come
// back unresolved with the primary down reason and cost no call either
// (#2613).
func ResolveGoodreadsRows(
	ctx context.Context,
	rows []GoodreadsRow,
	opts GoodreadsImportOptions,
	resolver goodreadsResolver,
	books *db.BookRepo,
	pacing time.Duration,
) []GoodreadsResolvedRow {
	shelves := opts.shelfSet()
	out := make([]GoodreadsResolvedRow, 0, len(rows))
	outage := &primaryOutage{}

	var ticker *time.Ticker
	if pacing > 0 {
		ticker = time.NewTicker(pacing)
		defer ticker.Stop()
	}
	pace := func() {
		if ticker == nil {
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
		}
	}

	done := 0
	for _, row := range rows {
		resolved := GoodreadsResolvedRow{Row: row}

		// Shelf filter — cheap, no provider call.
		shelf := rowShelf(row)
		if !shelves[shelf] {
			resolved.Outcome = outcomeSkippedShelf
			resolved.Reason = fmt.Sprintf("shelf %q not selected", shelf)
			out = append(out, resolved)
			continue
		}

		if opts.progress != nil {
			opts.progress(done)
		}
		done++

		if err := ctx.Err(); err != nil {
			resolved.Outcome = outcomeUnresolved
			resolved.Reason = "import cancelled"
			out = append(out, resolved)
			continue
		}

		// The primary stopped answering earlier in this run. Asking again
		// costs about a minute per ISBN lookup, and nothing it returned
		// could bind while the primary was failing (#2613).
		if outage.down() {
			resolved.Outcome = outcomeUnresolved
			resolved.Reason = outage.reason()
			out = append(out, resolved)
			continue
		}

		pace()
		book, matchedBy, outcome := resolveGoodreadsRow(ctx, row, resolver, outage)
		if book == nil {
			resolved.Outcome = outcomeUnresolved
			resolved.Reason = goodreadsUnresolvedReason(row, outcome)
			out = append(out, resolved)
			continue
		}

		// Already tracked? GetByForeignID is the same dedupe the Hardcover
		// list syncer uses.
		if book.ForeignID != "" && books != nil {
			if existing, _ := books.GetByForeignID(ctx, book.ForeignID); existing != nil {
				resolved.Outcome = outcomeSkippedExisting
				resolved.Reason = "already in your library"
				resolved.MatchedBy = matchedBy
				out = append(out, resolved)
				continue
			}
		}

		// A match that only won because the primary provider failed would,
		// on commit, make its provider the author's permanent link: #2271's
		// failure mode, and the duplicate authors in #2117. Leave the row
		// unresolved with the reason, so the failed rows download carries it
		// and a later upload can retry it (#2332).
		if authorID := bookAuthorForeignID(book); !outcome.SafeToBind(authorID) {
			slog.Warn("goodreads import: refusing to bind author to a fallback provider",
				"title", row.Title, "primary", outcome.Primary, "failed", outcome.FailureSummary(),
				"wouldHaveLinked", authorID)
			resolved.Outcome = outcomeUnresolved
			resolved.Reason = refusedBindReason(outcome, authorID)
			out = append(out, resolved)
			continue
		}

		resolved.Outcome = outcomeResolved
		resolved.MatchedBy = matchedBy
		resolved.book = book
		out = append(out, resolved)
	}
	return out
}

// resolveGoodreadsRow attempts ISBN-13, then ISBN-10, then a title+author
// search. Returns the matched book and the path that produced it, or
// (nil, "") on a complete miss, plus the provider outcome the match must be
// checked against before its author is bound.
//
// The lookups are alternative ways of asking for the same row, so one that
// lost the primary provider taints the row whichever lookup finally matched:
// a record the primary would have returned for the ISBN is just as missing
// when the title search is what answers. The providers that answered are
// pooled across the lookups, for the reason an unmatched row is given.
//
// Each lookup feeds the run's outage streak, and a streak that trips part way
// through the row ends it there: the lookup that tripped it already marked
// the row's outcome PrimaryFailed, so it comes back with the primary down
// reason (#2613).
func resolveGoodreadsRow(ctx context.Context, row GoodreadsRow, resolver goodreadsResolver, outage *primaryOutage) (*models.Book, string, metadata.SearchOutcome) {
	var (
		outcome  metadata.SearchOutcome
		answered []string
	)
	note := func(o metadata.SearchOutcome) {
		for _, name := range o.Answered {
			if !slices.Contains(answered, name) {
				answered = append(answered, name)
			}
		}
		if !outcome.PrimaryFailed {
			outcome = o
		}
		outcome.Answered = answered
		outage.observe("goodreads", o)
	}
	byISBN := func(isbn string) (*models.Book, metadata.SearchOutcome, error) {
		return lookupWaitingOutHolds(ctx, outage, "goodreads", func() (*models.Book, metadata.SearchOutcome, error) {
			return resolver.ResolveBookByISBNWithOutcome(ctx, isbn)
		})
	}
	if isbn := strings.TrimSpace(row.ISBN13); isbn != "" {
		book, o, err := byISBN(isbn)
		note(o)
		if err != nil {
			slog.Debug("goodreads import: isbn13 lookup failed", "isbn", isbn, "error", err)
		} else if book != nil {
			return book, "isbn13", outcome
		}
	}
	if isbn := strings.TrimSpace(row.ISBN); isbn != "" && !outage.down() {
		book, o, err := byISBN(isbn)
		note(o)
		if err != nil {
			slog.Debug("goodreads import: isbn10 lookup failed", "isbn", isbn, "error", err)
		} else if book != nil {
			return book, "isbn10", outcome
		}
	}
	if outage.down() {
		return nil, "", outcome
	}
	// Title+author fallback, the path that carries most ISBN sparse exports.
	book, o := resolveGoodreadsByTitleAuthor(ctx, row, resolver, outage)
	note(o)
	if book != nil {
		return book, "title+author", outcome
	}
	return nil, "", outcome
}

// resolveGoodreadsByTitleAuthor searches the metadata providers by "title
// author" and picks the first result whose author carries a usable foreign ID
// (so the author can be canonicalised the same way manual add book does). A
// result with no author identity is unusable for import and is skipped.
func resolveGoodreadsByTitleAuthor(ctx context.Context, row GoodreadsRow, resolver goodreadsResolver, outage *primaryOutage) (*models.Book, metadata.SearchOutcome) {
	title := strings.TrimSpace(row.Title)
	if title == "" {
		return nil, metadata.SearchOutcome{}
	}
	query := title
	if author := strings.TrimSpace(row.Author); author != "" {
		query = title + " " + author
	}
	results, outcome, err := lookupWaitingOutHolds(ctx, outage, "goodreads", func() ([]models.Book, metadata.SearchOutcome, error) {
		return resolver.SearchBooksWithOutcome(ctx, query)
	})
	if err != nil {
		slog.Debug("goodreads import: title+author search failed", "query", query, "error", err)
		return nil, outcome
	}
	for i := range results {
		book := results[i]
		if book.Author == nil || strings.TrimSpace(book.Author.ForeignID) == "" {
			continue
		}
		return &book, outcome
	}
	return nil, outcome
}

// bookAuthorForeignID is the author identity a resolved book would bind on
// commit, or "" when it carries none.
func bookAuthorForeignID(book *models.Book) string {
	if book == nil || book.Author == nil {
		return ""
	}
	return strings.TrimSpace(book.Author.ForeignID)
}

// goodreadsUnresolvedReason produces a human readable failure reason for a row
// that no provider could match, shown in the preview and the failed rows CSV.
// The wiki tells users to fix the ISBN or title in that CSV and upload it
// again, so when the primary did not answer the reason must say so instead:
// the row may be fine, and editing it would change correct data (#2332).
func goodreadsUnresolvedReason(row GoodreadsRow, outcome metadata.SearchOutcome) string {
	if outcome.PrimaryFailed {
		return primaryDownReason(outcome)
	}
	miss := noMatchReason(outcome)
	if strings.TrimSpace(row.ISBN13) == "" && strings.TrimSpace(row.ISBN) == "" {
		return miss + " (row has no ISBN; title+author search found nothing)"
	}
	return miss + " for ISBN or title+author"
}

// CommitGoodreadsImport persists every resolved row as a monitored, wanted
// book. Authors are looked up by foreign ID and a minimal record is created
// when missing, the same canonicalisation by provider id the Hardcover list
// syncer uses, so a Goodreads author and a manually-added author of the same
// person collapse onto one row. Books are never auto-grabbed here; they land
// as Wanted and the normal search loop picks them up.
func CommitGoodreadsImport(
	ctx context.Context,
	resolvedRows []GoodreadsResolvedRow,
	authors *db.AuthorRepo,
	settings *db.SettingsRepo,
	books *db.BookRepo,
) GoodreadsCommitResult {
	result := GoodreadsCommitResult{Failures: map[string]string{}}

	for _, rr := range resolvedRows {
		if rr.Outcome != outcomeResolved || rr.book == nil {
			continue
		}
		book := rr.book

		// Re-check existence at commit time — the preview may be minutes old.
		if book.ForeignID != "" {
			if existing, _ := books.GetByForeignID(ctx, book.ForeignID); existing != nil {
				result.Skipped++
				continue
			}
		}

		authorID, err := ensureGoodreadsAuthor(ctx, authors, settings, book)
		if err != nil {
			result.Failed++
			result.Failures[book.Title] = "author: " + err.Error()
			continue
		}

		book.AuthorID = authorID
		book.Monitored = true
		book.Status = models.BookStatusWanted
		if book.Genres == nil {
			book.Genres = []string{}
		}

		if err := books.Create(ctx, book); err != nil {
			if errors.Is(err, db.ErrBookMergedAway) {
				// Merged into another book by hand (#1358): stays merged.
				result.Skipped++
				continue
			}
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				// Race with another importer / manual add — treat as skip.
				result.Skipped++
				continue
			}
			result.Failed++
			result.Failures[book.Title] = err.Error()
			continue
		}
		result.Added++
		slog.Info("goodreads import: book added", "title", book.Title, "matchedBy", rr.MatchedBy)
	}
	return result
}

// ensureGoodreadsAuthor resolves the book's author to a Bindery author ID,
// creating a minimal record (canonicalised by its provider foreign ID) when
// the author is not yet known. Returns the author's database ID.
func ensureGoodreadsAuthor(ctx context.Context, authors *db.AuthorRepo, settings *db.SettingsRepo, book *models.Book) (int64, error) {
	if book.Author == nil || strings.TrimSpace(book.Author.ForeignID) == "" {
		return 0, fmt.Errorf("book %q has no resolvable author", book.Title)
	}
	existing, err := authors.GetByAnyForeignID(ctx, book.Author.ForeignID)
	if err != nil {
		return 0, err
	}
	if existing != nil {
		return existing.ID, nil
	}

	author := book.Author
	author.Monitored = true
	// The provider the author's foreign ID belongs to, not a blanket
	// "openlibrary" (#2332).
	author.MetadataProvider = boundProvider(author)
	if strings.TrimSpace(author.SortName) == "" {
		author.SortName = goodreadsSortName(author.Name)
	}
	// Created as a side effect of importing a book, so there is no per-author
	// monitor choice — take the install-wide default (#1666).
	db.ApplyAuthorCreateDefaults(ctx, settings, author)
	if err := authors.Create(ctx, author); err != nil {
		if isAuthorCreateConflict(err) {
			existing, _ = authors.GetByAnyForeignID(ctx, author.ForeignID)
			if existing != nil {
				return existing.ID, nil
			}
		}
		return 0, fmt.Errorf("create author %q: %w", author.Name, err)
	}
	return author.ID, nil
}

// goodreadsSortName derives a "Last, First" sort name from a display name.
// A single-word name (mononym or organisation) is returned unchanged.
// Delegates to textutil.SortName so an imported author sorts identically to
// one added any other way (#2363).
func goodreadsSortName(name string) string {
	return textutil.SortName(name)
}

// summarisePreview fills the counts on a GoodreadsPreview from its rows.
func summarisePreview(p *GoodreadsPreview) {
	for _, rr := range p.Rows {
		switch rr.Outcome {
		case outcomeResolved:
			p.Resolved++
		case outcomeSkippedShelf:
			p.SkippedShelf++
		case outcomeSkippedExisting:
			p.SkippedExisting++
		case outcomeUnresolved:
			p.Unresolved++
		}
	}
}
