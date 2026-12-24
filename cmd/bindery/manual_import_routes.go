package main

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/api"
	"github.com/vavallee/bindery/internal/auth"
)

// manualImportRoutes is the part of api.ManualImportHandler the router
// mounts. It exists so a test can mount the same routes with a stub.
type manualImportRoutes interface {
	Lookup(http.ResponseWriter, *http.Request)
	BrowseFolders(http.ResponseWriter, *http.Request)
	Scan(http.ResponseWriter, *http.Request)
	Import(http.ResponseWriter, *http.Request)
	UploadEPUB(http.ResponseWriter, *http.Request)
	ImportBatch(http.ResponseWriter, *http.Request)
	Reassign(http.ResponseWriter, *http.Request)
	ReassignPreview(http.ResponseWriter, *http.Request)
	MatchDownload(http.ResponseWriter, *http.Request)
	StartMatchAll(http.ResponseWriter, *http.Request)
	MatchAllStatus(http.ResponseWriter, *http.Request)
	CancelMatchAll(http.ResponseWriter, *http.Request)
}

var _ manualImportRoutes = (*api.ManualImportHandler)(nil)

// registerManualImportRoutes mounts manual import (#766) and the Wanted page
// EPUB upload, admin only: they read and move arbitrary paths on the server
// filesystem. The upload route raises the body cap for itself alone.
func registerManualImportRoutes(r chi.Router, h manualImportRoutes) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/queue/manual-import/lookup", h.Lookup)
		r.Get("/queue/manual-import/folders", h.BrowseFolders)
		r.Get("/queue/manual-import/scan", h.Scan)
		r.Post("/queue/manual-import", h.Import)
		r.With(api.WithMaxBody(api.EPUBUploadBodyLimit)).Post("/book/{id}/epub", h.UploadEPUB)
		r.Post("/queue/manual-import/batch", h.ImportBatch)
		r.Post("/queue/manual-import/reassign", h.Reassign)
		// Read-only destination preview for Fix Match (#2055): the modal
		// warns that the file will be moved and renamed, and names where.
		r.Get("/queue/manual-import/reassign/preview", h.ReassignPreview)
		r.Post("/queue/manual-import/match", h.MatchDownload)
		// "Match all" (#4200): proposals only, nothing is written.
		r.Post("/queue/manual-import/match-all", h.StartMatchAll)
		r.Get("/queue/manual-import/match-all", h.MatchAllStatus)
		r.Delete("/queue/manual-import/match-all", h.CancelMatchAll)
	})
}
