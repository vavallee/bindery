package main

import (
	"github.com/go-chi/chi/v5"
	"github.com/vavallee/bindery/internal/api"
	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/backup"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/scheduler"
	"net/http"
	"time"
)

// systemLogRouteHandler is the surface registerSystemLogRoutes needs.
type systemLogRouteHandler interface {
	List(http.ResponseWriter, *http.Request)
	Export(http.ResponseWriter, *http.Request)
	GetLevel(http.ResponseWriter, *http.Request)
	SetLevel(http.ResponseWriter, *http.Request)
}

// registerSystemLogRoutes mounts the /system/logs and /system/loglevel routes.
// The whole subtree is admin-only: List streams app-wide log output — other
// users' book/author names, OIDC usernames, download titles — which is exactly
// the cross-tenant disclosure the multi-user model forbids, and SetLevel is a
// global mutation that can be flipped to debug to amplify it. Same privilege
// level as /system/storage. Export returns the same rows as List as a
// downloadable file, so it inherits the same requirement — a non-admin must not
// be able to walk out with a text dump of the app-wide log (#1903).
func registerSystemLogRoutes(r chi.Router, h systemLogRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/system/logs", h.List)
		r.Get("/system/logs/export", h.Export)
		r.Get("/system/loglevel", h.GetLevel)
		r.Put("/system/loglevel", h.SetLevel)
	})
}

// migrateRouteHandler is the surface registerMigrateRoutes needs.
type migrateRouteHandler interface {
	ImportCSV(http.ResponseWriter, *http.Request)
	ImportCSVStatus(http.ResponseWriter, *http.Request)
	CancelCSVImport(http.ResponseWriter, *http.Request)
	ImportReadarr(http.ResponseWriter, *http.Request)
	ImportReadarrStatus(http.ResponseWriter, *http.Request)
	ImportGoodreadsPreview(http.ResponseWriter, *http.Request)
	ImportGoodreadsStatus(http.ResponseWriter, *http.Request)
	CancelGoodreadsPreview(http.ResponseWriter, *http.Request)
	ImportGoodreadsCommit(http.ResponseWriter, *http.Request)
}

// registerMigrateRoutes mounts the /migrate/* import routes. The whole subtree
// is admin-only: these import authors, indexers, and download-client
// credentials and parse uploaded files server-side, the same config-mutating
// privilege level as the other admin routes. A non-admin must not be able to
// import a Readarr DB full of indexer keys / client passwords. The per-route
// WithMaxBody overrides raise the outer router ceiling; the handler-side
// acceptUpload still applies the authoritative cap.
func registerMigrateRoutes(r chi.Router, h migrateRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		// Author list CSV: POST starts the import in the background, GET polls
		// it, DELETE stops it.
		r.With(api.WithMaxBody(6<<20)).Post("/migrate/csv", h.ImportCSV) // CSV under 5 MiB
		r.Get("/migrate/csv", h.ImportCSVStatus)
		r.Delete("/migrate/csv", h.CancelCSVImport)
		r.With(api.WithMaxBody(2<<30)).Post("/migrate/readarr", h.ImportReadarr) // readarr.db can be hundreds of MiB
		r.Get("/migrate/readarr/status", h.ImportReadarrStatus)
		// Goodreads library CSV import: POST the export to /goodreads/preview
		// for a dry-run that runs in the background, GET it for progress and
		// the result, then POST its token to /goodreads/commit.
		r.With(api.WithMaxBody(24<<20)).Post("/migrate/goodreads/preview", h.ImportGoodreadsPreview) // export under 20 MiB
		r.Get("/migrate/goodreads/preview", h.ImportGoodreadsStatus)
		r.Delete("/migrate/goodreads/preview", h.CancelGoodreadsPreview)
		r.Post("/migrate/goodreads/commit", h.ImportGoodreadsCommit)
	})
}

// indexerRouteHandler is the surface registerIndexerRoutes needs. The full
// IndexerHandler exposes more methods (SearchBook, LastSearchDebug,
// resolveAllowedLanguages); only the routes mounted under /indexer are listed
// here so tests can supply a stub.
type indexerRouteHandler interface {
	List(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Test(http.ResponseWriter, *http.Request)
	TestConfig(http.ResponseWriter, *http.Request)
	SearchQuery(http.ResponseWriter, *http.Request)
	LastSearchDebug(http.ResponseWriter, *http.Request)
}

// registerIndexerRoutes mounts the /indexer and /search/last-debug routes.
// List/Get are admin-only because the response includes Indexer.APIKey.
// SearchQuery and LastSearchDebug return only release metadata, so they stay
// open to authenticated non-admin users.
func registerIndexerRoutes(r chi.Router, h indexerRouteHandler) {
	r.Get("/indexer/search", h.SearchQuery)
	r.Get("/search/last-debug", h.LastSearchDebug)
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/indexer", h.List)
		r.Get("/indexer/{id}", h.Get)
		r.Post("/indexer", h.Create)
		r.Put("/indexer/{id}", h.Update)
		r.Delete("/indexer/{id}", h.Delete)
		r.Post("/indexer/{id}/test", h.Test)
		// Test an unsaved config posted in the body (inline form Test button).
		r.Post("/indexer/test", h.TestConfig)
	})
}

// prowlarrRouteHandler is the surface registerProwlarrRoutes needs.
type prowlarrRouteHandler interface {
	List(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Test(http.ResponseWriter, *http.Request)
	Sync(http.ResponseWriter, *http.Request)
}

// registerProwlarrRoutes mounts /prowlarr/* — the entire subtree is admin-only
// because List/Get return ProwlarrInstance.APIKey and the mutations always were.
func registerProwlarrRoutes(r chi.Router, h prowlarrRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/prowlarr", h.List)
		r.Post("/prowlarr", h.Create)
		r.Get("/prowlarr/{id}", h.Get)
		r.Put("/prowlarr/{id}", h.Update)
		r.Delete("/prowlarr/{id}", h.Delete)
		r.Post("/prowlarr/{id}/test", h.Test)
		r.Post("/prowlarr/{id}/sync", h.Sync)
	})
}

// downloadClientRouteHandler is the surface registerDownloadClientRoutes needs.
type downloadClientRouteHandler interface {
	List(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Test(http.ResponseWriter, *http.Request)
	TestConfig(http.ResponseWriter, *http.Request)
	Diagnose(http.ResponseWriter, *http.Request)
}

// registerDownloadClientRoutes mounts /downloadclient/*. The whole subtree
// stays admin-only: List/Get still return the connection details and
// DownloadClient.Username, and every write route sets credentials. Password and
// APIKey themselves are write-only as of #2213, so a response no longer carries
// them, but that reduced the blast radius rather than opening the routes up.
func registerDownloadClientRoutes(r chi.Router, h downloadClientRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/downloadclient", h.List)
		r.Get("/downloadclient/{id}", h.Get)
		r.Post("/downloadclient", h.Create)
		r.Put("/downloadclient/{id}", h.Update)
		r.Delete("/downloadclient/{id}", h.Delete)
		r.Post("/downloadclient/{id}/test", h.Test)
		r.Post("/downloadclient/{id}/diagnose", h.Diagnose)
		// Test an unsaved config posted in the body (inline form Test button).
		r.Post("/downloadclient/test", h.TestConfig)
	})
}

// oidcDiscoveryRouteHandler is the surface registerOIDCDiscoveryRoutes needs.
type oidcDiscoveryRouteHandler interface {
	TestDiscovery(http.ResponseWriter, *http.Request)
}

// registerOIDCDiscoveryRoutes mounts POST /auth/oidc/test-discovery, which is
// admin-only. The handler fetches an issuer URL supplied in the request body
// from inside the container under PolicyLAN, so RFC1918 destinations are in
// range, and it reports connection refused, an HTTP status, a parse failure
// carrying the head of the body, and a full discovery document as
// distinguishable outcomes. That is a host and port oracle for whatever
// network Bindery sits on, and BINDERY_ALLOW_LAN_OIDC=1 widens it to loopback
// and cloud metadata. It belonged with the other OIDC provider management
// routes from the start (its own doc comment in internal/api/auth_oidc.go
// already calls it "this admin probe") but the route line sat one block above
// the admin group, so every authenticated role reached it (#2348).
func registerOIDCDiscoveryRoutes(r chi.Router, h oidcDiscoveryRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Post("/auth/oidc/test-discovery", h.TestDiscovery)
	})
}

// oidcRedirectBaseRouteHandler is the surface registerOIDCRedirectBaseRoute needs.
type oidcRedirectBaseRouteHandler interface {
	GetRedirectBase(http.ResponseWriter, *http.Request)
}

// registerOIDCRedirectBaseRoute mounts GET /auth/oidc/redirect-base, which is
// admin-only (#1640). It reports the base URL Bindery resolved for the OIDC
// redirect_uri and whether BINDERY_OIDC_REDIRECT_BASE_URL is set, and exists
// only to drive the admin settings preview. The login page does not call it, so
// gating it costs nothing for sign-in.
func registerOIDCRedirectBaseRoute(r chi.Router, h oidcRedirectBaseRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/auth/oidc/redirect-base", h.GetRedirectBase)
	})
}

// useAPIAuth installs the auth stack every /api route sits behind: identity
// and mode resolution, the requester allow list, then the two CSRF guards.
// Shared by both API trees in main.go (/api and /api/v1) and by the route
// tests, so a test cannot pass against a stack the server does not run.
//
// RestrictRequester sits directly after Middleware because it needs the role
// Middleware resolves, and before everything else so a requester is refused
// on any route not on auth.RequesterAllowList, including routes registered
// after this call.
func useAPIAuth(r chi.Router, p auth.Provider) {
	r.Use(auth.Middleware(p))
	r.Use(auth.RestrictRequester)
	r.Use(auth.RequireXRequestedWith)
	r.Use(auth.RequireCSRFToken(p.SessionSecrets))
}

type storageRouteHandler interface {
	Get(http.ResponseWriter, *http.Request)
}

// registerStorageRoutes mounts the read-only view of the env and config
// driven directories with their exists, writable and hardlink health (#1183).
// Admin-only: it reveals the server's filesystem layout and writability.
func registerStorageRoutes(r chi.Router, h storageRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/system/storage", h.Get)
	})
}

// schedulerHealthJobs adapts the scheduler to the health handler's job
// source. The api package cannot import the scheduler (the scheduler's
// tests import api), so the conversion lives here.
type schedulerHealthJobs struct{ s *scheduler.Scheduler }

func (a schedulerHealthJobs) HealthJobs() map[string]api.HealthJob {
	statuses := a.s.JobStatuses()
	out := make(map[string]api.HealthJob, len(statuses))
	for name, st := range statuses {
		out[name] = api.HealthJob{Interval: st.Interval, LastSuccess: st.LastSuccess}
	}
	return out
}

func (a schedulerHealthJobs) StartedAt() time.Time { return a.s.StartedAt() }

// newSystemHealthHandler wires the Dashboard health list (GET /system/health)
// to the state Bindery already holds in memory and the database. It makes no
// network calls.
func newSystemHealthHandler(
	indexers *db.IndexerRepo, searcher *indexer.Searcher, clients *db.DownloadClientRepo,
	clientHealth *downloader.HealthStore, downloads *db.DownloadRepo, roots *db.RootFolderRepo,
	sched *scheduler.Scheduler, backups *backup.Schedule,
) *api.SystemHealthHandler {
	return api.NewSystemHealthHandler(api.SystemHealthDeps{
		Indexers: indexers, Cooldowns: searcher, Clients: clients, ClientHealth: clientHealth,
		Downloads: downloads, RootFolders: roots, Jobs: schedulerHealthJobs{sched},
		Backups: backups,
	})
}

// registerBackupRoutes mounts the backup endpoints. Restore replaces the live
// database (staged now, swapped in by db.ApplyPendingRestore at the next
// start), Delete removes stored backups, and List leaks filenames containing
// timestamps that help an attacker target Restore. Admin-only across the whole
// surface.
func registerBackupRoutes(r chi.Router, h *api.BackupHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/backup", h.List)
		r.Post("/backup", h.Create)
		r.Get("/backup/pending-restore", h.PendingRestore)
		r.Delete("/backup/pending-restore", h.CancelPendingRestore)
		r.Post("/backup/{filename}/restore", h.Restore)
		r.Delete("/backup/{filename}", h.Delete)
	})
}

type systemHealthRouteHandler interface {
	Get(http.ResponseWriter, *http.Request)
}

// registerSystemHealthRoute mounts the dashboard health list. Admin-only: it
// names indexers and download clients, quotes their errors, and shows root
// folder paths and free space.
func registerSystemHealthRoute(r chi.Router, h systemHealthRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/system/health", h.Get)
	})
}

type dbIntegrityRouteHandler interface {
	Check(http.ResponseWriter, *http.Request)
	Preview(http.ResponseWriter, *http.Request)
	Cleanup(http.ResponseWriter, *http.Request)
}

// registerDBIntegrityRoutes mounts the on demand foreign key drift report
// (#3356) and its cleanup (#3357). Admin-only: a scan reads the whole database
// and names the schema's tables, and the cleanup deletes rows. All POST, never
// GET, so a prefetcher or crawler cannot start a scan or a repair, and all
// behind the CSRF guards useAPIAuth installs. The cleanup additionally needs a
// token from the preview route and an explicit confirm field.
func registerDBIntegrityRoutes(r chi.Router, h dbIntegrityRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Post("/system/db-integrity", h.Check)
		r.Post("/system/db-integrity/cleanup/preview", h.Preview)
		r.Post("/system/db-integrity/cleanup", h.Cleanup)
	})
}

// adoptionRouteHandler is the surface registerAdoptionRoutes needs.
type adoptionRouteHandler interface {
	List(http.ResponseWriter, *http.Request)
	Summary(http.ResponseWriter, *http.Request)
	Adopt(http.ResponseWriter, *http.Request)
	Undo(http.ResponseWriter, *http.Request)
	Ignore(http.ResponseWriter, *http.Request)
	Unignore(http.ResponseWriter, *http.Request)
	IgnoreMany(http.ResponseWriter, *http.Request)
}

// registerAdoptionRoutes mounts /library/unmatched, library adoption, admin
// only. The rows carry absolute library paths (the same disclosure
// registerLibraryScanStatusRoute gates), adopt creates authors and books and
// writes book_files, and the summary behind the nav badge counts them. No
// route takes a path: every row is addressed by id.
func registerAdoptionRoutes(r chi.Router, h adoptionRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/library/unmatched", h.List)
		r.Get("/library/unmatched/summary", h.Summary)
		r.Post("/library/unmatched/ignore", h.IgnoreMany)
		r.Post("/library/unmatched/{id}/adopt", h.Adopt)
		r.Post("/library/unmatched/{id}/undo", h.Undo)
		r.Post("/library/unmatched/{id}/ignore", h.Ignore)
		r.Post("/library/unmatched/{id}/unignore", h.Unignore)
	})
}

// libraryScanStatusRouteHandler is the surface registerLibraryScanStatusRoute
// needs.
type libraryScanStatusRouteHandler interface {
	Scan(http.ResponseWriter, *http.Request)
	ScanStatus(http.ResponseWriter, *http.Request)
}

// registerLibraryScanStatusRoute mounts GET /library/scan/status admin only
// (#2361). The response is the library.lastScan blob verbatim, which carries
// library_dir, audiobook_dir, scanned_paths and the absolute path of every
// unmatched file: the server filesystem layout /system/storage is gated for,
// and the key isAdminOnlySetting already withholds from GET /setting. Leaving
// this route open kept a second door to the same value.
//
// POST /library/scan sits in the same group. The scan walks the whole library
// with no owner filter and runs the reconciliation side effects, so under
// multi user enforcement it is a server operation, not a per user one. Its only
// callers are the admin scan panel and the admin adoption view; the scheduler
// calls the scanner directly, not over HTTP.
//
// Gated rather than redacted because the only caller is the scan panel in
// Settings > General, which renders inside that tab's isAdmin block, so no non
// admin screen loses anything and no third response shape enters the API.
func registerLibraryScanStatusRoute(r chi.Router, h libraryScanStatusRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Post("/library/scan", h.Scan)
		r.Get("/library/scan/status", h.ScanStatus)
	})
}

// blocklistRouteHandler is the surface registerBlocklistRoutes needs.
type blocklistRouteHandler interface {
	List(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	BulkDelete(http.ResponseWriter, *http.Request)
}

// registerBlocklistRoutes mounts the /blocklist routes admin only. The
// blocklist is app wide (no owner column) and every search consults it, so a
// non-admin who could list it saw every release anyone had blocked, and one who
// could delete from it re-enabled releases an admin had blocked for everybody.
// docs/multi-user.md already placed Blocklist under the admin only System tab.
// POST /history/{id}/blocklist stays open: it adds an entry only for a history
// event the caller owns.
func registerBlocklistRoutes(r chi.Router, h blocklistRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/blocklist", h.List)
		r.Delete("/blocklist/bulk", h.BulkDelete)
		r.Delete("/blocklist/{id}", h.Delete)
	})
}

// notificationRouteHandler is the surface registerNotificationRoutes needs.
type notificationRouteHandler interface {
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Test(http.ResponseWriter, *http.Request)
	Deliveries(http.ResponseWriter, *http.Request)
}

// registerNotificationRoutes puts the whole notification surface behind
// RequireAdmin. Notification.Headers carries arbitrary HTTP headers (often
// auth tokens for ntfy, Gotify or webhook routing), and the delivery log
// names every target and what every user's events were about.
func registerNotificationRoutes(r chi.Router, h notificationRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/notification", h.List)
		r.Post("/notification", h.Create)
		r.Get("/notification/deliveries", h.Deliveries)
		r.Get("/notification/{id}", h.Get)
		r.Put("/notification/{id}", h.Update)
		r.Delete("/notification/{id}", h.Delete)
		r.Post("/notification/{id}/test", h.Test)
	})
}

// profileRouteHandler is the surface registerQualityProfileRoutes and
// registerMetadataProfileRoutes need.
type profileRouteHandler interface {
	List(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
}

// registerQualityProfileRoutes mounts the /qualityprofile routes. Profiles are
// instance wide configuration: reads open to every authenticated user (the
// author forms fill their pickers from the list, and requesters are kept out by
// auth.RequesterAllowList), mutations admin only.
func registerQualityProfileRoutes(r chi.Router, h profileRouteHandler) {
	r.Get("/qualityprofile", h.List)
	r.Get("/qualityprofile/{id}", h.Get)
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Post("/qualityprofile", h.Create)
		r.Put("/qualityprofile/{id}", h.Update)
		r.Delete("/qualityprofile/{id}", h.Delete)
	})
}

// authorQualityProfileUnsetRouteHandler is the surface
// registerAuthorQualityProfileUnsetRoutes needs.
type authorQualityProfileUnsetRouteHandler interface {
	Count(http.ResponseWriter, *http.Request)
	Apply(http.ResponseWriter, *http.Request)
}

// registerAuthorQualityProfileUnsetRoutes mounts the count of authors with no
// quality profile and the opt in apply that gives them one (#3831). Admin
// only: the only screen offering it is the admin only Quality tab, and the
// apply is a bulk write across many authors. The handler still limits both to
// the caller's own and unowned authors, never another account's.
func registerAuthorQualityProfileUnsetRoutes(r chi.Router, h authorQualityProfileUnsetRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Get("/authors/without-quality-profile", h.Count)
		r.Post("/authors/without-quality-profile", h.Apply)
	})
}

// registerMetadataProfileRoutes mounts the /metadataprofile routes with the
// same split as registerQualityProfileRoutes. Writes used to be open to every
// user; a metadata profile filters what every author refresh adds, and the
// Settings UI already showed the tab to admins only.
func registerMetadataProfileRoutes(r chi.Router, h profileRouteHandler) {
	r.Get("/metadataprofile", h.List)
	r.Get("/metadataprofile/{id}", h.Get)
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Post("/metadataprofile", h.Create)
		r.Put("/metadataprofile/{id}", h.Update)
		r.Delete("/metadataprofile/{id}", h.Delete)
	})
}

// forgetMissingRouteHandler is the surface registerForgetMissingRoute needs.
type forgetMissingRouteHandler interface {
	Run(http.ResponseWriter, *http.Request)
}

// registerForgetMissingRoute mounts POST /library/forget-missing admin only
// (#4516). It drops book_files rows across the library, names absolute paths
// in its dry run and returns books to Wanted, so it is a server operation, not
// a per user one. POST only, never GET, and the dry run is the default.
func registerForgetMissingRoute(r chi.Router, h forgetMissingRouteHandler) {
	r.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Post("/library/forget-missing", h.Run)
	})
}
