package scheduler

import (
	"context"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/searchruns"
)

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

// WithBookFileSizes enables the size backfill: a pass at startup and then
// daily that stats book_files rows whose size is still unknown (#4216).
func (s *Scheduler) WithBookFileSizes(r *db.BookFileRepo) {
	s.fileSizes = r
}

// WithNotifier attaches a webhook event notifier so auto-grab successes
// publish EventGrabbed (issue #849). Manual grabs from the queue page already
// fire via QueueHandler; without this wiring the auto-grab path (wanted-scan,
// on-add hook, bulk grab, recommendation grab, series grab) was silent.
func (s *Scheduler) WithNotifier(n eventNotifier) {
	s.notif = n
}

// backupJob takes a database backup when one is due.
type backupJob interface{ Run(ctx context.Context) }

// WithBackups attaches the scheduled database backup (#4425). Must be called
// before Start.
func (s *Scheduler) WithBackups(b backupJob) {
	s.backups = b
}
