package api

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/models"
)

type arrQueueResponse struct {
	Page          int              `json:"page,omitempty"`
	PageSize      int              `json:"pageSize,omitempty"`
	SortKey       string           `json:"sortKey,omitempty"`
	SortDirection string           `json:"sortDirection,omitempty"`
	TotalRecords  int              `json:"totalRecords"`
	Records       []arrQueueRecord `json:"records"`
}

type arrQueueRecord struct {
	ID                    int64  `json:"id"`
	BookID                int64  `json:"bookId"`
	Title                 string `json:"title"`
	Status                string `json:"status"`
	TrackedDownloadStatus string `json:"trackedDownloadStatus"`
	Size                  int64  `json:"size"`
	SizeLeft              int64  `json:"sizeleft"`
	DownloadClient        string `json:"downloadClient"`
	DownloadID            string `json:"downloadId"`
	Protocol              string `json:"protocol"`
}

// ListArrCompatible exposes a small Sonarr/Radarr-style queue payload for
// external tools such as Harpoon. The existing /api/v1/queue UI shape remains
// unchanged.
func (h *QueueHandler) ListArrCompatible(w http.ResponseWriter, r *http.Request) {
	enriched, _, err := h.enrichedQueueItems(r.Context())
	if err != nil {
		writeServerError(w, r, err)
		return
	}

	records := make([]arrQueueRecord, 0, len(enriched))
	for _, item := range enriched {
		if !includeArrQueueItem(item) {
			continue
		}
		bookID := int64(0)
		if item.Download.BookID != nil {
			bookID = *item.Download.BookID
		}
		records = append(records, arrQueueRecord{
			ID:                    item.Download.ID,
			BookID:                bookID,
			Title:                 item.Download.Title,
			Status:                string(item.Download.Status),
			TrackedDownloadStatus: trackedDownloadStatus(item),
			Size:                  queueItemSize(item),
			SizeLeft:              queueItemSizeLeft(item),
			DownloadClient:        item.ClientName,
			DownloadID:            item.RemoteID,
			Protocol:              item.Download.Protocol,
		})
	}

	opts := parseArrQueueOptions(r)
	sortArrQueueRecords(records, opts.sortKey, opts.sortDirection)
	total := len(records)
	records = paginateArrQueueRecords(records, opts.page, opts.pageSize)

	resp := arrQueueResponse{
		TotalRecords: total,
		Records:      records,
	}
	if opts.pageSize > 0 {
		resp.Page = opts.page
		resp.PageSize = opts.pageSize
	}
	if opts.sortKey != "" {
		resp.SortKey = opts.sortKey
		resp.SortDirection = opts.sortDirection
	}

	writeJSON(w, http.StatusOK, resp)
}

type arrQueueOptions struct {
	page          int
	pageSize      int
	sortKey       string
	sortDirection string
}

func parseArrQueueOptions(r *http.Request) arrQueueOptions {
	q := r.URL.Query()
	opts := arrQueueOptions{
		page:          1,
		sortKey:       strings.TrimSpace(q.Get("sortKey")),
		sortDirection: strings.ToLower(strings.TrimSpace(q.Get("sortDirection"))),
	}
	if opts.sortDirection != "descending" && opts.sortDirection != "desc" {
		opts.sortDirection = "ascending"
	}
	if page, err := strconv.Atoi(q.Get("page")); err == nil && page > 0 {
		opts.page = page
	}
	if pageSize, err := strconv.Atoi(q.Get("pageSize")); err == nil && pageSize > 0 {
		opts.pageSize = pageSize
	}
	return opts
}

func sortArrQueueRecords(records []arrQueueRecord, sortKey, sortDirection string) {
	sortKey = strings.ToLower(sortKey)
	if sortKey == "" {
		return
	}
	desc := sortDirection == "descending" || sortDirection == "desc"
	less := func(i, j int) bool {
		a, b := records[i], records[j]
		switch sortKey {
		case "id":
			return a.ID < b.ID
		case "title":
			return strings.ToLower(a.Title) < strings.ToLower(b.Title)
		case "status":
			return a.Status < b.Status
		case "size":
			return a.Size < b.Size
		case "sizeleft":
			return a.SizeLeft < b.SizeLeft
		case "downloadclient":
			return strings.ToLower(a.DownloadClient) < strings.ToLower(b.DownloadClient)
		case "protocol":
			return a.Protocol < b.Protocol
		default:
			return false
		}
	}
	sort.SliceStable(records, func(i, j int) bool {
		if desc {
			return less(j, i)
		}
		return less(i, j)
	})
}

func paginateArrQueueRecords(records []arrQueueRecord, page, pageSize int) []arrQueueRecord {
	if pageSize <= 0 {
		return records
	}
	if page <= 0 {
		page = 1
	}
	if len(records) == 0 {
		return []arrQueueRecord{}
	}
	if page > 1 && page-1 > (len(records)-1)/pageSize {
		return []arrQueueRecord{}
	}
	start := (page - 1) * pageSize
	end := len(records)
	if pageSize < len(records)-start {
		end = start + pageSize
	}
	return records[start:end]
}

func storedDownloadID(d models.Download) string {
	if d.TorrentID != nil && *d.TorrentID != "" {
		return strings.ToLower(*d.TorrentID)
	}
	if d.SABnzbdNzoID != nil && *d.SABnzbdNzoID != "" {
		return *d.SABnzbdNzoID
	}
	return ""
}

func includeArrQueueItem(item enrichedQueueItem) bool {
	return item.Download.Status != models.StateImported
}

func trackedDownloadStatus(item enrichedQueueItem) string {
	if item.Download.ErrorMessage != "" || downloader.LiveStatusIsError(item.Live.Status) {
		return "error"
	}
	switch item.Download.Status {
	case models.StateFailed, models.StateImportFailed, models.StateImportBlocked:
		return "error"
	}
	if item.PollFailed {
		return "warning"
	}
	return "ok"
}

func queueItemSize(item enrichedQueueItem) int64 {
	if item.HasLive && item.Live.Size > 0 {
		return item.Live.Size
	}
	return item.Download.Size
}

func queueItemSizeLeft(item enrichedQueueItem) int64 {
	if item.HasLive {
		if item.Live.SizeLeft > 0 {
			return item.Live.SizeLeft
		}
		if item.Live.Size > 0 {
			return 0
		}
		if left, ok := sizeLeftFromPercentage(item.Download.Size, item.Live.Percentage); ok {
			return left
		}
	}

	switch item.Download.Status {
	case models.StateCompleted, models.StateImportPending, models.StateImporting,
		models.StateImported, models.StateFailed, models.StateImportFailed,
		models.StateImportBlocked, models.StateImportExternal, models.StateImportHeld:
		return 0
	default:
		return item.Download.Size
	}
}

func sizeLeftFromPercentage(size int64, percentage string) (int64, bool) {
	if size <= 0 {
		return 0, false
	}
	percentage = strings.TrimSpace(strings.TrimSuffix(percentage, "%"))
	if percentage == "" {
		return 0, false
	}
	pct, err := strconv.ParseFloat(percentage, 64)
	if err != nil {
		return 0, false
	}
	if pct <= 0 {
		return size, true
	}
	if pct >= 100 {
		return 0, true
	}
	left := int64(math.Round(float64(size) * (100 - pct) / 100))
	if left < 0 {
		return 0, true
	}
	if left > size {
		return size, true
	}
	return left, true
}
