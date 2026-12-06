package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/models"
)

const epubFileLimit int64 = 32 << 20

// EPUBUploadBodyLimit includes allowance for multipart headers and boundaries.
const EPUBUploadBodyLimit = epubFileLimit + (64 << 10)

// UploadEPUB handles POST /api/v1/book/{id}/epub. It accepts one multipart file
// and runs the existing manual importer against the selected catalogue record.
func (h *ManualImportHandler) UploadEPUB(w http.ResponseWriter, r *http.Request) {
	respond := func(status int, message string) {
		writeJSON(w, status, map[string]string{"error": message})
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		respond(http.StatusBadRequest, "invalid book ID")
		return
	}
	book, err := h.books.GetByID(r.Context(), id)
	if err != nil || book == nil {
		writeNotFoundOrServerError(w, r, err, book != nil)
		return
	}
	reader, err := r.MultipartReader()
	if err != nil {
		respond(http.StatusBadRequest, "send one EPUB in a multipart file field")
		return
	}
	part, err := reader.NextPart()
	if err != nil {
		writeBodyReadError(w, err)
		return
	}
	if part.FormName() != "file" || !importer.IsEpubFile(part.FileName()) {
		respond(http.StatusBadRequest, "select an EPUB file")
		return
	}
	temp, err := os.CreateTemp("", "bindery-upload-*.epub")
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	path := temp.Name()
	defer os.Remove(path)
	written, copyErr := io.Copy(temp, io.LimitReader(part, epubFileLimit+1))
	closeErr := temp.Close()
	if written > epubFileLimit {
		respond(http.StatusRequestEntityTooLarge, "EPUB files must be 32 MiB or smaller")
		return
	}
	if closeErr != nil {
		writeServerError(w, r, closeErr)
		return
	}
	if copyErr != nil {
		var pathErr *os.PathError
		if errors.As(copyErr, &pathErr) {
			writeServerError(w, r, copyErr)
		} else {
			writeBodyReadError(w, copyErr)
		}
		return
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		if err != nil {
			writeBodyReadError(w, err)
		} else {
			respond(http.StatusBadRequest, "upload one EPUB at a time")
		}
		return
	}
	if _, err := importer.ReadEpubMetadata(path); err != nil {
		respond(http.StatusBadRequest, "the uploaded file is not a readable EPUB")
		return
	}

	// Let a started import finish even if the browser closes the connection.
	ctx := context.WithoutCancel(r.Context())
	download, status, message := h.createManualDownload(ctx, book)
	if download == nil {
		respond(status, message)
		return
	}
	started := h.scanner.ImportUploadedEPUB(ctx, download, path)
	if started {
		result, err := h.downloads.GetByID(ctx, download.ID)
		if err != nil {
			writeServerError(w, r, err)
			return
		}
		if result != nil && result.Status == models.StateImported {
			writeJSON(w, http.StatusOK, map[string]string{"status": "imported"})
			return
		}
	}
	// The staged file is removed at request end. Keep import history, but avoid
	// a queue row whose Retry import action would point at a missing file.
	if err := h.downloads.Delete(ctx, download.ID); err != nil {
		slog.Error("failed to clear unsuccessful EPUB upload", "download", download.ID, "error", err)
	}
	if !started {
		respond(http.StatusConflict, "this book already has an ebook")
		return
	}
	respond(http.StatusUnprocessableEntity, "Bindery could not import this EPUB. Check the book’s History for details.")
}
