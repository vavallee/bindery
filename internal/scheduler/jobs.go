package scheduler

import (
	"fmt"
	"log/slog"
	"strconv"
	"time"
)

// Start registers and runs all background jobs.
func (s *Scheduler) Start() {
	s.jobs.markStarted(time.Now())

	// Check downloads every 15 seconds so completed imports land quickly
	// after SABnzbd finishes post-processing (unrar/par-check). The actual
	// lag between "100%" and "imported" = SAB post-processing time +
	// up to 15s poll + file-move time.
	s.addJob("@every 15s", "check-downloads", func() {
		slog.Debug("job: check downloads")
		s.scanner.CheckDownloads(s.ctx())
	})

	// Stall detection runs every 5 minutes. Checking every 15s would be
	// noisy for a condition that changes slowly; 5 minutes is frequent
	// enough to act well within any reasonable stall timeout.
	s.addJob("@every 5m", "check-stalled", func() {
		slog.Debug("job: check stalled downloads")
		s.checkStalledDownloads(s.ctx())
	})

	// Re-probe download-client health every 15 minutes. Health was previously
	// only written at boot and on create/update/test, so a client that broke
	// after setup stayed green indefinitely (#2029). 15 minutes is frequent
	// enough that a broken mount is noticed within a download's lifetime, and
	// rare enough that it is not hammering remote clients. HealthStore.Set
	// edge-triggers the notification, so a persistent failure still notifies
	// once rather than every cycle.
	if s.downloadHealth != nil {
		s.addJob("@every 15m", "download-client-health", func() {
			slog.Debug("job: refresh download client health")
			s.refreshDownloadClientHealth(s.ctx())
		})
	}

	// Search for wanted books on a configurable interval (default 12h).
	// Read the setting once at Start() — a restart is required to apply changes.
	// resolveSearchInterval clamps to the same [1h, 168h] bounds the API
	// validator enforces, falling back to the default for out-of-range values.
	searchDuration := s.resolveSearchInterval()
	s.addJob(fmt.Sprintf("@every %s", searchDuration), "search-wanted", func() {
		slog.Info("job: search wanted books")
		s.searchWanted()
	})

	// Refresh author profiles a batch at a time, so each author is refreshed
	// about once every 24 hours without a nightly burst (#2595). See
	// metadata_refresh.go for the batch size and the staleness cursor.
	s.addJob("@every 1h", "refresh-metadata", func() {
		slog.Info("job: refresh metadata")
		s.refreshMetadata()
	})

	// Scan library on a configurable interval (default 6h). Read once at
	// Start(), so a restart applies a change, and clamped to the bounds the API
	// validator enforces (#3692).
	s.addJob(fmt.Sprintf("@every %s", s.resolveLibraryScanInterval()), "scan-library", func() {
		slog.Info("job: scan library")
		s.scanner.ScanLibrary(s.ctx())
	})

	// Sync Calibre library every 24 hours when a syncer is registered.
	if s.calibreSyncer != nil {
		s.addJob("@every 24h", "calibre-sync", func() {
			slog.Info("job: calibre library sync")
			s.calibreSyncer.RunSync(s.ctx())
		})
	}

	// Generate recommendations every 24 hours when the engine is registered.
	if s.recommender != nil {
		s.addJob("@every 24h", "recommendations", func() {
			slog.Info("job: generate recommendations")
			if s.settings != nil {
				if setting, _ := s.settings.Get(s.ctx(), "recommendations.enabled"); setting == nil || setting.Value != "true" {
					return
				}
			}
			ctx := s.ctx()
			for _, uid := range s.recommendationUserIDs(ctx) {
				// One account failing must not stop the others.
				if err := s.recommender.Run(ctx, uid); err != nil {
					slog.Error("recommendation engine failed", "userId", uid, "error", err)
				}
			}
		})
	}

	// Sync Hardcover import lists on a configurable interval (default 24h).
	// Read once at Start() like the search interval — a restart applies changes
	// — and clamped to the same [1h, 168h] bounds the API validator enforces
	// (#1848).
	if s.hcSyncer != nil {
		hcInterval := s.resolveHardcoverSyncInterval()
		s.addJob(fmt.Sprintf("@every %s", hcInterval), "hardcover-sync", func() {
			slog.Info("job: sync hardcover lists")
			if err := s.hcSyncer.Sync(s.ctx()); err != nil {
				slog.Error("hardcover list sync failed", "error", err)
			}
		})
	}

	// Send anonymous install ping every 24 hours.
	if s.telemetry != nil {
		s.addJob("@every 24h", "telemetry-ping", func() {
			s.telemetry.Ping(s.ctx())
		})
		// Also fire once on startup (non-blocking). Tracked so Stop() can
		// wait for it to finish before tearing down other resources.
		s.bgWg.Add(1)
		go func() {
			defer s.bgWg.Done()
			s.telemetry.Ping(s.ctx())
		}()
	}

	// Fill in book_files sizes (#4216): once at startup, then daily so a file
	// that was missing or on an unmounted share gets measured when it returns.
	// A pass with nothing unknown is one indexed query.
	if s.fileSizes != nil {
		s.addJob("@every 24h", "book-file-sizes", func() {
			s.backfillFileSizes(s.ctx())
		})
		s.bgWg.Add(1)
		go func() {
			defer s.bgWg.Done()
			s.backfillFileSizes(s.ctx())
		}()
	}

	// Scheduled database backups (#4425). The job ticks hourly, and once at
	// startup so an install that restarts often still gets them; whether a
	// backup is due is decided from the settings and the files on disk.
	if s.backups != nil {
		s.addJob("@every 1h", "scheduled-backup", func() {
			s.backups.Run(s.ctx())
		})
		s.bgWg.Add(1)
		go func() {
			defer s.bgWg.Done()
			s.backups.Run(s.ctx())
		}()
	}

	// Trim old log entries once per day.
	if s.logs != nil {
		defaultRetainDays := s.logRetainDays
		if defaultRetainDays <= 0 {
			defaultRetainDays = 14
		}
		s.addJob("@every 24h", "log-trim", func() {
			slog.Debug("job: trim log entries")
			retainDays := defaultRetainDays
			// Prefer the DB setting when available so UI changes take effect without restart.
			if s.settings != nil {
				if v, _ := s.settings.Get(s.ctx(), "log.retention_days"); v != nil {
					if n, err := strconv.Atoi(v.Value); err == nil && n > 0 {
						retainDays = n
					}
				}
			}
			cutoff := time.Now().UTC().Add(-time.Duration(retainDays) * 24 * time.Hour)
			if err := s.logs.Trim(s.ctx(), cutoff); err != nil {
				slog.Warn("log trim failed", "error", err)
			}
		})
	}

	// Trim finished download rows (imported or failed, past the retention
	// window) four times a day rather than once: a daily timer restarts from
	// zero on every process start, so an install that restarts more often than
	// that would never reach it. A pass with nothing to trim is one indexed
	// query. Not registered when retention is off (BINDERY_DOWNLOAD_RETENTION_DAYS=0).
	if s.downloads != nil && s.downloadRetainDays > 0 {
		s.addJob("@every 6h", "download-trim", func() {
			slog.Debug("job: trim finished downloads")
			s.trimFinishedDownloads(s.ctx())
		})
	}

	s.cron.Start()
	slog.Info("scheduler started", "jobs", len(s.cron.Entries()))
}

// Stop gracefully stops the scheduler.
// It waits for the cron scheduler's in-flight jobs to complete and then waits
// for any background goroutines tracked by bgWg (startup telemetry ping, stall
// re-search) to finish before returning.
func (s *Scheduler) Stop() {
	ctx := s.cron.Stop()
	<-ctx.Done()
	// Drain goroutines that were launched outside the cron scheduler.
	s.bgWg.Wait()
	slog.Info("scheduler stopped")
}
