package main

import (
	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/api"
)

// registerManualImportPostRoutes mounts the single path manual import and the
// Wanted page EPUB upload. The caller registers it inside the RequireAdmin
// group; the body cap is raised for the upload route only.
func registerManualImportPostRoutes(r chi.Router, h *api.ManualImportHandler) {
	r.Post("/queue/manual-import", h.Import)
	r.With(api.WithMaxBody(api.EPUBUploadBodyLimit)).Post("/book/{id}/epub", h.UploadEPUB)
}
