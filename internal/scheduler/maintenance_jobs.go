package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/downloader"
)

// refreshDownloadClientHealth re-probes every enabled download client.
//
// Health used to be written only when a client was created, updated, or
// explicitly tested, so a client that was healthy at setup and broke afterwards
// (a seedbox remount, a rotated password, a container that moved) stayed green
// until somebody pressed Test on a hunch. The information was always available;
// nothing was asking for it.
func (s *Scheduler) refreshDownloadClientHealth(ctx context.Context) {
	if s.downloadHealth == nil || s.clients == nil {
		return
	}
	clients, err := s.clients.List(ctx)
	if err != nil {
		slog.Warn("failed to list download clients for health refresh", "error", err)
		return
	}
	downloader.RefreshDownloadClientHealthAsync(ctx, nil, s.downloadHealth, clients,
		s.downloadDir, s.audiobookDownloadDir, s.downloadPathRemap)
}

// recommendationUserIDs returns the accounts the nightly job refreshes: the
// operator first (the same identity a manual refresh from an install-level
// credential uses, #1725; falls back to user 1), then every admin and user
// account. Requesters are left out because they cannot open Discover.
func (s *Scheduler) recommendationUserIDs(ctx context.Context) []int64 {
	op := int64(1)
	if s.operatorUserID != nil {
		if resolved := s.operatorUserID(ctx); resolved != 0 {
			op = resolved
		}
	}
	ids := []int64{op}
	if s.users == nil {
		return ids
	}
	users, err := s.users.List(ctx)
	if err != nil {
		slog.Error("recommendation job: list users failed, refreshing the operator only", "error", err)
		return ids
	}
	for _, u := range users {
		if u.ID == op || u.Role == auth.RoleRequester {
			continue
		}
		ids = append(ids, u.ID)
	}
	return ids
}

// downloadTrimBatch and downloadTrimPause shape the retention delete: small
// batches with a pause between them, so the single database connection is
// handed back to request handlers and the 15 second download poll between
// batches instead of being held for one large delete.
const (
	downloadTrimBatch = 500
	downloadTrimPause = 250 * time.Millisecond
)

// trimFinishedDownloads deletes imported and failed download rows older than
// the retention window. See db.DownloadRepo.TrimTerminal for what it keeps.
// A zero or negative window, or no downloads store, does nothing.
func (s *Scheduler) trimFinishedDownloads(ctx context.Context) {
	if s.downloads == nil || s.downloadRetainDays <= 0 {
		return
	}
	cutoff := time.Now().UTC().Add(-time.Duration(s.downloadRetainDays) * 24 * time.Hour)
	n, err := s.downloads.TrimTerminal(ctx, cutoff, downloadTrimBatch, downloadTrimPause)
	if err != nil {
		slog.Warn("download retention trim failed", "removed_before_error", n, "error", err)
		return
	}
	if n > 0 {
		slog.Info("trimmed finished download rows", "removed", n, "older_than_days", s.downloadRetainDays)
	}
}

// backfillFileSizes runs one BackfillSizes pass and logs the outcome. It is
// bounded and cancellable (see BookFileRepo.BackfillSizes); a missing file is
// skipped, not an error.
func (s *Scheduler) backfillFileSizes(ctx context.Context) {
	if s.fileSizes == nil {
		return
	}
	res, err := s.fileSizes.BackfillSizes(ctx)
	if err != nil {
		slog.Warn("book file size backfill stopped", "error", err,
			"examined", res.Examined, "updated", res.Updated)
		return
	}
	if res.Examined > 0 {
		slog.Info("book file size backfill", "examined", res.Examined, "updated", res.Updated, "skipped", res.Skipped)
	}
}
