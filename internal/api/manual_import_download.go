package api

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/models"
)

// createManualDownloadFor creates the synthetic Download record a manual import
// of book runs under. mediaType, when set, is stamped on the row: the library
// scan retires a handed off download only if it knows which format slot the
// row was for. On failure it returns nil with a status and message.
func (h *ManualImportHandler) createManualDownloadFor(ctx context.Context, book *models.Book, mediaType string) (*models.Download, int, string) {
	bookID := book.ID
	now := time.Now().UTC()
	dl := &models.Download{
		GUID:      importer.ManualDownloadGUIDPrefix + uuid.New().String(),
		BookID:    &bookID,
		Title:     book.Title,
		Status:    models.StateCompleted,
		MediaType: mediaType,
		// Tenancy (#1457): downloads use the strict owner scope, so an
		// unstamped row is invisible to its own non-admin creator. Stamp
		// from the request identity, falling back to the book's owner for
		// API-key callers (uid 0).
		OwnerUserID: downloadOwnerForRequest(ctx, book.OwnerUserID),
	}
	dl.CompletedAt = &now
	if err := h.downloads.Create(ctx, dl); err != nil {
		return nil, http.StatusInternalServerError, "failed to create import record"
	}
	return dl, 0, ""
}
