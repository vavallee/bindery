package api

import (
	"context"
	"log/slog"

	"github.com/vavallee/bindery/internal/models"
)

// #4656. With no enabled download client every bulk search still asked each
// indexer, then scheduler.SearchAndGrabBook dropped the results with the
// outcome "no download client for protocol", after the handler had already
// answered ok:true. The Wanted page reloaded and the book page said
// "Automatic search started", so it looked like the search worked.
//
// This is the same honest refusal as the auto grab switch (autograb_gate.go):
// asked once per request, reported per owned id with a machine readable code
// the web UI turns into a message naming Settings, Download Clients.
//
// The check is deliberately "no enabled client at all", not "no client for
// the protocol the indexers will return". Which protocols come back is only
// known after the indexers answer (one Prowlarr or Jackett indexer can return
// either), so refusing on a protocol guess could block a search that would
// have grabbed. A run that does reach the indexers and finds only releases no
// enabled client can take still ends with the scheduler's outcome, which the
// book page reads back from the run. With zero enabled clients no protocol can
// be grabbed, so this refusal never blocks a search the scheduler would act on.
//
// The interactive search (POST /book/{id}/search) is not gated: it lists
// releases and grabs nothing, so a catalogue only install keeps it.

// noDownloadClientCode is the per id reason code for a search refused because
// no download client is enabled. The web UI matches on it.
const noDownloadClientCode = "no_download_client"

// searchSkipNoDownloadClient is the bulkItemResult.SearchSkipped value for an
// action that succeeded (a monitor) but whose follow up search was not queued
// because no download client is enabled.
const searchSkipNoDownloadClient = "no_download_client"

// noDownloadClientMessage is the fallback English text for API clients that
// do not localise.
const noDownloadClientMessage = "no download client is enabled, so no search was run. Add or enable one in Settings > Download Clients, or search this book on its own page to see the releases by hand."

// enabledClientLister is the one download client query the gate needs.
// *db.DownloadClientRepo satisfies it.
type enabledClientLister interface {
	ListEnabled(ctx context.Context) ([]models.DownloadClient, error)
}

// WithDownloadClients attaches the download client table the search actions
// consult. Without it the handler assumes a client exists, which is the
// behaviour before #4656 and what tests that do not care still get.
func (h *BulkHandler) WithDownloadClients(clients enabledClientLister) *BulkHandler {
	if clients != nil {
		h.clients = clients
	}
	return h
}

// noEnabledDownloadClient reports whether the server has no enabled download
// client. A missing table or a failed lookup reads as "a client exists": the
// scheduler records a failed lookup as its own outcome, and the gate must
// never refuse a search the scheduler might have run.
func (h *BulkHandler) noEnabledDownloadClient(ctx context.Context) bool {
	if h.clients == nil {
		return false
	}
	enabled, err := h.clients.ListEnabled(ctx)
	if err != nil {
		slog.Warn("bulk search: download client lookup failed, not refusing", "error", err)
		return false
	}
	return len(enabled) == 0
}

// searchGate returns why no search started by this request can grab
// anything: autoGrabDisabledCode, noDownloadClientCode, or "" when a search
// may run. The auto grab switch is checked first: it is the setting the user
// changed on purpose, and the client table is not read when it is off.
func (h *BulkHandler) searchGate(ctx context.Context) string {
	if !autoGrabEnabled(ctx, h.settings) {
		return autoGrabDisabledCode
	}
	if h.noEnabledDownloadClient(ctx) {
		return noDownloadClientCode
	}
	return ""
}

// searchRefusalResult is the per id entry for a search refused by searchGate.
func searchRefusalResult(code string) bulkItemResult {
	if code == noDownloadClientCode {
		return bulkItemResult{Code: noDownloadClientCode, Error: noDownloadClientMessage}
	}
	return autoGrabDisabledResult()
}
