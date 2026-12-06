// Package scheduler runs Bindery's periodic background jobs (wanted-book
// search, download-status polling, metadata refresh, library rescan) via
// robfig/cron.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/decision"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/metrics"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/searchruns"
)

// CalibreSyncer is the narrow interface the scheduler calls to trigger a
// Calibre library import. Implemented by *calibre.Importer; the interface
// keeps the scheduler package free of a direct import of the calibre package.
type CalibreSyncer interface {
	RunSync(ctx context.Context)
}

// CalibreDeliverer runs one pass of the Calibre delivery queue (#2832).
// Implemented by *calibre.Deliverer. A pass returns at once when another is
// already running, so the tick and an import's kick never overlap.
type CalibreDeliverer interface {
	RunDeliveries(ctx context.Context)
}

// bookSearcher is the narrow interface the scheduler uses for indexer
// searches. *indexer.Searcher satisfies it; the interface keeps the scheduler
// testable without real network calls.
type bookSearcher interface {
	SearchBook(ctx context.Context, indexers []models.Indexer, c indexer.MatchCriteria) []newznab.SearchResult
}

// outcomeSearcher is the optional capability of reporting what each indexer
// did, not just what came back (#1936). *indexer.Searcher implements it; the
// scheduler falls back to plain SearchBook when it is absent, which keeps every
// stub that only implements Searcher working.
//
// Same optional-interface shape as librarySnapshotter in internal/api/helpers.go.
type outcomeSearcher interface {
	SearchBookWithOutcomes(ctx context.Context, indexers []models.Indexer, c indexer.MatchCriteria) ([]newznab.SearchResult, []indexer.IndexerDebug)
}

// debugSearcher is the optional capability of returning the whole audit
// trail the interactive search panel shows. The scheduler asks for it only
// when it has a DebugLog to record into, so GET /search/last-debug can show
// an automatic search too (#2154). SearchBookWithOutcomes is a projection of
// the same call, so asking for the trail costs nothing extra.
type debugSearcher interface {
	SearchBookWithDebug(ctx context.Context, indexers []models.Indexer, c indexer.MatchCriteria) ([]newznab.SearchResult, *indexer.SearchDebug)
}

// searchBookWithOutcomes runs the search, reporting per-indexer outcomes when
// the searcher can supply them, and the full audit trail when there is a
// debug log to record it in.
func (s *Scheduler) searchBookWithOutcomes(ctx context.Context, idxs []models.Indexer, crit indexer.MatchCriteria) ([]newznab.SearchResult, []indexer.IndexerDebug, *indexer.SearchDebug) {
	if ds, ok := s.searcher.(debugSearcher); ok && s.debugLog != nil {
		results, dbg := ds.SearchBookWithDebug(ctx, idxs, crit)
		if dbg == nil {
			return results, nil, nil
		}
		// Dropped releases are for the interactive search's "filtered"
		// section (#2334); an automatic search never acts on them, and the
		// debug log should not hold their raw URLs.
		dbg.Dropped = nil
		return results, dbg.Indexers, dbg
	}
	if os, ok := s.searcher.(outcomeSearcher); ok {
		results, outcomes := os.SearchBookWithOutcomes(ctx, idxs, crit)
		return results, outcomes, nil
	}
	return s.searcher.SearchBook(ctx, idxs, crit), nil, nil
}

// RecommendationEngine is the narrow interface the scheduler calls to
// regenerate recommendations. *recommender.Engine satisfies it.
type RecommendationEngine interface {
	Run(ctx context.Context, userID int64) error
}

// HCListSyncer is the interface the scheduler calls to sync Hardcover import
// lists. Implemented by *hardcoverlistsyncer.ListSyncer.
type HCListSyncer interface {
	Sync(ctx context.Context) error
}

// TelemetryPinger is the interface the scheduler calls to send the daily
// anonymous install ping. Implemented by *telemetry.Client.
type TelemetryPinger interface {
	Ping(ctx context.Context)
}

// eventNotifier publishes a webhook event for a downstream notification
// target (Discord/ntfy/etc.). Narrow shape of *notifier.Notifier so tests can
// spy on auto-grab Send calls without standing up an HTTP fixture (issue #849).
type eventNotifier interface {
	Send(ctx context.Context, eventType string, payload map[string]interface{})
}

// Event-type strings. Kept in sync with internal/notifier.Event* — declared
// here to avoid having the scheduler import notifier just for two string
// constants (and to keep the eventNotifier interface untied to the real type).
const (
	notifierEventGrabbed        = "grabbed"
	notifierEventDownloadFailed = "downloadFailed"
)

// defaultSearchInterval is the fallback wanted-book search cadence used when
// the "search.interval" DB setting is absent or invalid. Typed as a
// time.Duration (not a string) so the unset-path default and the
// invalid-value fallback can never diverge — both derive from this constant.
const defaultSearchInterval = 12 * time.Hour

// minSearchInterval and maxSearchInterval mirror the bounds the API validator
// enforces for the "search.interval" setting (see
// internal/api/settings_handler.go::validateSettingValue, SettingSearchInterval
// case). A value can still reach the DB out-of-band (e.g. direct DB edit) past
// the API, so the scheduler re-checks the same bounds and falls back to the
// default rather than honouring an absurd cadence.
const (
	minSearchInterval = time.Hour
	maxSearchInterval = 168 * time.Hour
)

// defaultHardcoverSyncInterval is the fallback Hardcover import-list sync
// cadence used when the "hardcover.sync_interval" DB setting is absent or
// invalid. 24h is the literal the job was registered with before the setting
// existed (#1848), so an install that never touches the setting keeps its
// previous behaviour.
const defaultHardcoverSyncInterval = 24 * time.Hour

// minHardcoverSyncInterval and maxHardcoverSyncInterval mirror the bounds the
// API validator enforces for "hardcover.sync_interval" (see
// internal/api/settings_handler.go::validateSettingValue,
// SettingHardcoverSyncInterval case) — the same [1h, 168h] window as the
// wanted-book search interval, re-checked here for values that reached the DB
// out-of-band.
const (
	minHardcoverSyncInterval = time.Hour
	maxHardcoverSyncInterval = 168 * time.Hour
)

// defaultLibraryScanInterval is the fallback library scan cadence used when the
// "library.scan_interval" DB setting is absent or invalid. 6h is the literal the
// scan-library job was registered with before the setting existed (#3692), so an
// install that never touches the setting keeps its previous behaviour.
const defaultLibraryScanInterval = 6 * time.Hour

// minLibraryScanInterval and maxLibraryScanInterval mirror the bounds the API
// validator enforces for "library.scan_interval" (see
// internal/api/settings_handler.go::validateSettingValue,
// SettingLibraryScanInterval case), re-checked here for values that reached the
// DB out-of-band. The floor is 15m: a scan walks every library root, and the
// cron chain skips a run while the previous one is still going, so a faster
// setting would only keep a big library permanently scanning.
const (
	minLibraryScanInterval = 15 * time.Minute
	maxLibraryScanInterval = 168 * time.Hour
)

// resolveLibraryScanInterval reads the "library.scan_interval" DB setting and
// returns the library scan cadence, with the same unset/invalid/out-of-bounds
// fallback rules as resolveSearchInterval (#3692).
func (s *Scheduler) resolveLibraryScanInterval() time.Duration {
	return s.resolveInterval("library.scan_interval", defaultLibraryScanInterval, minLibraryScanInterval, maxLibraryScanInterval)
}

// resolveSearchInterval reads the "search.interval" DB setting and returns the
// wanted-book search cadence. It falls back to defaultSearchInterval (logging a
// WARN) when the setting is unset/empty, unparseable, or outside the
// [minSearchInterval, maxSearchInterval] bounds enforced by the API validator.
func (s *Scheduler) resolveSearchInterval() time.Duration {
	return s.resolveInterval("search.interval", defaultSearchInterval, minSearchInterval, maxSearchInterval)
}

// resolveHardcoverSyncInterval reads the "hardcover.sync_interval" DB setting
// and returns the Hardcover import-list sync cadence, with the same
// unset/invalid/out-of-bounds fallback rules as resolveSearchInterval (#1848).
func (s *Scheduler) resolveHardcoverSyncInterval() time.Duration {
	return s.resolveInterval("hardcover.sync_interval", defaultHardcoverSyncInterval, minHardcoverSyncInterval, maxHardcoverSyncInterval)
}

// resolveInterval is the shared body behind every DB-backed cron cadence: read
// key, fall back to def when unset/empty/unparseable, and clamp to [min, max]
// by falling back rather than honouring an absurd cadence. Kept in one place so
// a new interval setting can never drift from the established semantics.
func (s *Scheduler) resolveInterval(key string, def, minInterval, maxInterval time.Duration) time.Duration {
	if s.settings == nil {
		return def
	}
	v, _ := s.settings.Get(s.ctx(), key)
	if v == nil || v.Value == "" {
		return def
	}
	d, err := time.ParseDuration(v.Value)
	if err != nil || d < minInterval || d > maxInterval {
		slog.Warn("scheduler: invalid interval setting, falling back to default",
			"setting", key, "value", v.Value, "default", def)
		return def
	}
	return d
}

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

const scheduledWantedSearchConcurrency = 2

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

// WithDelayProfiles attaches the delay profile repo used when evaluating releases.
// Must be called before Start.
func (s *Scheduler) WithDelayProfiles(dp *db.DelayProfileRepo) {
	s.delayProfiles = dp
}

// WithQualityProfiles attaches the quality profile repo so an author's
// "allowed formats" list is enforced on automatic grabs (#1693). Must be
// called before Start. Leaving it unset keeps the pre-#1693 behaviour of no
// format filtering.
func (s *Scheduler) WithQualityProfiles(qp *db.QualityProfileRepo) {
	s.qualityProfiles = qp
}

// WithPendingReleases attaches the pending releases repo so delay-rejected
// results are stored for re-evaluation. Must be called before Start.
func (s *Scheduler) WithPendingReleases(pr *db.PendingReleaseRepo) {
	s.pending = pr
}

// WithHistory attaches a HistoryRepo so stall events can be recorded.
// Must be called before Start.
func (s *Scheduler) WithHistory(h *db.HistoryRepo) {
	s.history = h
}

// WithAliases attaches the author alias repo used to populate AuthorAliases
// in MatchCriteria for non-latin author name matching. Must be called before Start.
func (s *Scheduler) WithAliases(aliases *db.AuthorAliasRepo) {
	s.aliases = aliases
}

// WithSeries attaches the series repo so auto-grab can give the relevance
// filter the wanted book's position in its series (#3268). Optional: without
// it the filter judges a numbered release on the release name alone. Must be
// called before Start.
func (s *Scheduler) WithSeries(series *db.SeriesRepo) {
	s.series = series
}

// WithMetadataProfiles attaches the metadata profile repo so auto-grab can
// apply the author's allowed-languages set to search results — previously
// only the interactive search honoured it (Discussion #1572). Must be called
// before Start.
func (s *Scheduler) WithMetadataProfiles(profiles *db.MetadataProfileRepo) {
	s.profiles = profiles
}

// WithEditions attaches the edition repo so auto-grab can populate
// MatchCriteria.ISBN from the book's editions (#1724). Must be called
// before Start.
func (s *Scheduler) WithEditions(editions *db.EditionRepo) {
	s.editions = editions
}

// WithDownloadClientHealth attaches the health store and the global path remap
// so client health can be re-probed on a schedule (#2029). Without it the
// periodic job is not registered and health stays what it was at boot. The
// remap is also what automatic grabs and rTorrent removals fall back to.
func (s *Scheduler) WithDownloadClientHealth(store *downloader.HealthStore, globalRemap string) {
	s.downloadHealth = store
	s.downloadPathRemap = globalRemap
}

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

// WithStoragePaths attaches the process-level download roots used when sending
// torrent clients an explicit save path.
func (s *Scheduler) WithStoragePaths(downloadDir, audiobookDownloadDir string) {
	s.downloadDir = downloadDir
	s.audiobookDownloadDir = audiobookDownloadDir
}

// WithCalibreSyncer registers a CalibreSyncer that the scheduler will call
// every 24 hours when Calibre is configured. Must be called before Start.
func (s *Scheduler) WithCalibreSyncer(syncer CalibreSyncer) {
	s.calibreSyncer = syncer
}

// WithCalibreDeliverer registers the Calibre delivery job, every minute
// under the name calibre-deliver. A pass with Calibre off, an empty queue or
// an unreachable Calibre does nothing, so the short interval costs one local
// query when idle. It is what delivers a book imported while Calibre was
// closed once Calibre is back. A nil deliverer registers nothing.
func (s *Scheduler) WithCalibreDeliverer(d CalibreDeliverer) {
	if d == nil {
		return
	}
	s.addJob("@every 1m", "calibre-deliver", func() {
		d.RunDeliveries(s.ctx())
	})
}

// WithRecommender registers a recommendation engine that runs every 24 hours.
// Must be called before Start.
func (s *Scheduler) WithRecommender(engine RecommendationEngine) {
	s.recommender = engine
}

// WithSearchDebugLog shares the log behind GET /search/last-debug, so the
// automatic searches the scheduler runs (scheduled, bulk, series fill and the
// rest) are recorded there next to the interactive ones (#2154).
func (s *Scheduler) WithSearchDebugLog(l *indexer.DebugLog) {
	s.debugLog = l
}

// WithSearchRuns shares the store behind GET /search/runs/{id}. A handler
// registers a run and passes its id in the context; SearchAndGrabBook moves it
// to running and finishes it with the outcome the completion log line carries
// (#3133).
func (s *Scheduler) WithSearchRuns(store *searchruns.Store) {
	s.searchRuns = store
}

// WithOperatorUserID supplies the identity the recommendation job attributes
// its batch to. It must agree with the id the auth layer stamps on
// install-authenticated requests, or a manual refresh and the nightly job
// write to different users and dismissals never suppress anything (#1725).
func (s *Scheduler) WithOperatorUserID(fn func(context.Context) int64) {
	s.operatorUserID = fn
}

// UserLister lists the accounts the nightly recommendation job refreshes.
// *db.UserRepo satisfies it.
type UserLister interface {
	List(ctx context.Context) ([]db.User, error)
}

// WithUsers registers the user list the nightly recommendation job walks, so
// every account that can open Discover gets a fresh list, not only the
// operator. Without it the job refreshes the operator alone.
func (s *Scheduler) WithUsers(u UserLister) {
	s.users = u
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

// WithHardcoverSyncer registers a Hardcover list syncer that runs every 24
// hours to import books from the user's Hardcover reading lists.
func (s *Scheduler) WithHardcoverSyncer(syncer HCListSyncer) {
	s.hcSyncer = syncer
}

// WithTelemetry registers the telemetry client for the daily anonymous ping.
// Must be called before Start.
func (s *Scheduler) WithTelemetry(p TelemetryPinger) {
	s.telemetry = p
}

// WithLogRepo registers a log repository for the daily retention trim job.
// retainDays controls how many days of log entries to keep; 0 uses the
// default (14). Must be called before Start.
func (s *Scheduler) WithLogRepo(logs *db.LogRepo, retainDays int) {
	s.logs = logs
	s.logRetainDays = retainDays
}

// WithDownloadRetention sets how many days a finished (imported or failed)
// download row is kept before the retention job deletes it. 0, the zero value,
// registers no job and keeps every row. Must be called before Start.
func (s *Scheduler) WithDownloadRetention(days int) {
	s.downloadRetainDays = days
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

// WithBookFileSizes enables the size backfill: a pass at startup and then
// daily that stats book_files rows whose size is still unknown (#4216).
func (s *Scheduler) WithBookFileSizes(r *db.BookFileRepo) {
	s.fileSizes = r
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

// WithNotifier attaches a webhook event notifier so auto-grab successes
// publish EventGrabbed (issue #849). Manual grabs from the queue page already
// fire via QueueHandler; without this wiring the auto-grab path (wanted-scan,
// on-add hook, bulk grab, recommendation grab, series grab) was silent.
func (s *Scheduler) WithNotifier(n eventNotifier) {
	s.notif = n
}

// notify is a nil-safe Send wrapper so the auto-grab path stays a one-liner.
func (s *Scheduler) notify(ctx context.Context, eventType string, payload map[string]interface{}) {
	if s.notif == nil {
		return
	}
	s.notif.Send(ctx, eventType, payload)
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

// runJob wraps a cron callback so each invocation is recorded via the
// metrics package — duration, completion count, and panic count. Jobs that
// panic are recovered here so a single buggy job doesn't tear down the
// scheduler goroutine; the panic is logged and counted with result="panic".
func runJob(name string, fn func()) func() {
	return runTrackedJob(name, fn, nil)
}

// runTrackedJob is runJob that also hands a clean run's completion time to
// onSuccess, for the in memory last success map the health list reads. A
// panicking run does not call it, the same rule as the gauge.
func runTrackedJob(name string, fn func(), onSuccess func(name string, at time.Time)) func() {
	return func() {
		start := time.Now()
		result := "ok"
		defer func() {
			if r := recover(); r != nil {
				result = "panic"
				slog.Error("scheduler job panicked", "job", name, "panic", r)
			}
			metrics.ObserveSchedulerRun(name, result, time.Since(start))
			if result == "ok" && onSuccess != nil {
				onSuccess(name, time.Now())
			}
		}()
		fn()
	}
}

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

// SearchAndGrabBook performs an immediate indexer search for a wanted book and
// auto-grabs the top result. For dual-format books (media_type='both') it fires
// independent searches for whichever formats still lack a file on disk.
// It is the same logic the 12-hour wanted-scan uses, promoted so on-add and
// status-transition hooks can trigger a search without waiting for the next run.
//
// When ctx carries a run id (searchruns.WithRunID), the run is marked running
// here and finished on the way out, whatever path the search takes. A caller
// with no run id registers nothing: nobody holds an id to poll it by, and a
// background sweep would push the runs people are polling out of the bounded
// store.
//
// A search that reached an indexer stamps the book as searched, the same stamp
// the wanted sweep writes, so the sweep does not open its next run by repeating
// a search an add or a Search button just made (see noteAutoSearched).
func (s *Scheduler) SearchAndGrabBook(ctx context.Context, book models.Book) {
	if runID := searchruns.RunIDFrom(ctx); runID != "" {
		s.searchRuns.Running(runID)
		defer s.searchRuns.Finish(runID)
	}
	// A format that already has a download in flight (including one handed to
	// an external importer that no scan has reconciled yet) is not searched
	// again, the same filter the wanted sweep applies. Without it a second
	// click on Search or Monitor grabbed a different release for the format
	// (#4257). An explicit grab from the release list does not come through
	// here and still overrides.
	formats, skip := formatsNotInFlight(&book, s.inFlightFormatsByBook(ctx)[book.ID])
	if len(formats) == 0 && len(neededFormats(&book)) > 0 {
		slog.Info("search skipped: "+skip, "book_id", book.ID, "title", book.Title)
		s.searchRuns.Record(searchruns.RunIDFrom(ctx), searchruns.Result{Outcome: OutcomeInFlight})
		return
	}
	if s.searchAndGrabFormats(ctx, book, formats, nil) {
		s.noteAutoSearched(ctx, book)
	}
}

// noteAutoSearched stamps the book with the time an automatic search for it
// last reached an indexer (books.last_auto_search_at, migration 139). The
// wanted sweep orders its queue by that stamp, never searched first and then
// least recently searched, which is what lets a sweep that an indexer's daily
// query cap or a restart ended early carry on from where it stopped. Before the
// stamp existed every sweep started from the head of the title order, so a
// capped sweep searched the same head every run and never reached the rest.
//
// What stamps: the sweep, and every other search and grab through
// SearchAndGrabBook (a book being added, the Search buttons, series fill, the
// stalled download re-search), because each runs the search the sweep would.
// What does not: the interactive release list, which grabs nothing; the
// upgrade branch, whose books are not on the wanted list and which keeps its
// own cooldown; and any search no indexer was asked for (see
// searchAndGrabFormats). A failed write costs the book one early repeat and
// is only logged.
func (s *Scheduler) noteAutoSearched(ctx context.Context, book models.Book) {
	if s.books == nil || book.ID == 0 {
		return
	}
	if err := s.books.MarkAutoSearched(ctx, book.ID, time.Now()); err != nil {
		slog.Warn("failed to record the automatic search time; the book keeps its place in the wanted queue",
			"book_id", book.ID, "error", err)
	}
}

// OutcomeInFlight is the search run outcome for a book skipped because every
// format it needs already has a download in flight, such as a hand-off to an
// external importer that no library scan has reconciled yet.
const OutcomeInFlight = "download in flight"

// neededFormats returns the media types a book still wants and does not have
// on disk, ebook first. It is the whole-book answer; the wanted sweep narrows
// it further by removing formats that already have a grab in flight (#2365).
func neededFormats(book *models.Book) []string {
	formats := make([]string, 0, 2)
	if book.NeedsEbook() {
		formats = append(formats, models.MediaTypeEbook)
	}
	if book.NeedsAudiobook() {
		formats = append(formats, models.MediaTypeAudiobook)
	}
	return formats
}

// searchAndGrabFormats runs the search for an explicit list of media types.
// SearchAndGrabBook passes everything the book needs; the wanted sweep passes
// only the formats that are not already being downloaded.
// The sweep snapshot is threaded through as well: sweep is nil for every
// one-off caller, which makes each invariant load happen lazily exactly as it
// used to (#2370).
//
// It reports whether the book was searched: true when the search for at least
// one of the formats reached at least one indexer. False means the book is
// owed a search and keeps its place at the front of the wanted queue: nothing
// was dispatched (no formats, auto-grab off, an unmonitored author), every
// indexer was skipped for every format (disabled, cooling down, or at its
// daily query cap, including a cap that ran out part way through a search),
// or the context ended under the search. A search that reached an indexer and
// found nothing, or got an error back, counts as searched.
//
// One format is enough, not all of them: a book left at the front after one of
// its formats was searched has that search repeated at the start of the next
// sweep. The cost is at the edge of a cap, where a book wanted in both formats
// whose second search was refused waits a full rotation for it.
func (s *Scheduler) searchAndGrabFormats(ctx context.Context, book models.Book, formats []string, sweep *sweepContext) bool {
	runID := searchruns.RunIDFrom(ctx)
	if len(formats) == 0 {
		s.searchRuns.Record(runID, searchruns.Result{Outcome: searchruns.OutcomeNotSearched})
		return false
	}
	// The global auto-grab kill switch is enforced here, at the single point
	// where a grab is actually dispatched, rather than at each caller (#2256).
	// Every caller reaches a download through this function, so a new dispatch
	// site inherits the switch instead of having to know the rule exists.
	// Callers keep marking books wanted and monitored; only the grab stops.
	if !s.autoGrabEnabled(ctx) {
		slog.Info("auto-grab disabled globally, skipping search",
			"book_id", book.ID, "title", book.Title)
		s.searchRuns.Record(runID, searchruns.Result{Outcome: "auto-grab disabled"})
		return false
	}
	// An unmonitored author's books are never grabbed automatically (#2742).
	// Enforced here for the same reason the switch above is: this is the one
	// place a grab is dispatched from, so a new automatic caller inherits the
	// rule rather than having to know it exists.
	if s.skipUnmonitoredAuthor(ctx, book, sweep) {
		s.searchRuns.Record(runID, searchruns.Result{Outcome: "unmonitored author"})
		return false
	}
	searched := false
	for _, mediaType := range formats {
		if s.searchAndGrabFormat(ctx, book, mediaType, sweep) {
			searched = true
		}
	}
	return searched
}

// sweepContext is a snapshot of the tables an automatic search reads that
// cannot change while one sweep runs. searchWanted loads them once and hands
// the same snapshot to every book, instead of every book reloading the indexer
// list, the whole blocklist, the delay profiles and the preferred-language
// setting for itself. The blocklist grows monotonically, so the old shape cost
// O(wanted books x blocklist rows) of decoding per tick (#2370).
//
// A nil *sweepContext means "no sweep in progress": each value is loaded on
// demand, which is what SearchAndGrabBook's other callers (the on-add hook, the
// stall re-search, the API) get, and what keeps a one-off search reading fresh
// state.
type sweepContext struct {
	indexers []models.Indexer
	// blocklistLoaded distinguishes "the blocklist is empty" from "the
	// blocklist could not be read", because only the first should still build
	// the spec. Same distinction the per-book code made with its err check.
	blocklist       []models.BlocklistEntry
	blocklistLoaded bool
	delayProfiles   []models.DelayProfile
	preferredLang   string
	// unmonitoredAuthors is the set of author ids whose monitored flag is off
	// (#2742). Loaded with the rest so the author monitoring rule costs one
	// query per sweep rather than one per wanted book, which is the whole
	// point of this type.
	//
	// unmonitoredAuthorsLoaded separates "every author is monitored" from
	// "the authors table could not be read", the same distinction
	// blocklistLoaded makes: only the first may suppress a grab, because a
	// failed read must not silently stop the sweep grabbing anything.
	unmonitoredAuthors       map[int64]bool
	unmonitoredAuthorsLoaded bool
}

// newSweepContext loads the sweep-invariant tables once. It returns nil when
// the indexer list cannot be read, which drops the sweep back to the per-book
// lazy path so each book reports (and fails on) the error the way it always
// has, rather than the whole sweep silently searching no indexers.
func (s *Scheduler) newSweepContext(ctx context.Context) *sweepContext {
	sweep := &sweepContext{}
	if s.indexers != nil {
		idxs, err := s.indexers.List(ctx)
		if err != nil {
			slog.Error("wanted sweep: failed to list indexers, falling back to a per-book load", "error", err)
			return nil
		}
		sweep.indexers = idxs
	}
	if s.blocklist != nil {
		if entries, err := s.blocklist.List(ctx); err != nil {
			slog.Warn("wanted sweep: failed to load the blocklist", "error", err)
		} else {
			sweep.blocklist = entries
			sweep.blocklistLoaded = true
		}
	}
	if s.delayProfiles != nil {
		if profiles, err := s.delayProfiles.List(ctx); err != nil {
			slog.Warn("wanted sweep: failed to load delay profiles", "error", err)
		} else {
			sweep.delayProfiles = profiles
		}
	}
	if s.authors != nil {
		if ids, err := s.authors.UnmonitoredAuthorIDs(ctx); err != nil {
			slog.Warn("wanted sweep: failed to load unmonitored authors, falling back to a per-book load", "error", err)
		} else {
			sweep.unmonitoredAuthors = ids
			sweep.unmonitoredAuthorsLoaded = true
		}
	}
	sweep.preferredLang = s.loadPreferredLanguage(ctx)
	return sweep
}

// skipUnmonitoredAuthor reports whether this search must not run because the
// book's author is not monitored, and logs the reason when it does.
//
// Two rules meet here, and both are load bearing:
//
//   - Only an automatic search is suppressed. SearchOrigin.Automatic draws
//     that line, and a search the user asked for by name still runs, so
//     unmonitoring an author never breaks "search this book now".
//   - The author flag wins outright, whatever the book's own monitored flag
//     says. That is the #2742 report: a bulk unmonitor on the Authors page
//     wrote the author flag and never cascaded to the books, so every book
//     under those 200 authors was still monitored and the sweep kept grabbing.
//     Reading the author directly means a stale or partly cascaded state
//     cannot grab either.
//
// It fails open, like autoGrabEnabled: no authors repo, an unreadable row, or
// a book whose author has gone all keep searching. Closing on a failed read
// would turn one bad query into a library that silently stops grabbing, which
// is a worse failure than the one this fixes.
func (s *Scheduler) skipUnmonitoredAuthor(ctx context.Context, book models.Book, sweep *sweepContext) bool {
	if !indexer.SearchOriginFrom(ctx).Automatic() {
		return false
	}
	name, unmonitored := s.authorMonitorState(ctx, book, sweep)
	if !unmonitored {
		return false
	}
	slog.Info("skipping automatic search: the author is not monitored",
		"book_id", book.ID, "title", book.Title, "author", name,
		"origin", string(indexer.SearchOriginFrom(ctx)), "issue", 2742)
	return true
}

// authorMonitorState answers "is this book's author unmonitored", plus the
// author name for the log line. The sweep snapshot answers it without a query
// when there is one; a one-off search loads the single author it needs.
func (s *Scheduler) authorMonitorState(ctx context.Context, book models.Book, sweep *sweepContext) (string, bool) {
	name := ""
	if book.Author != nil {
		name = book.Author.Name
	}
	if sweep != nil && sweep.unmonitoredAuthorsLoaded {
		return name, sweep.unmonitoredAuthors[book.AuthorID]
	}
	if s.authors == nil {
		return name, false
	}
	author, err := s.authors.GetByID(ctx, book.AuthorID)
	if err != nil {
		slog.Warn("failed to load the author for a search, allowing it", "book_id", book.ID, "author_id", book.AuthorID, "error", err)
		return name, false
	}
	if author == nil {
		return name, false
	}
	if name == "" {
		name = author.Name
	}
	return name, !author.Monitored
}

// sweepIndexers returns the indexer list for one search: the sweep snapshot
// when there is one, a fresh load otherwise.
func (s *Scheduler) sweepIndexers(ctx context.Context, sweep *sweepContext) ([]models.Indexer, error) {
	if sweep != nil {
		return sweep.indexers, nil
	}
	if s.indexers == nil {
		return nil, nil
	}
	return s.indexers.List(ctx)
}

// sweepBlocklist returns the blocklist entries and whether they were readable.
// A false second value means the blocklist spec must not be built, matching the
// pre-snapshot behaviour of skipping the spec when the load errored.
func (s *Scheduler) sweepBlocklist(ctx context.Context, sweep *sweepContext) ([]models.BlocklistEntry, bool) {
	if sweep != nil {
		return sweep.blocklist, sweep.blocklistLoaded
	}
	if s.blocklist == nil {
		return nil, false
	}
	entries, err := s.blocklist.List(ctx)
	if err != nil {
		return nil, false
	}
	return entries, true
}

// sweepDelayProfiles returns the delay profiles for one search.
func (s *Scheduler) sweepDelayProfiles(ctx context.Context, sweep *sweepContext) []models.DelayProfile {
	if sweep != nil {
		return sweep.delayProfiles
	}
	if s.delayProfiles == nil {
		return nil
	}
	profiles, err := s.delayProfiles.List(ctx)
	if err != nil {
		return nil
	}
	return profiles
}

// sweepPreferredLanguage returns the search.preferredLanguage setting for one
// search.
func (s *Scheduler) sweepPreferredLanguage(ctx context.Context, sweep *sweepContext) string {
	if sweep != nil {
		return sweep.preferredLang
	}
	return s.loadPreferredLanguage(ctx)
}

// loadPreferredLanguage reads the global search.preferredLanguage setting,
// falling back to "" (no filter) when it is unset or unreadable.
func (s *Scheduler) loadPreferredLanguage(ctx context.Context) string {
	if s.settings == nil {
		return ""
	}
	langSetting, err := s.settings.Get(ctx, "search.preferredLanguage")
	if err != nil {
		slog.Warn("failed to load preferred search language", "error", err)
		return ""
	}
	if langSetting == nil {
		return ""
	}
	return langSetting.Value
}

// autoGrabEnabled reports whether the global autoGrab.enabled kill switch is
// on. It fails open: an unattached settings repo, a missing row or a read
// error all read as enabled, matching what every existing call site already
// did (internal/api/authors.go autoGrabEnabled, books.go, searchWanted).
//
// This is read once per SearchAndGrabBook call rather than cached, because
// searchAndGrabFormat already performs a settings read of its own per format
// ("search.preferredLanguage"), so the check costs at most one extra
// single-row primary-key lookup against a book that is about to pay for
// several indexer HTTP round trips. A TTL cache would make the switch take
// effect late, which is the exact failure #2242 reported.
func (s *Scheduler) autoGrabEnabled(ctx context.Context) bool {
	if s.settings == nil {
		return true
	}
	setting, err := s.settings.Get(ctx, "autoGrab.enabled")
	if err != nil {
		slog.Warn("failed to load auto-grab setting", "error", err)
		return true
	}
	return setting == nil || setting.Value != "false"
}

// resolveAllowedLanguages returns the parsed allowed-language list for an
// author's metadata profile, mirroring the api package's resolver. Returns
// empty (no filter) when the repo is unattached or the profile cannot be
// loaded — falling back to English-only would silently break users whose
// indexers return language-tagged releases.
func (s *Scheduler) resolveAllowedLanguages(ctx context.Context, author *models.Author) []string {
	if s.profiles == nil {
		return nil
	}
	res, err := db.ResolveMetadataProfile(ctx, s.profiles, author)
	if err != nil {
		return nil
	}
	return models.ParseAllowedLanguages(res.Profile.AllowedLanguages)
}

// resultIndexerID is the id of the indexer that produced res, or 0 when none
// did. A result from a search source such as Soulseek has a nil IndexerID, and
// no indexer has id 0, so 0 is safe as the "none" key in the pin bookkeeping.
func resultIndexerID(res *newznab.SearchResult) int64 {
	if res == nil || res.IndexerID == nil {
		return 0
	}
	return *res.IndexerID
}

// copyIndexerID returns a pointer to a copy of id, nil for nil or 0, so a
// stored row gets NULL (the downloads.indexer_id foreign key rejects 0) and
// never aliases the search result.
func copyIndexerID(id *int64) *int64 {
	if id == nil || *id == 0 {
		return nil
	}
	v := *id
	return &v
}

// pinnedClient returns the download client the release's indexer is pinned to
// (#3080), or (nil, nil) when the indexer has no pin. A pin that cannot be
// honoured is a *db.PinnedClientError, never a different client.
func (s *Scheduler) pinnedClient(ctx context.Context, res *newznab.SearchResult) (*models.DownloadClient, error) {
	if s.indexers == nil || res.IndexerID == nil || *res.IndexerID == 0 {
		return nil, nil
	}
	idx, err := s.indexers.GetByID(ctx, *res.IndexerID)
	if err != nil {
		return nil, err
	}
	if idx == nil || idx.DownloadClientID == nil {
		return nil, nil
	}
	return s.clients.ResolvePinnedClient(ctx, idx, res.Protocol)
}

// checkPin decides whether an approved release may go ahead. It returns the
// pinned client for a pinned indexer, a nil client for an unpinned one, and
// skip=true when the indexer is pinned to a client that cannot take it. The
// first failure for an indexer is logged and recorded; later releases from the
// same indexer in this sweep are skipped quietly.
func (s *Scheduler) checkPin(ctx context.Context, book models.Book, res *newznab.SearchResult, skipped map[int64]bool) (*models.DownloadClient, bool, error) {
	if skipped[resultIndexerID(res)] {
		return nil, true, nil
	}
	c, err := s.pinnedClient(ctx, res)
	if err == nil {
		return c, false, nil
	}
	var perr *db.PinnedClientError
	if !errors.As(err, &perr) {
		return nil, false, err
	}
	slog.Warn("SearchAndGrabBook: the indexer's pinned download client cannot take the grab, skipping that indexer",
		"book", book.Title, "release", res.Title, "error", perr.Error())
	skipped[resultIndexerID(res)] = true
	s.recordPinnedFailure(ctx, book.ID, res, perr)
	return nil, true, nil
}

// pinnedFailureCode marks a History event written for a pinned client failure.
const pinnedFailureCode = "indexer_client_unavailable"

// pinnedFailureQuietPeriod is how long an identical failure for the same book
// and indexer stays recorded only once. The wanted sweep can run hourly, and a
// down client would otherwise write one row per book per sweep.
const pinnedFailureQuietPeriod = 24 * time.Hour

// recordPinnedFailure writes the refused grab to History and the notifier, so
// it is not only a log line. History is readable by every user and a webhook
// leaves the house, so both name the indexer and not the client; the log line
// carries both. An identical failure for the same book and indexer in the last
// day is not recorded again.
func (s *Scheduler) recordPinnedFailure(ctx context.Context, bookID int64, res *newznab.SearchResult, perr *db.PinnedClientError) {
	if s.history == nil {
		return
	}
	message := perr.Message(false)
	if events, err := s.history.ListByBook(ctx, bookID); err == nil {
		cutoff := time.Now().UTC().Add(-pinnedFailureQuietPeriod)
		for _, e := range events {
			if e.EventType != models.HistoryEventDownloadFailed || e.CreatedAt.Before(cutoff) {
				continue
			}
			var prior struct {
				Code      string `json:"code"`
				IndexerID int64  `json:"indexerId"`
				Message   string `json:"message"`
			}
			if json.Unmarshal([]byte(e.Data), &prior) == nil && prior.Code == pinnedFailureCode &&
				prior.IndexerID == resultIndexerID(res) && prior.Message == message {
				return
			}
		}
	}
	data, _ := json.Marshal(map[string]any{"guid": res.GUID, "message": message, "code": pinnedFailureCode, "indexerId": resultIndexerID(res)})
	_ = s.history.Create(ctx, &models.HistoryEvent{
		BookID:      &bookID,
		EventType:   models.HistoryEventDownloadFailed,
		SourceTitle: res.Title,
		Data:        string(data),
	})
	s.notify(ctx, notifierEventDownloadFailed, map[string]interface{}{"title": res.Title, "message": message})
}

// resolveSeedLimits looks up the per-indexer seed ratio (#883) and seed time
// (#2206) overrides for the indexer a release was grabbed from. Each is nil
// (no override) when the indexer repo is unset, the id is zero, the lookup
// fails, or the indexer has none stored, so the download client keeps its own
// rule.
func (s *Scheduler) resolveSeedLimits(ctx context.Context, indexerID int64) downloader.SeedLimits {
	if s.indexers == nil || indexerID == 0 {
		return downloader.SeedLimits{}
	}
	idx, err := s.indexers.GetByID(ctx, indexerID)
	if err != nil {
		return downloader.SeedLimits{}
	}
	return downloader.SeedLimitsFor(idx)
}

// freeleechOnlyIndexerIDs returns the set of indexer ids whose freeleech-only
// policy is enabled. Returns nil when none are, so the caller can skip adding
// the specification entirely and leave the decision path untouched for the
// (overwhelmingly common) case where nobody uses a private tracker.
func freeleechOnlyIndexerIDs(idxs []models.Indexer) map[int64]bool {
	var out map[int64]bool
	for _, idx := range idxs {
		if !idx.FreeleechOnly {
			continue
		}
		if out == nil {
			out = make(map[int64]bool)
		}
		out[idx.ID] = true
	}
	return out
}

// searchAndGrabFormat searches for and grabs a specific format of a book.
// mediaType must be MediaTypeEbook or MediaTypeAudiobook.
//
// reached reports whether the search was sent to at least one indexer; see
// searchAndGrabFormats for what the callers do with it. It is settled as soon
// as the indexers have answered, so nothing that happens to the results
// afterwards (filters, the decision, a failed grab) changes it.
func (s *Scheduler) searchAndGrabFormat(ctx context.Context, book models.Book, mediaType string, sweep *sweepContext) (reached bool) {
	// #2154: a search that found nothing used to log nothing at all, so "the
	// sweep never ran" and "the sweep ran and found nothing" were
	// indistinguishable from the outside. Every return path below now leaves
	// exactly one INFO line. The counters are filled in as the search
	// progresses, so a path that returns early leaves them at zero, which is
	// the honest reading of how far it got.
	started := time.Now()
	outcome := "aborted"
	var indexerCount, rawResults, afterFilters, approved int
	// grabbed is the release this search sent to a download client, for the
	// run record (#3133). Title and indexer only; never the URL or GUID.
	var grabbed *searchruns.Release
	// dbg is the search's audit trail, set only when there is a debug log to
	// record it in. It is recorded on the way out, with the outcome, so
	// GET /search/last-debug shows automatic searches too (#2154).
	var dbg *indexer.SearchDebug
	defer func() {
		if dbg != nil {
			dbg.Origin = string(indexer.SearchOriginFrom(ctx))
			dbg.BookID = book.ID
			dbg.Outcome = outcome
			s.debugLog.RecordBackground(book.OwnerUserID, dbg)
		}
		s.searchRuns.Record(searchruns.RunIDFrom(ctx), searchruns.Result{
			Outcome: outcome, Indexers: indexerCount, RawResults: rawResults,
			AfterFilters: afterFilters, Approved: approved,
			ElapsedMs: time.Since(started).Milliseconds(), Grabbed: grabbed,
		})
		slog.Info("book search finished",
			"origin", string(indexer.SearchOriginFrom(ctx)),
			"book", book.Title,
			"book_id", book.ID,
			"format", mediaType,
			"indexers", indexerCount,
			"raw_results", rawResults,
			"after_filters", afterFilters,
			"approved", approved,
			"outcome", outcome,
			"elapsed_ms", time.Since(started).Milliseconds())
	}()

	idxs, err := s.sweepIndexers(ctx, sweep)
	if err != nil {
		slog.Error("SearchAndGrabBook: failed to list indexers", "error", err)
		outcome = "indexer list failed"
		return
	}
	indexerCount = len(idxs)

	lang := s.sweepPreferredLanguage(ctx, sweep)

	authorName := ""
	var authorAliases []string
	var allowedLangs []string
	var qualityProfile *models.QualityProfile
	if s.authors != nil {
		if a, err := s.authors.GetByID(ctx, book.AuthorID); err != nil {
			slog.Warn("failed to load author for search", "author_id", book.AuthorID, "error", err)
		} else if a != nil {
			authorName = a.Name
			allowedLangs = s.resolveAllowedLanguages(ctx, a)
			qualityProfile = db.ResolveAuthorQualityProfile(ctx, s.qualityProfiles, a)
			if s.aliases != nil {
				if aliases, err := s.aliases.ListByAuthor(ctx, a.ID); err == nil {
					for _, al := range aliases {
						authorAliases = append(authorAliases, al.Name)
					}
				}
			}
		}
	}
	crit := indexer.MatchCriteria{
		Title:            indexer.SearchTitle(book, allowedLangs),
		Author:           authorName,
		MediaType:        mediaType,
		ASIN:             book.ASIN,
		AuthorAliases:    authorAliases,
		AllowedLanguages: allowedLangs,
		// Ranked by the profile's order (#2733). The grab below takes the
		// first approved release in ranked order, so this is what decides
		// which format the sweep picks.
		Profile: qualityProfile,
		// The book's stored runtime lets the size term score an audio release
		// by its density instead of its total size; zero keeps the flat bonus
		// (#2740).
		DurationSeconds: book.DurationSeconds,
	}
	if book.ReleaseDate != nil {
		crit.Year = book.ReleaseDate.Year()
	}
	// Install wide rejected title words (#3416), the same list the interactive
	// search reads. A failed read rejects nothing.
	if s.settings != nil {
		if rw, err := s.settings.Get(ctx, indexer.SettingRejectWords); err == nil && rw != nil {
			crit.RejectWords = indexer.ParseRejectWords(rw.Value)
		}
	}
	// What the library knows about the wanted book lets the relevance filter
	// tell a release of this book from the next one in its series (#3268).
	// Two reads per search, never per release; a missing repo or a failed
	// read only leaves the rules that need it quiet.
	indexer.WarnLibraryContextMissing(&s.libraryContextWarn, "scheduler", s.series == nil, s.books == nil)
	var seriesRead indexer.SeriesReader
	if s.series != nil {
		seriesRead = s.series.GetPrimarySeriesForBook
	}
	var booksRead indexer.AuthorBooksReader
	if s.books != nil {
		// The wanted book's owner scopes the author's titles, as the
		// interactive search scopes them to the caller. No owner means no
		// scope, the same fallback ListByAuthorAndUser applies to user 0.
		booksRead = func(ctx context.Context, authorID int64) ([]models.Book, error) {
			return s.books.ListByAuthorAndUser(ctx, authorID, book.OwnerUserID)
		}
	}
	crit.SetLibraryContext(ctx, book, seriesRead, booksRead)
	if s.editions != nil {
		if eds, err := s.editions.ListByBook(ctx, book.ID); err != nil {
			slog.Warn("failed to load editions for search ISBN", "book_id", book.ID, "error", err)
		} else {
			crit.ISBN = indexer.CriteriaISBN(&book, eds)
		}
	}

	results, outcomes, searchDbg := s.searchBookWithOutcomes(ctx, idxs, crit)
	dbg = searchDbg
	rawResults = len(results)
	// A searcher that reports no per indexer outcomes cannot say whether it
	// was refused, so it reads as reached: the alternative is a book that is
	// never stamped and holds the front of the wanted queue for good.
	reached = ctx.Err() == nil && (outcomes == nil || indexer.Attempted(outcomes) > 0)
	// An indexer that failed contributed zero results and is otherwise
	// indistinguishable from one that answered with nothing, so a grab decided
	// on a shrunken pool used to leave no trace at all. Recording only: what
	// gets grabbed is unchanged (#1936, option 1).
	failedIndexers := indexer.HardFailures(outcomes)
	attemptedIndexers := indexer.Attempted(outcomes)
	if len(failedIndexers) > 0 {
		names := make([]string, 0, len(failedIndexers))
		for _, f := range failedIndexers {
			names = append(names, f.IndexerName)
		}
		slog.Info("searching with an incomplete indexer pool",
			"book", book.Title,
			"failed", len(failedIndexers),
			"attempted", attemptedIndexers,
			"indexers", strings.Join(names, ", "))
	}
	// Author profile takes precedence over the global preferred-language
	// setting, mirroring the interactive SearchBook endpoint (Discussion
	// #1572: auto-grab previously ignored the profile entirely).
	if len(allowedLangs) > 0 {
		results = indexer.FilterByAllowedLanguages(results, allowedLangs)
	} else {
		results = indexer.FilterByLanguage(results, lang)
	}
	if dbg != nil && len(results) < rawResults {
		dbg.Filters = append(dbg.Filters, indexer.FilterDebug{
			Stage:  "language",
			Reason: "release name or indexer language attribute outside the profile",
			Title:  "(" + strconv.Itoa(rawResults-len(results)) + " result(s) dropped)",
		})
	}
	afterFilters = len(results)

	var specs []decision.Specification
	if entries, ok := s.sweepBlocklist(ctx, sweep); ok {
		specs = append(specs, decision.NewBlocklistedSpec(entries))
	}
	if guid := stalledReleaseFrom(ctx); guid != "" {
		specs = append(specs, stalledReleaseSpec{guid: guid})
	}
	// Multi-book pack guard (#2276). A download row carries one BookID and the
	// importer computes one destination from it, so an explicit "Books 1-4"
	// pack has no correct import — the reported case put all 117 files of a
	// four-book release into one book's folder. Automatic selection must not
	// pick one. Interactive search builds this spec only as a label, so a user
	// who wants the pack can still see and grab it; the importer blocks that
	// before it writes anything. The library context lets it recognise the
	// packs named after this book or its series (#3247).
	specs = append(specs, decision.MultiBookPackSpec{SeriesTitle: crit.SeriesTitle, AuthorTitles: crit.AuthorTitles})
	// The author's quality profile "allowed formats" list (#1693). The UI has
	// always presented these checkboxes as a hard allow-list, but the spec that
	// implements them was never constructed anywhere, so nothing stopped a
	// disallowed format being auto-grabbed as the best-scoring candidate.
	// Scoring by models.QualityRank is a preference, not a filter.
	//
	// This runs on the same DecisionMaker that checkPendingReleases re-uses, so
	// a release rejected here keeps failing re-evaluation instead of being
	// grabbed on a later sweep.
	if qualityProfile != nil {
		specs = append(specs, decision.QualityAllowed{Profile: qualityProfile, MediaType: mediaType})
		specs = append(specs, decision.EditionAllowed{Profile: qualityProfile, MediaType: mediaType, Title: crit.Title, Authors: append([]string{crit.Author}, crit.AuthorAliases...)})
	}
	// An upgrade search (#2420) takes only a release that would beat the
	// ebook the book already has. The profile is the one the sweep resolved,
	// which is the one this search resolved too.
	upgrade := upgradeBaselineFrom(ctx)
	if upgrade != nil && mediaType == models.MediaTypeEbook {
		specs = append(specs, decision.EbookUpgrade{Profile: upgrade.profile, ExistingPaths: upgrade.paths})
	} else {
		upgrade = nil
	}
	var delayProfile *models.DelayProfile
	if profiles := s.sweepDelayProfiles(ctx, sweep); len(profiles) > 0 {
		delayProfile = &profiles[0]
		specs = append(specs, decision.DelayProfileSpec{Profile: delayProfile})
	}
	// Per-indexer freeleech-only policy: releases that would cost download
	// ratio on a flagged indexer are rejected here and parked in
	// pending_releases below for manual approval. Applied only on this
	// automatic path — interactive search (api/indexers.go) builds its own
	// specification set deliberately without it, so a user can still see and
	// hand-pick a ratio-costing release for a book they care about.
	if freeleechOnly := freeleechOnlyIndexerIDs(idxs); len(freeleechOnly) > 0 {
		specs = append(specs, decision.FreeleechOnlySpec{IndexerIDs: freeleechOnly})
	}
	// Torrents the indexer reports with zero seeders are never auto-grabbed
	// (#3953). Not parked in pending: a dead swarm is not expected to revive,
	// and a later search can find a seeded copy.
	specs = append(specs, decision.DeadTorrentSpec{})
	dm := decision.New(specs...)
	enabledProtocols := map[string]bool{"usenet": true, "torrent": true}
	eligibleProtocols := map[string]bool{"usenet": true, "torrent": true}
	if s.clients != nil {
		enabledClients, err := s.clients.ListEnabled(ctx)
		if err != nil {
			slog.Error("SearchAndGrabBook: failed to list download clients", "error", err)
			outcome = "download client lookup failed"
			return
		}
		enabledProtocols = make(map[string]bool)
		eligibleProtocols = make(map[string]bool)
		for _, client := range enabledClients {
			protocol := downloader.ProtocolForClient(client.Type)
			enabledProtocols[protocol] = true
			if len(db.FilterEligibleForMediaType([]models.DownloadClient{client}, mediaType)) > 0 {
				eligibleProtocols[protocol] = true
			}
		}
	}
	resultProtocolEnabled := false
	for _, result := range results {
		if enabledProtocols[result.Protocol] {
			resultProtocolEnabled = true
			break
		}
	}
	resultCountBeforeClientFilter := len(results)
	filteredResults := results[:0]
	for _, result := range results {
		if eligibleProtocols[result.Protocol] {
			filteredResults = append(filteredResults, result)
		}
	}
	results = filteredResults
	if len(results) == 0 && resultCountBeforeClientFilter > 0 {
		if resultProtocolEnabled {
			slog.Warn("SearchAndGrabBook: no enabled download client eligible for media type", "book", book.Title, "mediaType", mediaType)
			outcome = "no eligible download client for media type"
		} else {
			slog.Warn("SearchAndGrabBook: no enabled download client for protocol", "book", book.Title)
			outcome = "no download client for protocol"
		}
		return
	}
	releases := make([]decision.Release, len(results))
	for i, res := range results {
		releases[i] = decision.ReleaseFromSearchResult(res)
	}

	var best *newznab.SearchResult
	// bestClient is the client the best release's indexer is pinned to
	// (#3080), nil for an unpinned indexer. skippedPinned holds the indexers
	// whose pinned client could not take a release this sweep: their other
	// releases would fail the same way, so they are passed over without a second
	// record, and the next approved release from a different indexer is tried.
	// A pinned indexer's release is never sent to another client.
	var bestClient *models.DownloadClient
	skippedPinned := map[int64]bool{}
	// bestExisting is the download row that already names the chosen
	// release's GUID, or nil. heldOutcome names the first approved release
	// passed over because another book's download row holds it (#3564):
	// downloads.guid is unique, so such a release cannot be grabbed for this
	// book while that row is live, and the next approved release is tried
	// instead of ending the search. It becomes the outcome when nothing else
	// is grabbed, in the shape the single release skip has always used.
	// stopOutcome is set when accept fails.
	var bestExisting *models.Download
	heldOutcome := ""
	stopOutcome := ""
	deadSkipped := 0
	accept := func(res *newznab.SearchResult) (*models.DownloadClient, bool, error) {
		c, skip, err := s.checkPin(ctx, book, res, skippedPinned)
		if err != nil {
			slog.Error("SearchAndGrabBook: failed to resolve the indexer's pinned download client", "indexer", res.IndexerName, "error", err)
			stopOutcome = "download client lookup failed"
			return nil, false, err
		}
		if skip {
			return nil, true, nil
		}
		existing, err := s.downloads.GetByGUID(ctx, res.GUID)
		if err != nil {
			slog.Warn("failed to check existing download", "guid", res.GUID, "error", err)
			stopOutcome = "duplicate check failed"
			return nil, false, err
		}
		if reason := heldForAnotherBook(existing, book.ID, time.Now().UTC()); reason != "" {
			if heldOutcome == "" {
				heldOutcome = reason + " (" + string(existing.Status) + ")"
			}
			slog.Info("skipping a release another book's download holds, trying the next one",
				"book", book.Title,
				"release", res.Title,
				"guid", res.GUID,
				"existing_status", string(existing.Status),
				"existing_download_id", existing.ID,
				"reason", reason)
			if dbg != nil {
				dbg.Filters = append(dbg.Filters, indexer.FilterDebug{
					Title:       res.Title,
					IndexerName: res.IndexerName,
					Stage:       "decision",
					Reason:      "another book's download holds this release: " + reason,
				})
			}
			// Another book has imported it: this book can never have it
			// while that import stands, so a pending row for it would sit
			// in Pending for good. errDropPending asks pendingApproved to
			// remove it; on a search result it is an ordinary skip.
			if existing.Status == models.StateImported {
				return nil, true, errDropPending
			}
			return nil, true, nil
		}
		if until, backedOff := s.indexerBackedOff(resultIndexerID(res), time.Now().UTC()); backedOff {
			if heldOutcome == "" {
				heldOutcome = "indexer backing off until " + until.Format(time.RFC3339)
			}
			slog.Info("skipping a release from an indexer that is backing off, trying the next one",
				"book", book.Title, "release", res.Title, "indexer", res.IndexerName, "until", until)
			return nil, true, nil
		}
		bestExisting = existing
		return c, false, nil
	}
	for i, d := range dm.Evaluate(releases, book) {
		if d.Approved {
			c, skip, err := accept(&results[i])
			if err != nil && !errors.Is(err, errDropPending) {
				outcome = stopOutcome
				return
			}
			if skip {
				continue
			}
			best = &results[i]
			bestClient = c
			break
		}
		if dbg != nil {
			dbg.Filters = append(dbg.Filters, indexer.FilterDebug{
				Title:       results[i].Title,
				IndexerName: results[i].IndexerName,
				Stage:       "decision",
				Reason:      d.Rejection,
			})
		}
		// Store delay-rejected releases so they can be re-evaluated next sweep.
		// The sentinel "delay not met" matches both "usenet delay not met" and
		// "torrent delay not met" produced by DelayProfileSpec. There is no typed
		// flag on Decision today; left as-is per #707 (minor finding).
		// A freeleech hold is stored the same way, but for the opposite reason:
		// a delayed release is expected to pass on a later sweep, whereas a
		// ratio-costing one never will (the same spec runs in
		// checkPendingReleases), so it waits in Pending until the user
		// approves it by hand. Without this it would simply be discarded and
		// the user would never learn the release existed.
		if s.pending != nil && (strings.Contains(d.Rejection, "delay not met") ||
			strings.Contains(d.Rejection, decision.RejectionFreeleechHold)) {
			s.storePending(ctx, book.ID, mediaType, results[i], d.Rejection)
		}
		// A pack is deliberately NOT parked in pending: pending exists for
		// releases that may become grabbable later or on approval, and
		// approving a pack would just walk it into the importer's own block.
		// Log it instead, so "nothing was grabbed" is not silent when the only
		// candidates were packs.
		if strings.Contains(d.Rejection, decision.RejectionDeadTorrent) {
			deadSkipped++
			slog.Info("skipping a torrent with 0 seeders",
				"book", book.Title, "release", results[i].Title, "indexer", results[i].IndexerName)
		}
		if strings.Contains(d.Rejection, decision.RejectionMultiBookPack) {
			slog.Info("skipping a multi-book pack for a single-book search",
				"book", book.Title, "release", results[i].Title, "reason", d.Rejection)
		}
	}
	if best == nil {
		// Re-evaluate any existing pending releases for this book/format with the current age.
		var pendErr error
		best, bestClient, pendErr = s.pendingApproved(ctx, book, mediaType, dm, accept)
		if pendErr != nil {
			outcome = stopOutcome
			return
		}
		if best == nil {
			switch {
			case len(skippedPinned) > 0:
				outcome = "pinned download client unavailable"
			case heldOutcome != "":
				outcome = heldOutcome
			case rawResults == 0:
				outcome = "no results"
			case deadSkipped > 0:
				slog.Info("no seeded torrent found, leaving the book wanted",
					"book", book.Title, "dead_torrents", deadSkipped)
				outcome = "only torrents with 0 seeders"
			default:
				outcome = "nothing approved"
			}
			return
		}
	}
	approved = 1

	// An indexer pinned to a download client (#3080) sends every grab to that
	// client or, above, was skipped. There is deliberately no fallback to the
	// default pick for its releases.
	var candidates []models.DownloadClient
	if bestClient != nil {
		candidates = []models.DownloadClient{*bestClient}
	} else {
		var err error
		candidates, err = s.clients.GetEnabledByProtocol(ctx, best.Protocol)
		if err != nil {
			slog.Error("SearchAndGrabBook: failed to list download clients", "protocol", best.Protocol, "error", err)
			outcome = "download client lookup failed"
			return
		}
	}
	if len(candidates) == 0 {
		slog.Warn("SearchAndGrabBook: no enabled download client for protocol", "book", book.Title, "protocol", best.Protocol)
		outcome = "no download client for protocol"
		return
	}
	// No cross-protocol fallback: a usenet release must not be pushed to a
	// torrent client (qBittorrent would accept the .nzb URL, fail to parse it
	// as a torrent, and report "hash could not be determined"), and vice versa.
	eligible := db.FilterEligibleForMediaType(candidates, mediaType)
	if len(eligible) == 0 {
		slog.Warn("SearchAndGrabBook: no enabled download client eligible for media type", "book", book.Title, "protocol", best.Protocol, "mediaType", mediaType)
		outcome = "no eligible download client for media type"
		return
	}
	ranked := db.RankClientsForMediaType(eligible, mediaType)
	client := &ranked[0]

	slog.Info("auto-grabbing book",
		"book", book.Title,
		"author", authorName,
		"format", mediaType,
		"result", best.Title,
		"indexer", best.IndexerName,
		"protocol", best.Protocol,
		"client", ranked[0].Name,
		"size", best.Size,
	)

	// accept read the release's download row before choosing it, and passed
	// over a release another book's live row holds (#3564). What is left
	// here is this book's own row, or a dead row of any book.
	existing := bestExisting
	// Live work blocks the grab; a failed attempt does not (#2710). A failed
	// row is reused once deadRegrabCooldown has passed since it died, and an
	// import whose book has since been deleted is reused whatever its age
	// (#2289). An importBlocked row is left to the manual grab and the
	// queue's Retry import. blockingRegrabReason decides, and names the reason
	// so the skip is not silent: the "auto-grabbing book" line above has
	// already been written by now.
	if reason := blockingRegrabReason(existing, time.Now().UTC()); reason != "" {
		outcome = reason + " (" + string(existing.Status) + ")"
		slog.Info("skipping a release the queue still holds",
			"book", book.Title,
			"release", best.Title,
			"guid", best.GUID,
			"existing_status", string(existing.Status),
			"existing_download_id", existing.ID,
			"reason", reason)
		return
	}

	dl := &models.Download{
		GUID:             best.GUID,
		BookID:           &book.ID,
		OwnerUserID:      book.OwnerUserID, // tenancy (#1457): background grab inherits the book's owner
		IndexerID:        copyIndexerID(best.IndexerID),
		DownloadClientID: &ranked[0].ID,
		Title:            best.Title,
		NZBURL:           best.NZBURL,
		Size:             best.Size,
		Status:           models.StateGrabbed,
		Protocol:         best.Protocol,
		Quality:          indexer.ParseRelease(best.Title).Format,
		MediaType:        mediaType, // the slot this grab fills (#1964)
	}

	if existing != nil {
		// RetryDeadForAutoGrab resets every per grab column, owner and
		// import_path included, so the reused row carries nothing of the
		// attempt it replaces, and the history row and the queue entry below
		// describe this grab alone. It re-checks the same conditions in SQL,
		// so a row a manual grab claimed between the read above and here is a
		// skip rather than a second send to the client.
		dl.ID = existing.ID
		ok, err := claimDeadRowForAutoGrab(ctx, s.downloads, dl, time.Now().UTC().Add(-deadRegrabCooldown))
		if err != nil {
			slog.Error("SearchAndGrabBook: failed to reuse download record", "download_id", existing.ID, "error", err)
			outcome = "download record failed"
			return
		}
		if !ok {
			slog.Info("a concurrent grab claimed the release first",
				"book", book.Title, "guid", best.GUID, "existing_download_id", existing.ID)
			outcome = "claimed by another grab"
			return
		}
	} else if err := s.downloads.Create(ctx, dl); err != nil {
		slog.Error("SearchAndGrabBook: failed to create download record", "error", err)
		outcome = "download record failed"
		return
	}

	sendRes, err := downloader.SendDownload(ctx, client, best.NZBURL, best.Title, downloader.SendOptions{
		MediaType:            mediaType,
		DownloadDir:          s.downloadDir,
		AudiobookDownloadDir: s.audiobookDownloadDir,
		GlobalRemap:          s.downloadPathRemap,
	}.WithSeedLimits(s.resolveSeedLimits(ctx, resultIndexerID(best))))
	if err != nil {
		slog.Error("SearchAndGrabBook: failed to send to downloader", "client", client.Type, "client_name", client.Name, "indexer", best.IndexerName, "title", best.Title, "error", err)
		if setErr := s.downloads.SetError(ctx, dl.ID, downloader.SendFailureMessage(err)); setErr != nil {
			slog.Warn("failed to persist download error", "download_id", dl.ID, "error", setErr)
		}
		s.recordSendFailure(ctx, dl, err)
		outcome = "send to downloader failed"
		return
	}
	if sendRes.RemoteID != "" {
		if sendRes.UsesTorrentID {
			normalised := strings.ToLower(sendRes.RemoteID)
			if err := s.downloads.SetTorrentID(ctx, dl.ID, normalised); err != nil {
				slog.Warn("failed to set torrent ID", "download_id", dl.ID, "error", err)
			}
		} else {
			if err := s.downloads.SetNzoID(ctx, dl.ID, sendRes.RemoteID); err != nil {
				slog.Warn("failed to set NZO ID", "download_id", dl.ID, "error", err)
			}
		}
	}
	if err := s.downloads.UpdateStatus(ctx, dl.ID, models.StateDownloading); err != nil {
		slog.Warn("failed to update download status", "download_id", dl.ID, "status", models.StateDownloading, "error", err)
	}
	outcome = "grabbed"
	grabbed = &searchruns.Release{
		Title: best.Title, Indexer: best.IndexerName, Protocol: best.Protocol,
		MediaType: mediaType, Size: best.Size,
	}
	slog.Info("sent to downloader", "client", client.Type, "title", best.Title)
	// Record history for the auto-grab. Without this the History tab is
	// empty for every scheduler-initiated grab (manual grabs via the queue
	// handler already record themselves at queue.go::recordHistory), which
	// the user-visible audit trail makes very confusing: search-and-grab is
	// the only path that produces zero history rows. Surfaced via a user
	// report from ThatGuyHere in Discord, 2026-05-30.
	if s.history != nil {
		payload := map[string]any{
			"guid":      best.GUID,
			"author":    authorName,
			"indexer":   best.IndexerName,
			"indexerId": resultIndexerID(best),
			"protocol":  best.Protocol,
			"size":      best.Size,
			"mediaType": mediaType,
		}
		if upgrade != nil {
			payload["upgrade"] = true
		}
		// Record when this grab was decided on an incomplete pool, so "why did
		// it pick that release" is answerable after the fact rather than being
		// a question with no evidence either way (#1936).
		describeIndexerFailures(payload, failedIndexers, attemptedIndexers)
		data, _ := json.Marshal(payload)
		_ = s.history.Create(ctx, &models.HistoryEvent{
			BookID:      &book.ID,
			EventType:   models.HistoryEventGrabbed,
			SourceTitle: best.Title,
			Data:        string(data),
		})
	}
	// Publish EventGrabbed so user-configured notification webhooks fire for
	// auto-grabs as well as the queue-page manual grabs (issue #849). Payload
	// shape mirrors the queue.go manual-grab Send so existing webhook
	// templates keep working without modification; "author" is added because
	// we have it here and it costs nothing.
	s.notify(ctx, notifierEventGrabbed, map[string]interface{}{
		"title":  best.Title,
		"size":   best.Size,
		"author": authorName,
	})
	// Scope the deletion to the format just grabbed. Deleting all pending
	// entries for the book would discard the other format's candidates for a
	// dual-format ('both') book, forcing an unnecessary re-search (see #707).
	if s.pending != nil {
		if err := s.pending.DeleteByBookAndMediaType(ctx, book.ID, mediaType); err != nil {
			// A surviving pending entry can be re-approved and re-grabbed on a
			// later cycle, producing duplicate downloads with no visible cause.
			slog.Warn("failed to clear pending releases after grab",
				"book_id", book.ID, "media_type", mediaType, "error", err)
		}
	}
	return reached
}

// storePending records a delay-rejected release in pending_releases.
// mediaType ("ebook" or "audiobook") is stored so that a successful grab of
// one format does not delete the other format's pending entries for a
// dual-format book (see #707).
func (s *Scheduler) storePending(ctx context.Context, bookID int64, mediaType string, res newznab.SearchResult, reason string) {
	blob, err := json.Marshal(res)
	if err != nil {
		return
	}
	pr := &models.PendingRelease{
		BookID:      bookID,
		MediaType:   mediaType,
		Title:       res.Title,
		GUID:        res.GUID,
		Protocol:    res.Protocol,
		Size:        res.Size,
		AgeMinutes:  decision.PubDateToAge(res.PubDate),
		Quality:     indexer.ParseRelease(res.Title).Format,
		Reason:      reason,
		ReleaseJSON: string(blob),
	}
	if res.IndexerID != nil && *res.IndexerID != 0 {
		pr.IndexerID = copyIndexerID(res.IndexerID)
	}
	if err := s.pending.Upsert(ctx, pr); err != nil {
		slog.Warn("failed to store pending release", "guid", res.GUID, "error", err)
	}
}

// checkPendingReleases re-evaluates existing pending releases for a book and
// format. Only releases whose MediaType matches are considered, so a dual-format
// book's ebook and audiobook pending entries are evaluated independently.
// If any now passes the decision engine it is returned for immediate grab.
func (s *Scheduler) checkPendingReleases(ctx context.Context, book models.Book, mediaType string, dm *decision.DecisionMaker) *newznab.SearchResult {
	res, _, _ := s.pendingApproved(ctx, book, mediaType, dm, nil)
	return res
}

// pendingApproved is checkPendingReleases with a gate. accept, when set, is
// asked about each approved release before it is taken: it returns the client to
// use, whether to skip the release, or an error that stops the sweep. A skipped
// release stays pending, untouched, for the next sweep (a pinned client that is
// down must not cost the user a held release), and the next approved row is
// tried. Only a release that is taken is deleted from pending, and one accept
// refuses with errDropPending, which can never be taken for this book.
func (s *Scheduler) pendingApproved(ctx context.Context, book models.Book, mediaType string, dm *decision.DecisionMaker,
	accept func(*newznab.SearchResult) (*models.DownloadClient, bool, error)) (*newznab.SearchResult, *models.DownloadClient, error) {
	if s.pending == nil {
		return nil, nil, nil
	}
	pendingList, err := s.pending.ListByBookAndMediaType(ctx, book.ID, mediaType)
	if err != nil || len(pendingList) == 0 {
		return nil, nil, nil
	}

	// Re-hydrate stored releases and re-evaluate with current age.
	for i := range pendingList {
		var res newznab.SearchResult
		if err := json.Unmarshal([]byte(pendingList[i].ReleaseJSON), &res); err != nil {
			continue
		}
		// Age is recalculated from PubDate by ReleaseFromSearchResult.
		rel := decision.ReleaseFromSearchResult(res)
		decisions := dm.Evaluate([]decision.Release{rel}, book)
		if len(decisions) > 0 && decisions[0].Approved {
			var client *models.DownloadClient
			if accept != nil {
				c, skip, err := accept(&res)
				if errors.Is(err, errDropPending) {
					if err := s.pending.DeleteByID(ctx, pendingList[i].ID); err != nil {
						slog.Warn("failed to drop a pending release another book has imported",
							"pending_id", pendingList[i].ID, "book_id", book.ID, "guid", res.GUID, "error", err)
					}
					continue
				}
				if err != nil {
					return nil, nil, err
				}
				if skip {
					continue
				}
				client = c
			}
			if err := s.pending.DeleteByID(ctx, pendingList[i].ID); err != nil {
				// If the entry survives it is re-approved and re-grabbed on the
				// next cycle — duplicate grabs with no visible cause.
				slog.Warn("failed to delete pending release after approval",
					"pending_id", pendingList[i].ID, "book_id", book.ID, "guid", res.GUID, "error", err)
			}
			return &res, client, nil
		}
	}
	return nil, nil, nil
}

func (s *Scheduler) searchWanted() {
	ctx := s.ctx()

	// Respect the global auto-grab kill-switch. When disabled, the
	// scheduled wanted-scan is skipped entirely — users manage grabs
	// manually from the Wanted page.
	//
	// Kept as a cheap early exit rather than removed in #2256: it skips
	// building the whole wanted queue and the paced fan-out over it, so a
	// sweep of thousands costs one settings read instead of one per book.
	// SearchAndGrabBook holds the authoritative check.
	if s.settings != nil {
		if setting, err := s.settings.Get(ctx, "autoGrab.enabled"); err != nil {
			slog.Warn("failed to load auto-grab setting", "error", err)
		} else if setting != nil && setting.Value == "false" {
			slog.Info("job: auto-grab disabled globally, skipping wanted search")
			return
		}
	}

	searchQueue := s.wantedSearchQueue(ctx)
	upgradeQueue := s.upgradeSearchQueue(ctx)
	if len(searchQueue) == 0 && len(upgradeQueue) == 0 {
		return
	}
	// Load the tables that cannot change during this sweep once, rather than
	// once per book (#2370).
	sweep := s.newSweepContext(ctx)
	concurrency.RunBoundedPaced(ctx, searchQueue, scheduledWantedSearchConcurrency, searchPaceInterval, func(ctx context.Context, w wantedSearch) {
		if s.searchAndGrabFormats(indexer.WithSearchOrigin(ctx, indexer.OriginScheduled), w.book, w.formats, sweep) {
			s.noteAutoSearched(ctx, w.book)
		}
	})
	// The upgrade branch runs after the wanted one, so a missing book always
	// gets its search before a book that already has a file is looked at
	// again, and both share the one pacing and concurrency budget.
	concurrency.RunBoundedPaced(ctx, upgradeQueue, scheduledWantedSearchConcurrency, searchPaceInterval, func(ctx context.Context, u upgradeSearch) {
		ctx = withUpgradeBaseline(indexer.WithSearchOrigin(ctx, indexer.OriginScheduled), u.baseline)
		s.searchAndGrabFormats(ctx, u.book, []string{models.MediaTypeEbook}, sweep)
		// Stamped after the search, and not when the sweep was cancelled
		// under it, so a search that never ran is not waited out.
		if ctx.Err() == nil {
			s.noteUpgradeSearched(u.book.ID, time.Now())
		}
	})
}

// wantedSearch is one unit of work for the sweep: a Wanted book plus the media
// types that still need searching for it. The formats are the book's needed
// formats minus those that already have a download in flight, so a dual-format
// book whose ebook is parked still gets its audiobook searched (#2365).
type wantedSearch struct {
	book    models.Book
	formats []string
}

// inFlightDownloadStates are the states in which a download is actively working
// toward a completed import. A Wanted book's FORMAT with a download in any of
// these must not be re-searched: nothing flips the book off Wanted when it's
// grabbed (that happens only once the file is imported and reconciled), so a
// re-search would grab a *second* release for the same format, and even a
// same-GUID hit burns indexer calls. Dead states (failed / import-failed /
// import-blocked) are intentionally excluded from this list — those are the
// recovery path where re-searching for a different release is correct.
//
// The filter is per (book, format), not per book: StateImportExternal and
// StateImportHeld have no automatic exit, so treating them as a whole-book
// block left a media_type='both' book with one format parked and the other
// never searched — which under pair gating is a deadlock, because the sibling
// the hold is waiting for can only arrive via the search the hold disabled
// (#2365).
var inFlightDownloadStates = []models.DownloadState{
	models.StateGrabbed,
	models.StateDownloading,
	models.StateCompleted,
	models.StateImportPending,
	models.StateImporting,
	models.StateImportExternal, // external hand-off outstanding (issue #706 finding 3)
	models.StateImportHeld,     // drop-folder format held awaiting its pair (#942)
}

// wantedSearchQueue returns this sweep's work: the Wanted books eligible for an
// auto-grab, each paired with the formats that still need searching. It
// excludes user-excluded books, formats that already have a grab in flight
// (see inFlightDownloadStates), and books left with nothing to search.
func (s *Scheduler) wantedSearchQueue(ctx context.Context) []wantedSearch {
	// Never searched first, then least recently searched, so a sweep
	// an indexer's daily query cap or a restart ended early carries on from
	// where it stopped. The skips below are applied after the ordering and
	// stamp nothing, so a book that is held or in flight keeps its place.
	wanted, err := s.books.ListByStatusLeastRecentlySearched(ctx, models.BookStatusWanted)
	if err != nil {
		slog.Error("failed to list wanted books", "error", err)
		return nil
	}
	if len(wanted) == 0 {
		return nil
	}

	inFlight := s.inFlightFormatsByBook(ctx)
	splitParts := s.coveredSplitEditionParts(ctx)
	upcoming := s.upcomingHolds(ctx)

	searchQueue := make([]wantedSearch, 0, len(wanted))
	for _, book := range wanted {
		if book.Excluded {
			continue
		}
		// Upcoming (#2523): a book with a known future release date has
		// nothing to find yet, so the scheduled sweep leaves it alone until
		// that date. Nothing changes state on the day, the hold simply stops
		// applying. A manual search is not affected.
		if until, ok := upcoming[book.ID]; ok {
			slog.Debug("skipping wanted search: the book is upcoming and not released yet",
				"book", book.Title, "bookID", book.ID, "releases", until)
			continue
		}
		// A split edition part of a book the library already has or is
		// already looking for is not a missing volume (#3048). Searching it
		// downloads text that is already on the shelf. The row stays as it
		// is; the series page offers to unmonitor it.
		if whole, ok := splitParts[book.ID]; ok {
			slog.Debug("skipping wanted search: the book is a split edition part of a book already in the library",
				"book", book.Title, "bookID", book.ID, "wholeBookID", whole)
			continue
		}
		formats, skip := formatsNotInFlight(&book, inFlight[book.ID])
		if len(formats) == 0 {
			slog.Debug("skipping wanted search: "+skip, "book", book.Title)
			continue
		}
		searchQueue = append(searchQueue, wantedSearch{book: book, formats: formats})
	}
	return searchQueue
}

// formatsNotInFlight returns the formats of book that still need a search once
// the ones that already have a download in flight are taken out. held is the
// book's entry in inFlightFormatsByBook. When nothing is left it also returns
// the reason, for the log. The wanted sweep and SearchAndGrabBook both use it,
// so the Search and Monitor buttons follow the same rule as the sweep (#4257).
func formatsNotInFlight(book *models.Book, held map[string]bool) (formats []string, skip string) {
	// A book monitored for a SINGLE format has only one slot a download can
	// be filling, whatever container tokens the release title happens to
	// carry, so the book's own media type settles it and inference is not
	// consulted at all. This is the precedence importer.downloadFormat
	// already applies to the same question (#1885). Without it an audiobook
	// release that names a PDF booklet but no audio container ("(Unabridged)
	// [64kbps] [PDF]") resolves to "ebook", the audiobook slot reads as
	// free, and the sweep grabs a second copy of the release that is
	// already downloading.
	if book.MediaType == models.MediaTypeEbook || book.MediaType == models.MediaTypeAudiobook {
		if len(held) > 0 {
			return nil, "a grab is already in flight for this single-format book"
		}
	}
	// An unresolvable format blocks the whole book: guessing wrong here
	// means grabbing a second release for a format that is already on its
	// way, which is the bug the in-flight filter exists to prevent.
	if held[""] {
		return nil, "a grab of an undetermined format is already in flight for this book"
	}
	formats = make([]string, 0, 2)
	for _, mediaType := range neededFormats(book) {
		if held[mediaType] {
			continue
		}
		formats = append(formats, mediaType)
	}
	if len(formats) == 0 {
		return nil, "every format this book needs already has a grab in flight"
	}
	return formats, ""
}

// upcomingHolds maps the id of every book held out of the search until a future
// release date (#2523) to that date. A lookup failure holds nothing, so a
// broken query can never stop the sweep.
func (s *Scheduler) upcomingHolds(ctx context.Context) map[int64]time.Time {
	holds, err := s.books.SearchHolds(ctx, time.Now())
	if err != nil {
		slog.Warn("failed to list upcoming holds; searching every wanted book", "error", err)
		return nil
	}
	return holds
}

// coveredSplitEditionParts maps the id of every book that is a split edition
// part of a whole already in the library to that whole's id (#3048). A lookup
// failure skips nothing, so a broken query can never stop the sweep.
func (s *Scheduler) coveredSplitEditionParts(ctx context.Context) map[int64]int64 {
	parts, err := s.books.ListCoveredSplitEditionParts(ctx, 0)
	if err != nil {
		slog.Warn("failed to list split edition parts; searching every wanted book", "error", err)
		return nil
	}
	covered := make(map[int64]int64, len(parts))
	for _, p := range parts {
		covered[p.BookID] = p.WholeBookID
	}
	return covered
}

// inFlightFormatsByBook maps a book id to the set of media types that already
// have a download working toward an import. The empty-string key is the
// catch-all for a download whose format could not be determined; the caller
// treats it as blocking every format of that book.
func (s *Scheduler) inFlightFormatsByBook(ctx context.Context) map[int64]map[string]bool {
	inFlight := make(map[int64]map[string]bool)
	if s.downloads == nil {
		return inFlight
	}
	// One query over all the in-flight states, not one per state (#2370).
	active, derr := s.downloads.ListByStatuses(ctx, inFlightDownloadStates...)
	if derr != nil {
		slog.Warn("failed to list in-flight downloads", "error", derr)
	}
	for i := range active {
		d := &active[i]
		if d.BookID == nil {
			continue
		}
		if inFlight[*d.BookID] == nil {
			inFlight[*d.BookID] = make(map[string]bool, 2)
		}
		inFlight[*d.BookID][downloadMediaType(d)] = true
	}
	return inFlight
}

// downloadMediaType resolves which format slot a download is working toward,
// or "" when the release names containers of both kinds or none at all.
//
// A download row carries no media type of its own, so this reads the same two
// sources importer.formatForRelease does: the container tokens in the release
// title, plus the Quality token the grab recorded. It is deliberately the more
// cautious of the two — where the importer breaks a both-kinds tie on an
// "unabridged"/"audiobook" marker in the title, this returns "" and lets the
// caller block the whole book. The importer is deciding where a file it already
// has should go; this is deciding whether to spend a grab, and a wrong guess
// here buys a duplicate release.
//
// It reads the download alone and can still be wrong: an audiobook naming only
// a PDF booklet, or a book whose own title contains a container token ("Lit"),
// reads as an ebook. wantedSearchQueue therefore consults it only for a
// media_type=both book, where the release is the sole per-download signal. For
// a single-format book the book's own media type settles the slot.
func downloadMediaType(dl *models.Download) string {
	if dl == nil {
		return ""
	}
	// The grab's own stamp (#1964) outranks anything read from the title. A
	// title with no format token would otherwise block both formats of a dual
	// format book.
	if dl.MediaType == models.MediaTypeEbook || dl.MediaType == models.MediaTypeAudiobook {
		return dl.MediaType
	}
	var audiobook, ebook bool
	mark := func(mediaType string) {
		switch mediaType {
		case models.MediaTypeAudiobook:
			audiobook = true
		case models.MediaTypeEbook:
			ebook = true
		}
	}
	for _, token := range indexer.ReleaseFormats(dl.Title) {
		mark(indexer.MediaTypeForFormat(token))
	}
	// Quality is normally one of the title's own tokens, but it is what the
	// grab actually recorded and a title can be edited or absent, so it counts.
	mark(indexer.MediaTypeForFormat(dl.Quality))
	switch {
	case audiobook && !ebook:
		return models.MediaTypeAudiobook
	case ebook && !audiobook:
		return models.MediaTypeEbook
	default:
		return ""
	}
}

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

// describeIndexerFailures annotates a grab's history payload with the part of
// the indexer pool that never answered (#1936).
//
// A failing indexer returns zero results and is otherwise indistinguishable
// from one that genuinely had nothing, so a grab decided on a shrunken pool
// used to leave no evidence at all: no history row, no field on the download,
// nothing above debug in the log. If the better release was on one of the
// indexers that failed, it simply was not grabbed and nothing said why.
//
// This is deliberately a record and not a policy. What gets grabbed is
// unchanged; whether to defer a marginal grab when part of the pool is down is
// a separate decision worth making on purpose rather than as a side effect.
//
// A healthy pool adds no keys at all, so the common case stays clean.
func describeIndexerFailures(payload map[string]any, failed []indexer.IndexerDebug, attempted int) {
	if len(failed) == 0 {
		return
	}
	details := make([]map[string]any, 0, len(failed))
	for _, f := range failed {
		details = append(details, map[string]any{
			"indexerId":   f.IndexerID,
			"indexerName": f.IndexerName,
			"error":       f.Error,
		})
	}
	payload["indexersFailed"] = fmt.Sprintf("%d of %d", len(failed), attempted)
	payload["indexerFailures"] = details
}

// addJob registers fn under name on spec, wrapped by runJob. A spec cron
// cannot parse is logged with the job name and the job is skipped; it never
// panics, so one bad interval cannot take the other jobs down with it.
func (s *Scheduler) addJob(spec, name string, fn func()) {
	if _, err := s.cron.AddFunc(spec, runTrackedJob(name, fn, s.jobs.succeeded)); err != nil {
		slog.Error("scheduler: could not register job", "job", name, "spec", spec, "error", err)
		return
	}
	s.jobs.register(name, everyInterval(spec))
}
