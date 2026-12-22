// Package downloader provides a unified interface for dispatching download
// requests to different download clients (SABnzbd, NZBGet, Transmission,
// qBittorrent, Deluge, rTorrent).
package downloader

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/downloader/nzbget"
	"github.com/vavallee/bindery/internal/downloader/qbittorrent"
	"github.com/vavallee/bindery/internal/downloader/transmission"
	"github.com/vavallee/bindery/internal/metrics"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/pathmap"
)

type LiveStatus struct {
	Percentage string
	TimeLeft   string
	Speed      string
	Size       int64
	SizeLeft   int64
	// Status is an optional client-specific status string. For Transmission,
	// non-empty errorString values are exposed as error statuses; otherwise the
	// integer torrent status code is serialised via strconv.Itoa.
	Status string
	// Soulseek is set for a slskd download: what the queue shows besides the
	// percentage. nil for every other client.
	Soulseek *SoulseekLive
}

// SoulseekLive is the part of a slskd download's state the queue shows.
type SoulseekLive struct {
	// State is waiting, starting, downloading, completed or failed.
	State string `json:"state"`
	// Files and FilesDone count the download's files and the finished ones.
	Files     int `json:"files"`
	FilesDone int `json:"filesDone"`
	// QueuePosition is the place in the peer's upload queue, nil when unknown.
	QueuePosition *int `json:"queuePosition,omitempty"`
}

// LiveStatusIsError reports whether a client status string represents an error
// state. It handles human-readable strings from qBittorrent (including the
// "missingFiles" state), Deluge, SABnzbd, NZBGet, and Transmission
// errorString overlays.
func LiveStatusIsError(status string) bool {
	s := strings.ToLower(status)
	return strings.Contains(s, "error") ||
		strings.Contains(s, "fail") ||
		s == "missingfiles"
}

type SendResult struct {
	RemoteID      string
	Protocol      string
	UsesTorrentID bool
}

type SendOptions struct {
	MediaType            string
	DownloadDir          string
	AudiobookDownloadDir string
	// SeedRatio is the per-indexer seed-ratio override (#883) resolved from the
	// grabbed release's indexer. nil means "no override" (keep the client's
	// global rule); -1 is the unlimited sentinel. Only honored by torrent
	// clients; SAB/NZBGet ignore it (ratio is a torrent concept).
	SeedRatio *float64
	// SeedTimeMinutes and InactiveSeedTimeMinutes are the per-indexer seed time
	// overrides (#2206), in minutes, nil for no override. qBittorrent honours
	// both, Transmission only the inactive one; see unappliedSeedLimits for
	// the full table. Usenet clients ignore them.
	SeedTimeMinutes         *int
	InactiveSeedTimeMinutes *int
	// GlobalRemap is BINDERY_DOWNLOAD_PATH_REMAP. torrentSavePath falls back
	// to it when the client's own PathRemap does not cover the download
	// folder, the same precedence the importer reads paths back with (#2665).
	GlobalRemap string
	// DownloadID is the download row's id. slskd uses it for the folder the
	// files land in (slskd.DownloadFolder), so no title or user name reaches
	// the disk.
	DownloadID int64
	// Source says who asked for the grab: metrics.GrabSourceAuto for the
	// scheduler's search, metrics.GrabSourceManual for a person. It only
	// labels bindery_grabs_total; an empty value is recorded as other.
	Source string
	// FromFilteredStage is the filter stage that dropped the release, set only
	// for a manual grab taken out of the Filtered section. A grab the client
	// accepts then also counts in bindery_grabs_from_filtered_total.
	FromFilteredStage string
}

// SeedLimits is the set of per-indexer seeding overrides resolved for a grab.
type SeedLimits struct {
	Ratio                   *float64
	SeedTimeMinutes         *int
	InactiveSeedTimeMinutes *int
}

// SeedLimitsFor reads the seeding overrides off the indexer a release was
// grabbed from. A nil indexer (unknown, or the lookup failed) has none.
func SeedLimitsFor(idx *models.Indexer) SeedLimits {
	if idx == nil {
		return SeedLimits{}
	}
	return SeedLimits{
		Ratio:                   idx.SeedRatio,
		SeedTimeMinutes:         idx.SeedTimeMinutes,
		InactiveSeedTimeMinutes: idx.InactiveSeedTimeMinutes,
	}
}

// WithSeedLimits returns the options with the given seeding overrides set.
func (o SendOptions) WithSeedLimits(l SeedLimits) SendOptions {
	o.SeedRatio = l.Ratio
	o.SeedTimeMinutes = l.SeedTimeMinutes
	o.InactiveSeedTimeMinutes = l.InactiveSeedTimeMinutes
	return o
}

// unappliedSeedLimits names the seed time overrides (#2206) a torrent client
// has no per-torrent way to apply, so the grab can say so in the log instead
// of quietly pretending:
//
//	client        seed ratio  seed time  inactive seed time
//	qBittorrent   yes         yes        yes (4.6 and later)
//	Transmission  yes         no         yes (seedIdleLimit)
//	Deluge        yes         no         no
//	rTorrent      no          no         no
//
// The ratio column is not reported here: rTorrent's client already warns about
// an ignored ratio itself. Usenet clients have no seeding at all and report
// nothing.
func unappliedSeedLimits(clientType string, opts SendOptions) []string {
	var seedTime, inactive bool
	switch clientType {
	case "transmission":
		seedTime = true
	case "deluge", "rtorrent":
		seedTime, inactive = true, true
	}
	var out []string
	if seedTime && opts.SeedTimeMinutes != nil {
		out = append(out, "seedTimeMinutes")
	}
	if inactive && opts.InactiveSeedTimeMinutes != nil {
		out = append(out, "inactiveSeedTimeMinutes")
	}
	return out
}

// logValue dereferences an optional override for a log line, which would
// otherwise print the pointer's address. nil logs as nil ("not set").
func logValue[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// logUnappliedSeedLimits records, at debug, any seed time override the
// client cannot carry. Debug rather than warn because nothing is wrong with
// the grab: the torrent seeds under the client's own rule, which is what the
// settings help text says will happen for that client.
func logUnappliedSeedLimits(clientType string, opts SendOptions) {
	if skipped := unappliedSeedLimits(clientType, opts); len(skipped) > 0 {
		slog.Debug("seed time override not supported by this download client; the client's own rule applies",
			"client_type", clientType, "limits", skipped)
	}
}

func IsTorrentClient(clientType string) bool {
	return clientType == "transmission" || clientType == "qbittorrent" ||
		clientType == "deluge" || clientType == "rtorrent"
}

// IsNZBGetClient reports whether the given client type is NZBGet.
func IsNZBGetClient(clientType string) bool {
	return clientType == "nzbget"
}

// ClientTypeSlskd is the download client type for slskd, the Soulseek daemon
// (#1717). It is the only client of the soulseek protocol.
const ClientTypeSlskd = "slskd"

// ProtocolSoulseek is the release protocol served by slskd.
const ProtocolSoulseek = "soulseek"

// IsSlskdClient reports whether the given client type is slskd.
func IsSlskdClient(clientType string) bool {
	return clientType == ClientTypeSlskd
}

func ProtocolForClient(clientType string) string {
	switch {
	case IsTorrentClient(clientType):
		return "torrent"
	case IsSlskdClient(clientType):
		return ProtocolSoulseek
	}
	return "usenet"
}

func TestClient(ctx context.Context, client *models.DownloadClient) error {
	switch client.Type {
	case ClientTypeSlskd:
		return SlskdFor(client).Test(ctx)
	case "transmission":
		trans := TransmissionFor(client)
		return trans.Test(ctx)
	case "qbittorrent":
		qb := QbittorrentFor(client)
		return qb.Test(ctx)
	case "deluge":
		dl := DelugeFor(client)
		return dl.Test(ctx)
	case "rtorrent":
		rt := RtorrentFor(client)
		return rt.Test(ctx)
	case "nzbget":
		ng := NzbgetFor(client)
		if err := ng.Test(ctx); err != nil {
			return err
		}
		// Catch the most common misconfig (category in Bindery doesn't exist
		// in NZBGet) at save time rather than on the first grab. Surfaces
		// both list-RPC errors and mismatch errors; if version succeeded but
		// config doesn't, that's a real configuration question worth showing.
		return ng.CheckCategories(ctx, client.Category, client.CategoryAudiobook)
	default:
		sab := SabnzbdFor(client)
		// Pass the configured categories so Test validates them against SAB's
		// category list at save time. Without this a typo'd category passes the
		// reachability check, then downloads silently land in SAB's default
		// category and the poller never finds them. Mirrors the NZBGet path above.
		return sab.Test(ctx, client.Category, client.CategoryAudiobook)
	}
}

// SendDownload sends a release to a download client and records the attempt
// in bindery_grabs_total. Both grab paths (the queue handler and the
// scheduler's auto grab) come through here, so this one call counts them all.
func SendDownload(ctx context.Context, client *models.DownloadClient, sourceURL, title string, options ...SendOptions) (*SendResult, error) {
	res, err := sendDownload(ctx, client, sourceURL, title, options...)
	var mediaType, source, fromFiltered string
	if len(options) > 0 {
		mediaType, source, fromFiltered = options[0].MediaType, options[0].Source, options[0].FromFilteredStage
	}
	metrics.ObserveGrab(mediaType, source, err)
	if err == nil && fromFiltered != "" {
		metrics.ObserveGrabFromFiltered(fromFiltered)
	}
	return res, err
}

func sendDownload(ctx context.Context, client *models.DownloadClient, sourceURL, title string, options ...SendOptions) (*SendResult, error) {
	var opts SendOptions
	if len(options) > 0 {
		opts = options[0]
	}
	result := &SendResult{
		Protocol:      ProtocolForClient(client.Type),
		UsesTorrentID: IsTorrentClient(client.Type),
	}

	switch client.Type {
	case ClientTypeSlskd:
		return sendSlskd(ctx, client, sourceURL, opts, result)
	case "transmission":
		trans := TransmissionFor(client)
		// Transmission's download-dir must be an absolute path. The Category
		// and audiobook Category fields are repurposed as optional path
		// overrides for Transmission, picked per media type like every other
		// client (#2499); if the user left the one in force as a bare label
		// (e.g. "books") we pass "" so Transmission falls back to its own
		// configured default directory.
		transDL := transmissionDownloadDir(client, opts.MediaType)
		added, err := trans.AddTorrentWithLimits(ctx, sourceURL, transDL, transmission.SeedLimits{
			Ratio:       opts.SeedRatio,
			IdleMinutes: opts.InactiveSeedTimeMinutes,
		})
		if err != nil {
			return nil, err
		}
		logUnappliedSeedLimits(client.Type, opts)
		if added.ID == 0 {
			return nil, fmt.Errorf("downloader accepted request but did not return a trackable torrent ID")
		}
		// Persist the info hash, not the numeric id. Transmission ids are
		// session-scoped and are renumbered on every daemon restart, so a
		// stored id stops matching the torrent it was grabbed for — the
		// download then sits at "downloading" forever, and any later action
		// keyed on that id (import, removal) lands on whichever torrent
		// inherited the number. Fall back to the id only if the daemon gave
		// us no hash at all, which keeps a grab trackable in the same session.
		if hash := strings.ToLower(strings.TrimSpace(added.HashString)); hash != "" {
			result.RemoteID = hash
		} else {
			result.RemoteID = strconv.FormatInt(added.ID, 10)
		}
		return result, nil
	case "qbittorrent":
		qb := QbittorrentFor(client)
		savePath := torrentSavePath(client, opts)
		hash, err := qb.AddTorrent(ctx, sourceURL, ResolveCategory(client, opts.MediaType), savePath)
		if err != nil {
			return nil, err
		}
		hash = strings.ToLower(strings.TrimSpace(hash))
		if hash == "" {
			return nil, fmt.Errorf("downloader accepted request but did not return a trackable torrent ID")
		}
		// Apply the per-indexer seed ratio (#883) and seed time (#2206)
		// overrides with one setShareLimits call once the hash is known. An
		// unset limit is sent as -2 so it keeps qBittorrent's global rule, and
		// with nothing set the call is skipped. A failure here must not fail
		// the grab, since the torrent is already added, so it is logged.
		limits := qbittorrent.ShareLimits{
			Ratio:                      opts.SeedRatio,
			SeedingTimeMinutes:         opts.SeedTimeMinutes,
			InactiveSeedingTimeMinutes: opts.InactiveSeedTimeMinutes,
		}
		if !limits.IsZero() {
			if err := qb.SetShareLimitsDetailed(ctx, hash, limits); err != nil {
				slog.Warn("qbittorrent: failed to set seed limits", "hash", hash,
					"ratio", logValue(opts.SeedRatio), "seed_time_minutes", logValue(opts.SeedTimeMinutes),
					"inactive_seed_time_minutes", logValue(opts.InactiveSeedTimeMinutes), "error", err)
			}
		}
		result.RemoteID = hash
		return result, nil
	case "deluge":
		dl := DelugeFor(client)
		hash, err := dl.AddTorrent(ctx, sourceURL, ResolveCategory(client, opts.MediaType), opts.SeedRatio)
		if err != nil {
			return nil, err
		}
		logUnappliedSeedLimits(client.Type, opts)
		if hash == "" {
			return nil, fmt.Errorf("downloader accepted request but did not return a trackable torrent ID")
		}
		result.RemoteID = hash
		return result, nil
	case "rtorrent":
		rt := RtorrentFor(client)
		// Category is the ruTorrent label (d.custom1); the download directory
		// comes from Bindery's configured download dir run back through the
		// path remaps, same as qBittorrent's savePath.
		hash, err := rt.AddTorrent(ctx, sourceURL, ResolveCategory(client, opts.MediaType), torrentSavePath(client, opts), opts.SeedRatio)
		if err != nil {
			return nil, err
		}
		logUnappliedSeedLimits(client.Type, opts)
		hash = strings.ToLower(strings.TrimSpace(hash))
		if hash == "" {
			return nil, fmt.Errorf("downloader accepted request but did not return a trackable torrent ID")
		}
		result.RemoteID = hash
		return result, nil
	case "nzbget":
		ng := NzbgetFor(client)
		nzbID, err := ng.Add(ctx, sourceURL, title, ResolveCategory(client, opts.MediaType), 0)
		if err != nil {
			return nil, err
		}
		result.RemoteID = strconv.Itoa(nzbID)
		return result, nil
	default:
		sab := SabnzbdFor(client)
		resp, err := sab.AddURL(ctx, sourceURL, title, ResolveCategory(client, opts.MediaType), 0)
		if err != nil {
			return nil, err
		}
		if len(resp.NzoIDs) == 0 || strings.TrimSpace(resp.NzoIDs[0]) == "" {
			return nil, fmt.Errorf("SABnzbd accepted the download but did not return a trackable NZO id")
		}
		result.RemoteID = resp.NzoIDs[0]
		return result, nil
	}
}

// transmissionDownloadDir is the download-dir a Transmission grab of mediaType
// sends: the audiobook category for an audiobook grab when it is an absolute
// path, otherwise the ebook category when that is absolute, otherwise "" (the
// client default). Falling back to the ebook path keeps an audiobook out of
// Transmission's default folder, where nothing Bindery polls would match it,
// because Bindery sets no Transmission labels on add (#2499).
func transmissionDownloadDir(client *models.DownloadClient, mediaType string) string {
	if mediaType == models.MediaTypeAudiobook && strings.HasPrefix(client.CategoryAudiobook, "/") {
		return client.CategoryAudiobook
	}
	if strings.HasPrefix(client.Category, "/") {
		return client.Category
	}
	return ""
}

// torrentSavePath renders Bindery's target download directory in the download
// client's own filesystem namespace via ClientSidePath: the client's PathRemap
// first, then the global remap in opts.GlobalRemap, the order the importer
// reads the path back in. Shared by qBittorrent (savePath) and rTorrent
// (d.directory.set).
func torrentSavePath(client *models.DownloadClient, opts SendOptions) string {
	localPath := TargetDownloadDir(opts.MediaType, opts.DownloadDir, opts.AudiobookDownloadDir)
	if strings.TrimSpace(localPath) == "" {
		return ""
	}
	return ClientSidePath(client, localPath, pathmap.Parse(opts.GlobalRemap))
}

// errTransmissionSessionID is returned when a removal is asked to act on a
// download that still stores Transmission's session-scoped numeric id.
var errTransmissionSessionID = errors.New("this download predates info hash tracking and its stored Transmission id may now belong to a different torrent; refusing to remove by that id, remove the torrent in Transmission")

// RemoveTransmissionTorrent removes a torrent identified by whatever Bindery
// persisted for it. Anything grabbed since hashes were persisted stores an
// info hash, which Transmission accepts anywhere an id is taken, and is
// removed by that hash.
//
// A row written before that stores the session-scoped numeric id, and it is
// refused rather than removed. Transmission renumbers every torrent when the
// daemon restarts, so the number may now name a torrent Bindery never grabbed,
// and removing it (with its data, for a queue removal that asks for that)
// cannot be undone (#2808). The poller rewrites such rows to the hash as soon
// as it can pair them with a torrent unambiguously, so the refusal is only
// reached for a row it could not pair, which is exactly the row whose torrent
// Bindery cannot name.
func RemoveTransmissionTorrent(ctx context.Context, trans *transmission.Client, ref string, deleteFiles bool) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	if _, err := strconv.ParseInt(ref, 10, 64); err == nil {
		return fmt.Errorf("transmission torrent %s: %w", ref, errTransmissionSessionID)
	}
	return trans.RemoveTorrentByHash(ctx, ref, deleteFiles)
}

// RemoveDownload removes a download from its client, optionally taking the data
// with it.
//
// globalRemap is the BINDERY_DOWNLOAD_PATH_REMAP fallback. Only rTorrent reads
// it: every other client deletes the data itself and never tells Bindery a path,
// whereas rTorrent has no delete-with-data command, so Bindery has to resolve
// the payload on its own filesystem first — and it must resolve it exactly the
// way the importer and the Test button do, client remap first with the global
// remap as fallback. Pass "" when there is no global remap configured.
func RemoveDownload(ctx context.Context, client *models.DownloadClient, dl *models.Download, deleteFiles bool, globalRemap string) error {
	switch client.Type {
	case ClientTypeSlskd:
		return removeSlskdDownload(ctx, client, dl, deleteFiles, globalRemap)
	case "transmission":
		if dl.TorrentID == nil || *dl.TorrentID == "" {
			return nil
		}
		return RemoveTransmissionTorrent(ctx, TransmissionFor(client), *dl.TorrentID, deleteFiles)
	case "qbittorrent":
		if dl.TorrentID == nil || *dl.TorrentID == "" {
			return nil
		}
		qb := QbittorrentFor(client)
		return qb.DeleteTorrent(ctx, *dl.TorrentID, deleteFiles)
	case "deluge":
		if dl.TorrentID == nil || *dl.TorrentID == "" {
			return nil
		}
		delugeClient := DelugeFor(client)
		return delugeClient.RemoveTorrent(ctx, *dl.TorrentID, deleteFiles)
	case "rtorrent":
		if dl.TorrentID == nil || *dl.TorrentID == "" {
			return nil
		}
		return removeRtorrentDownload(ctx, client, *dl.TorrentID, deleteFiles, globalRemap)
	case "nzbget":
		if dl.SABnzbdNzoID == nil || *dl.SABnzbdNzoID == "" {
			return nil
		}
		nzbID, err := nzbget.ParseNZBID(*dl.SABnzbdNzoID)
		if err != nil {
			return err
		}
		ng := NzbgetFor(client)
		return ng.Remove(ctx, nzbID, deleteFiles)
	default:
		if dl.SABnzbdNzoID == nil || *dl.SABnzbdNzoID == "" {
			return nil
		}
		sab := SabnzbdFor(client)
		return sab.Delete(ctx, *dl.SABnzbdNzoID, deleteFiles)
	}
}

// GetStalledTorrents reports what the download client says about its own
// stalls, split by how far each signal can be trusted on its own. See
// StallReport: ClientReported is the client asserting that one torrent has
// gone wrong, NoMetadata is an inference about torrents the client accepted
// and never resolved (#2709), and the caller owes the NoMetadata half an age
// gate and the LooksLikeClientOutage breadth check before acting on it.
//
// SABnzbd has no stall concept — its failures are already surfaced as
// Failed-status NZBs in the existing checkSABnzbdDownloads path — so it
// returns a zero report with UsesTorrentID false.
//
// Keys for torrent clients are lower-cased info hashes, Transmission included
// since downloads store its hash rather than the session id (#2711).
func GetStalledTorrents(ctx context.Context, client *models.DownloadClient) (StallReport, error) {
	report := StallReport{
		ClientReported: map[string]bool{},
		NoMetadata:     map[string]bool{},
	}
	switch client.Type {
	case "qbittorrent":
		report.UsesTorrentID = true
		qb := QbittorrentFor(client)
		// Poll every category this client may have grabbed under; categoriesToPoll
		// returns both Category and CategoryAudiobook when the latter is set
		// (closes #700).
		for _, cat := range CategoriesToPoll(client) {
			torrents, err := qb.GetTorrents(ctx, cat)
			if err != nil {
				return StallReport{}, err
			}
			for _, t := range torrents {
				if t.Progress < 1 {
					report.Incomplete++
				}
				switch {
				case strings.ToLower(t.State) == "stalleddl":
					report.ClientReported[strings.ToLower(t.Hash)] = true
				case qbittorrentHasNoMetadata(t):
					report.NoMetadata[strings.ToLower(t.Hash)] = true
				}
			}
		}
		return report, nil
	case "transmission":
		report.UsesTorrentID = true
		trans := TransmissionFor(client)
		// Poll every category this client may have grabbed under, the same way
		// the importer does (#2712). Polling Category alone left audiobook
		// torrents out of stall detection. A torrent both filters return is
		// counted once, or the outage guard's denominator would double it.
		// One fetch filtered locally: torrent-get returns the whole list
		// whatever the category (#3714).
		all, err := trans.GetTorrents(ctx, "")
		if err != nil {
			return StallReport{}, err
		}
		for _, t := range transmission.SelectCategories(all, CategoriesToPoll(client)) {
			if t.PercentDone < 1 {
				report.Incomplete++
			}
			// Keyed by info hash, which is what a download stores (#2711).
			// The numeric id is deliberately not offered as a fallback: the
			// caller removes what it matches here, and a session id that
			// has been renumbered would remove the wrong torrent. A magnet
			// carries its info hash from the moment it is added, so one
			// with no metadata still has a hash to key on.
			hash := strings.ToLower(strings.TrimSpace(t.HashString))
			if hash == "" {
				continue
			}
			switch {
			// status 0 = stopped; treat stopped+error as stalled
			case t.Status == 0 && strings.TrimSpace(t.ErrorString) != "":
				report.ClientReported[hash] = true
			case transmissionHasNoMetadata(t):
				report.NoMetadata[hash] = true
			}
		}
		return report, nil
	case "deluge":
		report.UsesTorrentID = true
		dl := DelugeFor(client)
		torrents, err := dl.GetTorrents(ctx)
		if err != nil {
			return StallReport{}, err
		}
		for h, t := range torrents {
			// Deluge reports progress as a percentage, not a fraction.
			if t.Progress < 100 {
				report.Incomplete++
			}
			switch {
			case strings.ToLower(t.State) == "error":
				report.ClientReported[h] = true
			case delugeHasNoMetadata(t):
				report.NoMetadata[h] = true
			}
		}
		return report, nil
	case "rtorrent":
		report.UsesTorrentID = true
		rt := RtorrentFor(client)
		// One multicall covers every label this client may have grabbed under;
		// rTorrent has no server-side filter, so the extra label costs nothing.
		torrents, err := rt.GetTorrents(ctx, CategoriesToPoll(client)...)
		if err != nil {
			return StallReport{}, err
		}
		for _, t := range torrents {
			if !t.Complete {
				report.Incomplete++
			}
			switch {
			// rTorrent has no stall state. d.message is its per-torrent error
			// slot — a tracker rejection or a failed hash check lands there and
			// the torrent then sits inactive, which is the shape the stall
			// detector exists to surface.
			case t.Message != "" && !t.Complete:
				report.ClientReported[t.Hash] = true
			case rtorrentHasNoMetadata(t):
				report.NoMetadata[t.Hash] = true
			}
		}
		return report, nil
	default:
		return StallReport{}, nil
	}
}

func GetLiveStatuses(ctx context.Context, client *models.DownloadClient) (map[string]LiveStatus, bool, error) {
	if IsSlskdClient(client.Type) {
		statuses, err := getSlskdLiveStatuses(ctx, client)
		return statuses, false, err
	}
	if IsTorrentClient(client.Type) {
		statuses, err := getTorrentLiveStatuses(ctx, client)
		return statuses, true, err
	}
	if IsNZBGetClient(client.Type) {
		statuses, err := getNZBGetLiveStatuses(ctx, client)
		return statuses, false, err
	}
	statuses, err := getSABLiveStatuses(ctx, client)
	return statuses, false, err
}

func getSABLiveStatuses(ctx context.Context, client *models.DownloadClient) (map[string]LiveStatus, error) {
	sab := SabnzbdFor(client)
	queue, err := sab.GetQueue(ctx)
	if err != nil {
		return nil, err
	}

	out := make(map[string]LiveStatus, len(queue.Slots))
	for _, slot := range queue.Slots {
		out[slot.NzoID] = LiveStatus{
			Percentage: slot.Percentage,
			TimeLeft:   slot.TimeLeft,
			Speed:      queue.Speed,
			Size:       megabytesStringToBytes(slot.MB),
			SizeLeft:   megabytesStringToBytes(slot.MBLeft),
			Status:     slot.Status,
		}
	}
	return out, nil
}

func getNZBGetLiveStatuses(ctx context.Context, client *models.DownloadClient) (map[string]LiveStatus, error) {
	ng := NzbgetFor(client)
	groups, err := ng.GetQueue(ctx)
	if err != nil {
		return nil, err
	}

	out := make(map[string]LiveStatus, len(groups))
	for _, g := range groups {
		id := strconv.Itoa(g.NZBID)
		pct := ""
		if g.FileSizeMB > 0 {
			done := g.FileSizeMB - g.RemainingSizeMB
			pct = fmt.Sprintf("%.1f", done/g.FileSizeMB*100)
		}
		out[id] = LiveStatus{
			Percentage: pct,
			Size:       megabytesToBytes(g.FileSizeMB),
			SizeLeft:   megabytesToBytes(g.RemainingSizeMB),
			Status:     g.Status,
		}
	}
	return out, nil
}

func getTorrentLiveStatuses(ctx context.Context, client *models.DownloadClient) (map[string]LiveStatus, error) {
	if client.Type == "transmission" {
		trans := TransmissionFor(client)
		// Both the ebook and the audiobook destination, as the stall check and
		// the importer poll (#2499). One fetch: torrent-get always returns the
		// whole list, so filtering per category locally saves pulling and
		// decoding it again for the second category.
		all, err := trans.GetTorrents(ctx, "")
		if err != nil {
			return nil, err
		}
		torrents := transmission.SelectCategories(all, CategoriesToPoll(client))

		out := make(map[string]LiveStatus, len(torrents))
		for _, t := range torrents {
			id := strconv.FormatInt(t.ID, 10)
			hash := strings.ToLower(strings.TrimSpace(t.HashString))
			status := strconv.Itoa(t.Status)
			if errString := strings.TrimSpace(t.ErrorString); errString != "" {
				status = "error: " + errString
			}
			live := LiveStatus{
				Percentage: fmt.Sprintf("%.1f", t.PercentDone*100),
				TimeLeft:   liveTimeLeft(t.ETA, t.PercentDone >= 1),
				Speed:      bytesPerSecondToString(t.DownloadRate),
				Size:       t.TotalSize,
				SizeLeft:   t.LeftUntilDone,
				Status:     status,
			}
			// Hash is what a download stores; the numeric id is kept as an
			// alias so a row the poller has not reconciled yet still shows
			// progress. This overlay is read-only, so a stale id can only
			// mislabel a queue row, never act on a torrent.
			if hash != "" {
				out[hash] = live
			}
			out[id] = live
		}
		return out, nil
	}

	if client.Type == "deluge" {
		dl := DelugeFor(client)
		torrents, err := dl.GetTorrents(ctx)
		if err != nil {
			return nil, err
		}
		out := make(map[string]LiveStatus, len(torrents))
		for h, t := range torrents {
			out[h] = LiveStatus{
				Percentage: fmt.Sprintf("%.1f", t.Progress),
				TimeLeft:   liveTimeLeft(t.ETA, t.Progress >= 100),
				Speed:      bytesPerSecondToString(t.DownloadRate),
				Size:       t.TotalSize,
				SizeLeft:   maxInt64(t.TotalSize-t.TotalDone, 0),
				Status:     t.State,
			}
		}
		return out, nil
	}

	if client.Type == "rtorrent" {
		rt := RtorrentFor(client)
		torrents, err := rt.GetTorrents(ctx, CategoriesToPoll(client)...)
		if err != nil {
			return nil, err
		}
		out := make(map[string]LiveStatus, len(torrents))
		for _, t := range torrents {
			out[t.Hash] = LiveStatus{
				Percentage: fmt.Sprintf("%.1f", t.Progress()),
				TimeLeft:   etaToTimeLeft(t.ETA()),
				Speed:      bytesPerSecondToString(t.DownRate),
				Size:       t.SizeBytes,
				SizeLeft:   t.LeftBytes,
				Status:     RtorrentStatus(t),
			}
		}
		return out, nil
	}

	qb := QbittorrentFor(client)
	// Poll every category this client may have grabbed under; categoriesToPoll
	// returns both Category and CategoryAudiobook when the latter is set
	// (closes #700).
	out := make(map[string]LiveStatus)
	for _, cat := range CategoriesToPoll(client) {
		torrents, err := qb.GetTorrents(ctx, cat)
		if err != nil {
			return nil, err
		}
		for _, t := range torrents {
			out[strings.ToLower(t.Hash)] = LiveStatus{
				Percentage: fmt.Sprintf("%.1f", t.Progress*100),
				TimeLeft:   liveTimeLeft(int64(t.ETA), t.Progress >= 1),
				Speed:      bytesPerSecondToString(t.DLSpeed),
				Size:       t.Size,
				SizeLeft:   t.AmountLeft,
				Status:     t.State,
			}
		}
	}
	return out, nil
}

func megabytesStringToBytes(s string) int64 {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" {
		return 0
	}
	fields := strings.Fields(s)
	if len(fields) > 0 {
		s = fields[0]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return megabytesToBytes(v)
}

func megabytesToBytes(v float64) int64 {
	if v <= 0 {
		return 0
	}
	return int64(math.Round(v * 1024 * 1024))
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// etaInfinity is the value qBittorrent reports as its "no estimate" ETA
// (8640000 seconds, 100 days), which it sends for completed and stalled
// torrents. Anything at or above it is not a real estimate.
const etaInfinity = 8640000

// liveTimeLeft is etaToTimeLeft for a download that may already be complete:
// a finished download has no time left, whatever the client's ETA says.
func liveTimeLeft(etaSeconds int64, complete bool) string {
	if complete {
		return ""
	}
	return etaToTimeLeft(etaSeconds)
}

func etaToTimeLeft(etaSeconds int64) string {
	// Zero and negatives are the clients' "unknown" values (Transmission uses
	// -1 and -2); etaInfinity is qBittorrent's.
	if etaSeconds <= 0 || etaSeconds >= etaInfinity {
		return ""
	}
	h := etaSeconds / 3600
	m := (etaSeconds % 3600) / 60
	s := etaSeconds % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func bytesPerSecondToString(v int64) string {
	if v <= 0 {
		return ""
	}
	if v >= 1024*1024 {
		return fmt.Sprintf("%.1f MB/s", float64(v)/float64(1024*1024))
	}
	if v >= 1024 {
		return fmt.Sprintf("%.1f KB/s", float64(v)/1024)
	}
	return fmt.Sprintf("%d B/s", v)
}
