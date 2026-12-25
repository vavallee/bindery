package main

import (
	"context"

	"github.com/vavallee/bindery/internal/api"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/searchruns"
)

// bulkHandlerDeps is what the bulk endpoints read. Every field is wired by
// newBulkHandler, which main and the tests both call, so a repository the
// search gate depends on cannot drop out of main without a test noticing.
type bulkHandlerDeps struct {
	authors   *db.AuthorRepo
	books     *db.BookRepo
	blocklist *db.BlocklistRepo
	series    *db.SeriesRepo
	settings  *db.SettingsRepo
	searcher  api.BookSearcher
	runs      *searchruns.Store
}

// newBulkHandler builds the bulk handler with every repository its "search"
// actions consult. The settings table carries the auto grab switch (#2669)
// and the download client table lets a search with no enabled client be
// refused instead of reported as started (#4656). Both fail open when
// missing, so leaving one out would turn the refusal off silently; the test
// next door posts a search through this constructor to catch that. clients is
// a required argument rather than a deps field, so leaving it out of main
// fails to compile instead of failing open.
func newBulkHandler(ctx context.Context, clients *db.DownloadClientRepo, d bulkHandlerDeps) *api.BulkHandler {
	h := api.NewBulkHandler(d.authors, d.books, d.blocklist, d.searcher).
		WithSearchRuns(d.runs).
		WithSeriesRepo(d.series).
		WithSettingsRepo(d.settings).
		WithLifetimeCtx(ctx)
	// A nil *DownloadClientRepo inside the interface would not read as nil
	// there, and ListEnabled would then dereference it.
	if clients != nil {
		h.WithDownloadClients(clients)
	}
	return h
}
