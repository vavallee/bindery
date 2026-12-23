package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/abs"
	"github.com/vavallee/bindery/internal/api"
	"github.com/vavallee/bindery/internal/auth"
	oidcauth "github.com/vavallee/bindery/internal/auth/oidc"
	"github.com/vavallee/bindery/internal/backup"
	"github.com/vavallee/bindery/internal/bookhydrate"
	"github.com/vavallee/bindery/internal/bookorbit"
	"github.com/vavallee/bindery/internal/calibre"
	"github.com/vavallee/bindery/internal/config"
	"github.com/vavallee/bindery/internal/covers"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/grimmory"
	"github.com/vavallee/bindery/internal/hardcoverlistsyncer"
	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/logbuf"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/metadata/dnb"
	"github.com/vavallee/bindery/internal/metadata/hardcover"
	"github.com/vavallee/bindery/internal/metadata/openlibrary"
	"github.com/vavallee/bindery/internal/metrics"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/notifier"
	"github.com/vavallee/bindery/internal/opds"
	"github.com/vavallee/bindery/internal/prowlarr"
	"github.com/vavallee/bindery/internal/recommender"
	"github.com/vavallee/bindery/internal/scheduler"
	"github.com/vavallee/bindery/internal/searchruns"
	"github.com/vavallee/bindery/internal/telemetry"
	"github.com/vavallee/bindery/internal/useragent"
	"github.com/vavallee/bindery/internal/webui"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

// Aliases for the two spellings the Google Books API key has been stored
// under. They live in internal/api so isSecretSetting and this reader cannot
// drift apart again: a copy here is what let the key stay readable through
// GET /setting (#2351).
const (
	settingGoogleBooksAPIKey       = api.SettingGoogleBooksAPIKey
	legacySettingGoogleBooksAPIKey = api.LegacySettingGoogleBooksAPIKey
)

func main() {
	// Healthcheck subcommand — used by the Docker HEALTHCHECK directive.
	// Hits the local /api/v1/health endpoint and exits 0 on 200, else 1.
	// Runs before config load so it works with a minimal environment.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		runHealthcheck()
		return
	}

	cfg := config.Load()

	// Offline database maintenance — `bindery db-check` / `bindery db-repair`
	// (see dbcheck.go). These exist for an instance that cannot get past
	// migrations, so they run before anything else touches the database and
	// never return.
	runDBMaintenance(cfg.DBPath)
	runDBFKCheckFromEnv(cfg.DBPath)

	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	// Ring buffer captures the last 1000 entries for the UI log viewer.
	// Tee sends every record to both stdout (JSON) and the ring.
	ring := logbuf.New(logbuf.DefaultCapacity)
	ring.SetLevel(level)
	stdoutHandler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})
	slog.SetDefault(slog.New(logbuf.NewTee(stdoutHandler, ring)))

	// Install the canonical User-Agent before any HTTP client constructs
	// requests. Every external client reads from this singleton.
	useragent.Set(version)

	// Install the outbound proxy (if configured) before any HTTP client is
	// constructed, so the remote-facing clients pick up the shared transport.
	// Log only the scheme and host — never the userinfo, which may carry
	// credentials.
	if proxyURL, err := httpsec.ConfigureOutboundProxy(cfg.OutboundProxy, cfg.OutboundProxyNoProxy, cfg.OutboundProxyBypassLocal); err != nil {
		slog.Warn("outbound proxy disabled — invalid BINDERY_OUTBOUND_PROXY", "error", err)
	} else if proxyURL != nil {
		slog.Info("outbound proxy enabled",
			"scheme", proxyURL.Scheme, "host", proxyURL.Host,
			"bypassLocal", cfg.OutboundProxyBypassLocal)
	}

	if httpsec.LinkLocalServicesEnabled() {
		slog.Warn(httpsec.LinkLocalServicesEnvVar + " is on: the service URLs you type (indexers, Prowlarr, download clients, Audiobookshelf, Grimmory, Calibre plugin) may use link-local addresses. Cloud metadata addresses stay blocked.")
	}

	slog.Info("starting bindery",
		"version", version,
		"commit", commit,
		"port", cfg.Port,
		"dbPath", cfg.DBPath,
		"dataDir", cfg.DataDir,
		"userAgent", useragent.Get(),
	)

	// Validate config before anything else touches the filesystem or network.
	// Warnings are logged inline; a non-nil return means a clearly broken
	// config (e.g. an unparseable OIDC redirect URL) and is treated as fatal.
	if err := cfg.Validate(slog.Default()); err != nil {
		slog.Error("configuration error — refusing to start", "error", err)
		os.Exit(1)
	}

	// Fail fast if BINDERY_PUID/PGID is set but the container isn't running
	// as that UID/GID. See cmd/bindery/uidcheck.go for the full rationale.
	checkPUIDPGID()

	// Database
	database, err := db.Open(cfg.DBPath, dbOpenOptions(cfg)...)
	if err != nil {
		slog.Error("failed to open database", "error", err)
		os.Exit(1)
	}
	defer database.Close()
	readPool := openReadPool(cfg.DBPath) // polled reads off the writer (#2147)
	defer closeReadPool(readPool)

	// Repos
	// Persistent log store — extend the slog pipeline to also write to SQLite.
	logRepo := db.NewLogRepo(database)
	logDBHandler := db.NewLogSlogHandler(logRepo, level)
	slog.SetDefault(slog.New(logbuf.NewTee(logbuf.NewTee(stdoutHandler, ring), logDBHandler)))
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := logDBHandler.Stop(shutdownCtx); err != nil {
			slog.Warn("log handler shutdown timed out", "error", err)
		}
	}()

	authorRepo := db.NewAuthorRepo(database)
	authorAliasRepo := db.NewAuthorAliasRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	absImportRunRepo := db.NewABSImportRunRepo(database)
	absImportRunEntityRepo := db.NewABSImportRunEntityRepo(database)
	absProvenanceRepo := db.NewABSProvenanceRepo(database)
	absConflictRepo := db.NewABSMetadataConflictRepo(database)
	absReviewRepo := db.NewABSReviewItemRepo(database)
	calibreImportRunRepo := db.NewCalibreImportRunRepo(database)
	calibreSnapshotRepo := db.NewCalibreEntitySnapshotRepo(database)
	calibreProvenanceRepo := db.NewCalibreProvenanceRepo(database)
	indexerRepo := db.NewIndexerRepo(database)
	dlClientRepo := db.NewDownloadClientRepo(database)
	downloadRepo := db.NewDownloadRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	historyRepo := db.NewHistoryRepo(database)
	blocklistRepo := db.NewBlocklistRepo(database)
	pendingReleaseRepo := db.NewPendingReleaseRepo(database)
	notificationRepo := db.NewNotificationRepo(database)
	qualityProfileRepo := db.NewQualityProfileRepo(database)
	seriesRepo := db.NewSeriesRepo(database)
	rootFolderRepo := db.NewRootFolderRepo(database)
	importListRepo := db.NewImportListRepo(database)
	prowlarrRepo := db.NewProwlarrRepo(database)
	metadataProfileRepo := db.NewMetadataProfileRepo(database)
	delayProfileRepo := db.NewDelayProfileRepo(database)
	userRepo := db.NewUserRepo(database)
	// One denylist instance, shared by the logout handler and the auth
	// middleware, so a logout is seen by the very next request.
	sessionRevocations := db.NewSessionRevocations(database)

	// Auth bootstrap: seed the API key and session secret on first boot if
	// they're missing, so Bindery is never "open by default". If the user has
	// explicitly set BINDERY_API_KEY in the env (legacy path), we honour it as
	// the seed value so existing integrations keep working after upgrade.
	ctxBoot := context.Background()
	if err := bootstrapAuth(ctxBoot, settingsRepo, cfg.APIKey); err != nil {
		slog.Error("auth bootstrap failed", "error", err)
		os.Exit(1)
	}

	// Process-lifecycle context. Unlike a per-request context this is not tied
	// to any single HTTP request; it is cancelled when the process receives
	// SIGINT/SIGTERM (graceful shutdown). Long-lived background goroutines —
	// the scheduler's cron jobs, the recommendations refresh, and the bulk
	// search fan-out — derive from this so they observe shutdown instead of
	// running against a context that never cancels. See #550 and #846.
	//
	// Declared before any scheduler closure that needs to capture it (the
	// Calibre mode resolver below) and threaded into NewBulkHandler/
	// NewAuthorHandler/NewCalibreHandler/NewRecommendationHandler via the
	// WithLifetimeCtx / WithAppContext builders.
	appCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Background-jobs group. Detached jobs (ABS import, Grimmory bulk sync,
	// manual library scan, and the startup syncs below) run on this group's
	// shutdown-scoped context instead of context.WithoutCancel(request) /
	// context.Background(). That context is deliberately NOT derived from any
	// HTTP request (a response returning must not cancel the job) NOR from
	// appCtx: it is cancelled only when bgJobs.Shutdown() runs, which happens
	// AFTER srv.Shutdown during process teardown. So in-flight jobs keep making
	// progress while HTTP connections drain, then get the drain grace window —
	// measured from drain start — to wind down before database.Close(). The
	// group's WaitGroup lets that drain complete before the deferred DB close,
	// so jobs never race DB teardown (#1458). Drain step is below, after
	// srv.Shutdown.
	bgJobs := jobs.NewGroup(context.Background())

	// Parse trusted-proxy CIDRs once at startup (shared by trustedProxyMiddleware
	// and the proxy-auth identity check).
	trustedCIDRs := parseTrustedProxyCIDRs(os.Getenv("BINDERY_TRUSTED_PROXY"))

	// Warn loudly when the trusted-proxy allowlist effectively trusts every
	// possible peer (0.0.0.0/0 or ::/0). In that shape every client's
	// X-Forwarded-For header is honoured, defeating the login rate-limiter
	// (which keys off the post-RealIP `RemoteAddr`) and any other per-IP
	// decision in the stack. Operators sometimes do this in Helm charts to
	// silence the proxy-mode safety gate without thinking through the
	// implication; surfacing it at boot makes the misconfiguration obvious.
	for _, c := range trustedCIDRs {
		ones, bits := c.Mask.Size()
		if ones == 0 && bits > 0 {
			slog.Warn("BINDERY_TRUSTED_PROXY entry trusts every peer — login rate-limiter and per-IP decisions are effectively disabled",
				"cidr", c.String())
		}
	}

	// Effective auth mode at boot. bootstrapAuth has already defaulted the
	// setting, so an absent or empty row only happens on a settings read error;
	// ParseMode's fail-safe answer for anything unrecognised is ModeEnabled.
	bootAuthMode := auth.ModeEnabled
	if s, _ := settingsRepo.Get(ctxBoot, api.SettingAuthMode); s != nil && s.Value != "" {
		bootAuthMode = auth.ParseMode(s.Value)
	}

	// Safety gate: proxy auth mode requires at least one trusted proxy CIDR so
	// that the identity header cannot be forged by arbitrary LAN hosts.
	if bootAuthMode == auth.ModeProxy {
		if len(trustedCIDRs) == 0 {
			slog.Error("proxy auth mode is active but BINDERY_TRUSTED_PROXY is empty — refusing to start (any host could forge the identity header)")
			os.Exit(1)
		}
		slog.Info("proxy auth mode: trusted proxies", "cidrs", trustedCIDRs)
	}

	// Local-only mode gets a warning rather than the gate proxy mode has:
	// running Bindery directly on a LAN with no proxy in front is a perfectly
	// good deployment and must keep working. Behind a proxy it is not, because
	// the TCP peer is then the proxy's own private address.
	auth.WarnIfLocalOnlyWithoutTrustedProxy(bootAuthMode, trustedCIDRs)

	// BINDERY_ALLOWED_HOSTS is read per request, so a bad entry would
	// otherwise be ignored in silence, and a bare "*" (the Host check's
	// opt out) deserves a line of its own whatever the boot mode: the mode
	// can be switched to local-only or disabled at runtime.
	auth.WarnAllowedHostsConfig()

	// Same shape, different assumption: an operator who added a second account
	// through Settings has no way to learn that the two accounts share one
	// library until they look at it. A count read failure is not worth a line
	// of its own here; the rest of startup will report it soon enough.
	if n, err := userRepo.Count(ctxBoot); err == nil {
		auth.WarnIfMultiUserWithoutTenancy(n)
	}

	// Login rate limiter: thresholds are configurable via BINDERY_RATE_LIMIT_MAX_FAILURES
	// and BINDERY_RATE_LIMIT_WINDOW_MINUTES; defaults match the original Sonarr-style posture.
	loginLimiter := auth.NewLoginLimiter(cfg.RateLimitMaxFailures, time.Duration(cfg.RateLimitWindowMinutes)*time.Minute)

	// Metadata providers
	olClient := openlibrary.New()
	dnbClient := dnb.New()

	dailyQuota := hardcover.NewDailyQuota(settingsRepo)
	hcClient := hardcover.New().WithDailyQuota(dailyQuota).WithTokenSource(func(ctx context.Context) string {
		return api.GetHardcoverAPIToken(ctx, settingsRepo)
	})

	// The primary provider and the enrichers come from settings
	// (metadata.primary_provider, the Google Books key, the Hardcover token).
	// metaProviders builds them here and again whenever one of those settings
	// is saved, so a change applies to the next lookup without a restart
	// (#1771); see SettingsHandler.WithChangeHook below.
	metaProviders := newMetadataProviders(settingsRepo, olClient, dnbClient, hcClient)
	bootProviders := metaProviders.build(ctxBoot)
	bootProviders.log("metadata providers configured")
	metaAgg := metadata.NewAggregator(bootProviders.primary, bootProviders.enrichers...)
	metaAgg.SetAuthorEnrichers(bootProviders.authorEnrichers...)
	metaAgg.SetAudiobookSourcesDisabled(bootProviders.audibleOff, bootProviders.audnexOff)
	metaAgg.SetAudnexRegion(bootProviders.audnexRegion)

	// Optional CLI subcommand: `bindery migrate {csv,readarr} <path>`.
	// Runs the import and exits; does not start the HTTP server. Useful
	// for bulk first-time imports from a shell.
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		runMigrate(cfg, authorRepo, indexerRepo, dlClientRepo, blocklistRepo, settingsRepo, metaAgg)
		return
	}

	// Read-only report of Hardcover ids that more than one series holds, from
	// before the guards in SeriesRepo (#3368). Merge them from the series page.
	if dups, err := seriesRepo.ListHardcoverDuplicates(ctxBoot); err != nil {
		slog.Warn("could not check for duplicate hardcover series", "error", err)
	} else {
		for _, d := range dups {
			slog.Warn("several series share one hardcover id; merge them from the series page",
				"hardcoverId", d.HardcoverSeriesID, "seriesIds", d.SeriesIDs)
		}
	}

	// Optional CLI subcommand: `bindery reconcile-series`.
	// Re-fetches OpenLibrary series data for every already-ingested book and
	// populates the series / series_books tables. Run once when upgrading from
	// a version that did not populate series during ingestion.
	if len(os.Args) > 1 && os.Args[1] == "reconcile-series" {
		runReconcileSeries(authorRepo, bookRepo, seriesRepo, metaAgg)
		return
	}

	// Notifier — constructed early so it can be passed into the import scanner,
	// scheduler, and download-client health store before they start firing
	// events. Before issue #849 was fixed, this was constructed only after
	// scheduler.Start() and only injected into QueueHandler, which is why
	// auto-grab / import / download-failure events never reached webhooks.
	// Events go through the outbox (#4059), so no caller waits on a webhook.
	notificationDeliveryRepo := db.NewNotificationDeliveryRepo(database)
	notif := notifier.New(notificationRepo).WithOutbox(notificationDeliveryRepo, bgJobs)

	// Download-client health store. Constructed here rather than next to the
	// handlers because the scheduler registers its periodic re-probe during
	// Start(), which runs before that point (#2029).
	downloadHealth := downloader.NewHealthStore().WithNotifier(notif)

	// Indexer searcher. Health recording persists whether each indexer answered
	// its last search, so a suspended account or a revoked API key shows up in
	// Settings and notifies once, instead of only appearing in an interactive
	// search panel nobody opens unless they already suspect a problem (#1935).
	idxSearcher := indexer.NewSearcher().
		WithHealth(indexerRepo).
		WithHealthNotifier(notif).
		WithQuota(indexerRepo)

	// Import scanner
	namingTemplate := defaultNamingTemplate(settingsRepo)
	audiobookTemplate := audiobookNamingTemplate(settingsRepo)
	importScanner := importer.NewScanner(
		downloadRepo, dlClientRepo, bookRepo, authorRepo, historyRepo,
		cfg.LibraryDir, cfg.AudiobookDir, namingTemplate, audiobookTemplate,
		cfg.DownloadPathRemap,
	)
	importScanner.WithNotifier(notif)
	// A download grabbed without a book is matched only against its owner's
	// books under tenancy, unless the owner is an admin.
	importScanner.WithUsers(userRepo)
	// Re-check the actual downloaded file against the author's quality profile
	// before importing it, and blocklist a release rejected that way so the
	// next search does not grab it again (#1782).
	importScanner.WithFormatEnforcement(qualityProfileRepo, blocklistRepo)
	// Same for the file's declared language against the author's metadata
	// profile: a downloaded EPUB in a language the profile does not allow is
	// rejected and blocklisted instead of relabelling the book (#2998).
	importScanner.WithLanguageEnforcement(metadataProfileRepo, blocklistRepo)
	// And the file's own title and author against the book it was grabbed for,
	// with the author's aliases standing in for the author, so a pen name such
	// as "Franklin W. Dixon" is not read as a different writer (#3015).
	importScanner.WithAuthorAliases(authorAliasRepo)
	importScanner.WithClientHealth(downloadHealth)
	importScanner.WithJobs(bgJobs) // drain manual scans on shutdown (#1458)

	// Grimmory push pipeline (#826). Config is loaded live per push, so the
	// Settings toggle takes effect without a restart.
	grimmoryPushRepo := db.NewGrimmoryPushRepo(database)
	grimmoryLoadPushCfg := func() grimmory.PushConfig {
		return api.LoadGrimmoryConfig(settingsRepo).PushConfig()
	}
	grimmoryPusher := grimmory.NewPusher(grimmoryLoadPushCfg, grimmoryPushRepo)
	importScanner.WithGrimmory(grimmoryPusher)
	// The library scan leaves the download folders out when a client saves
	// inside a library root.
	wireScanDownloadDirs(importScanner, cfg)

	// Wire ABS post-import scan notification (Bug #10). The notifier reads ABS
	// config from settings at call time so that config changes (URL, API key,
	// library IDs) take effect without restarting Bindery.
	importScanner.WithABSNotifier(
		abs.NewScanNotifier(settingsRepo),
		func() []string {
			cfg := api.LoadABSConfig(context.Background(), settingsRepo)
			if !cfg.Enabled {
				return nil
			}
			return cfg.LibraryIDs
		},
	)

	mediaServersHandler := wireMediaServers(importScanner, settingsRepo)
	// The mode resolver is called from the importer on every scan; it must
	// observe shutdown when the scheduler is mid-tick, so it captures appCtx
	// (declared below) by closure rather than running on context.Background().
	// The boot-time reads on the next two lines use ctxBoot because appCtx
	// isn't constructed yet.
	modeResolver := func() calibre.Mode { return api.LoadCalibreMode(appCtx, settingsRepo) }
	// Both the mode and the client are resolved per delivery pass. The client
	// used to be built once here from the boot-time mode, which meant
	// switching mode in the UI, or correcting plugin_url, plugin_api_key or
	// push_path_remap, did nothing until a restart, and the resulting no-op
	// push was silent (#1355). The resolver caches by the settings that define
	// the client, so passes still reuse one connection pool.
	calibreLoadConfig := func() calibre.Config {
		return api.LoadCalibreConfig(appCtx, settingsRepo)
	}
	calibreAdders := calibre.NewAdderResolver(calibreLoadConfig)
	calibreCfg := api.LoadCalibreConfig(ctxBoot, settingsRepo)
	switch api.LoadCalibreMode(ctxBoot, settingsRepo) {
	case calibre.ModePlugin:
		slog.Info("calibre integration enabled", "mode", "plugin", "url", calibreCfg.PluginURL)
	case calibre.ModeCalibredb:
		slog.Info("calibre integration enabled", "mode", "calibredb")
	}

	// Library import (read side). Importer holds live progress state in
	// memory so the UI can poll /calibre/import/status while a long scan
	// runs. A single instance is shared between the API handler and the
	// startup-sync branch below — both paths share the "only one import
	// at a time" guard.
	// Covers Bindery stores itself (#2564): a Calibre library import copies
	// each book's cover.jpg here and the image proxy serves it back as a
	// bindery-cover: reference. Lives beside image-cache in the data dir
	// but outside it, because the image cache evicts by age and these have
	// no upstream to refetch from.
	coverStore := covers.NewStore(filepath.Join(cfg.DataDir, "covers"))
	importScanner.WithCoverStore(coverStore)
	calibreImporter := calibre.NewImporter(authorRepo, authorAliasRepo, bookRepo, editionRepo, settingsRepo).
		WithRunTracking(calibreImportRunRepo, calibreSnapshotRepo, calibreProvenanceRepo).
		WithSeries(seriesRepo).
		WithCoverStore(coverStore)
	// Remote covers are downloaded here before calibredb or the plugin can
	// be handed one.
	calibreCovers := calibre.CoverSource{Store: coverStore, CacheDir: filepath.Join(cfg.DataDir, "calibre-covers")}
	// Calibre deliveries (#2832): imports queue each ebook file and kick the
	// worker, and a one minute scheduler job retries whatever is still
	// pending, so a book imported while Calibre is closed arrives once it is
	// back. The jobs group drains an in-flight pass before the database
	// closes.
	calibreDeliveryRepo := db.NewCalibreDeliveryRepo(database)
	calibreDeliverer := calibre.NewDeliverer(calibreDeliveryRepo, bookRepo,
		modeResolver, calibreLoadConfig, calibreAdders.For).
		WithMetadata(authorRepo, editionRepo, seriesRepo).
		// A book with no editions on record, as every list synced book is,
		// gets its Hardcover editions fetched when it reaches Calibre (#1853).
		WithEditionHydrator(bookhydrate.EditionsOnly(editionRepo, func(ctx context.Context, foreignID string) ([]models.Edition, error) {
			return metaAgg.GetEditionsFromProvider(ctx, "hardcover", foreignID)
		}), func(b *models.Book) bool { return bookhydrate.IsHardcoverBook(b, "") }).
		WithCovers(calibreCovers).
		WithJobs(bgJobs).
		// In pull (#2833) the plugin fetches from /bridge/v1 and the
		// push pass stands down.
		WithTransport(func() calibre.Transport { return api.LoadCalibreTransport(appCtx, settingsRepo) })
	importScanner.WithCalibreDeliveries(modeResolver, calibreDeliverer)
	// Rows written by importers older than #2564 hold the library's host
	// path in editions.image_url; rewrite them into servable references now
	// that the store exists. Runs in the background so a slow or unmounted
	// library volume never delays startup, and it is safe to run again.
	bgJobs.Go("calibre-cover-repair", func(ctx context.Context) {
		if _, err := calibreImporter.RepairLocalCovers(ctx); err != nil {
			slog.Warn("calibre cover repair failed", "error", err)
		}
	})
	// One gate for every importer built on the Audiobookshelf engine: each
	// run matches against an author list loaded once, so two at a time could
	// each create the author the other just made.
	importRunGate := abs.NewRunGate()
	absImporter := abs.NewImporter(authorRepo, authorAliasRepo, bookRepo, editionRepo, seriesRepo, settingsRepo, absImportRunRepo, absImportRunEntityRepo, absProvenanceRepo, absReviewRepo, absConflictRepo).
		WithVersion(version).
		WithStoragePaths(cfg.LibraryDir, cfg.AudiobookDir, rootFolderRepo).
		WithMetadata(metaAgg).
		WithSeriesMatchState(db.NewABSSeriesMatchRepo(database)).
		WithEnhancedHardcoverSeriesEnabled(func(ctx context.Context) bool {
			return api.HardcoverFeatureStateFor(ctx, settingsRepo, cfg.EnhancedHardcoverAPI).EnhancedHardcoverAPI
		}).
		WithJobs(bgJobs). // drain in-flight imports on shutdown (#1458)
		WithRunGate(importRunGate).
		WithRunSource(abs.DefaultSourceID)
	// The BookOrbit importer (#1927) drives a second instance of the same
	// engine, so authors, books and series dedupe exactly as they do for
	// Audiobookshelf. It gets no review queue and no conflict store: both
	// screens act on Audiobookshelf's configuration. An ambiguous match is
	// reported on the run instead.
	bookOrbitImporter := bookorbit.NewImporter(
		abs.NewImporter(authorRepo, authorAliasRepo, bookRepo, editionRepo, seriesRepo, settingsRepo, absImportRunRepo, absImportRunEntityRepo, absProvenanceRepo, nil, nil).
			WithVersion(version).
			WithStoragePaths(cfg.LibraryDir, cfg.AudiobookDir, rootFolderRepo).
			WithMetadata(metaAgg).
			WithJobs(bgJobs).
			WithRunGate(importRunGate).
			WithItemProgress(db.NewImportItemProgressRepo(database)), // resumes a stopped run (#4264)
	).WithUserAgent(abs.UserAgent(version))
	storedABS := api.LoadABSConfig(ctxBoot, settingsRepo)
	resumeCfg := abs.ImportConfig{
		SourceID:   abs.DefaultSourceID,
		BaseURL:    storedABS.BaseURL,
		APIKey:     storedABS.APIKey,
		LibraryID:  storedABS.LibraryID,
		LibraryIDs: storedABS.LibraryIDs,
		PathRemap:  storedABS.PathRemap,
		Label:      storedABS.Label,
		Enabled:    storedABS.Enabled,
	}
	if resumed, err := absImporter.ResumeInterrupted(ctxBoot, resumeCfg); err != nil {
		slog.Warn("abs interrupted import resume skipped", "error", err)
	} else if resumed {
		slog.Info("abs interrupted import resumed from checkpoint")
	}
	if syncOnStartup(settingsRepo) {
		cfg := api.LoadCalibreConfig(ctxBoot, settingsRepo)
		switch {
		case !cfg.LibraryImportEnabled:
			slog.Info("calibre sync_on_startup is on but library import is disabled — skipping")
		case cfg.Enabled && cfg.LibraryPath != "":
			slog.Info("calibre sync_on_startup enabled — kicking off library import")
			libPath := cfg.LibraryPath
			bgJobs.Go("calibre-startup-import", func(ctx context.Context) {
				if _, err := calibreImporter.Run(ctx, libPath); err != nil {
					slog.Warn("calibre startup import failed", "error", err)
				}
			})
		default:
			slog.Info("calibre sync_on_startup is on but integration is not configured — skipping")
		}
	}

	// Prowlarr startup sync: kick off sync for all enabled instances that have
	// sync_on_startup set. Runs concurrently so it doesn't block server start.
	{
		prowlarrTimeout := api.LoadProwlarrTimeout(context.Background(), settingsRepo)
		instances, _ := prowlarrRepo.List(context.Background())
		for _, inst := range instances {
			if !inst.Enabled || !inst.SyncOnStartup {
				continue
			}
			inst := inst // capture
			bgJobs.Go("prowlarr-startup-sync", func(ctx context.Context) {
				client := prowlarr.NewWithTimeout(inst.URL, inst.APIKey, prowlarrTimeout)
				syncer := prowlarr.NewSyncer(client, indexerRepo, prowlarrRepo)
				if _, err := syncer.Sync(ctx, inst.ID); err != nil {
					slog.Warn("prowlarr startup sync failed", "instance", inst.Name, "error", err)
				}
			})
		}
	}

	// Scheduler
	sched := scheduler.New(appCtx, importScanner, idxSearcher, metaAgg,
		authorRepo, bookRepo, indexerRepo, downloadRepo, dlClientRepo, settingsRepo, blocklistRepo)
	sched.WithHistory(historyRepo)
	backupSchedule := backup.NewSchedule(backup.NewStore(database, cfg.DBPath, cfg.DataDir), settingsRepo)
	sched.WithBackups(backupSchedule)
	sched.WithBookFileSizes(db.NewBookFileRepo(database))
	sched.WithAliases(authorAliasRepo)
	sched.WithSeries(seriesRepo)
	sched.WithMetadataProfiles(metadataProfileRepo)
	sched.WithQualityProfiles(qualityProfileRepo)
	sched.WithEditions(editionRepo)
	sched.WithDelayProfiles(delayProfileRepo)
	sched.WithPendingReleases(pendingReleaseRepo)
	sched.WithStoragePaths(cfg.DownloadDir, cfg.AudiobookDownloadDir)
	sched.WithDownloadClientHealth(downloadHealth, cfg.DownloadPathRemap)
	sched.WithNotifier(notif)
	sched.WithNotificationDeliverer(notif)
	// One log behind GET /search/last-debug, written by both the interactive
	// search handler and the scheduler's automatic searches (#2154).
	searchDebugLog := indexer.NewDebugLog()
	sched.WithSearchDebugLog(searchDebugLog)
	// One bounded, in memory store of search runs (#3133): handlers register a
	// run and return its id, the scheduler finishes it, GET /search/runs/{id}
	// reads it. Not persisted, so a restart forgets old runs.
	searchRuns := searchruns.NewStore(searchruns.DefaultMax, searchruns.DefaultTTL)
	sched.WithSearchRuns(searchRuns)
	// Register the Calibre importer as the 24-hour sync job. The scheduler
	// only fires the job when the syncer is non-nil, so no guard needed here.
	sched.WithCalibreSyncer(calibreImporter)
	sched.WithCalibreDeliverer(calibreDeliverer)

	// Recommendation engine (24-hour job, gated on recommendations.enabled).
	recRepo := db.NewRecommendationRepo(database)
	recEngine := recommender.New(bookRepo, authorRepo, seriesRepo, recRepo, settingsRepo)
	recEngine.WithOLClient(olClient)
	recEngine.WithHCClient(hcClient)
	recEngine.WithUsers(userRepo)
	slog.Info("hardcover wishlist integration enabled for recommendations when a token is configured")
	sched.WithRecommender(recEngine)
	sched.WithUsers(userRepo)

	// Register the Hardcover list syncer (24-hour job).
	hcSyncer := hardcoverlistsyncer.New(importListRepo, authorRepo, bookRepo).
		WithDailyQuota(dailyQuota).
		WithSeriesRepo(seriesRepo).
		WithSettings(settingsRepo). // default quality profile for list created authors (#3831)
		WithTokenSource(func(ctx context.Context) string {
			return api.GetHardcoverAPIToken(ctx, settingsRepo)
		}).
		WithAudiobookEnricher(metaAgg).
		WithSearcher(sched). // immediate search for books a sync makes wanted (#2722)
		WithJobs(bgJobs)     // drain a manual "Sync now" on shutdown (#1854)
	sched.WithHardcoverSyncer(hcSyncer)
	sched.WithLogRepo(logRepo, cfg.LogRetentionDays)
	sched.WithDownloadRetention(cfg.DownloadRetentionDays)

	// Anonymous install ping (opt-out via telemetry.enabled=false in settings).
	// The gatherer captures repo handles by closure and runs at ping time. It
	// must not block on network IO; all queries are local SQLite reads.
	// The errors gatherer adds coarse error-class counters from the log store
	// (ERROR/WARN counts plus the top-5 slog message constants over 24h,
	// never attrs) so topology-specific breakage — e.g. loopback-Prowlarr
	// SSRF rejections — shows up in aggregate without waiting on bug reports.
	telemetryClient := telemetry.New(settingsRepo, version).
		WithGatherer(buildTelemetryGatherer(indexerRepo, dlClientRepo, notificationRepo, userRepo, settingsRepo, historyRepo)).
		WithErrorsGatherer(telemetry.NewLogErrorsGatherer(logRepo))
	sched.WithTelemetry(telemetryClient)

	// Recover downloads wedged mid-import by a prior crash or timeout before the
	// scheduler starts polling. StateImporting / StateImportPending are
	// non-terminal with no automatic re-entry; this sweeps them to
	// StateImportFailed so the scanner's retry path picks them up
	// (issue #706 finding 1).
	importScanner.RecoverInterruptedImports(ctxBoot)

	sched.Start()
	defer sched.Stop()

	// OIDC manager — loaded from settings, reload on config change. The
	// redirect base URL is resolved per-request from the Login/Callback
	// handlers, falling back through (1) BINDERY_OIDC_REDIRECT_BASE_URL,
	// (2) X-Forwarded-* from a trusted proxy, (3) the request Host.
	oidcMgr := oidcauth.NewManager()
	if s, _ := settingsRepo.Get(ctxBoot, api.SettingOIDCProviders); s != nil && s.Value != "" {
		if ps, err := oidcauth.ParseProviders(s.Value); err == nil && len(ps) > 0 {
			oidcMgr.Reload(ctxBoot, ps)
			slog.Info("oidc: loaded providers from settings", "count", len(ps))
			if cfg.OIDCRedirectBaseURL == "" && len(trustedCIDRs) == 0 {
				slog.Warn("oidc: BINDERY_OIDC_REDIRECT_BASE_URL is unset and no trusted-proxy CIDRs are configured — callback URLs will be derived from the request Host header, which is the internal hostname behind a proxy. Set BINDERY_OIDC_REDIRECT_BASE_URL or BINDERY_TRUSTED_PROXY to fix.")
			}
		}
	}

	// Retry providers whose discovery failed (an IdP unreachable while we were
	// starting, say) so they recover without a restart.
	oidcMgr.Start(appCtx)

	// API handlers
	authHandler := api.NewAuthHandler(userRepo, settingsRepo, loginLimiter).
		WithSessionRevocations(sessionRevocations).
		WithLocalAuthEnabled(cfg.LocalAuthEnabled)
	oidcResolveBase := func(r *http.Request) string {
		return api.ResolveOIDCRedirectBase(r, cfg.OIDCRedirectBaseURL, trustedCIDRs)
	}
	oidcHandler := api.NewOIDCHandler(oidcMgr, userRepo, settingsRepo, authHandler, oidcResolveBase).
		WithBaseConfigured(cfg.OIDCRedirectBaseURL != "").
		WithOIDCAutoProvision(cfg.OIDCAutoProvision).
		WithOIDCEmailLink(cfg.OIDCEmailLink).
		WithLocalAuthEnabled(cfg.LocalAuthEnabled).
		WithOIDCDefaultRole(cfg.OIDCDefaultRole).
		WithOIDCAdminGroup(cfg.OIDCAdminGroup).
		WithOIDCGroupClaim(cfg.OIDCGroupClaim).
		WithLifetimeCtx(appCtx)
	userMgmtHandler := api.NewUserManagementHandler(userRepo).
		WithSettings(settingsRepo).
		WithLocalAuthEnabled(cfg.LocalAuthEnabled)
	searchHandler := api.NewSearchHandler(metaAgg, bookRepo, authorRepo)
	librarySearchHandler := api.NewLibrarySearchHandler(authorRepo, bookRepo, seriesRepo)
	duplicateReviewHandler := api.NewDuplicateReviewHandler(bookRepo, seriesRepo)
	// Collection dashboard figures (GET /stats/collection), cached per scope.
	statsHandler := api.NewStatsHandler(db.NewStatsRepo(database), bookRepo, settingsRepo, cfg.EnhancedHardcoverAPI)
	systemHealthHandler := newSystemHealthHandler(indexerRepo, idxSearcher, dlClientRepo, downloadHealth, downloadRepo, rootFolderRepo, sched, backupSchedule)
	// Library-root containment checker (Wave 1 / Bundle B): used by the book
	// and author delete handlers to refuse on-disk removal of any path that
	// isn't inside a configured root. Defaults to the legacy single-root env
	// vars so installs that never created a root_folders row still get the
	// check.
	libraryRoots := newLibraryRoots(cfg, rootFolderRepo)
	authorHandler := api.NewAuthorHandler(authorRepo, authorAliasRepo, bookRepo, seriesRepo, metaAgg, settingsRepo, metadataProfileRepo, sched).
		WithFinder(importScanner).
		WithHardcoverFeatureSettings(settingsRepo, cfg.EnhancedHardcoverAPI).
		WithEditionHydration(editionRepo).
		WithRoots(libraryRoots).
		WithLifetimeCtx(appCtx).
		WithSearchRuns(searchRuns).
		WithNotifier(notif). // bookAnnounced when a refresh or discovery adds books (#2236)
		WithJobs(bgJobs).    // drain an in-flight author catalogue sync on shutdown (#2371)
		WithCoverStore(coverStore)
	authorAliasHandler := api.NewAuthorAliasHandler(authorRepo, authorAliasRepo)
	bookHandler := api.NewBookHandler(bookRepo, metaAgg, historyRepo, sched).
		WithSearchRuns(searchRuns).
		WithSettings(settingsRepo).
		WithDownloads(downloadRepo).
		WithAuthors(authorRepo).
		WithSeries(seriesRepo).
		WithEditionHydration(editionRepo).
		WithRoots(libraryRoots).
		WithCoverStore(coverStore).
		WithBookOrbitLinks(absProvenanceRepo).
		WithLifetimeCtx(appCtx)
	// Interactive search records what it returns here, and a grab from a
	// non-admin account is held to it: it can grab a search result, not make
	// Bindery fetch a URL of its own choosing.
	searchResults := api.NewSearchResultRegistry()
	indexerHandler := api.NewIndexerHandler(indexerRepo, bookRepo, authorRepo, metadataProfileRepo, idxSearcher, settingsRepo, blocklistRepo).
		WithAliases(authorAliasRepo).
		WithSeries(seriesRepo).
		WithQualityProfiles(qualityProfileRepo).
		WithEditions(editionRepo).
		WithDownloadClients(dlClientRepo).
		WithSearchResults(searchResults).
		WithSearchDebugLog(searchDebugLog)
	if clients, err := dlClientRepo.List(ctxBoot); err == nil {
		downloader.RefreshDownloadClientHealthAsync(context.Background(), bgJobs, downloadHealth, clients, cfg.DownloadDir, cfg.AudiobookDownloadDir, cfg.DownloadPathRemap)
	} else {
		slog.Warn("download client startup health check skipped", "error", err)
	}
	setupStateHandler := api.NewSetupStateHandler(indexerRepo, dlClientRepo, authorRepo, settingsRepo).WithBlockedChecks(cfg, downloadHealth, historyRepo, rootFolderRepo)
	dlClientHandler := api.NewDownloadClientHandler(dlClientRepo).
		WithHealth(downloadHealth).
		WithContentBreakerReset(importScanner.ResetContentBreaker).
		WithStoragePaths(cfg.DownloadDir, cfg.AudiobookDownloadDir).
		WithDownloadPathRemap(cfg.DownloadPathRemap).
		WithRoots(libraryRoots).
		WithLifetimeCtx(appCtx).
		WithSettings(settingsRepo)
	queueHandler := api.NewQueueHandler(downloadRepo, dlClientRepo, bookRepo, historyRepo).
		WithNotifier(notif).
		WithStoragePaths(cfg.DownloadDir, cfg.AudiobookDownloadDir).
		WithDownloadPathRemap(cfg.DownloadPathRemap).
		WithIndexers(indexerRepo).
		WithSearchResults(searchResults).
		WithReadPool(readPool)
	// Manual/bulk import may read from the download dirs as well as the library
	// roots — a Readarr/qBittorrent migrant's backlog sits in the download dir,
	// not the library (#1373). These are trusted, configured source dirs the
	// automated importer already reads from; the stricter `libraryRoots` (no
	// download dirs) still gates the delete handlers.
	importRoots := newImportRoots(cfg, rootFolderRepo, settingsRepo)
	manualImportHandler := api.NewManualImportHandler(importScanner, downloadRepo, bookRepo).
		WithRoots(importRoots).
		WithExcludedDirs(manualImportExcludedDirs(cfg)...).
		WithJobs(bgJobs).                    // drain in-flight batch imports and reassigns on shutdown (#2371)
		WithMatchAll(metaAgg, authorHandler) // "Match all" proposals (#4200)
	pendingHandler := api.NewPendingHandler(pendingReleaseRepo, queueHandler, downloadRepo, bookRepo)
	reorganizeHandler := api.NewReorganizeHandler(importScanner)
	importScanner.WithSettings(settingsRepo)
	importScanner.WithRootFolders(rootFolderRepo)
	importScanner.WithReplacedFileRemover(api.NewReplacedFileRemover(libraryRoots, bookRepo))
	importScanner.WithSeriesRepo(seriesRepo)
	importScanner.WithEditions(editionRepo)

	// Startup check: warn if a configured default root folder no longer exists on disk.
	for _, d := range []struct{ key, kind, fallback string }{
		{api.SettingDefaultLibraryRootFolderID, "library", "BINDERY_LIBRARY_DIR"},
		{api.SettingDefaultAudiobookRootFolderID, "audiobook", "BINDERY_AUDIOBOOK_DIR"},
	} {
		s, _ := settingsRepo.Get(ctxBoot, d.key)
		if s == nil || s.Value == "" {
			continue
		}
		id, err := strconv.ParseInt(s.Value, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		if rf, err := rootFolderRepo.GetByID(ctxBoot, id); err == nil && rf != nil {
			if _, statErr := os.Stat(rf.Path); statErr != nil {
				slog.Warn("default "+d.kind+" root folder does not exist on disk, falling back to "+d.fallback,
					"path", rf.Path, "rootFolderId", id, "error", statErr)
			}
		} else {
			slog.Warn("default "+d.kind+" root folder ID not found in database, falling back to "+d.fallback,
				"rootFolderId", id)
		}
	}

	libraryHandler := api.NewLibraryHandler(importScanner).WithSettings(settingsRepo)
	// Library adoption: the scan stores the books it could not match, and the
	// Import page's "In your library" view acts on them. Library roots, not
	// importRoots: adoption only registers files already in the library.
	unmatchedUnitRepo := db.NewUnmatchedUnitRepo(database)
	importScanner.WithUnmatchedUnits(unmatchedUnitRepo)
	// The library scan fills an empty book language from the ebook it
	// attaches (#1160). Books whose ebook was tracked before that get one
	// pass now, in the background, once the scanner is fully configured; a
	// settings row stops it repeating.
	bgJobs.Go("file-language-backfill", importScanner.BackfillFileLanguagesOnce)
	adoptionHandler := api.NewAdoptionHandler(unmatchedUnitRepo, bookRepo, authorRepo, authorHandler, libraryRoots, importScanner, settingsRepo)
	// Any claim present at startup belongs to a process that is gone.
	if n, err := adoptionHandler.RecoverStaleClaims(ctxBoot, 0); err != nil {
		slog.Warn("library adoption: could not recover abandoned claims", "error", err)
	} else if n > 0 {
		slog.Info("library adoption: recovered abandoned claims", "count", n)
	}
	fileHandler := api.NewFileHandler(bookRepo, cfg.LibraryDir, cfg.AudiobookDir).
		WithRootFolders(rootFolderRepo)
	historyHandler := api.NewHistoryHandler(historyRepo, blocklistRepo, bookRepo).WithLibraryRoots(libraryRoots)
	blocklistHandler := api.NewBlocklistHandler(blocklistRepo)
	notificationHandler := api.NewNotificationHandler(notificationRepo, notif).WithDeliveries(notificationDeliveryRepo)
	qualityProfileHandler := api.NewQualityProfileHandler(qualityProfileRepo)
	settingsHandler := api.NewSettingsHandler(settingsRepo).WithDailyQuota(dailyQuota).
		WithProtectedDirs(cfg.DataDir, filepath.Dir(cfg.DBPath)).
		WithChangeHook(metadataProvidersReconfigurer(metaProviders, metaAgg))
	seriesHandler := api.NewSeriesHandler(seriesRepo, bookRepo, authorRepo, metaAgg, sched).
		WithHardcoverFeatureSettings(settingsRepo, cfg.EnhancedHardcoverAPI).
		WithFinder(importScanner).
		WithEditionHydration(editionRepo).
		WithMetadataProfiles(metadataProfileRepo).
		WithSeriesCheckMediaType(func(ctx context.Context) string { return authorHandler.ResolveDefaultMediaType(ctx) }).
		WithLifetimeCtx(appCtx)
	importListHandler := api.NewImportListHandler(importListRepo, settingsRepo, hcSyncer, userRepo).WithDailyQuota(dailyQuota)
	metadataProfileHandler := api.NewMetadataProfileHandler(metadataProfileRepo)
	delayProfileHandler := api.NewDelayProfileHandler(delayProfileRepo)
	bulkHandler := api.NewBulkHandler(authorRepo, bookRepo, blocklistRepo, sched).
		WithSearchRuns(searchRuns).
		WithSeriesRepo(seriesRepo).
		WithSettingsRepo(settingsRepo).
		WithLifetimeCtx(appCtx).
		// Bulk "refresh" reuses the per-author catalogue fetch (metadata only,
		// never auto-grabs). Resolve the default media type per call so newly
		// discovered books inherit the global default, matching AuthorHandler.Refresh.
		WithRefreshFunc(func(a *models.Author) {
			authorHandler.RefreshAuthorBooks(a, false, authorHandler.ResolveDefaultMediaType(appCtx))
		})
	// "Refresh all authors" background job (#863, shape 2). Reuses the exact
	// per-author catalogue fetch the bulk "refresh" action and single-author
	// Refresh use (metadata only, never auto-grabs), run sequentially over
	// every author with progress persisted to the settings table.
	authorRefreshHandler := api.NewAuthorRefreshHandler(authorRepo, func(a *models.Author) {
		authorHandler.RefreshAuthorBooks(a, false, authorHandler.ResolveDefaultMediaType(appCtx))
	}).WithSettings(settingsRepo)
	// Scheduled release discovery (#2236): an hourly tick checks a share of the
	// monitored authors, stopped while Refresh all or refresh selected runs.
	sched.WithAuthorDiscoverer(newAuthorDiscoverer(authorHandler.DiscoverAuthorBooks, func() bool {
		return authorRefreshHandler.Running() || bulkHandler.RefreshRunning()
	}))
	// Scheduled series monitoring (#2523): off until series.monitoring.interval
	// is set, then an hourly tick checks a share of the monitored series.
	sched.WithSeriesChecker(newSeriesChecker(seriesHandler.CheckSeries, func() bool {
		return authorRefreshHandler.Running() || bulkHandler.RefreshRunning()
	}))
	backupHandler := api.NewBackupHandler(database, cfg.DBPath, cfg.DataDir)
	rootFolderHandler := api.NewRootFolderHandler(rootFolderRepo)
	logHandler := api.NewLogHandler(ring).WithLogRepo(logRepo).WithDBLogHandler(logDBHandler)
	prowlarrHandler := api.NewProwlarrHandler(prowlarrRepo, indexerRepo).WithSettings(settingsRepo)
	calibreHandler := api.NewCalibreHandler(settingsRepo).
		WithLifetimeCtx(appCtx).
		WithLibraryRoot(cfg.LibraryDir).
		WithBookFiles(db.NewBookFileRepo(database))
	grimmoryHandler := api.NewGrimmoryHandler(settingsRepo).WithVersion(version)
	grimmorySyncer := grimmory.NewSyncer(bookRepo, grimmoryPusher).WithJobs(bgJobs) // drain mid-upload syncs on shutdown (#1458)
	grimmorySyncHandler := api.NewGrimmorySyncHandler(grimmorySyncer, grimmoryLoadPushCfg).
		WithLastPush(grimmoryPushRepo.LastPush)
	absHandler := api.NewABSHandler(settingsRepo).WithVersion(version)
	bookOrbitHandler := api.NewBookOrbitHandler(settingsRepo, bookOrbitImporter).WithUserAgent(abs.UserAgent(version))
	absConflictHandler := api.NewABSConflictHandler(absConflictRepo, authorRepo, bookRepo)
	absImportHandler := api.NewABSImportHandler(absImporter, func(ctx context.Context) api.ABSStoredConfig {
		return api.LoadABSConfig(ctx, settingsRepo)
	})
	absReviewHandler := api.NewABSReviewHandler(absReviewRepo, absImportRunRepo, absImporter, func(ctx context.Context) api.ABSStoredConfig {
		return api.LoadABSConfig(ctx, settingsRepo)
	})
	calibreImportHandler := api.NewCalibreImportHandler(calibreImporter, func() calibre.Config {
		return api.LoadCalibreConfig(appCtx, settingsRepo)
	})
	calibreRunsHandler := api.NewCalibreRunsHandler(calibreImporter)
	// Push all queues books for the delivery worker (#2832) and reads its
	// progress back from the ledger; the worker does the sending.
	calibreSyncer := calibre.NewSyncer(bookRepo, calibreDeliveryRepo, calibreDeliverer).WithJobs(bgJobs)
	calibreDeliveryHandler := api.NewCalibreDeliveryHandler(calibreDeliveryRepo, calibreDeliverer, bookRepo,
		func() calibre.Mode { return api.LoadCalibreMode(appCtx, settingsRepo) }).
		WithTransport(func() calibre.Transport { return api.LoadCalibreTransport(appCtx, settingsRepo) })
	calibreSyncHandler := api.NewCalibreSyncHandler(
		calibreSyncer,
		func() calibre.Config { return api.LoadCalibreConfig(appCtx, settingsRepo) },
		func() calibre.Mode { return api.LoadCalibreMode(appCtx, settingsRepo) },
	).WithTransport(func() calibre.Transport { return api.LoadCalibreTransport(appCtx, settingsRepo) })
	// Requester requests: approval adds through authorHandler's add cores and removes through bookHandler's delete.
	requestHandler := api.NewRequestHandler(db.NewRequestRepo(database), bookRepo, authorRepo, settingsRepo, userRepo, metaAgg, authorHandler).
		WithNotifier(notif).WithRemover(bookHandler)
	recHandler := api.NewRecommendationHandler(recRepo, recEngine, authorRepo, bookRepo, sched).
		WithFinder(seriesRepo, importScanner).
		WithEditionHydration(editionRepo, metaAgg).
		WithAppContext(appCtx)
	imageProxyHandler := api.NewImageProxyHandler(cfg.DataDir).
		WithLocalCovers(coverStore).
		WithMaxCacheBytes(int64(cfg.ImageCacheMaxMB) << 20)
	imageProxyHandler.StartEviction(24 * time.Hour)
	// Proxied cover URLs must carry the path prefix so they resolve under a
	// subpath deploy (BINDERY_URL_BASE). No-op when URLBase is empty.
	api.SetImageProxyBase(cfg.URLBase)
	migrateHandler := api.NewMigrateHandler(
		authorRepo, indexerRepo, dlClientRepo, blocklistRepo, bookRepo, settingsRepo, metaAgg,
		// Bulk imports always populate the catalogue but never auto-grab.
		// Pass an empty media type so the handler falls back to the global
		// default.media_type setting for each newly-created book.
		func(a *models.Author) { authorHandler.FetchAuthorBooks(a, false, "") },
	).WithJobs(bgJobs) // drain running CSV and Goodreads imports on shutdown

	// Router
	r := chi.NewRouter()
	useCoreMiddleware(r, cfg.FrameAncestors)

	// Prometheus exposition. Mounted at the router root (no auth, no
	// CSRF, no XRequestedWith) because Prometheus scrapes don't carry
	// session cookies — operators are expected to restrict access via
	// NetworkPolicy / firewall / reverse-proxy ACL. Bindery's API key
	// is intentionally not honored here either; adding auth would
	// require every scrape config to also carry the key, which is a
	// worse default for the typical Helm-chart deployment.
	metrics.SetBuildInfo(version, commit, date)
	metrics.SetQueueCounter(downloadStateLabels(), downloadRepo.CountByStatus)
	r.Handle("/metrics", metrics.Handler())

	// Composite auth: session cookie (UI) OR API key (external apps) OR
	// local-IP bypass when mode=local-only. Mode, key, and secret are sourced
	// live from the DB so they can be rotated without a process restart.
	authProvider := &dbAuthProvider{
		settings:       settingsRepo,
		users:          userRepo,
		proxyHeader:    cfg.ProxyAuthHeader,
		proxyProvision: cfg.ProxyAutoProvision,
		proxyCIDRs:     trustedCIDRs,
		revocations:    sessionRevocations,
		readUsers:      readOnlyUsers(readPool),

		localAuthEnabled: cfg.LocalAuthEnabled,
	}

	// Keep the nightly recommendation batch and manual refreshes on one
	// identity: the auth layer stamps this same operator on trusted-local and
	// API-key requests, and a mismatch is why dismissals stopped applying
	// (#1725). Registered here rather than at WithRecommender because the
	// provider does not exist yet at that point.
	sched.WithOperatorUserID(authProvider.OperatorUserID)

	r.Route("/api", func(r chi.Router) {
		useAPIAuth(r, authProvider)
		registerAPIErrorHandlers(r)

		r.Get("/queue", queueHandler.ListArrCompatible)
	})

	r.Route("/api/v1", func(r chi.Router) {
		useAPIAuth(r, authProvider)
		registerAPIErrorHandlers(r)

		// System
		registerHealthRoutes(r, database)
		r.Get("/system/status", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			cacheBytes, _ := imageProxyHandler.CacheSize()
			hardcoverState := api.HardcoverFeatureStateFor(r.Context(), settingsRepo, cfg.EnhancedHardcoverAPI)
			pausedUntil, tokenRejected := hardcoverHoldStatus(hcClient.CheckQuota(r.Context()))
			_ = json.NewEncoder(w).Encode(struct {
				Version   string `json:"version"`
				Commit    string `json:"commit"`
				BuildDate string `json:"buildDate"`
				// LatestVersion is the newest published release as reported
				// by the telemetry ping server. Empty when no ping has
				// succeeded yet or telemetry is disabled — the frontend
				// shows an update badge only when it is set and newer.
				LatestVersion   string `json:"latestVersion,omitempty"`
				ImageCacheBytes int64  `json:"imageCacheBytes"`
				// ImageCacheMaxBytes is the cap the cover cache stops
				// growing at, so an admin can see when it is full.
				ImageCacheMaxBytes              int64  `json:"imageCacheMaxBytes"`
				EnhancedHardcoverAPI            bool   `json:"enhancedHardcoverApi"`
				HardcoverTokenConfigured        bool   `json:"hardcoverTokenConfigured"`
				HardcoverPausedUntil            string `json:"hardcoverPausedUntil,omitempty"`
				HardcoverTokenRejected          bool   `json:"hardcoverTokenRejected,omitempty"`
				GoogleBooksKeyConfigured        bool   `json:"googleBooksKeyConfigured"`
				CalibrePluginKeyConfigured      bool   `json:"calibrePluginKeyConfigured"`
				EnhancedHardcoverDisabledReason string `json:"enhancedHardcoverDisabledReason,omitempty"`
				// Features is optional API behaviour integrations detect
				// before relying on it (requestsForUser: #3337).
				Features api.SystemFeatures `json:"features"`
			}{
				Version:                         version,
				Commit:                          commit,
				BuildDate:                       date,
				LatestVersion:                   telemetryClient.LatestVersion(),
				ImageCacheBytes:                 cacheBytes,
				ImageCacheMaxBytes:              imageProxyHandler.MaxCacheBytes(),
				EnhancedHardcoverAPI:            hardcoverState.EnhancedHardcoverAPI,
				HardcoverTokenConfigured:        hardcoverState.HardcoverTokenConfigured,
				HardcoverPausedUntil:            pausedUntil,
				HardcoverTokenRejected:          tokenRejected,
				GoogleBooksKeyConfigured:        googleBooksKeyConfigured(r.Context(), settingsRepo),
				CalibrePluginKeyConfigured:      calibrePluginKeyConfigured(r.Context(), settingsRepo),
				EnhancedHardcoverDisabledReason: hardcoverState.EnhancedHardcoverDisabledReason,
				Features:                        api.CurrentSystemFeatures(),
			})
		})

		// Onboarding checklist state (indexer/client/author/grab/import).
		r.Get("/system/setup-state", setupStateHandler.Get)

		// Auth — status/login/logout/setup are always allowed through the
		// middleware (see auth.AllowUnauthPath). The config + mutation
		// endpoints below sit behind it.
		r.Get("/auth/status", authHandler.Status)
		r.Get("/auth/csrf", authHandler.CSRF)
		r.Post("/auth/login", authHandler.Login)
		r.Post("/auth/logout", authHandler.Logout)
		r.Post("/auth/setup", authHandler.Setup)
		r.Get("/auth/config", authHandler.GetConfig)
		r.Post("/auth/password", authHandler.ChangePassword)
		// OIDC — login/callback are unauthenticated; provider management requires auth.
		r.Get("/auth/oidc/providers", oidcHandler.GetProviders)
		registerOIDCRedirectBaseRoute(r, oidcHandler)
		// The discovery probe is admin-only: it is an outbound fetch oracle
		// against the container's own network (see registerOIDCDiscoveryRoutes).
		registerOIDCDiscoveryRoutes(r, oidcHandler)
		r.Get("/auth/oidc/{provider}/login", oidcHandler.Login)
		r.Get("/auth/oidc/{provider}/callback", oidcHandler.Callback)
		// Admin-only auth mutations.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAdmin)
			r.Post("/auth/apikey/regenerate", authHandler.RegenerateAPIKey)
			r.Post("/auth/session-secret/rotate", authHandler.RotateSessionSecret)
			r.Put("/auth/oidc/providers", oidcHandler.SetProviders)
			r.Put("/auth/mode", authHandler.SetMode)
		})
		registerUserAdminRoutes(r, userMgmtHandler)

		// Metadata search
		r.Get("/search/author", searchHandler.SearchAuthors)
		r.Get("/search/book", searchHandler.SearchBooks)
		// Library search (header typeahead, #2551): local catalogue only.
		r.Get("/search/library", librarySearchHandler.Search)
		r.Get("/book/lookup", searchHandler.Lookup)
		// How one search ended, by the run id a search response carried (#3133).
		r.Get("/search/runs/{id}", api.NewSearchRunHandler(searchRuns).Get)

		// Authors
		r.Get("/author", authorHandler.List)
		r.Post("/author", authorHandler.Create)
		r.Post("/author/book", authorHandler.AddBook)
		// A book no metadata provider knows, typed in by hand (#3840).
		r.Post("/author/book/manual", authorHandler.AddManualBook)
		r.Post("/author/bulk", bulkHandler.AuthorsBulk)
		r.Post("/author/bulk-relink", authorHandler.StartBulkRelink)
		r.Get("/author/bulk-relink", authorHandler.BulkRelinkStatus)
		r.Delete("/author/bulk-relink", authorHandler.CancelBulkRelink)
		r.Get("/author/{id}", authorHandler.Get)
		r.Put("/author/{id}", authorHandler.Update)
		r.Put("/author/{id}/genres", authorHandler.ApplyGenres)
		r.Delete("/author/{id}", authorHandler.Delete)
		r.Post("/author/{id}/refresh", authorHandler.Refresh)
		registerAuthorPhotoRoutes(r, authorHandler)
		r.Get("/author/{id}/catalogue-reconciliation", authorHandler.PreviewCatalogueReconciliation)
		r.Post("/author/{id}/catalogue-reconciliation", authorHandler.ApplyCatalogueReconciliation)
		r.Get("/author/{id}/relink-upstream/candidates", authorHandler.RelinkCandidates)
		r.Post("/author/{id}/relink-upstream", authorHandler.RelinkUpstream)
		r.Get("/author/{id}/duplicate-candidates", authorHandler.DuplicateCandidates)
		// Library-wide duplicate review (#2999): the same detection as the
		// per-author window, across every author the caller may see. Not admin
		// only, matching the per-author route; owner scoped inside the handler.
		r.Get("/library/duplicate-candidates", duplicateReviewHandler.List)
		r.Get("/author/{id}/series", authorHandler.ListSeries)
		r.Get("/author/{id}/aliases", authorAliasHandler.List)
		r.Delete("/author/{id}/aliases/{aliasID}", authorAliasHandler.Delete)
		r.Post("/author/{id}/merge", authorAliasHandler.Merge)

		// Books
		r.Get("/book", bookHandler.List)
		// Paged read only export for companion tools (#3328).
		r.Get("/library/export", api.NewLibraryExportHandler(bookRepo, db.NewBookFileRepo(database), editionRepo, seriesRepo).Export)
		r.Get("/book/languages", bookHandler.Languages)
		// Collection dashboard: owner scoped in the handler, 403 for requesters.
		r.Get("/stats/collection", statsHandler.Collection)
		r.Post("/book/bulk", bulkHandler.BooksBulk)
		r.Get("/book/{id}", bookHandler.Get)
		r.Put("/book/{id}", bookHandler.Update)
		r.Delete("/book/{id}", bookHandler.Delete)
		r.Delete("/book/{id}/file", bookHandler.DeleteFile)
		r.Put("/book/{id}/exclude", bookHandler.ToggleExcluded)
		r.Get("/book/{id}/series-exclusions", bookHandler.SeriesExclusions)
		r.Put("/book/{id}/edition/{editionId}", bookHandler.UpdateEdition)
		r.Post("/book/{id}/rebind", bookHandler.Rebind)
		r.Post("/book/{id}/enrich-audiobook", bookHandler.EnrichAudiobook)
		registerBookUploadAndMergeRoutes(r, bookHandler)
		r.Post("/book/{id}/search", indexerHandler.SearchBook)
		r.Get("/book/{id}/file", fileHandler.Download)
		r.Get("/book/{id}/files", fileHandler.ListFileNames)

		// Wanted
		r.Get("/wanted/missing", bookHandler.ListWanted)
		r.Post("/wanted/bulk", bulkHandler.WantedBulk)

		// Indexers, Prowlarr, and Download clients all return responses that
		// embed third-party credentials (APIKey, Password). Their routes are
		// registered via dedicated helpers so the admin-gate boundary is
		// enforced by a single, testable shape — see cmd/bindery/sensitive_routes.go.
		registerIndexerRoutes(r, indexerHandler)
		registerProwlarrRoutes(r, prowlarrHandler)

		// Root folders — List open, mutations admin-only (they point library
		// storage at server filesystem paths). See registerRootFolderRoutes.
		registerRootFolderRoutes(r, rootFolderHandler)

		registerDownloadClientRoutes(r, dlClientHandler)

		// Queue
		r.Get("/queue", queueHandler.List)
		r.Get("/queue/failed-count", queueHandler.FailedCount)
		r.Post("/queue/grab", queueHandler.Grab)
		r.Post("/queue/{id}/retry-import", queueHandler.RetryImport)
		// Retry the download itself: re-sends the release the row holds to the
		// download client (#2295). Distinct from retry-import, which re-runs the
		// import of files that are already on disk.
		r.Post("/queue/{id}/retry", queueHandler.RetryDownload)
		r.Post("/queue/bulk-retry", queueHandler.BulkRetry)
		r.Post("/queue/bulk-delete", queueHandler.BulkDelete)
		r.Delete("/queue/{id}", queueHandler.Delete)

		// Manual import (#766) — admin-only: can read/move arbitrary paths on the server filesystem.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAdmin)
			r.Get("/queue/manual-import/lookup", manualImportHandler.Lookup)
			r.Get("/queue/manual-import/folders", manualImportHandler.BrowseFolders)
			r.Get("/queue/manual-import/scan", manualImportHandler.Scan)
			r.Post("/queue/manual-import", manualImportHandler.Import)
			r.With(api.WithMaxBody(api.EPUBUploadBodyLimit)).Post("/book/{id}/epub", manualImportHandler.UploadEPUB)
			r.Post("/queue/manual-import/batch", manualImportHandler.ImportBatch)
			r.Post("/queue/manual-import/reassign", manualImportHandler.Reassign)
			// Read-only destination preview for Fix Match (#2055): the modal
			// warns that the file will be moved and renamed, and names where.
			r.Get("/queue/manual-import/reassign/preview", manualImportHandler.ReassignPreview)
			r.Post("/queue/manual-import/match", manualImportHandler.MatchDownload)
			// "Match all" (#4200): proposals only, nothing is written.
			r.Post("/queue/manual-import/match-all", manualImportHandler.StartMatchAll)
			r.Get("/queue/manual-import/match-all", manualImportHandler.MatchAllStatus)
			r.Delete("/queue/manual-import/match-all", manualImportHandler.CancelMatchAll)

			// Library reorganize (#1181) — admin-only: recomputes tracked files'
			// paths from the current naming template and moves them in place.
			r.Get("/reorganize/preview", reorganizeHandler.Preview)
			r.Post("/reorganize/apply", reorganizeHandler.Apply)
		})
		r.Get("/pending", pendingHandler.List)
		r.Delete("/pending/{id}", pendingHandler.Delete)
		r.Post("/pending/{id}/grab", pendingHandler.Grab)

		// History
		r.Get("/history", historyHandler.List)
		r.Delete("/history/{id}", historyHandler.Delete)
		// Blocklisting a release from history stays open to every user: the
		// handler 404s unless the caller owns the history event, so a user
		// can only add entries for their own grabs.
		r.Post("/history/{id}/blocklist", historyHandler.Blocklist)
		// Reject import (#3250) is gated the same way: the handler 404s
		// unless the caller may change the event's book.
		r.Post("/history/{id}/reject-import", historyHandler.RejectImport)

		// Blocklist, admin only (see registerBlocklistRoutes).
		registerBlocklistRoutes(r, blocklistHandler)

		// Notifications and their delivery log, admin only (see
		// registerNotificationRoutes).
		registerNotificationRoutes(r, notificationHandler)

		// Quality profiles: reads open, writes admin only (see
		// registerQualityProfileRoutes).
		registerQualityProfileRoutes(r, qualityProfileHandler)
		registerAuthorQualityProfileUnsetRoutes(r, api.NewAuthorQualityProfileUnsetHandler(authorRepo, qualityProfileRepo))

		// Settings: reads open to every role, but a non admin only gets the
		// keys on the handler's allowlist (isAdminOnlySetting, #2361);
		// mutations admin only.
		r.Get("/setting", settingsHandler.List)
		r.Get("/setting/{key}", settingsHandler.Get)
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAdmin)
			// The descriptor registry: key names, types, defaults and
			// descriptions, never stored values. Admin only for the same
			// reason the mutations are, and see SettingsHandler.Descriptors
			// for why the path is plural.
			r.Get("/settings/descriptors", settingsHandler.Descriptors)
			r.Put("/setting/{key}", settingsHandler.Set)
			r.Delete("/setting/{key}", settingsHandler.Delete)
			r.Post("/hardcover/test", settingsHandler.TestHardcover)
			r.Get("/abs/config", absHandler.GetConfig)
			r.Put("/abs/config", absHandler.SetConfig)
			r.Post("/abs/test", absHandler.Test)
			r.Post("/abs/libraries", absHandler.Libraries)
			r.Post("/abs/import", absImportHandler.Start)
			r.Get("/abs/import/status", absImportHandler.Status)
			r.Get("/abs/import/runs", absImportHandler.Runs)
			r.Post("/abs/import/runs/{runID}/rollback/preview", absImportHandler.RollbackPreview)
			r.Post("/abs/import/runs/{runID}/rollback", absImportHandler.Rollback)
			r.Get("/abs/review", absReviewHandler.List)
			r.Post("/abs/review/{id}/approve", absReviewHandler.Approve)
			r.Post("/abs/review/{id}/resolve-author", absReviewHandler.ResolveAuthor)
			r.Post("/abs/review/{id}/resolve-book", absReviewHandler.ResolveBook)
			r.Post("/abs/review/{id}/dismiss", absReviewHandler.Dismiss)
			r.Post("/abs/review/dismiss-run/{runID}", absReviewHandler.DismissRun)
			r.Get("/abs/conflicts", absConflictHandler.List)
			r.Post("/abs/conflicts/{id}/resolve", absConflictHandler.Resolve)
		})

		// Series
		registerSeriesRoutes(r, seriesHandler)

		// Requests from the requester role, and the admin queue (see
		// registerRequestRoutes).
		registerRequestRoutes(r, requestHandler)

		// Recommendations
		r.Get("/recommendations", recHandler.List)
		r.Post("/recommendations/{id}/dismiss", recHandler.Dismiss)
		r.Post("/recommendations/{id}/add", recHandler.Add)
		r.Post("/recommendations/refresh", recHandler.Refresh)
		r.Delete("/recommendations/dismissals", recHandler.ClearDismissals)
		r.Get("/recommendations/exclude-author", recHandler.ListAuthorExclusions)
		r.Post("/recommendations/exclude-author", recHandler.ExcludeAuthor)
		r.Delete("/recommendations/exclude-author/{name}", recHandler.RemoveAuthorExclusion)

		// Import lists, delay profiles, custom formats: shared deployment
		// config, not per-user content. Reads and writes are admin-only so
		// non-admin sessions can't enumerate which import lists feed the
		// library or which delay profiles gate downloads. Previously every
		// authenticated user could list/read these, which leaked operational
		// detail (which TRaSH custom-format rules are active, which
		// HC-list/RSS feeds are wired up, what the delay-profile policy is).
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAdmin)
			r.Get("/importlist", importListHandler.List)
			r.Post("/importlist", importListHandler.Create)
			r.Get("/importlist/hardcover/lists", importListHandler.HardcoverLists)
			r.Get("/importlist/{id}", importListHandler.Get)
			r.Put("/importlist/{id}", importListHandler.Update)
			r.Delete("/importlist/{id}", importListHandler.Delete)
			r.Post("/importlist/{id}/sync", importListHandler.Sync)
			r.Get("/importlist/sync/status", importListHandler.SyncStatus)

			r.Get("/importlistexclusion", importListHandler.ListExclusions)
			r.Post("/importlistexclusion", importListHandler.CreateExclusion)
			r.Delete("/importlistexclusion/{id}", importListHandler.DeleteExclusion)

			r.Get("/delayprofile", delayProfileHandler.List)
			r.Post("/delayprofile", delayProfileHandler.Create)
			r.Get("/delayprofile/{id}", delayProfileHandler.Get)
			r.Put("/delayprofile/{id}", delayProfileHandler.Update)
			r.Delete("/delayprofile/{id}", delayProfileHandler.Delete)
		})

		// Metadata profiles: reads open, writes admin only (see
		// registerMetadataProfileRoutes).
		registerMetadataProfileRoutes(r, metadataProfileHandler)

		// Backups, admin-only (see registerBackupRoutes).
		registerBackupRoutes(r, backupHandler)

		// System logs — admin-only (see registerSystemLogRoutes).
		registerSystemLogRoutes(r, logHandler)

		// Storage paths, admin-only (see registerStorageRoutes).
		registerStorageRoutes(r, api.NewStorageHandler(cfg))

		registerSystemHealthRoute(r, systemHealthHandler) // dashboard health list, admin-only
		// Foreign key drift report, admin-only and on demand (see
		// registerDBIntegrityRoutes).
		registerDBIntegrityRoutes(r, api.NewDBIntegrityHandler(database, cfg.DBPath, backupHandler))

		// Library scan and scan status, admin only: the status returns server
		// filesystem paths (#2361) and the scan walks the global library; see
		// registerLibraryScanStatusRoute.
		registerLibraryScanStatusRoute(r, libraryHandler)
		// Library adoption, admin only (see registerAdoptionRoutes).
		registerAdoptionRoutes(r, adoptionHandler)
		// Bulk forget of book_files rows whose file is gone, admin only (#4516).
		registerForgetMissingRoute(r, api.NewForgetMissingHandler(bookRepo, historyRepo, libraryRoots))

		// Refresh metadata for ALL authors (background job, #863). Per-selection
		// bulk refresh lives at /author/bulk; this is the "populate everything"
		// path with progress that survives a page reload.
		r.Post("/authors/refresh-all", authorRefreshHandler.RefreshAll)
		r.Get("/authors/refresh-all/status", authorRefreshHandler.RefreshAllStatus)

		// Grimmory integration — GetConfig open (redacts the key), writes admin.
		// See registerGrimmoryRoutes.
		registerGrimmoryRoutes(r, grimmoryHandler)
		registerMediaServersRoutes(r, mediaServersHandler)
		// BookOrbit import (#1927): admin only. See registerBookOrbitRoutes.
		registerBookOrbitRoutes(r, bookOrbitHandler)
		registerGrimmorySyncRoutes(r, grimmorySyncHandler)

		// Calibre integration (probe + library import + bulk push) — all
		// admin-only. See registerCalibreIntegrationRoutes.
		registerCalibreIntegrationRoutes(r, calibreHandler, calibreImportHandler, calibreSyncHandler, calibreDeliveryHandler)

		// Calibre import run history + rollback (#643). Admin-only — a bad
		// rollback can delete authors/books wholesale, so the destructive
		// path is gated by RequireAdmin and the read-only list is grouped
		// here for consistency.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAdmin)
			r.Get("/calibre/runs", calibreRunsHandler.List)
			r.Get("/calibre/runs/{runID}/rollback/preview", calibreRunsHandler.RollbackPreview)
			r.Post("/calibre/runs/{runID}/rollback", calibreRunsHandler.Rollback)
		})

		// Migration imports (CSV of author names, or Readarr SQLite DB). The
		// Readarr import is async — POST returns 202 immediately and the UI
		// polls GET /migrate/readarr/status. Admin-only (see registerMigrateRoutes).
		registerMigrateRoutes(r, migrateHandler)

		// Image proxy — caches external cover images locally so the browser
		// never leaks the user's IP to Goodreads / OpenLibrary / etc.
		r.Get("/images", imageProxyHandler.Serve)
	})

	// OPDS 1.2 catalogue — KOReader / Moon+ Reader / Aldiko speak this
	// natively. Sits on its own auth path (Basic + API key + session) so
	// headless reading devices don't need cookies.
	opdsBuilder := opds.NewBuilder(opds.Config{
		Title:    "Bindery",
		PageSize: 50,
		// Serve covers from this instance rather than hot-linking the
		// metadata provider's CDN — see api.OPDSImageURL and
		// docs/third-party-data.md.
		CoverURL: api.OPDSImageURL,
	}, bookRepo, authorRepo, seriesRepo)
	opdsHandler := api.NewOPDSHandler(opdsBuilder, bookRepo, fileHandler)
	r.Route("/opds", func(r chi.Router) {
		r.Use(api.OPDSAuth(authProvider, userRepo, loginLimiter))
		r.Get("/", opdsHandler.Root)
		// Cover images, same handler and same <dataDir>/image-cache as
		// /api/v1/images. Mounted here so it inherits OPDSAuth (Basic), which
		// is the only credential a reading app has.
		r.Get("/images", imageProxyHandler.Serve)
		r.Get("/authors", opdsHandler.Authors)
		r.Get("/authors/{id}", opdsHandler.Author)
		r.Get("/series", opdsHandler.Series)
		r.Get("/series/{id}", opdsHandler.OneSeries)
		r.Get("/recent", opdsHandler.Recent)
		r.Get("/opensearch.xml", opdsHandler.OpenSearch)
		r.Get("/search", opdsHandler.Search)
		r.Get("/book/{id}", opdsHandler.Book)
		r.Get("/book/{id}/file", opdsHandler.DownloadFile)
	})

	// Calibre bridge pull routes (#2833): the Calibre plugin connects out to
	// Bindery and fetches its deliveries. Like /opds it sits at the root,
	// inside trustedProxyMiddleware and outside the /api/v1 session and CSRF
	// stack, because its only credential is the plugin API key as a Bearer
	// token. Its failures count on a limiter of their own, so a plugin with
	// a stale key cannot lock the admin out of the login form.
	bridgeWindow := time.Duration(cfg.RateLimitWindowMinutes) * time.Minute
	bridgeLimiter := auth.NewLoginLimiter(cfg.RateLimitMaxFailures, bridgeWindow)
	calibreBridgeHandler := api.NewCalibreBridgeHandler(calibreDeliverer, fileHandler, settingsRepo, bridgeLimiter, bridgeWindow, version)
	registerCalibreBridgeRoutes(r, calibreBridgeHandler)

	// Serve embedded frontend
	distFS, err := fs.Sub(webui.DistFS, "dist")
	if err != nil {
		slog.Error("failed to load embedded frontend", "error", err)
		os.Exit(1)
	}

	// Build the index.html payload once at startup. injectBaseHTML prepends two
	// things to <head> (see that function for why position matters):
	//   1. <base href="<URLBase>/"> so that Vite's relative asset URLs
	//      (./assets/…) resolve correctly regardless of which SPA route the
	//      browser navigates to directly.
	//   2. window.__BINDERY_BASE__ (via __bindery_base.js) so the frontend can
	//      set BrowserRouter basename and prefix API calls without a
	//      per-deployment build.
	rawIndex, err := fs.ReadFile(distFS, "index.html")
	if err != nil {
		slog.Error("failed to read embedded index.html", "error", err)
		os.Exit(1)
	}
	baseJSON, _ := json.Marshal(cfg.URLBase)
	// Expose the base via a same-origin EXTERNAL script rather than an inline
	// <script>. The strict CSP (script-src 'self') blocks inline scripts, which
	// would silently drop window.__BINDERY_BASE__ — harmless at root (the ""
	// fallback is correct) but fatal under a path prefix.
	baseScript := []byte(fmt.Sprintf("window.__BINDERY_BASE__=%s;", baseJSON))
	indexHTML := []byte(injectBaseHTML(string(rawIndex), cfg.URLBase))

	r.Get("/__bindery_base.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		_, _ = w.Write(baseScript)
	})

	r.Get("/*", spaHandler(distFS, indexHTML))

	// If BINDERY_URL_BASE is set, mount the entire router under that prefix.
	// chi.Mount strips the prefix before dispatching so all inner routes and
	// the SPA handler continue to work unchanged against un-prefixed paths.
	handler := mountUnderURLBase(r, cfg.URLBase)
	if cfg.URLBase != "" {
		slog.Info("serving under path prefix", "urlBase", cfg.URLBase)
	}

	// HTTP-drain grace and the background-job drain grace (#1458) run serially on
	// shutdown, so their SUM is the pod's total termination budget. The defaults
	// (10s + 15s = 25s) are sized to finish under Kubernetes' default 30s
	// terminationGracePeriodSeconds with headroom before SIGKILL. Operators who
	// raise terminationGracePeriodSeconds can raise either env var to match.
	gracePeriod := 10 * time.Second
	if v := os.Getenv("BINDERY_SHUTDOWN_GRACE"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			gracePeriod = d
		}
	}

	// Grace window for draining detached background jobs after the HTTP server
	// stops, before the database is closed (#1458). Kept separate from the HTTP
	// grace above so a long-running import gets its own budget rather than
	// competing with in-flight request draining.
	bgDrainGracePeriod := 15 * time.Second
	if v := os.Getenv("BINDERY_JOBS_DRAIN_GRACE"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			bgDrainGracePeriod = d
		}
	}

	addr := ":" + cfg.Port
	slog.Info("listening", "addr", addr)
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "error", err)
			os.Exit(1)
		}
	case <-appCtx.Done():
		slog.Info("received shutdown signal, draining…")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), gracePeriod)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Warn("server shutdown did not complete cleanly", "error", err)
		}
		// Drain detached background jobs (ABS import, Grimmory sync, manual scan,
		// startup syncs) before the deferred database.Close() runs. srv.Shutdown
		// above already stopped accepting new work, so no new jobs can start.
		// bgJobs.Shutdown cancels their shutdown-scoped context and waits up to
		// the grace window; jobs that ignore cancellation are logged and we
		// proceed rather than hang the pod's termination indefinitely (#1458).
		if stillRunning := bgJobs.Shutdown(bgDrainGracePeriod); len(stillRunning) > 0 {
			slog.Warn("background jobs did not drain within grace period; proceeding to shut down",
				"jobs", stillRunning, "grace", bgDrainGracePeriod)
		}
		slog.Info("shutdown complete")
	}
}

// injectBaseHTML rewrites the embedded index.html so the <base href> and the
// __bindery_base.js bootstrap script are the FIRST children of <head>, ahead of
// Vite's relative-path asset tags.
//
// Vite (base: './') emits the entry <script type="module"> and the stylesheet
// <link> into <head> with relative "./assets/…" URLs. Per the HTML spec a <base>
// element only governs relative URLs that appear AFTER it in document order, so
// the base tag MUST precede those asset tags. Injecting it before </head> (i.e.
// last) leaves the assets resolving against the document path: at /<base>/ that
// coincidentally yields /<base>/assets/…, but a deep route like /<base>/author/10
// resolves to /<base>/author/assets/… → 404 → the SPA fallback returns index.html
// (text/html), the module load fails, and the page renders blank on reload.
//
// The __bindery_base.js classic script still executes before the deferred entry
// module, so window.__BINDERY_BASE__ is set in time for the BrowserRouter basename.
func injectBaseHTML(raw, urlBase string) string {
	injection := fmt.Sprintf(`<base href="%s/"><script src="%s/__bindery_base.js"></script>`, urlBase, urlBase)
	return strings.Replace(raw, "<head>", "<head>"+injection, 1)
}

// googleBooksKeyConfigured is what /system/status says about the key, which is
// never returned itself.
func googleBooksKeyConfigured(ctx context.Context, settings *db.SettingsRepo) bool {
	return googleBooksAPIKey(ctx, settings) != ""
}

// calibrePluginKeyConfigured says whether a Calibre Bridge key is saved, so the
// settings form only warns about removing one that exists. Never the key.
func calibrePluginKeyConfigured(ctx context.Context, settings *db.SettingsRepo) bool {
	if settings == nil {
		return false
	}
	s, _ := settings.Get(ctx, api.SettingCalibrePluginAPIKey)
	return s != nil && strings.TrimSpace(s.Value) != ""
}

func googleBooksAPIKey(ctx context.Context, settings *db.SettingsRepo) string {
	if settings == nil {
		return ""
	}
	if s, _ := settings.Get(ctx, settingGoogleBooksAPIKey); s != nil {
		return strings.TrimSpace(s.Value)
	}
	if s, _ := settings.Get(ctx, legacySettingGoogleBooksAPIKey); s != nil {
		return strings.TrimSpace(s.Value)
	}
	return ""
}

// defaultNamingTemplate returns the operator's ebook naming template.
// "naming.bookTemplate" is the key the Settings UI writes; "naming_template"
// is the original backend-only key kept as a fallback for hand-seeded values
// (#1356 — the two sides used different keys, so UI-configured templates were
// silently ignored and every import fell back to the built-in default).
func defaultNamingTemplate(settings *db.SettingsRepo) string {
	ebook, _ := importer.ResolveNamingTemplates(context.Background(), settings)
	return ebook
}

// syncOnStartup reads the calibre.sync_on_startup setting and returns
// true iff it's explicitly "true" (case-insensitive). Any other value
// — including absent — resolves to false so first boots don't kick off
// work the operator didn't ask for.
func syncOnStartup(settings *db.SettingsRepo) bool {
	s, _ := settings.Get(context.Background(), api.SettingCalibreSyncOnStartup)
	if s == nil {
		return false
	}
	return strings.EqualFold(s.Value, "true")
}

func audiobookNamingTemplate(settings *db.SettingsRepo) string {
	_, audiobook := importer.ResolveNamingTemplates(context.Background(), settings)
	return audiobook
}

// bootstrapAuth seeds the three auth settings on first boot:
//   - auth.api_key        (32 random bytes, hex-encoded)
//   - auth.session_secret (32 random bytes, base64)
//   - auth.mode           ('enabled' — safe default, forces first-run setup)
//
// If envSeed is non-empty (legacy BINDERY_API_KEY) and no api_key is stored
// yet, that value seeds the DB so existing integrations keep working after
// upgrade. Rotating the key in-UI then overrides the env.
func bootstrapAuth(ctx context.Context, settings *db.SettingsRepo, envSeed string) error {
	// API key
	existing, err := settings.Get(ctx, api.SettingAuthAPIKey)
	if err != nil {
		return err
	}
	if existing == nil || existing.Value == "" {
		key := envSeed
		if key == "" {
			if k, err := auth.RandomHex(32); err != nil {
				return err
			} else {
				key = k
			}
			slog.Info("generated new API key (visible in Settings → Security)")
		} else {
			slog.Info("seeded API key from BINDERY_API_KEY env var")
		}
		if err := settings.Set(ctx, api.SettingAuthAPIKey, key); err != nil {
			return err
		}
	}

	// Session signing secret
	if s, _ := settings.Get(ctx, api.SettingAuthSessionSecret); s == nil || s.Value == "" {
		secret, err := auth.RandomBase64(32)
		if err != nil {
			return err
		}
		if err := settings.Set(ctx, api.SettingAuthSessionSecret, secret); err != nil {
			return err
		}
	}

	// Auth mode default: 'enabled' so a fresh install forces first-run setup
	// before anything becomes reachable.
	if s, _ := settings.Get(ctx, api.SettingAuthMode); s == nil || s.Value == "" {
		if err := settings.Set(ctx, api.SettingAuthMode, string(auth.ModeEnabled)); err != nil {
			return err
		}
	}
	return nil
}

// dbAuthProvider adapts the DB-backed settings + user repo to the minimal
// auth.Provider interface consumed by auth.Middleware.
type dbAuthProvider struct {
	settings       *db.SettingsRepo
	users          *db.UserRepo
	proxyHeader    string
	proxyProvision bool
	proxyCIDRs     []*net.IPNet
	// localAuthEnabled mirrors BINDERY_LOCAL_AUTH_ENABLED. With it off and
	// proxy mode configured, first run setup is refused, so the first proxy
	// provisioned account has to become the admin (see promoteFirstProxyUser).
	localAuthEnabled bool
	// revocations is the logout denylist shared with the AuthHandler.
	revocations *db.SessionRevocations
	// readUsers serves the per request user lookups from the read pool (#2147).
	readUsers *db.UserRepo
}

func (p *dbAuthProvider) Mode() auth.Mode {
	s, _ := p.settings.Get(context.Background(), api.SettingAuthMode)
	if s == nil {
		return auth.ModeEnabled
	}
	return auth.ParseMode(s.Value)
}

func (p *dbAuthProvider) APIKey() string {
	s, _ := p.settings.Get(context.Background(), api.SettingAuthAPIKey)
	if s == nil {
		return ""
	}
	return s.Value
}

func (p *dbAuthProvider) SessionSecret() []byte {
	s, _ := p.settings.Get(context.Background(), api.SettingAuthSessionSecret)
	if s == nil {
		return nil
	}
	return []byte(s.Value)
}

// SessionSecrets returns the ordered verification candidate set
// {current, previous}. The previous secret is included only when it has been
// populated by a rotation; until then this is a single-element slice and
// verification is identical to single-secret behavior. VerifySessionMulti
// applies the minimum-length fail-closed guard to every entry.
func (p *dbAuthProvider) SessionSecrets() [][]byte {
	secrets := [][]byte{p.SessionSecret()}
	if s, _ := p.settings.Get(context.Background(), api.SettingAuthSessionSecretPrevious); s != nil && s.Value != "" {
		secrets = append(secrets, []byte(s.Value))
	}
	return secrets
}

func (p *dbAuthProvider) SetupRequired() bool {
	n, err := p.userReads().Count(context.Background())
	return err == nil && n == 0
}

func (p *dbAuthProvider) ProxyAuthHeader() string         { return p.proxyHeader }
func (p *dbAuthProvider) ProxyAutoProvision() bool        { return p.proxyProvision }
func (p *dbAuthProvider) TrustedProxyCIDRs() []*net.IPNet { return p.proxyCIDRs }

// OperatorUserID resolves the install's operator to the lowest-id admin, the
// identity trusted-local and API-key requests act as (#1725). Cheap indexed
// lookup on a tiny table, and it must stay live rather than cached at startup
// because the first admin is created during first-run setup.
func (p *dbAuthProvider) OperatorUserID(ctx context.Context) int64 {
	id, err := p.userReads().FirstAdminID(ctx)
	if err != nil {
		slog.Warn("auth: failed to resolve operator user id", "error", err)
		return 0
	}
	return id
}

func (p *dbAuthProvider) UserRole(ctx context.Context, userID int64) string {
	u, err := p.userReads().GetByID(ctx, userID)
	if err != nil || u == nil {
		return ""
	}
	return u.Role
}

// UserSessionEpoch returns the user's current users.session_epoch, the value
// the cookie payload must match for the auth middleware to accept it. Bumped
// inside UpdatePassword so a password change immediately evicts every
// outstanding cookie for that user (Wave 1 / Bundle C audit finding).
//
// The error is propagated rather than swallowed: a transient DB failure here
// previously returned epoch 0, which the middleware read as a mismatch and
// silently logged out users holding a valid cookie (cookies minted after the
// 047 migration carry epoch >= 1). The middleware now treats a non-nil error
// as a server-side failure (5xx) instead of a forced logout.
func (p *dbAuthProvider) UserSessionEpoch(ctx context.Context, userID int64) (int64, error) {
	return p.userReads().GetSessionEpoch(ctx, userID)
}

// SessionRevoked reports whether the token was signed out via /auth/logout.
// revocations is always set in production (main wires the same instance into
// the AuthHandler); the nil branch serves route tests that build the provider
// without a logout handler, where nothing can have been revoked.
func (p *dbAuthProvider) SessionRevoked(ctx context.Context, tokenHash string) (bool, error) {
	if p.revocations == nil {
		return false, nil
	}
	return p.revocations.IsRevoked(ctx, tokenHash)
}
func (p *dbAuthProvider) UserProvisioner() auth.UserProvisioner {
	return &dbUserProvisioner{users: p.users, settings: p.settings, localAuthEnabled: p.localAuthEnabled}
}

// dbUserProvisioner implements auth.UserProvisioner using the UserRepo.
type dbUserProvisioner struct {
	users            *db.UserRepo
	settings         *db.SettingsRepo
	localAuthEnabled bool
}

func (p *dbUserProvisioner) ResolveOrProvisionUser(ctx context.Context, username string, autoProvision bool) (int64, error) {
	if autoProvision {
		existing, err := p.users.GetByUsername(ctx, username)
		if err != nil {
			return 0, err
		}
		if existing != nil {
			return existing.ID, nil
		}
		u, err := p.users.Create(ctx, username, "")
		if err != nil {
			return 0, err
		}
		p.promoteFirstProxyUser(ctx, u.ID)
		return u.ID, nil
	}
	u, err := p.users.GetByUsername(ctx, username)
	if err != nil {
		return 0, err
	}
	if u == nil {
		return 0, nil
	}
	return u.ID, nil
}

// promoteFirstProxyUser makes a just provisioned proxy account the admin when
// nothing else can create one: local sign in is off, so first run setup is
// refused, no admin exists, and this is the install's first account. It mirrors the OIDC promote first rule
// (resolveProvisionRole in internal/api/auth_oidc.go), including the one shot
// guard, so deleting every admin later never promotes the next proxy login and
// two simultaneous first logins promote exactly one. Any error leaves the
// account as a plain user.
func (p *dbUserProvisioner) promoteFirstProxyUser(ctx context.Context, userID int64) {
	if p.localAuthEnabled || p.settings == nil {
		return
	}
	admins, err := p.users.CountAdmins(ctx)
	if err != nil || admins != 0 {
		return
	}
	// Only the first account the install ever had. On an install that
	// already has users but no admin (an older version let a proxy login
	// beat setup), the operator's account exists already and is never
	// re-provisioned, so promoting whoever the proxy sends next would hand
	// admin to a stranger. Those installs recover with the API key.
	if lowest, err := p.users.LowestID(ctx); err != nil || lowest != userID {
		return
	}
	won, err := p.settings.SetIfAbsent(ctx, api.SettingProxyFirstAdminPromoted, "true")
	if err != nil || !won {
		return
	}
	if err := p.users.SetRoleUnguarded(ctx, userID, auth.RoleAdmin); err != nil {
		slog.Error("proxy auth: could not promote the first proxy user to admin", "error", err)
		return
	}
	slog.Warn("proxy auth: promoted the first proxy user to admin because local sign in is off and no admin existed")
}

// routeTemplate returns the chi route pattern for the request (e.g.
// "/api/v1/book/{id}") rather than the raw URL. Critical for Prometheus
// metric labels — using the raw URL would create unbounded label cardinality
// because every distinct id becomes a separate time series.
//
// When chi matched nothing (an unknown method, or a known method with no route
// for the path, both answered 405 by chi) it returns the fixed unmatchedRoute,
// never the raw path. The metrics middleware runs before auth, so a raw path
// label would let any anonymous client mint a permanent series per request.
// Unknown GETs still report a template: "/*" for the SPA catch-all and
// "/api/v1/*" for misses inside the API subrouter. With BINDERY_URL_BASE set,
// the inner router shares the outer router's route context, so templates
// carry the prefix and a root level 405 reports the mount pattern (e.g.
// "/bindery/*") rather than unmatchedRoute; still one fixed value. Unknown
// methods under a prefix are rejected by the outer router and never reach
// the metrics middleware at all.
func routeTemplate(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if pat := rc.RoutePattern(); pat != "" {
			return pat
		}
	}
	return unmatchedRoute
}

// unmatchedRoute is the route label for requests no chi pattern matched.
const unmatchedRoute = "unmatched"

// buildTelemetryGatherer returns a telemetry.Gatherer closure that reads the
// current per-subsystem configuration counts directly from SQLite. Every
// query is best-effort: a failure on any one subsystem leaves that field at
// its zero value (which the Features struct omits from the wire), rather
// than skipping the entire ping. Costs at most a handful of small SELECTs
// per call; safe to invoke from the daily ping goroutine.
//
// Published schema: getbindery.dev/telemetry-fields. Adding a new field
// here means updating that page so opt-in users know what they're sending.
func buildTelemetryGatherer(
	indexers *db.IndexerRepo,
	clients *db.DownloadClientRepo,
	notifications *db.NotificationRepo,
	users *db.UserRepo,
	settings *db.SettingsRepo,
	history *db.HistoryRepo,
) telemetry.Gatherer {
	return func(ctx context.Context) telemetry.Features {
		f := telemetry.Features{}

		// Count enabled indexers / download clients / notifications. These
		// repos don't have a Count() variant so we List() and filter in
		// memory; the sets are small (under 100 per install in practice).
		if list, err := indexers.List(ctx); err == nil {
			for _, ix := range list {
				if ix.Enabled {
					f.Indexers++
				}
			}
		}
		if list, err := clients.List(ctx); err == nil {
			for _, c := range list {
				if c.Enabled {
					f.DownloadClients++
				}
			}
		}
		if list, err := notifications.List(ctx); err == nil {
			for _, n := range list {
				if n.Enabled {
					f.Notifications++
				}
			}
		}
		if n, err := users.Count(ctx); err == nil {
			f.Users = n
			if n > 1 {
				f.MultiUser = true
			}
		}

		// Per-subsystem enabled flags. "Enabled" is what the user actually
		// flipped on (not "configured but disabled"), matching the way the
		// dashboard groups by intent rather than state.
		f.CalibreEnabled = settingTruthy(ctx, settings, api.SettingCalibreEnabled)
		f.ABSEnabled = settingTruthy(ctx, settings, api.SettingABSEnabled)
		f.GrimmoryEnabled = settingTruthy(ctx, settings, api.SettingGrimmoryEnabled)

		// HardcoverToken is "is there a token saved" (presence, not value).
		// Bindery's enhanced Hardcover mode is gated on having one, so this
		// closely tracks whether the install uses Hardcover features.
		if v, err := settings.Get(ctx, api.SettingHardcoverAPIToken); err == nil && v != nil && v.Value != "" {
			f.HardcoverToken = true
		}

		// OIDC enabled if the providers list is non-empty (the same gate
		// the API uses to decide whether to render OIDC login buttons).
		if v, err := settings.Get(ctx, api.SettingOIDCProviders); err == nil && v != nil {
			trimmed := strings.TrimSpace(v.Value)
			if trimmed != "" && trimmed != "[]" && trimmed != "null" {
				f.OIDCEnabled = true
			}
		}

		// Setup-funnel day offsets (days from install to first indexer /
		// client / author / grab / import). See telemetry/funnel.go.
		telemetry.GatherFunnel(ctx, settings, history, &f)

		return f
	}
}
