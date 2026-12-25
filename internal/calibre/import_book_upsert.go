package calibre

import (
	"context"
	"log/slog"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/covers"
	"github.com/vavallee/bindery/internal/models"
)

// bookUpsertResult carries whether a book row was newly created and
// whether it was discovered via title-match (as opposed to calibre_id).
// matchedBy is breadcrumbed into the snapshot envelope so rollback previews
// can report how the original match happened.
type bookUpsertResult struct {
	row           *models.Book
	mergedByTitle bool
	matchedBy     string
}

func calibreBookForeignID(calibreID int64) string {
	return "calibre:book:" + strconv.FormatInt(calibreID, 10)
}

// upsertBookByIdentity runs the author-independent fast paths of book dedupe:
//  1. books.calibre_id == cb.CalibreID     (pure re-import; update in place)
//  2. books.foreign_id == "calibre:book:N" (recover from a crash between
//     Create and SetCalibreID — foreign_id was written, calibre_id was not)
//
// Matching here preserves the existing book's author_id and returns without
// resolving cb.Authors[0] so re-imports never create orphaned empty author
// rows (#4684). Returns (nil, nil) when neither identity path matches.
func (i *Importer) upsertBookByIdentity(ctx context.Context, runID int64, cb CalibreBook) (*bookUpsertResult, error) {
	externalID := calibreBookExternalID(cb.CalibreID)

	// Path 1 — exact calibre_id match.
	existing, err := i.books.GetByCalibreID(ctx, cb.CalibreID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		// Snapshot-before-mutation: must run before applyBookFields, not
		// after, or rollback gets the post-import state as the "before" and
		// becomes a no-op.
		i.recordBookBeforeSnapshot(ctx, runID, externalID, existing, outcomeUpdated, map[string]any{"matchedBy": "calibre_id"})
		if err := i.applyBookFields(ctx, existing, cb); err != nil {
			return nil, err
		}
		return &bookUpsertResult{row: existing, matchedBy: "calibre_id"}, nil
	}

	// Path 2 — foreign_id match: book was created in a previous run but
	// calibre_id was never persisted (e.g. crash between Create and SetCalibreID).
	fid := calibreBookForeignID(cb.CalibreID)
	if existing, err := i.books.GetByForeignID(ctx, fid); err != nil {
		return nil, err
	} else if existing != nil {
		i.recordBookBeforeSnapshot(ctx, runID, externalID, existing, outcomeUpdated, map[string]any{"matchedBy": "foreign_id"})
		if existing.CalibreID == nil {
			if err := i.books.SetCalibreID(ctx, existing.ID, cb.CalibreID); err != nil {
				return nil, err
			}
			id := cb.CalibreID
			existing.CalibreID = &id
		}
		if err := i.applyBookFields(ctx, existing, cb); err != nil {
			return nil, err
		}
		return &bookUpsertResult{row: existing, matchedBy: "foreign_id"}, nil
	}

	return nil, nil
}

// upsertBookForAuthor runs the author-scoped fallback paths of book dedupe
// once upsertBookByIdentity misses and cb.Authors[0] has been resolved:
//  3. author_id + title match (existing Bindery book adopted into Calibre;
//     link + update)
//  4. Create a fresh row with the Calibre id set.
//
// Returns (result, created). result.mergedByTitle is true only for path 3.
func (i *Importer) upsertBookForAuthor(ctx context.Context, runID int64, author *models.Author, cb CalibreBook) (*bookUpsertResult, bool, error) {
	externalID := calibreBookExternalID(cb.CalibreID)

	// Path 3 — same author + canonical dedup key. Binds to a book the user (or
	// a previous ABS/Calibre/CWA ingest) already filed for the same work even
	// when the stored title differs by subtitle, case, bracketed qualifier, or
	// umlaut form. Previously this matched on raw
	// LOWER(title) SQL, which disagreed with the ABS importer's normalized
	// match and produced duplicate rows (#940).
	//
	// A candidate whose calibre_id belongs to another book that is still in
	// this library is a different Calibre entry (path 1 would have matched our
	// id otherwise), so binding would overwrite its identity and collapse two
	// library books into one (#3631). Those rows are skipped. A calibre_id that
	// is no longer in the library is stale (book removed and re-added, or the
	// library renumbered) and is rebound as before. Candidates are tried in id
	// order so the choice does not depend on the query plan; with none left a
	// fresh row is created below.
	//
	// Known residual: an unbound row with the same dedup key (for example one a
	// metadata provider created) is still adopted, as it always was.
	candidates, err := i.books.FindAllByAuthorAndDedupKey(ctx, author.ID, cb.Title)
	if err != nil {
		return nil, false, err
	}
	sort.Slice(candidates, func(a, b int) bool { return candidates[a].ID < candidates[b].ID })
	for idx := range candidates {
		existing := &candidates[idx]
		if existing.CalibreID != nil {
			if _, live := i.liveCalibreIDs[*existing.CalibreID]; live {
				continue
			}
		}
		i.recordBookBeforeSnapshot(ctx, runID, externalID, existing, outcomeLinked, map[string]any{"matchedBy": "title"})
		if err := i.books.SetCalibreID(ctx, existing.ID, cb.CalibreID); err != nil {
			return nil, false, err
		}
		id := cb.CalibreID
		existing.CalibreID = &id
		if err := i.applyBookFields(ctx, existing, cb); err != nil {
			return nil, false, err
		}
		return &bookUpsertResult{row: existing, mergedByTitle: true, matchedBy: "title"}, false, nil
	}

	// Path 4 — create fresh.
	id := cb.CalibreID
	book := &models.Book{
		ForeignID:        calibreBookForeignID(cb.CalibreID),
		AuthorID:         author.ID,
		OwnerUserID:      author.OwnerUserID, // tenancy (#1457): inherit author's owner
		Title:            cb.Title,
		SortTitle:        firstNonEmpty(cb.SortTitle, cb.Title),
		ReleaseDate:      cb.PublishDate,
		Language:         cb.Language,
		Monitored:        true,
		Status:           models.BookStatusImported,
		AnyEditionOK:     true,
		MediaType:        models.MediaTypeEbook,
		MetadataProvider: "calibre",
		CalibreID:        &id,
	}
	if err := i.books.Create(ctx, book); err != nil {
		return nil, false, err
	}
	// Create does not write calibre_id directly — persist it separately.
	if err := i.books.SetCalibreID(ctx, book.ID, cb.CalibreID); err != nil {
		return nil, false, err
	}
	return &bookUpsertResult{row: book, matchedBy: "created"}, true, nil
}

// applyBookFields updates a pre-existing book row with fresh data from
// Calibre. We refresh the scope of columns the Calibre library actually
// governs (title, sort, release date, status, file path to the first
// format) and leave anything outside that scope intact so user-curated
// metadata is preserved.
func (i *Importer) applyBookFields(ctx context.Context, book *models.Book, cb CalibreBook) error {
	// Locked fields (#1237): a manual edit survives Calibre re-imports.
	if !book.IsFieldLocked(models.BookFieldTitle) {
		book.Title = cb.Title
		book.SortTitle = firstNonEmpty(cb.SortTitle, cb.Title)
	}
	if cb.PublishDate != nil && !book.IsFieldLocked(models.BookFieldReleaseDate) {
		book.ReleaseDate = cb.PublishDate
	}
	if path := firstTrackedFormatPath(cb); path != "" {
		book.FilePath = path
		book.Status = models.BookStatusImported
	}
	if cb.Language != "" && book.Language == "" && !book.IsFieldLocked(models.BookFieldLanguage) {
		book.Language = cb.Language
	}
	if book.MetadataProvider == "" {
		book.MetadataProvider = "calibre"
	}
	return i.books.Update(ctx, book)
}

// firstTrackedFormatPath is the path of cb's first format the import tracks
// as a book file, or "" when none qualifies. The legacy books.file_path
// column is what OPDS and the file download serve, so it must never be
// pointed at a format registerBookFiles skips: Formats[0] is often the
// ORIGINAL_EPUB backup of a polished book (#3630).
func firstTrackedFormatPath(cb CalibreBook) string {
	for _, f := range cb.Formats {
		path := strings.TrimSpace(f.AbsolutePath)
		if path != "" && models.IsCalibreBookFilePath(path) {
			return path
		}
	}
	return ""
}

// storeCover copies cb's cover.jpg into the covers store and returns the
// bindery-cover: reference, or "" when the book has no cover, no store is
// wired, or the file is not a usable image. Never returns the library path:
// before #2564 that is exactly what landed in editions.image_url, and it
// rendered as the SPA shell.
func (i *Importer) storeCover(cb CalibreBook) string {
	if i.covers == nil || strings.TrimSpace(cb.CoverPath) == "" {
		return ""
	}
	ref, err := i.covers.Put(cb.CoverPath)
	if err != nil {
		slog.Debug("calibre import: cover not stored", "calibre_id", cb.CalibreID, "path", cb.CoverPath, "error", err)
		return ""
	}
	return ref
}

// applyBookCover sets book.image_url to coverRef when the book has no cover
// a metadata provider could have supplied: an empty value, a stale host path,
// or an earlier stored reference (the library's cover may have changed). A
// provider URL is left alone; Refresh Metadata owns that field once it is
// populated, and the Calibre cover is only ever the fallback.
func (i *Importer) applyBookCover(ctx context.Context, book *models.Book, coverRef string) {
	if book == nil || coverRef == "" || book.ImageURL == coverRef {
		return
	}
	current := strings.TrimSpace(book.ImageURL)
	if current != "" && !filepath.IsAbs(current) && !covers.IsRef(current) {
		return
	}
	if err := i.books.SetImageURL(ctx, book.ID, coverRef); err != nil {
		slog.Warn("calibre import: book cover not set", "book_id", book.ID, "error", err)
		return
	}
	book.ImageURL = coverRef
}
