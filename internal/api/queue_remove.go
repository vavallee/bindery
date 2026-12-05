package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/models"
)

func (h *QueueHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}

	// Per-user scoping (D3): cheaply resolve owner first so we 404 before
	// loading the full list. The legacy List+linear-scan stays for the
	// happy path because it sources Download state Delete still needs.
	owner, exists, err := h.downloads.GetOwnerByID(r.Context(), id)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if !exists {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "download not found"})
		return
	}
	if !auth.CheckWriteOwnership(r.Context(), owner) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "download not found"})
		return
	}

	downloads, err := h.downloads.List(r.Context())
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	var target *models.Download
	for _, d := range downloads {
		if d.ID == id {
			target = &d
			break
		}
	}
	if target == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "download not found"})
		return
	}

	// Removing an item from the queue keeps the downloaded data on disk by
	// default. Destroying the files is opt-in via `?deleteFiles=true`,
	// mirroring book Delete. It does NOT preserve a torrent's seed — the
	// client is told to delete the torrent either way, and data left on disk
	// with no torrent is not seeding. `?removeFromClient=false` is what keeps
	// the release where it is (#2167).
	opts := queueRemoveOptions{
		DeleteFiles:      r.URL.Query().Get("deleteFiles") == "true",
		RemoveFromClient: r.URL.Query().Get("removeFromClient") != "false",
	}
	if err := opts.validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if err := h.removeQueueItem(r.Context(), target, opts); err != nil {
		writeServerError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// queueRemoveOptions carries the choices a queue removal offers. They are
// separate decisions and were previously two positional bools; a third would
// have made every call site a row of unlabelled true/false.
type queueRemoveOptions struct {
	// DeleteFiles asks the download client to destroy the downloaded data as
	// well as the job. Only meaningful when RemoveFromClient is true, since it
	// is passed to the client and nowhere else.
	DeleteFiles bool
	// UnmonitorBook also unmonitors the linked book, so the scheduler's
	// wanted-search loop does not immediately re-grab it.
	UnmonitorBook bool
	// RemoveFromClient tells the download client to drop the job. Defaults to
	// true, which is what every caller did before #2167. Setting it false
	// forgets the download on Bindery's side and leaves the torrent or NZB
	// alone — the integration case: an item imported through the API mints a
	// new download row and leaves the earlier attempt in the queue, and
	// clearing that stale row should not end the seed.
	RemoveFromClient bool
}

// validate rejects the one incoherent combination. deleteFiles is only ever
// handed to the download client, so asking for it while telling Bindery not to
// contact the client cannot be honoured — better a 400 than silently dropping
// half of what was asked for.
func (o queueRemoveOptions) validate() error {
	if o.DeleteFiles && !o.RemoveFromClient {
		return errors.New("deleteFiles requires removeFromClient: the files are deleted by the download client")
	}
	return nil
}

// removeQueueItem removes one download from the local DB, and from its client
// unless opts.RemoveFromClient is false. The downloaded data stays on disk
// unless opts.DeleteFiles is set. When opts.UnmonitorBook is true the linked
// book is also unmonitored, so the scheduler's wanted-search loop won't
// immediately re-grab it, the key to making a bulk "clear the queue" actually
// stick after an accidental mass import (#Daize).
//
// The book's status is deliberately not touched. It never encoded the download
// at all: a book with a grab in flight is still 'wanted' and monitored, and an
// already-imported one is 'imported' because a file is on disk, so there is no
// stuck state here to reset. Dropping the queue row therefore leaves exactly
// the state the next wanted sweep should act on, and the only thing a user can
// ask to change is the monitored flag (#2374). Pinned by
// TestRemoveQueueItemLeavesBookState.
//
// Everything other than the client call runs either way: the point of
// RemoveFromClient=false is to forget the download, not to pretend it never
// happened.
//
// The client call is skipped, deleteFiles included, while another download
// row still uses the same torrent or job (downloader.ClientJobShared): a
// torrent client adopts a torrent it already holds, so two grabs of one
// release, by one user or two, can share it, and removing it for one row would
// take it, and with deleteFiles its data, from the other. Only this row goes.
//
// The row is deleted BEFORE that check. A bulk remove runs items concurrently,
// and two rows sharing a torrent would otherwise each see the other, both skip
// the client, and leave the torrent behind with nothing tracking it. Deleting
// first means whichever check runs last sees no other row and removes it.
func (h *QueueHandler) removeQueueItem(ctx context.Context, target *models.Download, opts queueRemoveOptions) error {
	if err := h.downloads.Delete(ctx, target.ID); err != nil {
		return err
	}

	if opts.RemoveFromClient && target.DownloadClientID != nil {
		client, err := h.clients.GetByID(ctx, *target.DownloadClientID)
		if err == nil && client != nil {
			if _, err := downloader.RemoveDownloadUnlessShared(ctx, h.downloads, client, target, opts.DeleteFiles, h.downloadPathRemap, "queue remove"); err != nil {
				slog.Warn("failed to remove download from client", "download_id", target.ID, "client_id", client.ID, "error", err)
			}
		} else if err != nil {
			slog.Warn("failed to load download client", "download_id", target.ID, "client_id", *target.DownloadClientID, "error", err)
		}
	}

	// Unmonitoring is the only reason to touch the book, so the load happens
	// only when it was asked for. A bulk clear fans out six at a time against a
	// single-connection pool, and a read per item that can never write is pure
	// contention.
	if opts.UnmonitorBook && target.BookID != nil {
		book, err := h.books.GetByID(ctx, *target.BookID)
		if err != nil {
			slog.Warn("failed to load book for download delete", "download_id", target.ID, "book_id", *target.BookID, "error", err)
		} else if book != nil && book.Monitored && auth.CheckWriteOwnership(ctx, book.OwnerUserID) {
			// A shared book (no owner) is left alone for a user who is not an
			// admin: removing their own download does not let them change it.
			book.Monitored = false
			if err := h.books.Update(ctx, book); err != nil {
				slog.Warn("failed to update book after download delete", "download_id", target.ID, "book_id", book.ID, "error", err)
			}
		}
	}

	return nil
}

// bulkDeleteConcurrency bounds how many queue items a single bulk-remove fans
// out at once. Each item makes one download-client call (RemoveDownload), so
// this keeps a 1000+ item cleanup from opening a connection per item against
// qBittorrent/SABnzbd. DB writes serialise on the single-conn pool regardless.
const bulkDeleteConcurrency = 6

// BulkDelete removes many queue items in one request. Body:
//
//	{"ids": [1,2,3], "deleteFiles": false, "unmonitorBooks": true,
//	 "removeFromClient": true}
//
// Per-ID results mirror the author/book bulk endpoints: a stale or not-owned id
// is reported inline (as "download not found", the same opaque message the
// single Delete uses under tenancy) rather than failing the whole batch. This
// is the recovery path for an accidental mass import that flooded the queue —
// pair it with unmonitorBooks:true so the freed books don't re-grab.
func (h *QueueHandler) BulkDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs            []int64 `json:"ids"`
		DeleteFiles    bool    `json:"deleteFiles"`
		UnmonitorBooks bool    `json:"unmonitorBooks"`
		// Pointer so an absent field keeps the pre-#2167 behaviour of always
		// removing from the client, while an explicit false is honoured.
		RemoveFromClient *bool `json:"removeFromClient"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(req.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ids required"})
		return
	}

	// One List instead of a GetByID per id: List already sources the full
	// Download state removeQueueItem needs, and the single Delete path reads it
	// the same way. Ownership is enforced per item against the loaded row.
	downloads, err := h.downloads.List(r.Context())
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	byID := make(map[int64]models.Download, len(downloads))
	for _, d := range downloads {
		byID[d.ID] = d
	}

	opts := queueRemoveOptions{
		DeleteFiles:      req.DeleteFiles,
		UnmonitorBook:    req.UnmonitorBooks,
		RemoveFromClient: req.RemoveFromClient == nil || *req.RemoveFromClient,
	}
	if err := opts.validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	results := make(map[string]bulkItemResult, len(req.IDs))
	var mu sync.Mutex
	setResult := func(id int64, res bulkItemResult) {
		mu.Lock()
		results[strconv.FormatInt(id, 10)] = res
		mu.Unlock()
	}

	concurrency.RunBounded(r.Context(), req.IDs, bulkDeleteConcurrency, func(ctx context.Context, id int64) {
		target, ok := byID[id]
		if !ok || !auth.CheckWriteOwnership(ctx, target.OwnerUserID) {
			setResult(id, bulkItemResult{Error: "download not found"})
			return
		}
		if err := h.removeQueueItem(ctx, &target, opts); err != nil {
			setResult(id, bulkItemResult{Error: queueItemMessage(ctx, err)})
			return
		}
		setResult(id, bulkItemResult{OK: true})
	})

	writeJSON(w, http.StatusOK, bulkResponse{Results: results})
}
