package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// noAudioEditionFilter reads the Wanted list's noAudioEdition parameter.
// only and hide are the two values the page sends; anything else, including
// a typo, must not narrow the list.
func noAudioEditionFilter(r *http.Request) string {
	switch v := r.URL.Query().Get("noAudioEdition"); v {
	case db.NoAudioEditionOnly, db.NoAudioEditionHide:
		return v
	}
	return ""
}

// applyNoAudiobookEdition stamps the Wanted note and, for the unpaged list,
// applies filter. The paged list has already applied it in SQL and passes an
// empty filter so the stamp cannot drop a row the total still counts. A
// failed lookup stamps nothing and filters nothing: claiming the note, or
// hiding books, on a page that could not check would be worse than saying
// nothing.
func (h *BookHandler) applyNoAudiobookEdition(ctx context.Context, books []models.Book, filter string) []models.Book {
	if len(books) == 0 {
		return books
	}
	ids := make([]int64, len(books))
	for i := range books {
		ids[i] = books[i].ID
	}
	flagged, err := h.books.IDsWithNoAudiobookEdition(ctx, ids)
	if err != nil {
		slog.Warn("wanted list: failed to load audiobook edition note", "error", err)
		return books
	}
	out := make([]models.Book, 0, len(books))
	for i := range books {
		hit := flagged[books[i].ID]
		books[i].NoAudiobookEdition = hit
		if (filter == db.NoAudioEditionOnly && !hit) || (filter == db.NoAudioEditionHide && hit) {
			continue
		}
		out = append(out, books[i])
	}
	return out
}

// persistASINIdentityMap writes the book after tryMapAudiobookMetadataByASIN
// has rewritten it in memory. The edition-list word described the previous
// work, so a landed map forgets it. A conflict leaves the word: the row
// still describes the work it described before.
func (h *BookHandler) persistASINIdentityMap(ctx context.Context, book *models.Book, expectedUpdatedAt string) (bool, error) {
	updated, err := h.books.UpdateIfUnchanged(ctx, book, expectedUpdatedAt)
	if err != nil || !updated {
		return updated, err
	}
	h.clearAudiobookEdition(ctx, book)
	return true, nil
}

// clearAudiobookEdition forgets the last edition-list result. The column
// says which work that fetch described, so an identity change leaves it
// unknown until the next successful fetch. A failed write keeps the old
// word: clearing is not what the caller asked to do.
func (h *BookHandler) clearAudiobookEdition(ctx context.Context, book *models.Book) {
	if h == nil || h.books == nil || book == nil || book.ID == 0 {
		return
	}
	if err := h.books.SetAudiobookEdition(ctx, book.ID, ""); err != nil {
		slog.Warn("audiobook edition signal: clear failed", "bookId", book.ID, "error", err)
		return
	}
	book.AudiobookEdition = ""
}
