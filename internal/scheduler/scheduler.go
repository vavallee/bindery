// Package scheduler runs Bindery's periodic background jobs (wanted-book
// search, download-status polling, metadata refresh, library rescan) via
// robfig/cron.
package scheduler

import (
	"context"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/searchruns"
)

// Scheduler runs background jobs on configurable intervals.
type Scheduler struct {
	// appCtx is the process-lifecycle context: it is not tied to any single
	// HTTP request but is cancelled when the process shuts down. Background
	// jobs that should observe shutdown will derive from it (see #707). It is
	// never nil — New falls back to context.Background() when given a nil ctx.
	appCtx context.Context

	// bgWg tracks raw goroutines that are not managed by the cron scheduler
	// (e.g. the startup telemetry ping and stall re-search). Stop() waits for
	// all of them to finish after the cron scheduler drains, so they cannot
	// run against resources that have already been torn down.
	bgWg sync.WaitGroup

	// jobs records each job's interval and last clean run for the dashboard
	// health list (GET /system/health). The zero value is ready to use.
	jobs jobTracker

	cron     *cron.Cron
	scanner  *importer.Scanner
	searcher bookSearcher
	// debugLog receives the audit trail of every automatic search, for
	// GET /search/last-debug (#2154). Optional; nil records nothing.
	debugLog *indexer.DebugLog
	// searchRuns holds the pollable record of the searches a handler
	// registered (#3133). Nil leaves every run call inert.
	searchRuns *searchruns.Store
	meta       *metadata.Aggregator

	authors            *db.AuthorRepo
	books              *db.BookRepo
	indexers           *db.IndexerRepo
	downloads          *db.DownloadRepo
	clients            *db.DownloadClientRepo
	history            *db.HistoryRepo
	settings           *db.SettingsRepo
	blocklist          *db.BlocklistRepo
	delayProfiles      *db.DelayProfileRepo
	pending            *db.PendingReleaseRepo
	aliases            *db.AuthorAliasRepo     // optional; used for non-latin author matching
	profiles           *db.MetadataProfileRepo // optional; applies profile language filters to auto-grab
	qualityProfiles    *db.QualityProfileRepo  // optional; enforces the profile's allowed formats on auto-grab (#1693)
	editions           *db.EditionRepo         // optional; supplies the book ISBN the ranker's exact-match bonus needs (#1724)
	libraryContextWarn sync.Once
	series             *db.SeriesRepo       // optional; supplies the wanted book's series position to the relevance filter (#3268)
	calibreSyncer      CalibreSyncer        // optional; nil if Calibre is not configured
	recommender        RecommendationEngine // optional; generates recommendations
	// operatorUserID resolves the user the recommendation job writes under.
	// Optional; nil falls back to the historical hardcoded admin id (#1725).
	operatorUserID       func(context.Context) int64
	users                UserLister       // optional; the nightly recommendation job refreshes each account
	hcSyncer             HCListSyncer     // optional; syncs Hardcover import lists
	telemetry            TelemetryPinger  // optional; sends daily anonymous install ping
	logs                 *db.LogRepo      // optional; enables periodic log retention trim
	fileSizes            *db.BookFileRepo // optional; enables the book_files size backfill (#4216)
	notif                eventNotifier    // optional; fires EventGrabbed on auto-grab success (#849)
	backups              backupJob        // optional; takes the scheduled database backups (#4425)
	logRetainDays        int              // 0 = use default (14)
	downloadRetainDays   int              // 0 = never trim finished download rows
	downloadDir          string
	audiobookDownloadDir string
	// downloadHealth and downloadPathRemap back the periodic client-health
	// probe (#2029). nil store means the job is not registered.
	// downloadPathRemap is also the global remap automatic grabs send their
	// save path through (#2665) and rTorrent removals resolve data with.
	downloadHealth    *downloader.HealthStore
	downloadPathRemap string

	// metadataCooldown holds authors whose profile refresh failed for their
	// own reasons, until when they are passed over (#2595). In memory only.
	// upgradeSearched holds when each book last had an upgrade search, so a
	// book with no better release is not searched every sweep (#2420). In
	// memory, like metadataCooldown: a restart forgets it and costs one extra
	// search per eligible book.
	upgradeSearchedMu  sync.Mutex
	upgradeSearched    map[int64]time.Time
	metadataCooldownMu sync.Mutex
	metadataCooldown   map[int64]time.Time
	// indexerBackoff holds, per indexer, until when its releases are passed
	// over after a grab found it rate limiting or failing (#4111). In memory,
	// like the maps above: a restart forgets it and costs one more attempt.
	indexerBackoffMu sync.Mutex
	indexerBackoff   map[int64]time.Time
	// metadataBreakerTrips counts, per author, the tripped passes in a row it
	// was part of; see metadataRefreshBreakerTripsToCool.
	metadataBreakerTrips map[int64]breakerTrip
}

// scheduledWantedSearchConcurrency is how many wanted searches the scheduled
// sweep runs at once. A variable so tests can run the sweep one search at a
// time, which is the only setting where the order books reach the searcher in
// is the queue order.
var scheduledWantedSearchConcurrency = 2

// searchPaceInterval is the minimum gap between successive indexer-search
// launches in the scheduled wanted loop. Kept in sync with the api package's
// searchPaceInterval so every search fan-out (manual bulk, per-author, series
// fill, and this loop) throttles Prowlarr at the same rate (#1515).
//
// A var, not a const, only so tests can set it to 0; production never mutates it.
var searchPaceInterval = 3 * time.Second

// New creates a new scheduler.
//
// appCtx is the process-lifecycle context — a context that is not tied to any
// single HTTP request but is cancelled when the process shuts down. It is
// stored on the Scheduler so background jobs can later derive request-free,
// shutdown-aware contexts from it (see #707). A nil appCtx is tolerated and
// replaced with context.Background().
func New(
	appCtx context.Context,
	scanner *importer.Scanner,
	searcher *indexer.Searcher,
	meta *metadata.Aggregator,
	authors *db.AuthorRepo,
	books *db.BookRepo,
	indexers *db.IndexerRepo,
	downloads *db.DownloadRepo,
	clients *db.DownloadClientRepo,
	settings *db.SettingsRepo,
	blocklist *db.BlocklistRepo,
) *Scheduler {
	if appCtx == nil {
		appCtx = context.Background()
	}
	return &Scheduler{
		appCtx:    appCtx,
		cron:      cron.New(cron.WithSeconds(), cron.WithChain(cron.SkipIfStillRunning(cron.DefaultLogger))),
		scanner:   scanner,
		searcher:  searcher,
		meta:      meta,
		authors:   authors,
		books:     books,
		indexers:  indexers,
		downloads: downloads,
		clients:   clients,
		settings:  settings,
		blocklist: blocklist,
	}
}

// ctx returns the process-lifecycle context, falling back to
// context.Background() when appCtx was not set (e.g. in unit tests that
// construct a Scheduler literal directly rather than calling New).
func (s *Scheduler) ctx() context.Context {
	if s.appCtx != nil {
		return s.appCtx
	}
	return context.Background()
}

// notify is a nil-safe Send wrapper so the auto-grab path stays a one-liner.
func (s *Scheduler) notify(ctx context.Context, eventType string, payload map[string]interface{}) {
	if s.notif == nil {
		return
	}
	s.notif.Send(ctx, eventType, payload)
}
