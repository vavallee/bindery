package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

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
