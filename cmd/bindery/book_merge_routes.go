package main

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/auth"
)

type bookMergeRouteHandler interface {
	Merge(http.ResponseWriter, *http.Request)
}

// registerBookMergeRoutes mounts POST /book/{id}/merge behind RequireAdmin
// (#1358). It is a hand merge that deletes a book, so it is admin only, and it
// is not in auth.RequesterAllowList, which keeps requesters out before this
// gate is reached.
func registerBookMergeRoutes(r chi.Router, h bookMergeRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Post("/book/{id}/merge", h.Merge)
	})
}

// registerBookUploadAndMergeRoutes mounts the cover upload and merge routes.
// One call from main(), because main.go sits at its file size ceiling.
func registerBookUploadAndMergeRoutes(r chi.Router, h interface {
	bookCoverRouteHandler
	bookMergeRouteHandler
}) {
	registerBookCoverRoutes(r, h)
	registerBookMergeRoutes(r, h)
}
