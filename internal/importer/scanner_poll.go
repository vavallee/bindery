package importer

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/downloader/deluge"
	"github.com/vavallee/bindery/internal/downloader/nzbget"
	"github.com/vavallee/bindery/internal/downloader/qbittorrent"
	"github.com/vavallee/bindery/internal/downloader/rtorrent"
	"github.com/vavallee/bindery/internal/downloader/sabnzbd"
	"github.com/vavallee/bindery/internal/downloader/transmission"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/pathmap"
	"github.com/vavallee/bindery/internal/releasefail"
)

// checkSABnzbdDownloads polls SABnzbd for status changes.
func (s *Scanner) checkSABnzbdDownloads(ctx context.Context, client *models.DownloadClient) {
	sab := downloader.SabnzbdFor(client)

	// Check history for completed downloads (no category filter — match by NZO ID)
	history, err := sab.GetHistory(ctx, "", 50)
	if err != nil {
		// Warn, not Debug: a persistent fetch failure means the import poller is
		// dead for this client and every download wedges at "downloading" with
		// no visible cause (the #1019 failure mode).
		slog.Warn("download poll: failed to fetch SABnzbd history — downloads will not be imported",
			"client", client.Name, "error", err)
		return
	}

	// Track which downloads' sources we observed this cycle so stale
	// StateImportFailed downloads (history entry cleared / aged out) can be
	// terminally blocked rather than left stuck (issue #706 finding 4).
	seenSourceIDs := make(map[int64]bool)

	// One query for the whole history page instead of one per slot. The
	// map is a snapshot, so a slot naming a row this poll already handled is
	// skipped (seenSourceIDs): its status here would be stale, where the
	// per-slot lookup used to see the update.
	slotIDs := make([]string, len(history.Slots))
	for i, slot := range history.Slots {
		slotIDs[i] = slot.NzoID
	}
	byNzo, err := s.downloads.ListByNzoIDs(ctx, slotIDs)
	if err != nil {
		slog.Warn("download poll: failed to look up SABnzbd downloads", "client", client.Name, "error", err)
		return
	}

	for _, slot := range history.Slots {
		row, ok := byNzo[slot.NzoID]
		if !ok {
			continue
		}
		dl := &row
		if seenSourceIDs[dl.ID] {
			continue
		}
		seenSourceIDs[dl.ID] = true

		switch slot.Status {
		case "Completed":
			if dl.Status == models.StateDownloading || dl.Status == models.StateGrabbed {
				localPath := s.remapDownloadClientPath(client, slot.Path)
				if localPath != slot.Path {
					slog.Debug("remapped download path", "sab", slot.Path, "local", localPath)
				}
				slog.Info("download completed", "title", dl.Title, "path", localPath)
				s.updateDownloadStatus(ctx, dl.ID, models.StateCompleted)
				s.tryImportSABnzbd(withZipExtractRoots(withClientDownloadRoots(ctx, s.usenetClientRoots(client, slot.Category)), s.usenetExtractRoots(client)), sab, dl, slot.NzoID, localPath)
			} else if dl.Status == models.StateImportFailed && dl.ImportRetryCount < importRetryLimit {
				// Bug #7: retry a previously failed import.
				localPath := s.remapDownloadClientPath(client, slot.Path)
				if !importSourcePresent(localPath, nil) {
					s.skipImportRetry(ctx, dl, localPath)
					continue
				}
				slog.Info("retrying failed import", "title", dl.Title, "path", localPath,
					"attempt", dl.ImportRetryCount+1, "limit", importRetryLimit)
				if err := s.downloads.IncrementImportRetryCount(ctx, dl.ID); err != nil {
					slog.Warn("failed to increment import retry count", "download_id", dl.ID, "error", err)
				}
				s.tryImportSABnzbd(withZipExtractRoots(withClientDownloadRoots(ctx, s.usenetClientRoots(client, slot.Category)), s.usenetExtractRoots(client)), sab, dl, slot.NzoID, localPath)
			}
		case "Failed":
			if dl.Status != models.StateFailed {
				slog.Warn("download failed", "title", dl.Title, "message", slot.FailMessage)
				s.setDownloadError(ctx, dl.ID, slot.FailMessage)
				// A content failure fails again on every re-send, so the
				// #2710 cooldown alone would re-grab it each sweep (#3024).
				// Any other one is counted per release (#4272).
				content := sabnzbd.IsContentFailure(slot.FailMessage)
				var class releasefail.Class
				if !content {
					class = sabnzbdFailureClass(slot.FailMessage)
				}
				s.recordUsenetFailure(ctx, client, dl, slot.FailMessage, class)
				if content {
					s.blocklistRejectedRelease(ctx, dl, models.BlocklistScopeRelease, "downloadFailed: "+slot.FailMessage)
				}
				s.notify(ctx, notifierEventDownloadFailed, map[string]interface{}{
					"title":   dl.Title,
					"message": slot.FailMessage,
				})
			}
		}
	}

	// Terminally block StateImportFailed downloads whose retry budget is spent
	// (issue #706 finding 4). sourceListIsComplete is false: SABnzbd history is
	// paginated (capped at 50 slots above), so a download missing from this poll
	// may simply have aged out while still healthy — only retry-exhaustion is a
	// safe, definitive signal here.
	s.blockStaleImportFailures(ctx, seenSourceIDs, false, func(d models.Download) bool {
		return d.DownloadClientID != nil && *d.DownloadClientID == client.ID
	})
}

// checkNZBGetDownloads polls NZBGet for status changes using its JSON-RPC API.
func (s *Scanner) checkNZBGetDownloads(ctx context.Context, client *models.DownloadClient) {
	ng := downloader.NzbgetFor(client)

	// Check history for completed/failed downloads (matched by NZBID stored as sabnzbd_nzo_id).
	history, err := ng.GetHistory(ctx)
	if err != nil {
		// Warn, not Debug: see checkSABnzbdDownloads (#1019 failure mode).
		slog.Warn("download poll: failed to fetch NZBGet history — downloads will not be imported",
			"client", client.Name, "error", err)
		return
	}

	// Track which downloads' sources we observed this cycle (issue #706 finding 4).
	seenSourceIDs := make(map[int64]bool)

	// One query for the whole history instead of one per item; see
	// checkSABnzbdDownloads.
	itemIDs := make([]string, len(history))
	for i, item := range history {
		itemIDs[i] = strconv.Itoa(item.NZBID)
	}
	byNzo, err := s.downloads.ListByNzoIDs(ctx, itemIDs)
	if err != nil {
		slog.Warn("download poll: failed to look up NZBGet downloads", "client", client.Name, "error", err)
		return
	}

	for _, item := range history {
		row, ok := byNzo[strconv.Itoa(item.NZBID)]
		if !ok {
			continue
		}
		dl := &row
		if seenSourceIDs[dl.ID] {
			continue
		}
		seenSourceIDs[dl.ID] = true

		if nzbget.IsSuccess(item.Status) {
			if dl.Status == models.StateDownloading || dl.Status == models.StateGrabbed {
				localPath := s.remapDownloadClientPath(client, item.DestDir)
				if localPath != item.DestDir {
					slog.Debug("remapped download path", "nzbget", item.DestDir, "local", localPath)
				}
				slog.Info("download completed", "title", dl.Title, "path", localPath)
				s.noteNZBGetCompletion(client, item)
				s.updateDownloadStatus(ctx, dl.ID, models.StateCompleted)
				s.tryImportNZBGet(withZipExtractRoots(withClientDownloadRoots(ctx, s.usenetClientRoots(client, item.Category)), s.usenetExtractRoots(client)), ng, dl, item.NZBID, localPath)
			} else if dl.Status == models.StateImportFailed && dl.ImportRetryCount < importRetryLimit {
				// Bug #7: retry a previously failed import.
				localPath := s.remapDownloadClientPath(client, item.DestDir)
				if !importSourcePresent(localPath, nil) {
					s.skipImportRetry(ctx, dl, localPath)
					continue
				}
				slog.Info("retrying failed import", "title", dl.Title, "path", localPath,
					"attempt", dl.ImportRetryCount+1, "limit", importRetryLimit)
				if err := s.downloads.IncrementImportRetryCount(ctx, dl.ID); err != nil {
					slog.Warn("failed to increment import retry count", "download_id", dl.ID, "error", err)
				}
				s.tryImportNZBGet(withZipExtractRoots(withClientDownloadRoots(ctx, s.usenetClientRoots(client, item.Category)), s.usenetExtractRoots(client)), ng, dl, item.NZBID, localPath)
			}
		} else if nzbget.IsFailure(item.Status) {
			if dl.Status != models.StateFailed {
				msg := fmt.Sprintf("NZBGet reported status: %s", item.Status)
				slog.Warn("download failed", "title", dl.Title, "status", item.Status)
				s.setDownloadError(ctx, dl.ID, msg)
				// See the SABnzbd branch. For the statuses NZBGet also uses for
				// its own faults, the job log is read first (#3024).
				content := nzbget.IsContentFailure(item.Status)
				var class releasefail.Class
				if !content {
					class = nzbgetFailureClass(item.Status)
				}
				s.recordUsenetFailure(ctx, client, dl, msg, class)
				if content {
					s.handleNZBGetContentFailure(ctx, client, ng, dl, item)
				}
				s.notify(ctx, notifierEventDownloadFailed, map[string]interface{}{
					"title":   dl.Title,
					"message": msg,
				})
			}
		}
	}

	// Terminally block StateImportFailed downloads whose retry budget is spent
	// (issue #706 finding 4). sourceListIsComplete is false: the NZBGet history
	// response is not a guaranteed-complete enumeration of every source we might
	// still retry, so only retry-exhaustion is acted on here.
	s.blockStaleImportFailures(ctx, seenSourceIDs, false, func(d models.Download) bool {
		return d.DownloadClientID != nil && *d.DownloadClientID == client.ID
	})
}

// tryImportNZBGet attempts to import a completed NZBGet download into the library.
// ng is used to clean up the NZBGet history entry once bindery has taken ownership.
//
// NZBGet always lands a job inside a per-job DestDir, so walking that path is
// safe; the issue #903 file-list API addition does not apply here.
func (s *Scanner) tryImportNZBGet(ctx context.Context, ng *nzbget.Client, dl *models.Download, nzbID int, downloadPath string) {
	nzbIDStr := strconv.Itoa(nzbID)
	s.tryImportInternal(ctx, dl, downloadPath, "nzbget", nzbIDStr, "", func() error {
		return ng.RemoveHistory(ctx, nzbID)
	}, nil)
}

// transmissionCompletion classifies a torrent from its RPC status and progress.
// The status enum is stable since Transmission 2.40:
//
//	0=stopped 1=queued-to-check 2=checking
//	3=queued-to-download 4=downloading 5=queued-to-seed 6=seeding
//
// complete means the payload is fully downloaded (seeding, or PercentDone at
// 1.0 for the brief window before it flips to seed/seed-wait). stopped means
// Transmission has halted the torrent (paused by the user, or failed with an
// errorString). The previous mapping treated status 3 as "seeding" and 6 as
// "stopped" — inverted — so a torrent merely *queued to download* at 0% was
// imported prematurely, failed with "no book files", burned its retry budget,
// and got terminally blocked while perfectly healthy.
func transmissionCompletion(status int, percentDone float64) (complete, stopped bool) {
	complete = status == 6 || percentDone >= 1.0 // 6=seeding
	stopped = status == 0                        // 0=stopped
	return complete, stopped
}

// checkTransmissionDownloads polls Transmission for status changes.
func (s *Scanner) checkTransmissionDownloads(ctx context.Context, client *models.DownloadClient) {
	trans := downloader.TransmissionFor(client)

	// Poll every category this client may have grabbed under. Audiobook grabs use
	// CategoryAudiobook (when set) while ebook grabs use Category; polling only
	// Category leaves audiobook torrents invisible and their downloads hang at
	// "downloading" forever. CategoriesToPoll returns both. transmission.InCategory
	// normalises the path comparison and also accepts Transmission 3.0+ labels,
	// so "books" matches both a downloadDir of "/data/books/" and a label "books".
	// Torrents are indexed by info hash, which is stable for the life of the
	// torrent. The session-scoped numeric id is indexed separately and used
	// only to reconcile rows grabbed before hashes were persisted: Transmission
	// renumbers every torrent when the daemon restarts, so an id stored at grab
	// time either matches nothing (the download strands at "downloading"
	// forever) or matches whichever unrelated torrent inherited the number.
	//
	// torrent-get always returns the whole list, so it is fetched once and
	// filtered per category locally rather than pulled again for each (#3714).
	all, err := trans.GetTorrents(ctx, "")
	if err != nil {
		// Warn, not Debug: see checkSABnzbdDownloads (#1019 failure mode).
		slog.Warn("download poll: failed to fetch Transmission torrents — downloads will not be imported",
			"client", client.Name, "category", client.Category, "category_audiobook", client.CategoryAudiobook, "error", err)
		return
	}
	allTorrents := transmission.SelectCategories(all, downloader.CategoriesToPoll(client))
	torrentsByHash := make(map[string]transmission.Torrent, len(allTorrents))
	for _, t := range allTorrents {
		if hash := strings.ToLower(strings.TrimSpace(t.HashString)); hash != "" {
			torrentsByHash[hash] = t
		}
	}

	// Surface a misconfiguration when the Category filter returns nothing but the
	// daemon actually holds torrents (#1091). A silent zero-match means every
	// Bindery grab permanently sits at "downloading" with no indication of why.
	if client.Category != "" && len(allTorrents) == 0 && len(all) > 0 {
		slog.Warn("transmission: Category filter matched zero torrents — verify Category matches the torrent download directory path or a torrent label",
			"client", client.Name, "category", client.Category, "category_audiobook", client.CategoryAudiobook, "total_torrents", len(all))
	}

	// Get all active downloads from DB (not yet completed/imported)
	allDownloads, err := s.downloads.List(ctx)
	if err != nil {
		slog.Warn("download poll: failed to list downloads", "client", client.Name, "error", err)
		return
	}

	// Track which downloads' sources we observed this cycle so stale
	// StateImportFailed downloads (torrent removed) can be terminally blocked
	// rather than left stuck below the retry limit (issue #706 finding 4).
	seenSourceIDs := make(map[int64]bool)

	// Every hash some download already owns. A torrent belongs to exactly one
	// download, so legacy reconciliation may never claim one out from under a
	// row that already names it, and two legacy rows may not both land on the
	// same torrent.
	claimedHashes := make(map[string]bool)
	for _, dl := range allDownloads {
		if dl.TorrentID == nil {
			continue
		}
		if ref := strings.ToLower(strings.TrimSpace(*dl.TorrentID)); ref != "" {
			if _, err := strconv.ParseInt(ref, 10, 64); err != nil {
				claimedHashes[ref] = true
			}
		}
	}

	legacyMatches := s.reconcileLegacyTransmissionIDs(ctx, client, allDownloads, allTorrents, claimedHashes)

	for _, dl := range allDownloads {
		if dl.DownloadClientID == nil || *dl.DownloadClientID != client.ID || dl.TorrentID == nil {
			continue
		}
		torrent, ok := torrentsByHash[strings.ToLower(strings.TrimSpace(*dl.TorrentID))]
		if !ok {
			torrent, ok = legacyMatches[dl.ID]
		}
		if !ok {
			continue
		}
		seenSourceIDs[dl.ID] = true

		if dl.Status == models.StateImported || dl.Status == models.StateFailed {
			continue
		}
		// Only a row that can still reach failDownloadThatNeverArrived needs the
		// sighting; after a restart this keeps the first poll from writing one
		// UPDATE per historical torrent still listed in the client.
		s.noteClientSeen(ctx, &dl)

		isComplete, isStopped := transmissionCompletion(torrent.Status, torrent.PercentDone)
		stopError := strings.TrimSpace(torrent.ErrorString)

		if isComplete && (dl.Status == models.StateDownloading || dl.Status == models.StateGrabbed) {
			// Download is complete
			downloadPath := s.remapDownloadClientPath(client, torrent.DownloadDir)
			// Issue #903: ask Transmission for the authoritative file list so
			// the importer only touches files belonging to THIS torrent rather
			// than walking the shared download root. A nil return signals
			// transmissionFilesFor to fall back to the legacy dir walk (a WARN
			// is already emitted inside the helper).
			bookFiles := s.transmissionFilesFor(ctx, trans, client, torrent)
			slog.Info("download completed", "title", dl.Title, "path", downloadPath, "files", len(bookFiles))
			s.updateDownloadStatus(ctx, dl.ID, models.StateCompleted)
			s.tryImportTransmission(ctx, trans, client, &dl, downloadPath, bookFiles)
		} else if isComplete && dl.Status == models.StateImportFailed && dl.ImportRetryCount < importRetryLimit {
			// Bug #7: retry a previously failed import.
			downloadPath := s.remapDownloadClientPath(client, torrent.DownloadDir)
			bookFiles := s.transmissionFilesFor(ctx, trans, client, torrent)
			if !importSourcePresent(downloadPath, bookFiles) {
				s.skipImportRetry(ctx, &dl, downloadPath)
				continue
			}
			slog.Info("retrying failed import", "title", dl.Title, "path", downloadPath,
				"attempt", dl.ImportRetryCount+1, "limit", importRetryLimit, "files", len(bookFiles))
			if err := s.downloads.IncrementImportRetryCount(ctx, dl.ID); err != nil {
				slog.Warn("failed to increment import retry count", "download_id", dl.ID, "error", err)
			}
			s.tryImportTransmission(ctx, trans, client, &dl, downloadPath, bookFiles)
		} else if isStopped && !isComplete && dl.Status != models.StateFailed {
			if stopError == "" {
				// Transmission also reports user-paused torrents as stopped.
				continue
			}
			slog.Warn("download failed", "title", dl.Title, "error", stopError)
			s.markDownloadFailed(ctx, &dl, stopError)
		}
	}

	// Terminally block StateImportFailed downloads whose torrent has been
	// removed from Transmission, or whose retry budget is spent (issue #706
	// finding 4). sourceListIsComplete only without a Category filter: with a
	// Category, GetTorrents filters by downloadDir/label, so a torrent that was
	// moved to another directory or lost its label is absent from the filtered
	// list while still healthy in the daemon — treating that as "source gone"
	// terminally blocked a seeding download (#1461). With a filter in play only
	// the retry-exhaustion case may block.
	s.blockStaleImportFailures(ctx, seenSourceIDs, client.Category == "", func(d models.Download) bool {
		return d.DownloadClientID != nil && *d.DownloadClientID == client.ID
	})
}

// qbitPayloadNotInPlaceStates are the qBittorrent states in which the torrent's
// payload is provably NOT sitting complete at its final save path, whatever the
// other fields say. Each is a state qBittorrent only reports while it is still
// working towards the payload:
//
//   - downloading / forcedDL / stalledDL / queuedDL / checkingDL / pausedDL /
//     stoppedDL — the *DL family means bytes are still outstanding;
//   - metaDL / forcedMetaDL — a magnet whose metadata has not arrived, so there
//     is not even a file list yet;
//   - allocating / checkingResumeData — the torrent has been handed to
//     libtorrent but not initialised;
//   - moving — the payload is complete but qBittorrent is still relocating it.
//     This is the tail of the temp/incomplete-directory flow: the final save
//     path does not exist until the move lands.
//
// checkingUP is deliberately absent: that is a re-check of a torrent whose data
// is already in place, and treating it as complete is long-standing behaviour.
var qbitPayloadNotInPlaceStates = map[string]bool{
	"downloading":        true,
	"forceddl":           true,
	"stalleddl":          true,
	"queueddl":           true,
	"checkingdl":         true,
	"pauseddl":           true,
	"stoppeddl":          true,
	"metadl":             true,
	"forcedmetadl":       true,
	"allocating":         true,
	"checkingresumedata": true,
	"moving":             true,
}

// qbitCompletion classifies a qBittorrent torrent from its state, progress and
// byte counters. complete means the payload is fully downloaded AND sitting at
// its final save path, so an import may run against it; failed means
// qBittorrent has errored the torrent.
//
// Negative signals are evaluated FIRST and win outright. That ordering is the
// #1884 fix: the previous check was a bare OR of positive signals, so ANY one
// of them flipped a torrent to "complete" with nothing to corroborate it. A
// torrent that has only just been added reports progress 1.0 for a moment
// (libtorrent's is_seed() is trivially true before the piece picker exists),
// which is how an import fired 0.15 s after the grab was sent, walked the final
// save path — still empty, because qBittorrent was downloading into its
// configured temp/incomplete directory — and burned the whole retry budget in
// under a minute while the torrent was healthy and downloading.
//
// The two negative signals:
//
//  1. qbitPayloadNotInPlaceStates — qBittorrent's own state machine saying the
//     payload is not (yet) where the importer would look;
//  2. amount_left > 0 — the client's byte counter saying bytes are outstanding.
//     This is the authoritative "not done" fact and outranks progress, which is
//     a display value that can lead the counters.
//
// One narrow exception to the second (#4310): pausedUP (stoppedUP since
// qBittorrent 5) with progress 1.0 is complete whatever amount_left says.
// rdt-client sets that pair once its own downloads have finished, but derives
// amount_left from the debrid provider's progress, which can stay short of 100.
// qBittorrent itself does not send the combination: outside a recheck (which
// has its own states) progress is 1.0 only when completed equals wanted, and
// amount_left is the difference of the two. Every other state keeps the veto.
//
// missingFiles is deliberately NOT treated as failed: a torrent whose data was
// moved into the library by a prior Bindery import legitimately reports that
// state, and the caller's already-in-library check (#769) is what must resolve
// it. What protects the importer there is that the file list and the content
// path are both checked against the filesystem before anything is imported.
func qbitCompletion(t qbittorrent.Torrent) (complete, failed bool) {
	state := strings.ToLower(strings.TrimSpace(t.State))
	if strings.Contains(state, "error") {
		return false, true
	}
	if (state == "pausedup" || state == "stoppedup") && t.Progress >= 1.0 {
		return true, false
	}
	if qbitPayloadNotInPlaceStates[state] || t.AmountLeft > 0 {
		return false, false
	}
	// #969: qBittorrent reports a fully-downloaded torrent as
	// {progress:1, amount_left:0, state:"stalledUP"|"uploading"|"pausedUP"|...}.
	// Treat any of those signals as complete. amount_left==0 (with a known
	// non-zero size) is the most reliable "all bytes present" indicator and
	// catches states the substring checks miss (e.g. "queuedUP", "forcedUP").
	complete = t.Progress >= 1.0 ||
		(t.Size > 0 && t.AmountLeft == 0) ||
		strings.Contains(state, "upload") ||
		strings.Contains(state, "stalledup") ||
		strings.Contains(state, "checkingup")
	return complete, false
}

// checkQbittorrentDownloads polls qBittorrent for status changes.
func (s *Scanner) checkQbittorrentDownloads(ctx context.Context, client *models.DownloadClient) {
	qb := downloader.QbittorrentFor(client)

	allDownloads, err := s.downloads.List(ctx)
	if err != nil {
		slog.Warn("download poll: failed to list downloads", "client", client.Name, "error", err)
		return
	}

	// Poll every category this client may have grabbed under. Audiobook grabs
	// use CategoryAudiobook (e.g. "audiobooks") while ebook grabs use Category
	// (e.g. "ebook"); querying only Category leaves audiobook torrents out of
	// the result, so their downloads never match here and hang in "downloading"
	// forever. CategoriesToPoll returns both. The stall/health adapters were
	// already fixed for #700; this is the main import poll that was missed.
	torrentsMap := make(map[string]qbittorrent.Torrent)
	for _, cat := range downloader.CategoriesToPoll(client) {
		torrents, err := qb.GetTorrents(ctx, cat)
		if err != nil {
			// Warn, not Debug: see checkSABnzbdDownloads (#1019 failure mode).
			slog.Warn("download poll: failed to fetch qBittorrent torrents — downloads will not be imported",
				"client", client.Name, "category", cat, "error", err)
			return
		}
		for _, t := range torrents {
			torrentsMap[strings.ToLower(t.Hash)] = t
		}
	}

	// Build an UNFILTERED index of every torrent qBittorrent holds, keyed by
	// hash. This is the reconciliation fallback for two stuck-in-"downloading"
	// bugs whose common root is that the category-filtered poll above can miss a
	// torrent that genuinely belongs to a tracked download:
	//
	//   - #969 (cross-seed / complete-at-grab): when Bindery grabs a release the
	//     client already holds complete+seeding, AddTorrent recovers the existing
	//     hash via the 409 path but its setCategory call is best-effort (the
	//     error is ignored, and some qBittorrent versions refuse to recategorise
	//     an actively-seeding torrent). The torrent then stays under the
	//     cross-seed's original category, so CategoriesToPoll never returns it and
	//     the import never fires — the queue item is wedged at downloading/100%.
	//
	//   - #939 (category-filter miss): same mechanism for any torrent qBittorrent
	//     placed outside Bindery's configured categories.
	//
	// GetTorrents("") returns every torrent regardless of category, so a
	// hash/name match here recovers torrents the category filter dropped.
	allTorrents, allErr := qb.GetTorrents(ctx, "")
	if allErr != nil {
		// Non-fatal: fall back to the category-filtered map only. We still want
		// to process the torrents we did find rather than abort the whole poll.
		// Warn, not Debug: when this fires the category-filtered fetch above
		// succeeded, so the divergence is real and the #969/#939 category-miss
		// recovery is silently disabled while it persists.
		slog.Warn("qbittorrent: unfiltered torrent listing failed; category-mismatch recovery disabled this cycle",
			"client", client.Name, "error", allErr)
	}
	unfilteredByHash := make(map[string]qbittorrent.Torrent, len(allTorrents))
	for _, t := range allTorrents {
		unfilteredByHash[strings.ToLower(t.Hash)] = t
	}

	slog.Debug("qbittorrent poll", "torrents", len(torrentsMap), "all_torrents", len(unfilteredByHash), "downloads", len(allDownloads), "categories", downloader.CategoriesToPoll(client))

	// Track which downloads' sources we observed this cycle (issue #706 finding 4).
	seenSourceIDs := make(map[int64]bool)

	for _, dl := range allDownloads {
		if dl.DownloadClientID == nil || *dl.DownloadClientID != client.ID {
			continue
		}

		var torrent qbittorrent.Torrent
		var ok bool
		if dl.TorrentID != nil {
			torrent, ok = torrentsMap[strings.ToLower(*dl.TorrentID)]
			if !ok {
				// Not in the category-filtered map. Fall back to the unfiltered
				// listing before giving up — this is the #969/#939 category-miss
				// recovery (a cross-seeded torrent qBittorrent kept under a
				// different category is still found here by hash).
				torrent, ok = unfilteredByHash[strings.ToLower(*dl.TorrentID)]
				if ok {
					slog.Info("qbittorrent: download found only via unfiltered listing (category mismatch)",
						"title", dl.Title, "hash", *dl.TorrentID, "category", torrent.Category, "dl_status", dl.Status)
				}
			}
		} else {
			// #939: a download with the client set but no torrent hash. The hash
			// is only persisted when SendDownload returned a RemoteID; if that
			// step failed (or the record predates the fix) the row was skipped
			// FOREVER, leaving the queue item stuck. Recover by matching the
			// torrent in the unfiltered listing by name (and save-path/category
			// when available), then BACKFILL the hash so all subsequent polls,
			// retries and removals work normally.
			if dl.Status == models.StateImported || dl.Status == models.StateFailed {
				continue
			}
			match, found := matchTorrentForDownload(client, &dl, allTorrents)
			if !found {
				slog.Debug("qbittorrent: download has no torrent hash and no listing match yet",
					"title", dl.Title, "dl_status", dl.Status)
				continue
			}
			torrent = match
			ok = true
			slog.Info("qbittorrent: backfilling missing torrent hash from listing match",
				"title", dl.Title, "hash", torrent.Hash, "category", torrent.Category)
			if err := s.downloads.SetTorrentID(ctx, dl.ID, torrent.Hash); err != nil {
				slog.Warn("qbittorrent: failed to backfill torrent hash", "download_id", dl.ID, "error", err)
			} else {
				h := strings.ToLower(torrent.Hash)
				dl.TorrentID = &h
			}
		}

		if !ok {
			// The torrent is not in qBittorrent's list at all (not under any
			// category). Common causes: the torrent was manually removed, or the
			// hash stored in Bindery doesn't match what qBittorrent returned. This
			// is blockStaleImportFailures territory; only log at Debug to avoid noise.
			//
			// Skip terminal downloads BEFORE logging, mirroring the no-hash branch
			// above (#1730): List() has no status filter, so every long-imported
			// download whose torrent was removed after import lands here on every
			// 15s poll, and the Debug line below dominated debug output (96% on a
			// 53-download library). StateImportFailed deliberately keeps flowing —
			// blockStaleImportFailures relies on those rows NOT being marked in
			// seenSourceIDs to detect a source that vanished from the client, and
			// the Debug line is the operator's trace for that path.
			if dl.Status == models.StateImported || dl.Status == models.StateFailed {
				continue
			}
			hash := ""
			if dl.TorrentID != nil {
				hash = *dl.TorrentID
			}
			slog.Debug("qbittorrent: download not found in torrent list",
				"title", dl.Title, "hash", hash, "dl_status", dl.Status)
			continue
		}
		seenSourceIDs[dl.ID] = true

		if dl.Status == models.StateImported || dl.Status == models.StateFailed {
			continue
		}
		// Only a row that can still reach failDownloadThatNeverArrived needs the
		// sighting; after a restart this keeps the first poll from writing one
		// UPDATE per historical torrent still listed in the client.
		s.noteClientSeen(ctx, &dl)

		isComplete, isFailed := qbitCompletion(torrent)

		slog.Debug("qbittorrent: torrent status",
			"title", dl.Title,
			"qbit_state", torrent.State,
			"progress", fmt.Sprintf("%.1f%%", torrent.Progress*100),
			"amount_left", torrent.AmountLeft,
			"dl_status", dl.Status,
			"is_complete", isComplete)

		// #969: import whenever the client reports the torrent complete and the
		// download has not yet reached a terminal/in-flight import state —
		// regardless of whether Bindery ever observed a "downloading" phase. The
		// cross-seed / complete-at-grab case lands the record at StateDownloading
		// (set right after the grab) or StateGrabbed and the torrent is already
		// seeding, so the old "must be downloading/grabbed" gate fired but the
		// torrent was invisible due to the category filter (now fixed above by the
		// unfiltered fallback). StateCompleted/StateImportPending are included so a
		// record wedged mid-transition (e.g. a crash between the status write and
		// the import call, or a stuck StateCompleted row encountered between boot
		// reconciliation sweeps) is also reconciled rather than stuck forever. The
		// importer's own idempotency guards (isBookAlreadyImported / alreadyImported*
		// — issue #706) prevent a double-import.
		importable := dl.Status == models.StateDownloading ||
			dl.Status == models.StateGrabbed ||
			dl.Status == models.StateCompleted
		if isComplete && importable {
			rawPath, ok := resolveQbitContentPath(torrent)
			if !ok {
				// content_path is absent or points to a path that no longer exists.
				// This can happen when files were moved to the library by a prior
				// Bindery import (move mode) and the torrent is re-grabbed via a
				// 409 duplicate-add (#769). If the book is already in the library,
				// close out this download immediately rather than looping forever.
				// Scoped to this torrent's format (#1885) so an imported audiobook
				// never closes out the ebook grab of the same title.
				if s.isBookAlreadyImported(ctx, &dl, downloader.FormatForCategory(client, torrent.Category)) {
					slog.Info("qbittorrent: content path gone but book already in library — marking as imported",
						"title", dl.Title)
					// Walk the state machine from wherever we are to imported,
					// skipping any state we have already passed (a self-transition
					// is rejected by validTransitions).
					if dl.Status == models.StateDownloading || dl.Status == models.StateGrabbed {
						s.updateDownloadStatus(ctx, dl.ID, models.StateCompleted)
					}
					if dl.Status != models.StateImportPending {
						s.updateDownloadStatus(ctx, dl.ID, models.StateImportPending)
					}
					s.updateDownloadStatus(ctx, dl.ID, models.StateImporting)
					s.updateDownloadStatus(ctx, dl.ID, models.StateImported)
					if cleanup := s.qbittorrentRemoveOnImportCleanup(ctx, qb, client, &dl); cleanup != nil {
						if err := cleanup(); err != nil {
							slog.Warn("cleanup failed", cleanupWarnAttrs("qbittorrent", safeRemoteID(dl.TorrentID), err)...)
						}
					}
					continue
				}
				// Path doesn't exist on disk yet (qBittorrent may sanitise characters
				// in the torrent name that differ from what the API reports, e.g. ':'→'_').
				// Do NOT fall back to torrent.SavePath — for multi-file torrents that is
				// the shared download root and walking it would import every unrelated file.
				//
				// Record the miss instead of leaving the row in progress (#2616): a row
				// that sits in grabbed or completed is never revisited by the retry
				// guard, so it showed as in progress forever while the log repeated.
				// The state machine has no grabbed/downloading → importFailed edge, so
				// walk through completed first — the client does report the torrent as
				// complete on this path. From importFailed the row is treated like any
				// other source-less failure: the import resumes if the files turn up,
				// and skipImportRetry blocks it once the skip streak runs out.
				if dl.Status == models.StateGrabbed || dl.Status == models.StateDownloading {
					s.updateDownloadStatus(ctx, dl.ID, models.StateCompleted)
				}
				s.failImport(ctx, &dl, models.StateImportFailed, importContentMissingReason(torrent.SavePath))
				continue
			}
			downloadPath := s.remapDownloadClientPath(client, rawPath)

			// Issue #903: ask qBittorrent for the authoritative file list so
			// the importer only touches files belonging to THIS torrent.
			// qbittorrentFilesFor returns nil and logs a WARN on RPC error
			// or empty-file response; tryImportInternal then falls back to
			// the legacy filepath.Walk(downloadPath).
			bookFiles := s.qbittorrentFilesFor(ctx, qb, client, torrent)
			slog.Info("download completed", "title", dl.Title, "path", downloadPath, "raw_path", rawPath, "files", len(bookFiles), "dl_status", dl.Status)
			// Advance to StateCompleted only from a pre-completion state;
			// tryImportQbittorrent moves on to importPending → importing →
			// imported. A record already at StateCompleted/StateImportPending
			// skips straight to the import (a self-transition would be rejected).
			if dl.Status == models.StateDownloading || dl.Status == models.StateGrabbed {
				s.updateDownloadStatus(ctx, dl.ID, models.StateCompleted)
			}
			s.tryImportQbittorrent(withTorrentOwnFolder(ctx, qbitHasOwnFolder(torrent)), qb, client, &dl, downloadPath, bookFiles)
		} else if isComplete && dl.Status == models.StateImportFailed && dl.ImportRetryCount < importRetryLimit {
			// Bug #7: a previous import attempt failed (e.g. transient filesystem
			// error, path mismatch). The torrent is still seeding so we have the
			// files — retry the import rather than leaving it stuck permanently.
			rawPath, ok := resolveQbitContentPath(torrent)
			if !ok {
				// Same guard as the StateGrabbed branch: if the book is already in
				// the library (files moved by a prior import), close out cleanly —
				// for THIS torrent's format only (#1885).
				if s.isBookAlreadyImported(ctx, &dl, downloader.FormatForCategory(client, torrent.Category)) {
					slog.Info("qbittorrent: content path gone but book already in library — marking as imported",
						"title", dl.Title)
					s.updateDownloadStatus(ctx, dl.ID, models.StateImportPending)
					s.updateDownloadStatus(ctx, dl.ID, models.StateImporting)
					s.updateDownloadStatus(ctx, dl.ID, models.StateImported)
					if cleanup := s.qbittorrentRemoveOnImportCleanup(ctx, qb, client, &dl); cleanup != nil {
						if err := cleanup(); err != nil {
							slog.Warn("cleanup failed", cleanupWarnAttrs("qbittorrent", safeRemoteID(dl.TorrentID), err)...)
						}
					}
					continue
				}
				// The files are still not here. Count the miss through the same
				// skip streak the source-less import retries use, so a row whose
				// content path never appears reaches importBlocked instead of
				// warning on every cycle forever (#2616). The row's own message
				// is left alone: recordImportSkip restarts the streak whenever it
				// changes, and the blocking reason names the missing path.
				s.skipImportRetry(ctx, &dl, pathmap.ClientPathJoin(torrent.SavePath, torrent.Name))
				continue
			}
			downloadPath := s.remapDownloadClientPath(client, rawPath)
			bookFiles := s.qbittorrentFilesFor(ctx, qb, client, torrent)
			if !importSourcePresent(downloadPath, bookFiles) {
				s.skipImportRetry(ctx, &dl, downloadPath)
				continue
			}
			slog.Info("retrying failed import", "title", dl.Title, "path", downloadPath,
				"attempt", dl.ImportRetryCount+1, "limit", importRetryLimit, "files", len(bookFiles))
			if err := s.downloads.IncrementImportRetryCount(ctx, dl.ID); err != nil {
				slog.Warn("failed to increment import retry count", "download_id", dl.ID, "error", err)
			}
			s.tryImportQbittorrent(withTorrentOwnFolder(ctx, qbitHasOwnFolder(torrent)), qb, client, &dl, downloadPath, bookFiles)
		} else if isFailed && dl.Status != models.StateFailed {
			slog.Warn("download failed", "title", dl.Title, "state", torrent.State)
			s.markDownloadFailedClass(ctx, &dl, "Torrent failed in qBittorrent. This is usually a disk or permissions problem where the client runs (a full disk, an unwritable save path), so the release was not blocklisted", string(releasefail.ClassClientError))
		}
	}

	// Terminally block StateImportFailed downloads whose torrent has been
	// removed from qBittorrent, or whose retry budget is spent (issue #706
	// finding 4). sourceListIsComplete only when the unfiltered listing
	// succeeded: seenSourceIDs then covers every torrent regardless of category,
	// so a missing entry definitively means the source is gone. When allErr is
	// non-nil the view degraded to the category-filtered fetches, and a healthy
	// torrent qBittorrent holds under another category would wrongly look
	// vanished (#1461) — only the retry-exhaustion case may block then.
	s.blockStaleImportFailures(ctx, seenSourceIDs, allErr == nil, func(d models.Download) bool {
		return d.DownloadClientID != nil && *d.DownloadClientID == client.ID
	})
}

// checkDelugeDownloads polls Deluge for status changes. Deluge returns every
// torrent in a single call keyed by lower-cased hash, so (unlike qBittorrent)
// there is no per-category filter that could hide a tracked download — it is
// matched directly by the hash stored in dl.TorrentID. Before this existed a
// Deluge client fell through CheckDownloads' default branch into the SABnzbd
// poller, which errored against the Deluge host and left every grab stuck at
// "downloading" with no visible failure (issue #1019).
func (s *Scanner) checkDelugeDownloads(ctx context.Context, client *models.DownloadClient) {
	dlc := downloader.DelugeFor(client)
	torrents, err := dlc.GetTorrents(ctx)
	if err != nil {
		// Warn, not Debug: see checkSABnzbdDownloads (#1019 failure mode — this
		// poller exists because exactly this failure was invisible at Debug).
		slog.Warn("download poll: failed to fetch Deluge torrents — downloads will not be imported",
			"client", client.Name, "error", err)
		return
	}

	allDownloads, err := s.downloads.List(ctx)
	if err != nil {
		slog.Warn("download poll: failed to list downloads", "client", client.Name, "error", err)
		return
	}

	seenSourceIDs := make(map[int64]bool)
	for _, dl := range allDownloads {
		if dl.DownloadClientID == nil || *dl.DownloadClientID != client.ID || dl.TorrentID == nil {
			continue
		}
		t, ok := torrents[strings.ToLower(*dl.TorrentID)]
		if !ok {
			continue
		}
		seenSourceIDs[dl.ID] = true
		if dl.Status == models.StateImported || dl.Status == models.StateFailed {
			continue
		}
		// Only a row that can still reach failDownloadThatNeverArrived needs the
		// sighting; after a restart this keeps the first poll from writing one
		// UPDATE per historical torrent still listed in the client.
		s.noteClientSeen(ctx, &dl)

		// Deluge reports a finished torrent as "Seeding" (or "Paused" when
		// seeding is disabled / ratio met) with progress 100. Treat any
		// completion signal as done so the import fires once it finishes.
		state := strings.ToLower(t.State)
		isComplete := state == "seeding" || t.Progress >= 100 || (t.TotalSize > 0 && t.TotalDone >= t.TotalSize)
		isFailed := state == "error"

		switch {
		case isComplete && (dl.Status == models.StateDownloading || dl.Status == models.StateGrabbed):
			downloadPath, bookFiles := s.delugeImportSources(ctx, dlc, client, t)
			slog.Info("download completed", "title", dl.Title, "path", downloadPath, "files", len(bookFiles))
			s.updateDownloadStatus(ctx, dl.ID, models.StateCompleted)
			s.tryImportDeluge(ctx, &dl, downloadPath, bookFiles)
		case isComplete && dl.Status == models.StateImportFailed && dl.ImportRetryCount < importRetryLimit:
			downloadPath, bookFiles := s.delugeImportSources(ctx, dlc, client, t)
			if !importSourcePresent(downloadPath, bookFiles) {
				s.skipImportRetry(ctx, &dl, downloadPath)
				continue
			}
			slog.Info("retrying failed import", "title", dl.Title, "path", downloadPath,
				"attempt", dl.ImportRetryCount+1, "limit", importRetryLimit, "files", len(bookFiles))
			if err := s.downloads.IncrementImportRetryCount(ctx, dl.ID); err != nil {
				slog.Warn("failed to increment import retry count", "download_id", dl.ID, "error", err)
			}
			s.tryImportDeluge(ctx, &dl, downloadPath, bookFiles)
		case isFailed && dl.Status != models.StateFailed:
			slog.Warn("download failed", "title", dl.Title, "state", t.State)
			s.markDownloadFailedClass(ctx, &dl, "Torrent failed in Deluge. This is usually a disk or permissions problem where the client runs, so the release was not blocklisted", string(releasefail.ClassClientError))
		}
	}

	// GetTorrents returns every torrent, so a missing entry definitively means
	// the source is gone — terminally block stale import failures (issue #706
	// finding 4), same as the transmission/qbittorrent pollers.
	s.blockStaleImportFailures(ctx, seenSourceIDs, true, func(d models.Download) bool {
		return d.DownloadClientID != nil && *d.DownloadClientID == client.ID
	})
}

// delugeImportSources resolves the per-torrent download path and the
// authoritative book-file list for a completed Deluge torrent. The save path is
// the join base (Deluge file names are relative to it); the download path is
// savePath/name — the torrent's own file or folder — mirroring how the
// qBittorrent poller avoids walking a shared download root (#903).
func (s *Scanner) delugeImportSources(ctx context.Context, dlc *deluge.Client, client *models.DownloadClient, t deluge.TorrentStatus) (string, []string) {
	savePath := strings.TrimSpace(t.DownloadLocation)
	if savePath == "" {
		savePath = strings.TrimSpace(t.SavePath)
	}
	downloadPath := s.remapClientJoin(client, savePath, t.Name)
	return downloadPath, s.delugeFilesFor(ctx, dlc, client, t, savePath)
}

// delugeFilesFor asks Deluge for the torrent's file list and returns the
// absolute Bindery-side book-file paths, or nil (caller falls back to a
// directory walk of downloadPath) when the save path is unknown or the RPC
// fails. See transmissionFilesFor / qbittorrentFilesFor for the same contract.
func (s *Scanner) delugeFilesFor(ctx context.Context, dlc *deluge.Client, client *models.DownloadClient, t deluge.TorrentStatus, savePath string) []string {
	if savePath == "" {
		slog.Warn("import: Deluge returned no save path for torrent, falling back to directory walk",
			"title", t.Name, "hash", t.Hash)
		return nil
	}
	files, err := dlc.Files(ctx, t.Hash)
	if err != nil {
		slog.Warn("import: Deluge Files RPC failed, falling back to directory walk (issue #903 fallback)",
			"title", t.Name, "hash", t.Hash, "error", err)
		return nil
	}
	if len(files) == 0 {
		slog.Warn("import: Deluge reported no files for torrent yet, falling back to directory walk",
			"title", t.Name, "hash", t.Hash)
		return nil
	}
	conv := make([]torrentFile, 0, len(files))
	for _, f := range files {
		conv = append(conv, torrentFile{Name: f.Name, Size: f.Size})
	}
	return s.resolveTorrentFiles(client, savePath, conv)
}

// tryImportDeluge attempts to import a completed Deluge download. See
// tryImportTransmission for the semantics of explicitFiles.
func (s *Scanner) tryImportDeluge(ctx context.Context, dl *models.Download, downloadPath string, explicitFiles []string) {
	// downloadPath is save path + torrent name: the torrent's own file or folder.
	s.tryImportInternal(withTorrentOwnFolder(ctx, true), dl, downloadPath, "deluge", safeRemoteID(dl.TorrentID), "", nil, explicitFiles)
}

// checkRtorrentDownloads polls rTorrent for status changes.
//
// The listing is deliberately unfiltered. rTorrent's d.multicall2 returns every
// torrent in one call regardless, and tracked downloads are matched by the hash
// stored in dl.TorrentID — so filtering by label here would buy nothing and
// cost correctness: a torrent whose label was edited in ruTorrent would look
// vanished, and blockStaleImportFailures below would terminally block it. Same
// reasoning as the Deluge poller.
//
// Completion is d.complete, rTorrent's own "all data present" flag, rather than
// a byte comparison: rTorrent sets it after the final hash check passes, which
// is exactly the moment the files are safe to import.
func (s *Scanner) checkRtorrentDownloads(ctx context.Context, client *models.DownloadClient) {
	rt := downloader.RtorrentFor(client)
	torrents, err := rt.GetTorrents(ctx)
	if err != nil {
		// Warn, not Debug: a poller that silently fails leaves every grab stuck
		// at "downloading" with no visible cause (the #1019 failure mode).
		slog.Warn("download poll: failed to fetch rTorrent torrents — downloads will not be imported",
			"client", client.Name, "error", err)
		return
	}

	byHash := make(map[string]rtorrent.Torrent, len(torrents))
	for _, t := range torrents {
		byHash[strings.ToLower(t.Hash)] = t
	}

	allDownloads, err := s.downloads.List(ctx)
	if err != nil {
		slog.Warn("download poll: failed to list downloads", "client", client.Name, "error", err)
		return
	}

	seenSourceIDs := make(map[int64]bool)
	for _, dl := range allDownloads {
		if dl.DownloadClientID == nil || *dl.DownloadClientID != client.ID || dl.TorrentID == nil {
			continue
		}
		t, ok := byHash[strings.ToLower(*dl.TorrentID)]
		if !ok {
			continue
		}
		seenSourceIDs[dl.ID] = true
		if dl.Status == models.StateImported || dl.Status == models.StateFailed {
			continue
		}
		// Only a row that can still reach failDownloadThatNeverArrived needs the
		// sighting; after a restart this keeps the first poll from writing one
		// UPDATE per historical torrent still listed in the client.
		s.noteClientSeen(ctx, &dl)

		// d.message is rTorrent's per-torrent error slot. It also carries benign
		// tracker chatter on a healthy torrent, so it only counts as a failure
		// while the torrent is still incomplete — a seeding torrent with a
		// grumpy tracker has nothing wrong with its files.
		isFailed := !t.Complete && strings.TrimSpace(t.Message) != ""

		switch {
		case t.Complete && (dl.Status == models.StateDownloading || dl.Status == models.StateGrabbed):
			downloadPath, bookFiles := s.rtorrentImportSources(ctx, rt, client, t)
			slog.Info("download completed", "title", dl.Title, "path", downloadPath, "files", len(bookFiles))
			s.updateDownloadStatus(ctx, dl.ID, models.StateCompleted)
			s.tryImportRtorrent(ctx, &dl, downloadPath, bookFiles)
		case t.Complete && dl.Status == models.StateImportFailed && dl.ImportRetryCount < importRetryLimit:
			downloadPath, bookFiles := s.rtorrentImportSources(ctx, rt, client, t)
			if !importSourcePresent(downloadPath, bookFiles) {
				s.skipImportRetry(ctx, &dl, downloadPath)
				continue
			}
			slog.Info("retrying failed import", "title", dl.Title, "path", downloadPath,
				"attempt", dl.ImportRetryCount+1, "limit", importRetryLimit, "files", len(bookFiles))
			if err := s.downloads.IncrementImportRetryCount(ctx, dl.ID); err != nil {
				slog.Warn("failed to increment import retry count", "download_id", dl.ID, "error", err)
			}
			s.tryImportRtorrent(ctx, &dl, downloadPath, bookFiles)
		case isFailed && dl.Status != models.StateFailed:
			slog.Warn("download failed", "title", dl.Title, "message", t.Message)
			s.markDownloadFailed(ctx, &dl, "Torrent failed in rTorrent: "+t.Message)
		}
	}

	// The unfiltered "main" view holds every torrent, so a missing entry
	// definitively means the source is gone — terminally block stale import
	// failures (issue #706 finding 4), same as the other torrent pollers.
	s.blockStaleImportFailures(ctx, seenSourceIDs, true, func(d models.Download) bool {
		return d.DownloadClientID != nil && *d.DownloadClientID == client.ID
	})
}

// rtorrentImportSources resolves the per-torrent download path and the
// authoritative book-file list for a completed rTorrent torrent.
//
// d.base_path is the torrent's own file or directory, which is what the
// fallback directory walk must be pointed at; d.directory is the parent the
// f.multicall file names are relative to, so it is the join base. For a
// multi-file torrent rTorrent reports the same value for both.
func (s *Scanner) rtorrentImportSources(ctx context.Context, rt *rtorrent.Client, client *models.DownloadClient, t rtorrent.Torrent) (string, []string) {
	basePath := strings.TrimSpace(t.BasePath)
	if basePath == "" {
		// Closed items after an rTorrent restart report an empty base path;
		// reconstruct it the way rTorrent would have, in its own namespace
		// (#2902).
		basePath = pathmap.ClientPathJoin(strings.TrimSpace(t.Directory), t.Name)
	}
	downloadPath := s.remapDownloadClientPath(client, basePath)
	return downloadPath, s.rtorrentFilesFor(ctx, rt, client, t)
}

// rtorrentFilesFor asks rTorrent for the torrent's file list and returns the
// absolute Bindery-side book-file paths, or nil (caller falls back to a
// directory walk of downloadPath) when the directory is unknown or the RPC
// fails. See transmissionFilesFor / delugeFilesFor for the same contract.
func (s *Scanner) rtorrentFilesFor(ctx context.Context, rt *rtorrent.Client, client *models.DownloadClient, t rtorrent.Torrent) []string {
	directory := strings.TrimSpace(t.Directory)
	if directory == "" {
		slog.Warn("import: rTorrent returned no directory for torrent, falling back to directory walk",
			"title", t.Name, "hash", t.Hash)
		return nil
	}
	files, err := rt.Files(ctx, t.Hash)
	if err != nil {
		slog.Warn("import: rTorrent f.multicall failed, falling back to directory walk (issue #903 fallback)",
			"title", t.Name, "hash", t.Hash, "error", err)
		return nil
	}
	if len(files) == 0 {
		slog.Warn("import: rTorrent reported no files for torrent yet, falling back to directory walk",
			"title", t.Name, "hash", t.Hash)
		return nil
	}
	conv := make([]torrentFile, 0, len(files))
	for _, f := range files {
		conv = append(conv, torrentFile{Name: f.Name, Size: f.Size})
	}
	return s.resolveTorrentFiles(client, directory, conv)
}

// tryImportRtorrent attempts to import a completed rTorrent download. See
// tryImportTransmission for the semantics of explicitFiles.
func (s *Scanner) tryImportRtorrent(ctx context.Context, dl *models.Download, downloadPath string, explicitFiles []string) {
	// downloadPath is d.base_path: the torrent's own file or folder.
	s.tryImportInternal(withTorrentOwnFolder(ctx, true), dl, downloadPath, "rtorrent", safeRemoteID(dl.TorrentID), "", nil, explicitFiles)
}

// tryImportSABnzbd attempts to import a completed SABnzbd download into the library.
// sab is used to clear the SABnzbd history entry once bindery has taken
// ownership of the files; nzoID is the history slot's NZO identifier.
//
// SAB always lands a job inside a per-job completed-folder (`storage` in the
// history slot), so walking that path is safe; the issue #903 file-list
// API addition does not apply here.
func (s *Scanner) tryImportSABnzbd(ctx context.Context, sab *sabnzbd.Client, dl *models.Download, nzoID, downloadPath string) {
	s.tryImportInternal(ctx, dl, downloadPath, "sabnzbd", nzoID, "", func() error {
		// Clean up SABnzbd history
		return sab.DeleteHistory(ctx, nzoID, false)
	}, nil)
}

// tryImportTransmission attempts to import a completed Transmission download into the library.
//
// explicitFiles, when non-nil and non-empty, is the absolute Bindery-side
// path of every file that belongs to this specific torrent (built from the
// Transmission torrent-get "files" RPC and run through PathRemap). Passing
// it avoids the legacy filepath.Walk(downloadPath) and the issue #903 class
// of bug where a single-file torrent at a shared download root would cause
// every unrelated sibling to be imported. Pass nil to fall back to the
// directory walk.
func (s *Scanner) tryImportTransmission(ctx context.Context, trans *transmission.Client, client *models.DownloadClient, dl *models.Download, downloadPath string, explicitFiles []string) {
	var cleanup func() error
	if client.RemoveOnImport && dl.TorrentID != nil && strings.TrimSpace(*dl.TorrentID) != "" {
		ref := strings.TrimSpace(*dl.TorrentID)
		cleanup = func() error {
			// Another download row may still use the torrent the client
			// adopted for both grabs; it stays until the last one is done.
			if downloader.ClientJobShared(ctx, s.downloads, client, dl, "remove on import") {
				return nil
			}
			slog.Info("removing torrent from Transmission after import", "torrent", ref, "title", dl.Title)
			// deleteFiles=false: the payload has been imported (hard linked or
			// copied) but the torrent may still be seeding from those files.
			if err := downloader.RemoveTransmissionTorrent(ctx, trans, ref, false); err != nil {
				return fmt.Errorf("remove torrent %s: %w", ref, err)
			}
			return nil
		}
	}
	s.tryImportInternal(ctx, dl, downloadPath, "transmission", safeRemoteID(dl.TorrentID), "", cleanup, explicitFiles)
}

// legacyTransmissionMatchWindow is how far apart Bindery's grab timestamp and
// Transmission's addedDate may be and still describe the same grab. The two are
// written seconds apart in practice; the window only has to absorb clock skew
// between Bindery and the daemon.
const legacyTransmissionMatchWindow = 5 * time.Minute

// reconcileLegacyTransmissionIDs recovers downloads grabbed before the info
// hash was persisted (their TorrentID holds Transmission's session-scoped
// numeric id) and backfills the hash so every later poll, import and removal
// keys on a stable value. Same recovery shape as the qBittorrent hash backfill
// (#939). It returns the torrent matched for each recovered download and
// rewrites the passed-in rows so the caller sees the new identifier.
//
// The stored id is deliberately never used to find the torrent. Transmission
// renumbers on restart, so that id either matches nothing or matches an
// unrelated torrent that inherited the number, and with remove_on_import
// enabled acting on a wrong match deletes somebody else's torrent.
//
// Matching compares each torrent's addedDate with each download's grab time,
// the one other field a restart leaves untouched, and a pairing is accepted
// only when it is unambiguous from BOTH sides:
//
//   - a download and a torrent that are each other's only candidate inside
//     the window are paired;
//   - when either side has several candidates (a batch grabbed minutes apart,
//     or an unrelated torrent another tool added to a shared daemon in the
//     same minute), the release name has to pick out exactly one partner on
//     each side, otherwise the rows are left for manual resolution.
//
// Checking only the torrent's side is not enough. A single legacy download
// with its own torrent and an unrelated one inside its window would be handed
// whichever torrent the daemon happened to list first.
//
// Terminal downloads are excluded outright: they will not be imported or
// removed again, so rewriting their identifier can only ever be wrong, and
// including them lets a long-finished row outbid the live one for a torrent.
func (s *Scanner) reconcileLegacyTransmissionIDs(
	ctx context.Context,
	client *models.DownloadClient,
	downloads []models.Download,
	torrents []transmission.Torrent,
	claimedHashes map[string]bool,
) map[int64]transmission.Torrent {
	// Index of rows still identified by a numeric id, by position, so a match
	// can write the hash back into the caller's slice.
	legacy := make([]int, 0, len(downloads))
	for i := range downloads {
		dl := &downloads[i]
		if dl.DownloadClientID == nil || *dl.DownloadClientID != client.ID || dl.TorrentID == nil {
			continue
		}
		if dl.Status == models.StateImported || dl.Status == models.StateFailed {
			continue
		}
		if _, err := strconv.ParseInt(strings.TrimSpace(*dl.TorrentID), 10, 64); err != nil {
			continue // already a hash
		}
		if legacyGrabTime(dl).IsZero() {
			continue
		}
		legacy = append(legacy, i)
	}
	if len(legacy) == 0 {
		return nil
	}

	// Torrents that could belong to a legacy row: carrying a hash and an
	// addedDate, and not already owned by a download that stores that hash.
	type candidate struct {
		t    transmission.Torrent
		hash string
	}
	var pool []candidate
	for _, t := range torrents {
		hash := strings.ToLower(strings.TrimSpace(t.HashString))
		if t.AddedDate == 0 || hash == "" || claimedHashes[hash] {
			continue
		}
		pool = append(pool, candidate{t: t, hash: hash})
	}

	// The window relation, indexed both ways: byTorrent[p] lists the legacy
	// downloads near pool[p], byDownload[i] the pool torrents near downloads[i].
	byTorrent := make([][]int, len(pool))
	byDownload := make(map[int][]int, len(legacy))
	for p, c := range pool {
		addedAt := time.Unix(c.t.AddedDate, 0)
		for _, i := range legacy {
			delta := addedAt.Sub(legacyGrabTime(&downloads[i]))
			if delta < 0 {
				delta = -delta
			}
			if delta <= legacyTransmissionMatchWindow {
				byTorrent[p] = append(byTorrent[p], i)
				byDownload[i] = append(byDownload[i], p)
			}
		}
	}

	matches := make(map[int64]transmission.Torrent)
	assigned := make(map[int64]bool) // download IDs already matched this pass
	for p, c := range pool {
		cands := byTorrent[p]
		if len(cands) == 0 {
			continue
		}
		pick := -1
		if len(cands) == 1 && len(byDownload[cands[0]]) == 1 {
			pick = cands[0]
		} else {
			var named []int
			for _, i := range cands {
				if releaseNamesMatch(c.t.Name, downloads[i].Title) {
					named = append(named, i)
				}
			}
			if len(named) == 1 {
				// The name must also single this torrent out among every
				// torrent near the download, or two torrents could each claim
				// the same row depending on listing order.
				rivals := 0
				for _, q := range byDownload[named[0]] {
					if releaseNamesMatch(pool[q].t.Name, downloads[named[0]].Title) {
						rivals++
					}
				}
				if rivals == 1 {
					pick = named[0]
				}
			}
			if pick < 0 {
				slog.Warn("transmission: a torrent was added close to several grabs, or a grab close to several torrents, and the release name does not settle it; leaving them for manual resolution rather than guessing",
					"torrent", c.t.Name, "hash", c.hash, "candidate_downloads", len(cands))
				continue
			}
		}
		dl := &downloads[pick]
		if assigned[dl.ID] || claimedHashes[c.hash] {
			continue
		}

		slog.Info("transmission: recovered a download stranded by a renumbered torrent id; backfilling its info hash",
			"title", dl.Title, "stale_torrent_id", *dl.TorrentID, "current_torrent_id", c.t.ID, "hash", c.hash)
		if err := s.downloads.SetTorrentID(ctx, dl.ID, c.hash); err != nil {
			slog.Warn("transmission: failed to backfill info hash", "download_id", dl.ID, "error", err)
			continue
		}
		h := c.hash
		dl.TorrentID = &h
		claimedHashes[c.hash] = true
		assigned[dl.ID] = true
		matches[dl.ID] = c.t
	}
	return matches
}

// legacyGrabTime is when Bindery handed the release to the client: grabbed_at
// when it was stamped, the row's creation time otherwise.
func legacyGrabTime(dl *models.Download) time.Time {
	if dl.GrabbedAt != nil {
		return *dl.GrabbedAt
	}
	return dl.AddedAt
}

// releaseNamesMatch compares a torrent name with a download title tolerantly.
// Trackers routinely hand back URL-ish names where the spaces became '+', '_'
// or '.', so "The+Lantern+Makers+Daughter+EPUB" and "The Lantern Makers
// Daughter EPUB" are the same release and a strict compare would reject the
// match.
func releaseNamesMatch(torrentName, title string) bool {
	a := normaliseReleaseName(torrentName)
	return a != "" && a == normaliseReleaseName(title)
}

func normaliseReleaseName(s string) string {
	var b strings.Builder
	pendingSpace := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if r == '+' || r == '_' || r == '.' || unicode.IsSpace(r) {
			pendingSpace = b.Len() > 0
			continue
		}
		if pendingSpace {
			b.WriteRune(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// tryImportQbittorrent attempts to import a completed qBittorrent download. See
// tryImportTransmission for the semantics of explicitFiles.
func (s *Scanner) tryImportQbittorrent(ctx context.Context, qb *qbittorrent.Client, client *models.DownloadClient, dl *models.Download, downloadPath string, explicitFiles []string) {
	cleanup := s.qbittorrentRemoveOnImportCleanup(ctx, qb, client, dl)
	s.tryImportInternal(ctx, dl, downloadPath, "qbittorrent", safeRemoteID(dl.TorrentID), "", cleanup, explicitFiles)
}

// qbittorrentRemoveOnImportCleanup builds the post-import removal callback
// shared by tryImportQbittorrent and the "book already in library" shortcuts
// in checkQbittorrentDownloads (issue #2046) — those shortcuts close out a
// download without ever calling tryImportInternal, so they need the same
// cleanup construction rather than only the normal import path getting it.
//
// The torrent stays while another download row still uses it
// (downloader.ClientJobShared): two grabs of one release share the torrent the
// client adopted, and the other row may not have imported yet.
func (s *Scanner) qbittorrentRemoveOnImportCleanup(ctx context.Context, qb *qbittorrent.Client, client *models.DownloadClient, dl *models.Download) func() error {
	if !client.RemoveOnImport || dl.TorrentID == nil {
		return nil
	}
	hash := *dl.TorrentID
	return func() error {
		if downloader.ClientJobShared(ctx, s.downloads, client, dl, "remove on import") {
			return nil
		}
		slog.Info("removing torrent from qBittorrent after import", "hash", hash, "title", dl.Title)
		if err := qb.DeleteTorrent(ctx, hash, false); err != nil {
			return fmt.Errorf("remove torrent %s: %w", hash, err)
		}
		return nil
	}
}

// torrentFile is the minimal shape resolveTorrentFiles consumes; it matches
// transmission.File / qbittorrent.File / deluge.File / rtorrent.File without taking a
// dependency on any of them. Each downloader's File type is converted to
// []torrentFile at the call site.
type torrentFile struct {
	Name string
	Size int64
}

// resolveTorrentFiles maps a downloader's per-torrent file list onto absolute
// Bindery-side book-file paths. For each file:
//
//  1. Join the client's save path with the file's relative name, producing
//     the path the download client sees on its filesystem.
//  2. Apply the download-client's PathRemap (and the global scanner remapper
//     when no client-level rule matches) so Bindery sees the file at its
//     local mount point. This is the same helper checkXxxDownloads already
//     uses for the per-torrent downloadPath, so a single shared rule covers
//     both the parent dir and the files inside it.
//  3. Filter to book files via IsBookFile to match what the legacy
//     filepath.Walk path produced.
//
// Files with empty or path-traversing names ("..", absolute paths) are
// rejected and logged at WARN; they shouldn't reach here from a sane client
// response and treating them as legitimate could resolve outside the
// download root.
//
// The Bindery-side absolute path is returned with filepath.Clean applied so
// downstream code (cleanupMovedSources, alreadyImportedPath) compares clean
// forms consistently.
func (s *Scanner) resolveTorrentFiles(client *models.DownloadClient, clientSavePath string, files []torrentFile) []string {
	return s.resolveTorrentFilesWithContentFallback(client, clientSavePath, "", files)
}

// resolveTorrentFilesWithContentFallback is resolveTorrentFiles with a second
// join base, for clients that speak the qBittorrent API but do not shape the
// files list the way qBittorrent does (#2878).
//
// Real qBittorrent names every file of a multi-file torrent relative to the
// save path, so the names carry the torrent's root folder
// ("Release/book.m4b") and save_path + name is the file on disk. rdt-client,
// and any other qBittorrent emulator that copied its shape, names them
// relative to the content folder instead ("book.m4b"), so the same join lands
// one directory too high and every file is reported missing.
//
// save_path + name stays the primary join. Only when that file is not on this
// host does the resolver try clientContentPath + name, and only when:
//
//   - clientContentPath is set and differs from the save path (otherwise the
//     two joins are the same path);
//   - the remapped content path is a directory on this host (for a single
//     file torrent content_path is the file itself, and the primary join is
//     already right);
//   - the name does not already start with the content folder's base name.
//     Such a name is qBittorrent's own shape, so joining it onto content_path
//     would double the root folder ("Release/Release/book.m4b").
//
// The candidate is used only when it exists; otherwise the primary path is
// returned unchanged so filterImportableFiles reports it as missing, exactly
// as before. Both joins go through the same path remap.
func (s *Scanner) resolveTorrentFilesWithContentFallback(client *models.DownloadClient, clientSavePath, clientContentPath string, files []torrentFile) []string {
	if len(files) == 0 || strings.TrimSpace(clientSavePath) == "" {
		return nil
	}
	// The content directory is only stat'ed once, and only after a primary
	// join misses, so the common qBittorrent path costs no extra syscalls.
	var contentDir, contentRoot string
	contentChecked := false
	contentBase := func() (string, string) {
		if !contentChecked {
			contentChecked = true
			contentDir, contentRoot = s.contentDirForFallback(client, clientSavePath, clientContentPath)
		}
		return contentDir, contentRoot
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			continue
		}
		// Reject absolute paths and any ".." path segment: both can resolve
		// outside the torrent's save path; a sane client never produces them
		// in the files-list response, so treat them as malformed and skip
		// rather than silently quoting an attacker-controlled name through
		// Join. Splitting and matching per-segment avoids false positives on
		// legitimate names like "My..Book.epub" while still catching
		// "MyBook/../escape.epub".
		// The absolute check covers both namespaces: on a Windows Bindery
		// filepath.IsAbs does not count "/etc/x" as absolute.
		if filepath.IsAbs(name) || pathmap.IsAbsClientPath(name) || strings.HasPrefix(name, `\`) || hasDotDotSegment(name) {
			slog.Warn("import: rejecting malformed file name from download client",
				"client", client.Name, "name", name)
			continue
		}
		binderyPath := filepath.Clean(s.remapClientJoin(client, clientSavePath, name))
		if !IsBookFile(binderyPath) {
			continue
		}
		if clientContentPath != "" && !pathOnHost(binderyPath) {
			if dir, root := contentBase(); dir != "" && firstPathSegment(name) != root {
				alt := filepath.Clean(s.remapClientJoin(client, dir, name))
				if pathOnHost(alt) {
					slog.Debug("import: file missing under the save path, using the content path as the join base",
						"client", client.Name, "name", name, "save_path_join", binderyPath, "path", alt)
					binderyPath = alt
				}
			}
		}
		out = append(out, binderyPath)
	}
	return out
}

// contentDirForFallback returns the client-side content directory (cleaned)
// and its base name when it is usable as the second join base described on
// resolveTorrentFilesWithContentFallback, or two empty strings when it is not.
// Both are worked out in the client's namespace (#2902); only the stat sees a
// host path.
func (s *Scanner) contentDirForFallback(client *models.DownloadClient, clientSavePath, clientContentPath string) (string, string) {
	dir := strings.TrimSpace(clientContentPath)
	if dir == "" {
		return "", ""
	}
	dir = pathmap.CleanClientPath(dir)
	if dir == pathmap.CleanClientPath(clientSavePath) {
		return "", ""
	}
	fi, err := os.Stat(filepath.Clean(s.remapDownloadClientPath(client, dir)))
	if err != nil || !fi.IsDir() {
		return "", ""
	}
	root := pathmap.ClientPathBase(dir)
	if root == "" || root == "." {
		return "", ""
	}
	return dir, root
}

// remapClientJoin joins name onto base the way the download client would,
// then runs the result through the path remap. The join has to happen in the
// client's namespace, before the remap: on a Windows Bindery filepath.Join
// turns a Docker client's "/downloads/x" into "\downloads\x", which a POSIX
// remap rule such as "/downloads:H:\Downloads" no longer matches, so every
// file is reported missing (#2902). The caller converts the result to a host
// path with filepath.Clean.
func (s *Scanner) remapClientJoin(client *models.DownloadClient, base, name string) string {
	return s.remapDownloadClientPath(client, pathmap.ClientPathJoin(base, name))
}

// pathOnHost reports whether anything exists at p, without following a
// symlink. Whether the entry is importable is filterImportableFiles' call.
func pathOnHost(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// firstPathSegment returns the leading segment of a client-reported relative
// file name, accepting either separator.
func firstPathSegment(name string) string {
	name = filepath.ToSlash(name)
	if i := strings.Index(name, "/"); i >= 0 {
		return name[:i]
	}
	return name
}

// hasDotDotSegment reports whether p contains a ".." path segment under
// either separator, whatever OS Bindery runs on. The downloader Files() APIs
// normalise to forward slash already, but checking both is defensive: a
// rogue Windows-format response then can't smuggle a "..\\" past the guard,
// and a Windows client's save path is joined with `\` as a separator even on
// a Linux Bindery.
func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// resolveAudiobookSource decides what to move/copy/hardlink for an audiobook
// import when the caller supplied an explicit per-torrent file list. The
// audiobook flow normally moves the whole download folder so cover art,
// cue sheets and other non-book companions land together, which is wrong
// for a single-file torrent whose downloadPath is a shared download root
// (issue #903).
//
// Returns either (path, false) when a safe source path is found:
//
//   - For a single book file the file's path itself (the existing
//     not-a-directory branch then places it inside destDir).
//   - For multiple book files sharing a common directory strictly under
//     downloadPath, that common directory (so companion files within the
//     torrent's folder ride along).
//
// Returns ("", true) when no safe directory exists, signalling the caller
// to fall back to per-file placement. This covers the shape where bookFiles
// share no parent below the (shared) downloadPath, i.e. exactly the
// dangerous case the issue describes.
//
// ownFolder says downloadPath is the torrent's own folder rather than the
// client's shared save path (see withTorrentOwnFolder). Then the common
// directory may be downloadPath itself and the folder is placed whole, as a
// Transmission download already is. Without it a multi-disc torrent
// ("Book/CD1/01.mp3", "Book/CD2/01.mp3") went to per-file placement, which
// names each file by its base name and blocked the import on the collision.
func (s *Scanner) resolveAudiobookSource(downloadPath string, bookFiles []string, ownFolder bool) (string, bool) {
	if len(bookFiles) == 0 {
		return downloadPath, false
	}
	if len(bookFiles) == 1 {
		return bookFiles[0], false
	}
	common := filepath.Clean(filepath.Dir(bookFiles[0]))
	for _, f := range bookFiles[1:] {
		fDir := filepath.Clean(filepath.Dir(f))
		// Walk common upward until it sits at or above fDir.
		for common != fDir && !pathUnderDir(fDir, common) {
			parent := filepath.Dir(common)
			if parent == common {
				break
			}
			common = parent
		}
	}
	cleanDownload := filepath.Clean(downloadPath)
	// Only accept a common directory that is strictly under downloadPath.
	// Equal-to-downloadPath means the bookFiles sit at the shared download
	// root (the issue #903 shape) and moving downloadPath would catch
	// unrelated siblings. Outside-downloadPath should never happen if the
	// remap is consistent; treat the same way.
	if common == cleanDownload && ownFolder {
		return cleanDownload, false
	}
	if common == cleanDownload || !pathUnderDir(common, cleanDownload) {
		return "", true
	}
	return common, false
}

// torrentOwnFolderKey marks a context whose download path is the torrent's
// own folder; see withTorrentOwnFolder.
type torrentOwnFolderKey struct{}

// withTorrentOwnFolder marks ctx as importing from a download path that is the
// torrent's own folder or file, not the client's shared save path. The
// qBittorrent, Deluge and rTorrent pollers pass the torrent's content path;
// only a qBittorrent torrent without a root folder reports its save path
// there. Transmission passes the shared save path and never sets it.
func withTorrentOwnFolder(ctx context.Context, own bool) context.Context {
	if !own {
		return ctx
	}
	return context.WithValue(ctx, torrentOwnFolderKey{}, true)
}

func isTorrentOwnFolder(ctx context.Context) bool {
	v, _ := ctx.Value(torrentOwnFolderKey{}).(bool)
	return v
}

// qbitHasOwnFolder reports whether a qBittorrent torrent's content path is a
// folder of its own: anything but its save path, which is what qBittorrent
// reports for a multi-file torrent added without a root folder.
func qbitHasOwnFolder(t qbittorrent.Torrent) bool {
	content := strings.TrimRight(strings.TrimSpace(t.ContentPath), `/\`)
	if content == "" {
		// resolveQbitContentPath fell back to save path + name.
		return true
	}
	return content != strings.TrimRight(strings.TrimSpace(t.SavePath), `/\`)
}

// PerFileCollisionError reports that two files in one download would flatten
// onto the same destination path during per-file audiobook placement.
type PerFileCollisionError struct {
	Dest      string // the projected destination both files claim
	FirstSrc  string // the source that would be placed first
	SecondSrc string // the source that would land on top of it
}

func (e *PerFileCollisionError) Error() string {
	return fmt.Sprintf("two files in this download would be placed at the same path %q: %q and %q share a filename but are different files. "+
		"Per-file audiobook import flattens every file into one folder by filename, so one would overwrite the other. "+
		"Nothing was imported. Use manual import to place these files, or rename one of them at the source",
		e.Dest, e.FirstSrc, e.SecondSrc)
}

// checkPerFileCollisions projects the destination path of every file the
// per-file audiobook branch would place and returns a PerFileCollisionError
// on the first pair that would collide (#2275).
//
// Per-file placement exists for downloads whose book files share no directory
// strictly below the download root (see resolveAudiobookSource), so the files
// routinely come from different source directories — which is exactly where
// two tracks can carry the same basename. Flattening them by
// filepath.Base then gives both the same destination, and each import mode
// loses that race differently: hardlink fails with EEXIST partway through and
// leaves a half-placed folder, copy truncates the first file via os.Create,
// and move replaces it via os.Rename after its own source was already
// consumed. Only the hardlink case is even visible.
//
// Running this before the destination directory is created means a collision
// blocks the import with nothing written at all.
//
// Comparison is byte-exact rather than case-folded: this predicts what the
// placement calls below would actually do, and on a case-sensitive filesystem
// "Track.mp3" and "track.mp3" genuinely coexist.
func checkPerFileCollisions(destDir string, bookFiles []string) error {
	names := make([]string, len(bookFiles))
	for i, f := range bookFiles {
		names[i] = filepath.Base(f)
	}
	return checkPerFileCollisionsNamed(destDir, bookFiles, names)
}

// checkPerFileCollisionsNamed is checkPerFileCollisions for files placed under
// the names perFileAudiobookNames chose rather than their own basenames.
// names[i] is the destination basename of bookFiles[i].
func checkPerFileCollisionsNamed(destDir string, bookFiles, names []string) error {
	seen := make(map[string]string, len(bookFiles))
	for i, f := range bookFiles {
		dst := filepath.Join(destDir, names[i])
		if prev, ok := seen[dst]; ok {
			return &PerFileCollisionError{Dest: dst, FirstSrc: prev, SecondSrc: f}
		}
		seen[dst] = f
	}
	return nil
}

// perFileAudiobookNames returns the destination basename for each of
// bookFiles in the per-file audiobook placement, aligned by index.
//
// Without naming.audiobook_file_template every file keeps its own name, as
// this branch always did. With one, the audio tracks are named from it the
// way the folder branch names them (#1126): in playback order, numbered from
// {Part}, and a lone track gets the single file name (#2900). This is the
// branch a manual import of an audiobook's loose tracks takes (#2935), so
// leaving the template out here would name those tracks differently from the
// same audiobook imported as a folder. Non-audio files (a companion PDF) keep
// their names.
//
// A template that gives two tracks the same name (one without {Part}) is an
// error: placing both would overwrite one with the other.
func (s *Scanner) perFileAudiobookNames(ctx context.Context, downloadPath string, bookFiles []string, author *models.Author, book *models.Book, seriesTitle, seriesNum string) ([]string, error) {
	names := make([]string, len(bookFiles))
	for i, f := range bookFiles {
		names[i] = filepath.Base(f)
	}
	tmpl := s.audiobookFileTemplate(ctx)
	if tmpl == "" || book == nil {
		return names, nil
	}
	index := make(map[string]int, len(bookFiles))
	tracks := make([]flattenTrack, 0, len(bookFiles))
	for i, f := range bookFiles {
		if !models.IsAudioPath(f) {
			continue
		}
		rel, err := filepath.Rel(downloadPath, f)
		if err != nil {
			rel = filepath.Base(f)
		}
		index[f] = i
		tracks = append(tracks, flattenTrack{
			src:   f,
			rel:   rel,
			disc:  extractDiscNumber(filepath.Dir(rel)),
			track: extractTrackNumber(filepath.Base(f)),
		})
	}
	sortFlattenTracks(tracks)
	seen := make(map[string]string, len(tracks))
	for n, tr := range tracks {
		ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(tr.src)), ".")
		var rendered string
		if len(tracks) == 1 {
			rendered = s.renamer.AudiobookSingleFileName(tmpl, author, book, seriesTitle, seriesNum, ext)
		} else {
			rendered = s.renamer.AudiobookFileName(tmpl, author, book, seriesTitle, seriesNum, ext, n+1)
		}
		name := filepath.Base(rendered)
		if rendered == "" || name == "." || name == ".." || name == string(filepath.Separator) {
			name = filepath.Base(tr.src)
		}
		if prev, clash := seen[name]; clash {
			return nil, fmt.Errorf("the audiobook file template gives %q and %q the same name %q, so one would overwrite the other. Nothing was imported. Include {Part} in the audiobook file template",
				prev, tr.src, name)
		}
		seen[name] = tr.src
		names[index[tr.src]] = name
	}
	return names, nil
}

// rollbackPlacedFiles removes the files a failed per-file placement attempt
// created inside destDir, then removes destDir if that leaves it empty.
//
// names are basenames within destDir, and the removals go through an os.Root
// opened on destDir, so the kernel scopes them: a name that tried to escape
// (or a symlink placed under destDir mid-import) is rejected there rather than
// by a user-space check that can race. Same reasoning as copyDirContext and
// hardlinkDirRooted, which use os.Root for the write side of the same paths.
//
// Safe only for copy and hardlink, where every source file is still in the
// download directory and the placed copies are redundant. Callers must NOT
// use it after a move: move consumes the source, so the placed files are the
// user's only copy and deleting them would destroy data. That is the same
// split the SetFormatFilePath failure path already makes.
//
// os.Remove (not RemoveAll) on destDir deliberately: it fails harmlessly if
// anything unexpected is in there, so nothing outside this attempt is touched.
func rollbackPlacedFiles(destDir string, names []string) {
	root, err := os.OpenRoot(destDir)
	if err != nil {
		slog.Warn("could not open the audiobook destination to roll it back", "path", destDir, "error", err)
		return
	}
	defer func() { _ = root.Close() }()
	for _, n := range names {
		if err := root.Remove(n); err != nil && !os.IsNotExist(err) {
			slog.Warn("could not roll back a partially placed audiobook file", "dir", destDir, "name", n, "error", err)
		}
	}
	// destDir itself goes the same way, through a root on its parent, so both
	// removals in this function are kernel-scoped rather than trusted.
	parent, err := os.OpenRoot(filepath.Dir(destDir))
	if err != nil {
		slog.Warn("could not open the audiobook destination's parent to remove it", "path", destDir, "error", err)
		return
	}
	defer func() { _ = parent.Close() }()
	if err := parent.Remove(filepath.Base(destDir)); err != nil && !os.IsNotExist(err) {
		slog.Warn("could not remove the partially placed audiobook folder", "path", destDir, "error", err)
	}
}

// transmissionFilesFor calls Transmission's torrent-get "files" RPC for the
// supplied torrent and returns the absolute Bindery-side book-file paths,
// or nil when the call fails or the torrent reported no files yet. A nil
// return signals tryImportInternal to fall back to filepath.Walk; the
// caller is responsible for emitting the WARN log that records the
// fallback so an operator can spot a misconfigured / unreachable client.
func (s *Scanner) transmissionFilesFor(ctx context.Context, trans *transmission.Client, client *models.DownloadClient, torrent transmission.Torrent) []string {
	files, err := trans.Files(ctx, torrent.ID)
	if err != nil {
		slog.Warn("import: Transmission Files RPC failed, falling back to directory walk (issue #903 fallback)",
			"title", torrent.Name, "id", torrent.ID, "error", err)
		return nil
	}
	if len(files) == 0 {
		slog.Warn("import: Transmission reported no files for torrent yet, falling back to directory walk",
			"title", torrent.Name, "id", torrent.ID)
		return nil
	}
	conv := make([]torrentFile, 0, len(files))
	for _, f := range files {
		conv = append(conv, torrentFile{Name: f.Name, Size: f.Size})
	}
	return s.resolveTorrentFiles(client, torrent.DownloadDir, conv)
}

// qbittorrentFilesFor calls qBittorrent's /torrents/files API for the
// supplied torrent and returns the absolute Bindery-side book-file paths,
// or nil when the call fails or qBittorrent reported no files yet.
//
// SavePath, not ContentPath, is the primary join base: qBittorrent's files
// API returns names that include the torrent's display folder (e.g.
// "MyBook/file.epub") when the torrent has one, and just the basename for
// single-file torrents. Joining against SavePath reproduces what's on disk
// in both cases. ContentPath is the wrong base for multi-file torrents
// because the file names already include the folder.
//
// ContentPath is passed as a fallback base for qBittorrent-compatible clients
// such as rdt-client, whose files list omits the root folder (#2878). It is
// consulted only for files missing under SavePath; see
// resolveTorrentFilesWithContentFallback for the guards.
func (s *Scanner) qbittorrentFilesFor(ctx context.Context, qb *qbittorrent.Client, client *models.DownloadClient, torrent qbittorrent.Torrent) []string {
	files, err := qb.Files(ctx, torrent.Hash)
	if err != nil {
		slog.Warn("import: qBittorrent Files API failed, falling back to directory walk (issue #903 fallback)",
			"title", torrent.Name, "hash", torrent.Hash, "error", err)
		return nil
	}
	if len(files) == 0 {
		slog.Warn("import: qBittorrent reported no files for torrent yet, falling back to directory walk",
			"title", torrent.Name, "hash", torrent.Hash)
		return nil
	}
	conv := make([]torrentFile, 0, len(files))
	for _, f := range files {
		conv = append(conv, torrentFile{Name: f.Name, Size: f.Size})
	}
	return s.resolveTorrentFilesWithContentFallback(client, torrent.SavePath, torrent.ContentPath, conv)
}

func (s *Scanner) remapDownloadClientPath(client *models.DownloadClient, rawPath string) string {
	localPath, _ := downloader.RemapClientPath(client, rawPath, s.remapper)
	return localPath
}

// resolveQbitContentPath returns the on-disk content path for a completed torrent.
//
// qBittorrent ≥ 4.1.x populates content_path with the authoritative on-disk path,
// correctly reflecting any character sanitisation it applied to the torrent name
// (e.g. ':' → '_'). When content_path is available it is used directly.
//
// For older clients that omit content_path the function falls back to
// SavePath + Name, joined in the client's namespace, and verifies the path
// exists with os.Stat.
//
// SavePath is deliberately never returned on its own. For multi-file torrents
// SavePath is the shared download root; falling back to it would cause Bindery
// to walk and import every unrelated file in that directory.
func resolveQbitContentPath(t qbittorrent.Torrent) (string, bool) {
	if t.ContentPath != "" {
		return t.ContentPath, true
	}
	candidate := pathmap.ClientPathJoin(t.SavePath, t.Name)
	if _, err := os.Stat(candidate); err == nil {
		return candidate, true
	}
	return "", false
}

// matchTorrentForDownload finds the torrent in candidates that corresponds to a
// download whose torrent hash was never persisted (#939). The hash is only
// stored when SendDownload returned a RemoteID; if that step failed, or the row
// predates the hash-setting fix, dl.TorrentID is nil and the poll loop would
// otherwise skip the record forever, leaving the queue item stuck.
//
// Matching is by torrent name against the download title. qBittorrent reports
// the torrent's display name, which for a Bindery grab is the release title we
// stored in dl.Title — so an exact (case-insensitive) name match is the primary
// signal. When the download client declares a category, a candidate whose
// category matches is preferred to disambiguate two same-named torrents.
//
// The match is intentionally conservative: an exact name match only. A fuzzy
// match risks backfilling the WRONG hash onto a download, which would then
// import the wrong torrent's files. When no confident match exists the caller
// leaves the record untouched (logged at Debug) and tries again next cycle.
func matchTorrentForDownload(client *models.DownloadClient, dl *models.Download, candidates []qbittorrent.Torrent) (qbittorrent.Torrent, bool) {
	if dl == nil || strings.TrimSpace(dl.Title) == "" {
		return qbittorrent.Torrent{}, false
	}
	wantName := strings.ToLower(strings.TrimSpace(dl.Title))

	var nameMatches []qbittorrent.Torrent
	for _, t := range candidates {
		if strings.ToLower(strings.TrimSpace(t.Name)) == wantName {
			nameMatches = append(nameMatches, t)
		}
	}
	switch len(nameMatches) {
	case 0:
		return qbittorrent.Torrent{}, false
	case 1:
		return nameMatches[0], true
	}

	// Multiple torrents share this name. Prefer one whose category matches a
	// category this client grabs under; if exactly one qualifies, take it.
	wantCats := map[string]struct{}{}
	for _, c := range downloader.CategoriesToPoll(client) {
		if c != "" {
			wantCats[strings.ToLower(c)] = struct{}{}
		}
	}
	var catMatches []qbittorrent.Torrent
	for _, t := range nameMatches {
		if _, ok := wantCats[strings.ToLower(t.Category)]; ok {
			catMatches = append(catMatches, t)
		}
	}
	if len(catMatches) == 1 {
		return catMatches[0], true
	}
	// Ambiguous — refuse to guess.
	return qbittorrent.Torrent{}, false
}
