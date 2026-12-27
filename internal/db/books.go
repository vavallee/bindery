package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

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
//
// audiobookFilePathSQL is the audiobook path a book read reports: the stored
// column, else the first audiobook file row. The wanted note uses the same
// text, so a file that exists only as a book_files row still counts as owned.
const audiobookFilePathSQL = `COALESCE(NULLIF(books.audiobook_file_path, ''), (SELECT bf.path FROM book_files bf WHERE bf.format = 'audiobook' AND bf.book_id = books.id ORDER BY bf.id LIMIT 1), '')`

const bookColumns = `books.id, books.foreign_id, books.author_id, books.title, books.sort_title,
	books.original_title, books.description, books.image_url, books.release_date,
	books.genres, books.average_rating, books.ratings_count, books.monitored, books.status,
	books.any_edition_ok, books.selected_edition_id, books.file_path, books.language,
	books.media_type, books.narrator, books.duration_seconds, books.asin,
	books.calibre_id, books.metadata_provider, books.last_metadata_refresh_at,
	books.created_at, books.updated_at, CAST(books.updated_at AS TEXT),
	COALESCE(NULLIF(books.ebook_file_path, ''),
		(SELECT bf.path FROM book_files bf WHERE bf.format = 'ebook' AND bf.book_id = books.id ORDER BY bf.id LIMIT 1), ''),
	` + audiobookFilePathSQL + `, books.excluded, COALESCE(books.dedup_key, ''),
	au.id, au.foreign_id, au.name, au.sort_name,
	COALESCE(books.owner_user_id, 0),
	COALESCE(books.locked_fields, '[]'),
	COALESCE(books.audiobook_edition, '')`

// bookJoins is the LEFT JOIN that attaches the author row to the books table.
// Must follow the FROM books clause.
const bookJoins = `LEFT JOIN authors au ON au.id = books.author_id`

// lockedOrEmpty normalises a nil LockedFields slice to an empty one so the
// persisted JSON is always an array ("[]"), never "null".
func lockedOrEmpty(fields []string) []string {
	if fields == nil {
		return []string{}
	}
	return fields
}

func (r *BookRepo) Create(ctx context.Context, b *models.Book) error {
	// A book merged into another by hand stays merged (#1358). Every writer
	// that mints a book from a provider id passes through here, so the
	// tombstones written by MergeBooks are consulted once, for all of them.
	if merged, err := r.IsMergedAway(ctx, b.OwnerUserID, b.ForeignID, b.HardcoverForeignID); err != nil {
		return fmt.Errorf("create book: %w", err)
	} else if merged {
		return fmt.Errorf("create book %q: %w", b.ForeignID, ErrBookMergedAway)
	}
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

// SetAudiobookEdition records the last successful Hardcover edition-list
// result. "" stores NULL (unknown). Only AudiobookEditionAvailable and
// AudiobookEditionNone are accepted, so a typo cannot land in the column.
// updated_at is left alone: this is not a book edit, and bumping it would
// invalidate the optimistic lock hydration just acquired.
func (r *BookRepo) SetAudiobookEdition(ctx context.Context, bookID int64, edition string) error {
	if bookID == 0 {
		return fmt.Errorf("set audiobook edition: invalid book")
	}
	var value any
	switch edition {
	case "":
		value = nil
	case models.AudiobookEditionAvailable, models.AudiobookEditionNone:
		value = edition
	default:
		return fmt.Errorf("set audiobook edition: %q", edition)
	}
	if _, err := r.exec.ExecContext(ctx, `UPDATE books SET audiobook_edition = ? WHERE id = ?`, value, bookID); err != nil {
		return fmt.Errorf("set audiobook edition for book %d: %w", bookID, err)
	}
	return nil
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
			&b.AudiobookEdition,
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
