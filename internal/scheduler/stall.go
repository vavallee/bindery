package scheduler

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
)

// stallTimeoutDefault is the duration a download must be in the downloading
// state before it can be considered stalled. Configurable via the
// stall.timeout_minutes setting (default 120 minutes / 2 hours).
const stallTimeoutDefault = 120 * time.Minute

// checkStalledDownloads detects downloads that have been stuck in
// "downloading" state for longer than the stall timeout and handles them:
// the release is marked failed, added to the blocklist so it won't be
// re-grabbed, and a fresh search is triggered for the same book.
//
// Detection uses the download client's native stall signal where available
// (qBittorrent: stalledDL state; Transmission: stopped with error), plus the
// "accepted but never resolved" rule that catches a magnet the client is still
// holding with no metadata (#2709). For SABnzbd the existing Failed-state
// detection in CheckDownloads already covers failures, so this job adds
// nothing for usenet downloads.
//
// The grabbed_at cutoff below is what makes the no-metadata rule safe: a
// healthy magnet is indistinguishable from a dead one until it resolves, so
// nothing is judged before it has had the whole stall timeout to do so.
func (s *Scheduler) checkStalledDownloads(ctx context.Context) {
	timeout := stallTimeoutDefault
	if s.settings != nil {
		if v, _ := s.settings.Get(ctx, "stall.timeout_minutes"); v != nil {
			if mins, err := strconv.Atoi(v.Value); err == nil && mins > 0 {
				timeout = time.Duration(mins) * time.Minute
			}
		}
	}

	active, err := s.downloads.ListByStatus(ctx, models.StateDownloading)
	if err != nil || len(active) == 0 {
		return
	}

	cutoff := time.Now().UTC().Add(-timeout)

	// Group downloads by client to avoid fetching stall status per-download.
	byClient := make(map[int64][]models.Download)
	for _, dl := range active {
		if dl.DownloadClientID == nil || dl.GrabbedAt == nil {
			continue
		}
		if dl.GrabbedAt.After(cutoff) {
			continue // not old enough yet
		}
		byClient[*dl.DownloadClientID] = append(byClient[*dl.DownloadClientID], dl)
	}

	for clientID, dls := range byClient {
		client, err := s.clients.GetByID(ctx, clientID)
		if err != nil || client == nil || !client.Enabled {
			continue
		}

		report, err := downloader.GetStalledTorrents(ctx, client)
		if err != nil {
			// Warn, not Debug: a persistent failure here silently disables stall
			// detection for this client (same invisibility class as #1019).
			slog.Warn("stall check: failed to fetch stalled IDs — stall detection inactive for this client",
				"client", client.Name, "error", err)
			continue
		}
		// Breadth guard (#2709). "No metadata" is as much a property of the
		// network as of the release, so a client that has lost DHT, UDP or its
		// port forward reports it for everything it is working on at once.
		// Failing that batch would turn one temporary fault into a pile of
		// failed downloads. One line per client per run, at Warn, because a
		// silent skip here looks exactly like a working stall detector.
		if report.LooksLikeClientOutage() {
			slog.Warn("stall check: most of this client's unfinished torrents have no metadata, so this is a download client or network fault rather than bad releases. Leaving them alone",
				"client", client.Name,
				"no_metadata", len(report.NoMetadata),
				"incomplete", report.Incomplete,
			)
			report.NoMetadata = nil
		}
		if len(report.ClientReported) == 0 && len(report.NoMetadata) == 0 {
			continue
		}

		for _, dl := range dls {
			if dl.TorrentID == nil {
				continue
			}
			id := strings.ToLower(*dl.TorrentID)
			var kind downloader.StallKind
			switch {
			case report.ClientReported[id]:
				kind = downloader.StallClientReported
			case report.NoMetadata[id]:
				kind = downloader.StallNoMetadata
			default:
				continue
			}
			slog.Warn("stall detected",
				"title", dl.Title,
				"grabbed_at", dl.GrabbedAt,
				"client", client.Name,
				"kind", kind.String(),
				"reason", kind.Reason(),
				"blocklisted", kind.Blocklists(),
			)
			s.handleStalledDownload(ctx, &dl, client, kind)
		}
	}
}

// handleStalledDownload removes the stalled release from the download client,
// marks the download failed, records history, blocklists the release when the
// stall says something about it, and triggers a fresh search for the same
// book.
//
// client is the download client the release lives in; it may be nil for
// callers that have no client to hand, in which case the removal is skipped.
//
// kind decides the wording and whether the release is blocklisted. Only the
// client's own per torrent signal blocklists: it is the client asserting that
// something is wrong with this torrent. A no-metadata stall does not, because
// nothing was learned about the release, and the blocklist is permanent and
// hand-cleared, so one lost port forward could otherwise ban a run of good
// releases for ever. See StallKind.Blocklists.
//
// kind must be a real stall. StallNone is rejected rather than defaulted,
// because a caller that forgot to set it would otherwise fail a download with
// a plausible-looking reason.
func (s *Scheduler) handleStalledDownload(ctx context.Context, dl *models.Download, client *models.DownloadClient, kind downloader.StallKind) {
	if kind == downloader.StallNone {
		slog.Error("stall: handler called with no stall reason, ignoring",
			"download_id", dl.ID, "title", dl.Title)
		return
	}
	reason := kind.Reason()

	s.removeStalledFromClient(ctx, dl, client, kind.DeletesData())

	// Mark failed in DB.
	if err := s.downloads.SetError(ctx, dl.ID, reason); err != nil {
		slog.Warn("stall: failed to set error", "download_id", dl.ID, "error", err)
	}

	// Record history event.
	if s.history != nil {
		data, _ := json.Marshal(map[string]string{"guid": dl.GUID, "message": reason})
		_ = s.history.Create(ctx, &models.HistoryEvent{
			BookID:      dl.BookID,
			EventType:   models.HistoryEventDownloadStalled,
			SourceTitle: dl.Title,
			Data:        string(data),
			OwnerUserID: dl.OwnerUserID,
		})
	}

	// Blocklist the release so the next search skips it, but only for a stall
	// that says something about the release itself.
	if !kind.Blocklists() {
		slog.Info("stall: not blocklisting the release, the stall says nothing about it",
			"download_id", dl.ID, "title", dl.Title, "kind", kind.String())
	}
	if kind.Blocklists() && s.blocklist != nil && dl.IndexerID != nil {
		entry := &models.BlocklistEntry{
			BookID:    dl.BookID,
			GUID:      dl.GUID,
			Title:     dl.Title,
			IndexerID: dl.IndexerID,
			Reason:    reason,
			// The client's own signal is about the torrent, not this
			// book, so it blocks the release for every book (#3563).
			Scope: models.BlocklistScopeRelease,
		}
		if err := s.blocklist.Create(ctx, entry); err != nil {
			slog.Warn("stall: failed to add to blocklist", "guid", dl.GUID, "error", err)
		}
	}

	// Trigger a fresh search if auto-grab is enabled. Early exit only: it
	// avoids the book load, the history row and the goroutine. The
	// authoritative check lives in SearchAndGrabBook (#2256).
	if dl.BookID == nil {
		return
	}
	if !s.autoGrabEnabled(ctx) {
		return
	}
	book, err := s.books.GetByID(ctx, *dl.BookID)
	if err != nil || book == nil {
		return
	}
	slog.Info("stall: triggering re-search", "title", dl.Title, "book_id", *dl.BookID)

	if s.history != nil {
		data, _ := json.Marshal(map[string]string{"guid": dl.GUID, "message": "stalled release removed, re-searching"})
		_ = s.history.Create(ctx, &models.HistoryEvent{
			BookID:      dl.BookID,
			EventType:   models.HistoryEventDownloadRequeued,
			SourceTitle: dl.Title,
			Data:        string(data),
			OwnerUserID: dl.OwnerUserID,
		})
	}

	// Track the goroutine so Stop() can drain it before tearing down
	// resources (see #707).
	s.bgWg.Add(1)
	go func() {
		defer s.bgWg.Done()
		s.SearchAndGrabBook(withStalledRelease(indexer.WithSearchOrigin(ctx, indexer.OriginRequeue), dl.GUID), *book)
	}()
}

// removeStalledFromClient deletes a stalled release from the download client,
// data included (#2367).
//
// Until this existed the stall handler blocklisted the release, grabbed a
// replacement, and wrote a "stalled release removed, re-searching" history
// line, while the torrent stayed in the client indefinitely: the poller skips
// failed rows, so nothing ever looked at it again. A user's queue filled with
// dead torrents Bindery had already written off.
//
// For a client reported stall, files are deleted along with it. Only
// qBittorrent's stalledDL and its equivalents reach here (see
// downloader.GetStalledTorrents) — never a seeding torrent — so there is no
// completed release to keep sharing, and the partial data belongs to a release
// that has just been blocklisted and replaced. Per indexer seed-ratio
// overrides (#883) apply to what a client does with a download it finished;
// they have nothing to say about one that never started.
//
// A torrent that never resolved its metadata has no files at all, so it is
// removed without asking the client to delete data (deleteFiles false), the
// same way remove on import takes the entry and leaves the disk alone (#2046).
// Asking for a data delete there could only ever hit something that is not
// this torrent's, which on rTorrent means Bindery's own RemoveAll.
//
// A removal failure is logged and swallowed: the blocklist and the re-search
// below are the recovery, and they must not be skipped because the client was
// unreachable for a moment.
//
// While another download row still uses the torrent, the client is left alone
// (downloader.ClientJobShared). This row is marked failed straight after, and
// failed rows do not count as users, so the last row of a shared stalled
// torrent is the one whose pass removes it.
func (s *Scheduler) removeStalledFromClient(ctx context.Context, dl *models.Download, client *models.DownloadClient, deleteFiles bool) {
	if client == nil {
		return
	}
	removed, err := downloader.RemoveDownloadUnlessShared(ctx, s.downloads, client, dl, deleteFiles, s.downloadPathRemap, "stall")
	if err != nil {
		slog.Warn("stall: failed to remove the stalled release from the download client",
			"download_id", dl.ID, "title", dl.Title, "client", client.Name, "error", err)
		return
	}
	if !removed {
		return
	}
	slog.Info("stall: removed the stalled release from the download client",
		"download_id", dl.ID, "title", dl.Title, "client", client.Name)
}
