package api

import (
	"context"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// testHealthRecorder is implemented by the searcher, which owns both the stored
// indexer health and the in memory snapshot of it.
type testHealthRecorder interface {
	NoteTestSuccess(ctx context.Context, idx models.Indexer)
}

var _ testHealthRecorder = (*indexer.Searcher)(nil)

// noteProbeHealth clears a saved indexer's stored failure when a test of its
// stored settings passed (#4449). The probe's search has to have answered too:
// an indexer past its API limit still serves caps.
//
// Only Test calls this. TestConfig probes values that may differ from what is
// saved, so it says nothing about the stored indexer. A failed probe records
// nothing.
func (h *IndexerHandler) noteProbeHealth(ctx context.Context, idx models.Indexer, probe newznab.ProbeResult) {
	if probe.Error != "" || probe.SearchError != "" {
		return
	}
	if rec, ok := h.searcher.(testHealthRecorder); ok {
		rec.NoteTestSuccess(ctx, idx)
	}
}
