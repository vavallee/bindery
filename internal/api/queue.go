package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/downloader/slskd"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/notifier"
)

// queueClientPollConcurrency caps how many downloader clients are polled
// in parallel when rendering the queue page. queueClientPollTimeout caps
// how long any one client gets before its result is dropped from the
// payload (with the page marked partial so the UI can surface that). The
// list endpoint is hot — every user with the queue page open hits it
// every 5 seconds — and one slow qBit shouldn't gate the whole render.
//
// queueClientPollTimeout is a var rather than a const so the slow-client
// integration test can shorten it without sleeping a second per case.
const queueClientPollConcurrency = 4

var queueClientPollTimeout = 1 * time.Second

// queueImportedVisibleFor is how long a finished import stays on the queue
// page. Imported is the one state with nothing left to do, so the queue lists
// an import for this long (a week covers "what arrived over the weekend") and
// then leaves it to the History page. Every other state is listed however old
// it is; see db.DownloadRepo.ListActive for why.
const queueImportedVisibleFor = 7 * 24 * time.Hour

type QueueHandler struct {
	downloads            *db.DownloadRepo
	clients              *db.DownloadClientRepo
	books                *db.BookRepo
	history              *db.HistoryRepo
	indexers             *db.IndexerRepo
	notif                *notifier.Notifier
	downloadDir          string
	audiobookDownloadDir string
	downloadPathRemap    string
	// searchResults is what a non-admin grab is held to (see
	// SearchResultRegistry). Nil refuses every non-admin grab.
	searchResults *SearchResultRegistry
	// reads serves the polled list endpoints from the read only pool, nil
	// meaning the repos above (see WithReadPool).
	reads *queueReads
}

func NewQueueHandler(downloads *db.DownloadRepo, clients *db.DownloadClientRepo, books *db.BookRepo, history *db.HistoryRepo) *QueueHandler {
	return &QueueHandler{downloads: downloads, clients: clients, books: books, history: history}
}

// WithNotifier attaches a notifier so grab/failure events fire webhooks.
func (h *QueueHandler) WithNotifier(n *notifier.Notifier) *QueueHandler {
	h.notif = n
	return h
}

// WithIndexers attaches the indexer repo used to resolve the per-indexer
// seed-ratio override (#883) when sending a torrent. Optional: when unset the
// grab proceeds without an override.
func (h *QueueHandler) WithIndexers(indexers *db.IndexerRepo) *QueueHandler {
	h.indexers = indexers
	return h
}

// WithStoragePaths attaches the process-level download roots used when sending
// torrent clients an explicit save path.
func (h *QueueHandler) WithStoragePaths(downloadDir, audiobookDownloadDir string) *QueueHandler {
	h.downloadDir = downloadDir
	h.audiobookDownloadDir = audiobookDownloadDir
	return h
}

// WithDownloadPathRemap attaches the global BINDERY_DOWNLOAD_PATH_REMAP.
//
// Two things read it. A manual grab runs the save path it sends to
// qBittorrent or rTorrent through it when the client's own PathRemap does not
// cover the download folder (#2665). "Remove with data" on an rTorrent client
// uses it too: rTorrent has no delete-with-data command, so Bindery deletes
// the payload itself and has to translate rTorrent's path the same way the
// importer does. Leaving it unset simply falls back to the client's own
// PathRemap.
func (h *QueueHandler) WithDownloadPathRemap(remap string) *QueueHandler {
	h.downloadPathRemap = remap
	return h
}

// QueueItem combines local download record with live downloader status.
type QueueItem struct {
	models.Download
	Percentage string   `json:"percentage,omitempty"`
	TimeLeft   string   `json:"timeLeft,omitempty"`
	Speed      string   `json:"speed,omitempty"`
	Book       *bookRef `json:"book,omitempty"`
	// Soulseek is what a slskd download shows besides its percentage: the
	// peer's name, and the state in words the row renders.
	Soulseek *queueSoulseek `json:"soulseek,omitempty"`
}

// queueSoulseek is the Soulseek part of a queue row. User is the peer the files
// come from, read from the download's own address. The rest is live and absent
// while slskd cannot be reached.
type queueSoulseek struct {
	User          string `json:"user"`
	State         string `json:"state,omitempty"`
	Files         int    `json:"files,omitempty"`
	FilesDone     int    `json:"filesDone,omitempty"`
	QueuePosition *int   `json:"queuePosition,omitempty"`
}

type enrichedQueueItem struct {
	Download   models.Download
	ClientName string
	RemoteID   string
	Live       downloader.LiveStatus
	HasLive    bool
	PollFailed bool
}

type liveStatusResult struct {
	client        *models.DownloadClient
	statuses      map[string]downloader.LiveStatus
	usesTorrentID bool
	pollFailed    bool
}

// queuePollDiagnostic records a downloader client whose live-status poll
// did not complete inside queueClientPollTimeout. The handler surfaces
// these on the queue response so users can tell a stale percentage from
// a fresh one when one of their clients is dragging.
type queuePollDiagnostic struct {
	ClientID int64  `json:"clientId"`
	Name     string `json:"name,omitempty"`
	Message  string `json:"message,omitempty"`
}

func (h *QueueHandler) enrichedQueueItems(ctx context.Context) ([]enrichedQueueItem, []queuePollDiagnostic, error) {
	// Per-user scoping (D3): when EnforceTenancy is on and the request carries
	// a non-admin user identity, restrict the queue to the caller's downloads.
	// Admin / API-key / disabled-auth fall through to the unscoped List, which
	// matches CheckOwnership's semantics in the Get/Delete paths.
	var (
		downloads []models.Download
		err       error
	)
	importedSince := time.Now().Add(-queueImportedVisibleFor)
	if auth.EnforceTenancy() && auth.UserRoleFromContext(ctx) != "admin" {
		if uid := auth.UserIDFromContext(ctx); uid != 0 {
			downloads, err = h.listReads().downloads.ListActiveByUser(ctx, uid, importedSince)
		} else {
			downloads, err = h.listReads().downloads.ListActive(ctx, importedSince)
		}
	} else {
		downloads, err = h.listReads().downloads.ListActive(ctx, importedSince)
	}
	if err != nil {
		return nil, nil, err
	}

	items := make([]enrichedQueueItem, len(downloads))
	for i, d := range downloads {
		items[i] = enrichedQueueItem{
			Download: d,
			RemoteID: storedDownloadID(d),
		}
	}

	// Collect every distinct client id referenced by the current downloads,
	// preserving first-seen order so a flaky client always slots into the
	// same fan-out bucket from one request to the next.
	clientIDs := make([]int64, 0)
	seen := make(map[int64]bool)
	for _, item := range items {
		if item.Download.DownloadClientID == nil {
			continue
		}
		cid := *item.Download.DownloadClientID
		if seen[cid] {
			continue
		}
		seen[cid] = true
		clientIDs = append(clientIDs, cid)
	}

	// Resolve each distinct client once. We do this serially (cheap DB
	// hits) before the parallel poll so the heavy fan-out is purely
	// network-bound and the slow-path is isolated to GetLiveStatuses.
	clients := make([]*models.DownloadClient, len(clientIDs))
	for i, cid := range clientIDs {
		client, err := h.listReads().clients.GetByID(ctx, cid)
		if err != nil || client == nil {
			continue
		}
		clients[i] = client
	}

	// Fan out the per-client live-status polls in parallel with a hard
	// per-client deadline. Without this, a single unreachable qBit dragged
	// the whole queue render (which every queue-page open hits every 5s)
	// until the client's own TCP timeout fired.
	pollResults := concurrency.RunBoundedWithTimeout(
		ctx,
		clients,
		queueClientPollConcurrency,
		queueClientPollTimeout,
		func(ctx context.Context, client *models.DownloadClient) (liveStatusResult, error) {
			res := liveStatusResult{client: client}
			if client == nil || !client.Enabled {
				return res, nil
			}
			statuses, usesTorrentID, err := downloader.GetLiveStatuses(ctx, client)
			if err != nil {
				res.pollFailed = true
				return res, err
			}
			res.statuses = statuses
			res.usesTorrentID = usesTorrentID
			return res, nil
		},
	)

	statusByClientID := make(map[int64]liveStatusResult, len(clientIDs))
	var diagnostics []queuePollDiagnostic
	for i, cid := range clientIDs {
		r := pollResults[i]
		client := clients[i]
		var res liveStatusResult
		switch {
		case r.Done:
			res = r.Value
		case client != nil && r.Err != nil:
			// Real upstream error from GetLiveStatuses (not a deadline).
			res = liveStatusResult{client: client, pollFailed: true}
			diagnostics = append(diagnostics, queuePollDiagnostic{
				ClientID: cid,
				Name:     client.Name,
				Message:  staleClientMessage(ctx, r.Err),
			})
		case client != nil:
			// Per-call deadline fired or parent ctx canceled before this
			// client ran. Treat as a soft failure so the row still renders
			// with whatever live data we already had (none, in this case)
			// and the partial flag tells the UI not to trust freshness.
			res = liveStatusResult{client: client, pollFailed: true}
			diagnostics = append(diagnostics, queuePollDiagnostic{
				ClientID: cid,
				Name:     client.Name,
				Message:  "live-status poll timed out",
			})
		default:
			// Client could not even be resolved; leave statusByClientID
			// empty so per-item enrichment falls back to the stored row.
			res = liveStatusResult{}
		}
		statusByClientID[cid] = res
	}

	for i, item := range items {
		if item.Download.DownloadClientID == nil {
			continue
		}
		result := statusByClientID[*item.Download.DownloadClientID]

		if result.client != nil {
			items[i].ClientName = result.client.Name
		}
		items[i].PollFailed = result.pollFailed

		if len(result.statuses) == 0 {
			continue
		}

		var remoteID string
		if result.usesTorrentID {
			if item.Download.TorrentID == nil {
				continue
			}
			remoteID = strings.ToLower(*item.Download.TorrentID)
		} else {
			if item.Download.SABnzbdNzoID == nil {
				continue
			}
			remoteID = *item.Download.SABnzbdNzoID
		}

		items[i].RemoteID = remoteID
		if status, ok := result.statuses[remoteID]; ok {
			items[i].Live = status
			items[i].HasLive = true
		}
	}

	return items, diagnostics, nil
}

// staleClientUserMessage is what a caller who is not an admin is told about a
// download client whose live-status poll failed.
const staleClientUserMessage = "download client unreachable"

// staleClientMessage is the staleClients message for a failed poll. The
// client's own error names its address, and download client configuration is
// admin only, so only an admin gets it; everyone else gets the client's name
// (on the diagnostic) and staleClientUserMessage.
func staleClientMessage(ctx context.Context, err error) string {
	if isAdminCtx(ctx) {
		return err.Error()
	}
	return staleClientUserMessage
}

// queueErrorMessage renders a download row's stored error message for the
// caller. A send failure is stored with the client's own text
// (downloader.SendFailureMessage), which names the client's address: an admin
// gets that text, anyone else gets sendFailedMessage. A row written before the
// marker existed is recognised by the address it carries (see
// looksLikeClientError), and only on a row in the failed state, which is where
// a send failure lands; an import failure's message is Bindery's own and can
// hold a path that looks like an address. Every other message passes through.
func queueErrorMessage(ctx context.Context, status models.DownloadState, msg string) string {
	detail, fromClient := downloader.SendFailureDetail(msg)
	if isAdminCtx(ctx) {
		return detail
	}
	if fromClient || (status == models.StateFailed && looksLikeClientError(msg)) {
		return sendFailedMessage
	}
	return msg
}

// queueListResponse wraps the queue items in an envelope so the handler
// can surface partial-data warnings when a downloader client failed or
// timed out during enrichment. Items remains the array clients have
// always rendered; partial/staleClients lets a future UI iteration show
// "1 of 3 download clients did not respond" without breaking the older
// flat-array shape any more than necessary.
type queueListResponse struct {
	Items        []QueueItem           `json:"items"`
	Partial      bool                  `json:"partial,omitempty"`
	StaleClients []queuePollDiagnostic `json:"staleClients,omitempty"`
}

func (h *QueueHandler) List(w http.ResponseWriter, r *http.Request) {
	enriched, diagnostics, err := h.enrichedQueueItems(r.Context())
	if err != nil {
		writeServerError(w, r, err)
		return
	}

	items := make([]QueueItem, len(enriched))
	bookIDs := make([]int64, 0, len(enriched))
	for i, item := range enriched {
		items[i] = QueueItem{Download: item.Download}
		items[i].ErrorMessage = queueErrorMessage(r.Context(), items[i].Status, items[i].ErrorMessage)
		// Strip the indexer apikey from the stored download URL before it
		// reaches the client. The queue is per-user but the apikey is the shared
		// indexer credential, so exposing it in any user's queue leaks it (same
		// reason SearchBook redacts). Retries re-sign server-side in grab().
		if item.Download.Protocol == downloader.ProtocolSoulseek {
			items[i].Soulseek = soulseekQueueInfo(item)
		}
		items[i].NZBURL = newznab.RedactDownloadURL(items[i].NZBURL)
		// A torznab GUID is often the download URL itself, credentials and all.
		items[i].GUID = newznab.RedactDownloadURL(items[i].GUID)
		if item.HasLive {
			items[i].Percentage = item.Live.Percentage
			items[i].TimeLeft = item.Live.TimeLeft
			items[i].Speed = item.Live.Speed
		}
		if item.Download.BookID != nil {
			bookIDs = append(bookIDs, *item.Download.BookID)
		}
	}

	// Attach a linkable book + author projection so the UI can deep-link each
	// row to /book/:id and /author/:id. Best-effort: this endpoint is hot
	// (polled every 5s) and a book lookup failure must not blank the queue.
	if refs, err := loadBookRefs(r.Context(), h.listReads().books, bookIDs); err != nil {
		slog.Warn("queue: failed to load book refs", "error", err)
	} else {
		for i := range items {
			if items[i].BookID != nil {
				items[i].Book = refs[*items[i].BookID]
			}
		}
	}

	writeJSON(w, http.StatusOK, queueListResponse{
		Items:        items,
		Partial:      len(diagnostics) > 0,
		StaleClients: diagnostics,
	})
}

// failedStates are the download states the queue shows as failed: the ones
// that need a retry or a removal. They match FAILED_STATUSES in
// web/src/components/downloadStatus.ts.
var failedStates = []models.DownloadState{models.StateFailed, models.StateImportFailed, models.StateImportBlocked}

// FailedCount answers GET /queue/failed-count with {"failed": n}: the number
// behind the nav's failed-downloads badge. It reads the downloads table only.
// List also asks every download client for live progress, which is the wrong
// cost for a badge on every page, and a count that only refreshed on a full
// queue read went stale while the Queue page was closed. Scoped the same way
// as List.
func (h *QueueHandler) FailedCount(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var uid int64
	if auth.EnforceTenancy() && auth.UserRoleFromContext(ctx) != "admin" {
		uid = auth.UserIDFromContext(ctx)
	}
	n, err := h.listReads().downloads.CountByStatuses(ctx, uid, failedStates...)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"failed": n})
}

// soulseekQueueInfo builds the Soulseek part of a queue row. The peer's name
// comes from the stored address before it is redacted for the response.
func soulseekQueueInfo(item enrichedQueueItem) *queueSoulseek {
	out := &queueSoulseek{}
	if g, err := slskd.DecodeGrab(item.Download.NZBURL); err == nil {
		out.User = g.User
	}
	if item.HasLive && item.Live.Soulseek != nil {
		l := item.Live.Soulseek
		out.State, out.Files, out.FilesDone, out.QueuePosition = l.State, l.Files, l.FilesDone, l.QueuePosition
	}
	return out
}
