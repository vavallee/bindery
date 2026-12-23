# Architecture

Bindery is a single Go binary with the React frontend embedded via `go:embed`. There are no sidecars, no separate static-file host, no external database. The runtime surface is one HTTP listener and one SQLite file.

## Data flow

```
   Newznab / Torznab
      indexers
         │
         ▼
┌────────────────────────────┐
│         Bindery            │──► SABnzbd / NZBGet / qBittorrent / Transmission / Deluge / rTorrent / slskd
│  Go backend + React SPA    │──► /books/ library  (and optional /audiobooks/ root)
│  SQLite (WAL mode)         │──► Webhook notifications
└────────────────────────────┘
    ▲                    ▲                    ▲
    │                    │                    │
OpenLibrary    Google Books, Hardcover.app,   Audnex, Audible
(default        DNB (enrichers)         (audiobook enrichment)
 primary)
```

Exactly one provider is *primary* — it defines what an author's catalogue is.
`metadata.primary_provider` selects OpenLibrary (default), DNB, Nasjonalbiblioteket
(`nb`), the Bibliothèque nationale de France (`bnf`), the Biblioteca Nacional de España (`bne`), or Hardcover (token required);
every provider that isn't primary is wired as an enricher, except Nasjonalbiblioteket,
BnF and BNE, which are wired only when primary. Switching the primary away from one
therefore leaves its `nb:`, `bnf:` or `bne:` authors with no provider to sync from until
they are relinked.

`metadata.enrichers_disabled` takes any of the non primary enrichers out of that
set (`openlibrary`, `hardcover`, `googlebooks`, `dnb`), and also switches off the
two audiobook sources that are not enrichers, the `audible` catalogue and
`audnex` (#1890, #2015). It is read by the same rebuild that handles the primary
provider, so a save applies to the next lookup. Because the provider set is part
of the cache keys, a smaller set never serves answers cached under a larger one;
the two audiobook sources return before their cache is read while off.

RanobeDB is the one enricher that is opt in rather than opt out:
`metadata.book_enrichment.ranobedb` adds it after every other enricher
(#2012). It is also the only enricher that writes a book's title, and only the
official English title of a match with a clear best score, the same volume
numbers and a matching author, never over a locked title and never for a book
with no author name, which it is not even asked about (see
[third-party-data.md](third-party-data.md#ranobedb)). It runs only where
enrichment runs: on a freshly fetched book that is missing a description or a
cover, so it titles books added after it is switched on. Existing books keep
their titles. Two paths can still bring a RanobeDB title in for a book the
library did not have: an author refresh that meets a work new to the library,
and the explicit rebind of a book to another record, which takes that record's
title wholesale.

`metadata.audnex_region` picks the Audible marketplace audnex is asked (`us` by
default; `ca`, `uk`, `au`, `fr`, `de`, `jp`, `it`, `in` and `es` are accepted). The
audnex client is rebuilt for the new region on a save, sharing the old one's
refusal gate, and the aggregator's answer cache starts empty so a result cached
for one marketplace is not served for another (#3982).

An author's photo and bio come from the author's own provider. When it has none,
the optional *author enrichers* fill the gap on the staggered `refresh-metadata`
job and on the two single author actions, adding an author and its Refresh
button, never inside `GetAuthor`. Bulk refresh, Refresh all and scheduled
discovery ask too, but only for an author whose enrichment is due: they stamp
the profile fresh, which takes the author out of `refresh-metadata`, so leaving
enrichment to that job postponed it by a day each time they ran (#3398).
Between them they enrich at most 100 authors an hour, leaving the rest due for
`refresh-metadata`. The imports send them nothing.
Today that is
Wikidata, found by the authority ID the author already carries (NORAF, GND, BnF
or OpenLibrary) and only while `metadata.author_enrichment.wikidata` is on
(#3287). An enriched value never replaces one from the provider or one a user
chose, and carries the credit its licence asks for (see
[third-party-data.md](third-party-data.md#wikidata-wikimedia-commons-and-wikipedia)).

## Components

| Layer | Stack | Notes |
|-------|-------|-------|
| **HTTP router** | [chi](https://github.com/go-chi/chi) v5 | Sub-routers per resource, middleware-driven auth/CSRF/rate-limit. |
| **Backend language** | Go 1.26 (built with `golang:1.26.12-alpine`, the toolchain pinned in `go.mod`) | Standard library HTTP server, structured logging via `slog`. |
| **Database** | SQLite, WAL mode | [`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite) — pure Go, no CGO. Single `bindery.db` file. Connection pragmas (`foreign_keys`, `busy_timeout`, `synchronous`, `temp_store`, `cache_size`) are carried in the DSN so the driver reapplies them to every connection it opens; see [Database durability](DEPLOYMENT.md#database-durability). |
| **Schema migrations** | Embedded SQL files in `internal/db/migrations/` | Linearly-numbered, additive-only, applied at startup. |
| **Frontend** | React 19 + TypeScript + Tailwind CSS 4 | Built with [Vite](https://vite.dev), output baked into the binary via `go:embed`. |
| **Container** | Multi-stage build on [distroless/static-debian13:nonroot](https://github.com/GoogleContainerTools/distroless) | No shell, no package manager, runs as UID `65532`. |
| **Helm chart** | `charts/bindery/` | ArgoCD- and Flux-friendly; supports `existingSecret`, NFS volumes, ingress. |

## Internal packages

The `internal/` tree is organised by domain, not by layer:

| Package | Responsibility |
|---------|----------------|
| `api` | HTTP handlers, request/response types, integration with `auth` middleware. |
| `auth` | Local accounts (argon2id), API keys, CSRF, sessions, OIDC, forward-auth, rate limiting. |
| `db` | Connection pooling, transaction helpers, repository interfaces, and the embedded schema migrations under `db/migrations/` (`NNN_description.sql`, applied idempotently at boot). |
| `migrate` | Bulk-import of authors and related records from a `readarr.db` or a Goodreads CSV export. |
| `models` | Domain types (Author, Book, Edition, Series, Indexer, etc.) shared across handlers, repos, and pipelines. |
| `metadata` | OpenLibrary, Google Books, Hardcover, DNB, Nasjonalbiblioteket, BnF, BNE, Audnex, Audible, RanobeDB, Wikidata: fetchers and unifying interfaces. The HTTP providers share one request loop (`metadata/providerhttp`): a 429, 502, 503, 504 or transport error is retried up to 3 times, `Retry-After` is honoured up to 30 seconds with jittered backoff otherwise, and a refusal holds every request that client makes, failing one at once when the hold would outlast its deadline, reported as rate limited after a 429 and as unavailable after a 5xx. A Google Books daily quota refusal (`dailyLimitExceeded`, `quotaExceeded`, or any 403 or 429 whose message names the `Queries per day` limit) is not retried. The CSV, Readarr and Goodreads importers wait out a primary's hold and ask again (up to 3 times per lookup, and at most 10 minutes of waiting per run) instead of failing the row. A lookup still refused after that counts toward their primary outage breaker, so a primary that keeps refusing stops the import after 3 such lookups and the remaining rows fail with a "try again later" reason. The Add Book ISBN and ASIN lookups run under one 20 second deadline. BnF also paces itself at a fixed one request a second, two in flight, for the whole process, because BnF publishes no limit (`metadata/bnf/pacer.go`), and BNE is paced the same way (`metadata/bne/pacer.go`). Hardcover paces itself adaptively instead, and treats a 200 whose GraphQL errors report a rate limit as a refusal ([#2369](https://github.com/vavallee/bindery/issues/2369), [#2791](https://github.com/vavallee/bindery/issues/2791)). |
| `indexer` | Newznab/Torznab clients, query builder, four-tier fallback, per-indexer query deduplication, result deduplication, ranking. |
| `decision` | Release specifications: quality profiles, editions, delay profiles, blocklist, already imported, freeleech only, multi book packs, ebook upgrades. Language filtering runs earlier, in `indexer`. |
| `downloader` | SABnzbd, NZBGet, qBittorrent, Transmission, Deluge, rTorrent and slskd clients (queue/history polling, submission, deletion). |
| `importer` | NZO-ID matching, Move/Copy/Hardlink semantics, naming-token expansion, cross-FS-safe moves. |
| `scheduler` | Cron loops for auto-grab, refresh, release discovery, recommendations, cleanup. See [Scheduled jobs](#scheduled-jobs). |
| `recommender` | Discover engine — taste profile, candidate filters, multi-source signals. |
| `seriesmatch` | Series title and position matching shared by Audiobookshelf import and manual series linking: name normalisation, a first-party WRatio-style title score, and volume-number comparison. |
| `textutil` | The character-level folds every string comparison shares and the reasons they differ (see [search-design.md](search-design.md)), plus author-name, alias and description cleanup and Jaro-Winkler similarity. |
| `covers` | On-disk store for cover images Bindery owns rather than fetches, addressed as `bindery-cover:<sha256>` and served through the image proxy. |
| `jobs` | Tracker for detached background goroutines so the process drains them on shutdown before closing the database. |
| `normdrift` | No production code: property tests asserting the folds above agree where they must and differ where they should. |
| `calibre` | `calibredb` CLI integration, plugin-bridge HTTP client, `metadata.db` direct ingest. |
| `abs` | Audiobookshelf import — runs, provenance, conflicts, review queue. |
| `prowlarr` | Prowlarr server registration and indexer sync. |
| `opds` | OPDS 1.2 catalogue feeds (root, recent, search, by author, by series, book entry/file). |
| `notifier` | Webhook sender (SSRF-guarded), outbox worker with retry policy and delivery log, test-fire endpoint. |
| `httpsec` | Outbound URL guards (SSRF, DNS-rebinding), inbound header hardening (CSP, HSTS, frame-deny). |
| `telemetry` | Once-daily anonymous ping: version, feature counts, coarse error-class counters (opt-out via setting or env var). |
| `logbuf` | Persistent log buffer backing the in-app Settings → Logs viewer. |
| `webui` | The `go:embed` filesystem for the built React SPA, with URL-base rewriting. |
| `config` | Loads bootstrap runtime configuration from environment variables (paths, ports, retention, feature flags). |
| `bookhydrate` | Persists metadata-provider edition details for newly created or rebound books. |
| `concurrency` | Small primitives for bounding goroutine fan-out in handlers and background jobs. |
| `grimmory` | Grimmory self-hosted digital-library integration: JWT/token client, post-import BookDrop pusher, and bulk sync job (Settings exposes config/test/sync routes under `/grimmory/*`). |
| `hardcoverlistsyncer` | Syncs Hardcover reading lists into the catalogue as "wanted" books. |
| `isbnutil` | Normalizes ISBN inputs for metadata-provider lookups. |
| `metrics` | Prometheus exposition-format runtime metrics (registry, instances, HTTP handler). Every metric and label is listed in [metrics.md](metrics.md). |
| `pathmap` | Rewrites paths between external-service mount points and Bindery-visible mount points. |
| `useragent` | Produces the canonical `User-Agent` string sent on every outbound HTTP request. |
| `bookorbit` | Read only BookOrbit client and library import. |
| `dirperm` | Mode of the directories the importer creates (`BINDERY_DIR_MODE`). |
| `duplicates` | Duplicate detection shown for review; writes nothing. |
| `fsutil` | Small shared filesystem helpers. |
| `importrollback` | Rollback pieces shared by the importers. |
| `releasefail` | Counts failed releases from history and decides when to blocklist one. |
| `searchruns` | In memory record of recent book search runs. |
| `backup` | Database snapshots into the backups directory, and the scheduled backups with their rotation. |
| `soulseek` | Turns slskd search results into releases. |

## Storage layout

A typical container has three logical mounts:

| Mount | Purpose | Default |
|-------|---------|---------|
| `/config` | SQLite database, backups, image cache, owned cover store (`covers/`), Calibre cover cache (`calibre-covers/`), cookie/CSRF secrets | `BINDERY_DATA_DIR`, `BINDERY_DB_PATH` |
| `/books` | Imported ebook library (and audiobooks unless split out) | `BINDERY_LIBRARY_DIR` |
| `/downloads` | Where the download client deposits completed jobs | `BINDERY_DOWNLOAD_DIR` |

If audiobooks live on a different volume, set `BINDERY_AUDIOBOOK_DIR` (and optionally `BINDERY_AUDIOBOOK_DOWNLOAD_DIR`). When Bindery and the download client mount the same storage at different paths (common in Kubernetes), use `BINDERY_DOWNLOAD_PATH_REMAP` — see [DEPLOYMENT.md](DEPLOYMENT.md#path-remapping-multi-container--multi-pod-setups).

## Concurrency model

- One HTTP server goroutine pool; chi's per-request handlers run on caller goroutines.
- Periodic work is run by the `scheduler` package (see [Scheduled jobs](#scheduled-jobs)). One off background work, such as an ABS import, runs in goroutines cancelled on shutdown.
- SQLite runs in WAL mode with one **writer** connection (`db.Open`, `SetMaxOpenConns(1)`) and, beside it, a **read only pool** of four connections (`db.OpenReadPool`, `mode=ro` plus `query_only`). Every write, every transaction and every migration runs on the writer, so writes are serialised exactly as they were when the writer was the only connection: no deferred transaction can lose a race to a second writer (`SQLITE_BUSY_SNAPSHOT` is not retried by `busy_timeout`), and the connection scoped `PRAGMA foreign_keys=OFF` in a migration always lands on the connection running it. The pool opens only after migrations finish and refuses an unmigrated database. Reads reach it only where a caller builds a repository on it explicitly: today the polled queue endpoints (`GET /queue`, `/queue/failed-count` and the Arr compatible queue) and the auth middleware's per request user lookups ([#2147](https://github.com/vavallee/bindery/issues/2147)). Everything else still reads through the writer, and a pool that fails to open leaves the process on the writer alone. Tests on `db.OpenMemory` have no pool (an in-memory database is per connection) and stay on one connection.
- The persistent log (`logs` table) is written by one drain goroutine in batches: a batch is one transaction and closes at 100 records or 250 ms after its first record, whichever comes first. The single connection is not held while a batch fills. Records are never reordered, a full 512 slot channel still drops records rather than block the caller, and a graceful shutdown flushes the batch in hand. The tradeoff is that a hard crash can lose up to 250 ms of the most recent log lines from the table (stdout and the in-memory ring are unaffected). If a batch fails to commit its records are retried one at a time and the first failure of a run is reported once on stderr.
- All outbound HTTP calls go through a shared client with timeouts, SSRF guards, and User-Agent stamping (`bindery/<version>`).

## Scheduled jobs

Registered by `internal/scheduler`. Every job runs under `SkipIfStillRunning`, so a run that overruns its interval skips the next one rather than queueing behind it, and each run is recorded through `metrics.ObserveSchedulerRun`.

| Job | Interval | What it does |
|-----|----------|--------------|
| `check-downloads` | 15s | Polls download clients and imports finished jobs. A job NZBGet or SABnzbd failed for its content (a failed repair or unpack, missing articles, a broken NZB) also blocklists the release, so the next search picks another. NZBGet's `FAILURE/UNPACK`, `FAILURE/PAR` and `FAILURE/SCAN` can also mean a fault on NZBGet's own machine, so for those the job log (`loadlog`) is read first, an evidence free `FAILURE/UNPACK` asks NZBGet 24's `sysinfo` for a missing UnRAR (lazily, cached six hours, never from the periodic probe; `HealthStore.NZBGetUnpackers`), and with no evidence a per client, per step breaker pauses blocklisting after three different releases fail the same step within two hours (`importer.contentFailureBreaker`, reported on the client's health); any other failure is retried after `models.DeadRegrabCooldown` ([#3024](https://github.com/vavallee/bindery/issues/3024)). SABnzbd's "Post-processing was aborted", "Unpacking failed, see logfile" and "Repairing failed, ..." (without errno, space or permission text) and NZBGet's `FAILURE/INTERNAL_ERROR` are also counted per release by `releasefail.AssessClient`: three at least an hour apart spanning 24 hours blocklist it, only while no other release failed on that client in the last day and the client completed another job of the same media type in between, and once per book and media type until that book imports that type again ([#4272](https://github.com/vavallee/bindery/issues/4272)). Torrent failures are judged by `internal/releasefail` ([#4111](https://github.com/vavallee/bindery/issues/4111)): a 404 or 410 on the download link, an origin 5xx (500, 502, 503, 504, 520 to 527) without a "disabled till" notice or Retry-After (which also pauses the indexer, and needs the run to span 24 hours) and a torrent no poll ever found in the client (`downloads.client_seen_at` is set on the first sighting, migration 136; a torrent that was listed and later removed is `clientRemoved` and never counts) are counted per release from `downloadFailed` history events and blocklist it after three at least an hour apart, but only while the indexer is otherwise serving and no other release of it failed; an indexer 429, "disabled till" or Retry-After only pauses that indexer in memory, and a client reported error is only recorded. |
| `check-stalled` | 5m | Fails and re-searches downloads stuck past the stall timeout (`stall.timeout_minutes`, default 120). Stuck means either the client's own per torrent signal (qBittorrent stalledDL, a Transmission errorString, Deluge Error, an rTorrent message), which also blocklists the release, or a torrent the client accepted and never resolved the metadata for: no files, no size, no progress ([#2709](https://github.com/vavallee/bindery/issues/2709)). The second kind does **not** blocklist, because it is as much a property of the network as of the release and the blocklist has no expiry; its torrent is removed without deleting data (it has none), and its re-search skips that one release so it can pick another. It is also only applied past the timeout, because a healthy magnet looks the same while it resolves, and it is skipped entirely for a client where more than half the unfinished torrents look that way, which is a connectivity fault rather than a run of bad releases. |
| `download-client-health` | 15m | Re-probes download client reachability and paths. |
| `search-wanted` | `search.interval`, default 12h, read at startup | Searches indexers for wanted books and auto-grabs when enabled. The queue is `BookRepo.ListByStatusLeastRecentlySearched`: never searched first in title order, then by `books.last_auto_search_at` oldest first (migration 139), 2 at a time with 3 seconds between launches. The upcoming, split edition part and in flight skips apply after the ordering. A book is stamped when the search for at least one of its formats reached an indexer (`indexer.Attempted` above zero) and the context is still live; a search every indexer skipped (disabled, cooldown, daily query cap) leaves it unstamped at the front. `SearchAndGrabBook` stamps on the same rule, so on add, Search button, series fill and stalled download searches count. The upgrade branch and the interactive release list never stamp. One queue for the whole instance, not one per user. |
| `refresh-metadata` | hourly tick | Refreshes four profile fields on a batch of monitored authors, the stalest first (`last_metadata_refresh_at` missing or older than 24 hours). Batch is `ceil(eligible / 24)`, clamped to 1..100, so each author is refreshed about once a day and a library past 2,400 authors stretches its cycle instead of growing the batch (a profile refresh is one provider call, so the clamp is four times discovery's). 3 seconds between authors. The stamp is written in the same guarded write as the refreshed profile, so a failed, rate limited or concurrently edited author stays stale and is retried. Stops on a rate limit from any provider or a held daily quota, leaving the refused author unstamped, and after 3 consecutive authors failing with the provider unavailable. An author that fails for its own reasons (not found, no provider for its id), or with a server error or timeout that a later author did not share, is passed over for 6 hours, in memory, so it cannot hold the front of the queue; authors caught by a tripped breaker are not cooled the first time, but one that is in 3 tripped passes in a row (a record the provider keeps failing on, not an outage; the count is cleared by any answer for that author) is cooled too, and a rate limit cools nobody. A refresh stamp in the future counts as never refreshed. An explicit author Refresh also stamps freshness and is never subject to this stagger. When an author enricher is on, the job also asks it for an author whose `last_enrichment_at` is missing or older than 30 days, and stamps that column only for a full answer that was saved, a miss included; adding an author and its Refresh button always ask and stamp the same way (#3287). Creates no books ([#2595](https://github.com/vavallee/bindery/issues/2595)). |
| `author-discovery` | hourly tick, cadence from `authors.discovery.interval` (unset and `off` both disable it, which is how it ships; a stored 24h to 720h duration turns it on), read every tick | Runs the author catalogue sync for a batch of monitored authors whose `last_discovery_at` is older than the interval, never checked first. Batch is `ceil(eligible / hours in interval)`, clamped to 1..25, read with 3 spare authors so one whose sync is already running is skipped without costing the slot, with 3 seconds between authors and a 10 minute budget per author (an author over budget is stamped). Checks before every author whether Refresh all or refresh selected is running and stops if so. Stops on a rate limit from any provider (`metadata.ErrRateLimited`, the refused author unstamped), and after 3 consecutive authors failing with the provider unavailable (`metadata.IsProviderUnavailable`: rate limit, 5xx, network error, timeout); the authors of that streak are stamped to be due again in 6 hours (capped at the interval) so they cannot hold the head of the queue. Any other error is about the author, is stamped and resets the streak. Re-reads each author and skips one deleted, unmonitored or set to add no new items, before any provider call. Enriches covers only for works the author does not have, so existing coverless books get covers from a manual refresh only. Same author catalogue syncs serialise from reading the author's books to hydrating the created ones; the lock is released before indexer searches and the announcement, waiting for it ends with the context, and the AddBook single work fallback does not take it. Never grabs; new monitored books reach indexers through `search-wanted`. Publishes `bookAnnounced` ([#2236](https://github.com/vavallee/bindery/issues/2236)). |
| `series-monitoring` | hourly tick, cadence from `series.monitoring.interval` (unset and `off` both disable it, which is how it ships; a stored 24h to 720h duration turns it on), read every tick | Checks a batch of monitored series whose `series_monitoring.next_check_at` has passed, never checked first, sized and paced like `author-discovery` (same batch formula, 3 second pace, rate limit stop, 3 failure breaker, with a 5 minute budget per series). A check runs `buildHardcoverDiff`, the diff Fill uses, so box sets and split edition parts are already out of the Missing set, and adds what is left through `ensureHardcoverCatalogBook`, the add path Fill uses, as monitored Wanted books. Per series mode `upcoming` (default) adds only books with a release date that is ahead or later than the previous check, `all` adds every missing book. Fails toward not adding: a row with no foreign id, or at a position the library already holds or another missing row holds, is left for a person. Reads the series as its owner sees it: the owner is stored when Monitored is toggled, or inferred from the series' books under tenancy, and a series holding several accounts' books is skipped. Under tenancy the catalogue author is looked up in the owner's scope only (their own authors and shared ones), so a book is never filed under another account's author; the owner gets their own row for it instead ([#3555](https://github.com/vavallee/bindery/issues/3555)). Records `last_check_at`, a status (`ok`, `no_link`, `provider_disabled`, `failed`, `timed_out`, `ambiguous_owner`) and the number added on the series. A provider failure, and a missing link or switched off provider, is retried in 6 hours, not a full interval. Upcoming mode compares release dates with `last_ok_at`, the last check that read the whole catalogue, so a release during an outage is still added, and turning Monitored off and on resets it. A book with a future release date is added with a `book_search_holds` row: `search-wanted` skips it until that date and every later check moves the hold to the catalogue's date, so a moved date is followed. Nothing changes state on the day, the hold just stops applying. A present wanted book with a future date and no hold gets one, which repairs a hold that failed to write. Holds are refreshed only while the series is monitored, so a hold on a series since unmonitored simply runs out at its date. Manual search is never blocked. Never grabs ([#2523](https://github.com/vavallee/bindery/issues/2523)). |
| `scan-library` | `library.scan_interval`, default 6h, 15m to 168h, read at startup | Reconciles files under the library roots against the catalogue. |
| `calibre-sync` | 24h | Imports from a Calibre library, when configured. |
| `notification-deliver` | 1m | Sends due webhook deliveries from the outbox. See `internal/notifier` for the retry policy. |
| `calibre-deliver` | 1m | Delivers queued ebook files to Calibre (`calibre_deliveries`). Does nothing with Calibre off or the queue empty; stops without counting an attempt when the bridge does not answer a 5 second health probe. Retries failures with backoff (1m, 5m, 15m, 1h, 6h, then 24h) and gives up after 8 attempts. Imports kick an extra pass; passes never overlap. |
| `recommendations` | 24h | Rebuilds Discover recommendations, when enabled. |
| `hardcover-sync` | `hardcover.sync_interval`, default 24h, read at startup | Syncs Hardcover import lists, when configured. |
| `telemetry-ping` | 24h | Anonymous install ping, unless opted out. |
| `log-trim` | 24h | Trims the persistent log store to its retention. |
| `scheduled-backup` | once at startup, then hourly tick | Writes a database backup when one is due under `backup.schedule` (`off`, `daily` or `weekly`), then removes scheduled backups past `backup.keep` (7 by default). The settings are read on every run, and when the last backup was made is read from the file names, so a restart neither loses nor repeats one ([#4425](https://github.com/vavallee/bindery/issues/4425)). |
| `download-trim` | 6h, not registered when `BINDERY_DOWNLOAD_RETENTION_DAYS=0` | Deletes finished (imported or failed) download rows older than the retention window. |
| `book-file-sizes` | once at startup, then 24h | Fills `book_files.size_bytes` for rows whose size is not yet known (`size_known = 0`, migration 141). Walks by id in batches of 200, stats with 4 at a time and a 10 second limit per batch, writes each batch in one short transaction and pauses 100 ms, so it never holds the database connection for long and a slow or unmounted share only delays itself. A missing or unreadable file is skipped and stays unknown for the next pass, an empty file is stored as a known 0 and never re-checked. An audiobook folder row is the sum of the regular files below it, measured when the row is recorded or moved: files added to the folder later do not change it, and a rescan keeps a known folder size rather than walking the tree again. A symlinked root is resolved, and a dangling or looping one stays unknown; symlinks inside the folder are not followed. The synchronous measurement in Track, MoveToBook and reorganize has a 5 second deadline and at most 16 stuck calls; a timeout or a full pool never changes a row that already has a size (a new row is inserted unknown for this job), and only a file that is really unreadable resets a row to unknown. A symlinked root is followed wherever it points: the database layer does not know the library roots, so a link leading outside them is measured too. New files are measured when they are tracked (import, scan, Fix match, reorganize), so only rows from before [#4216](https://github.com/vavallee/bindery/issues/4216) need the job. `BookFileRepo.TotalSizes` returns the known total plus how many rows are still unknown, so a size on disk figure can say when it is partial. |

## Why these choices

- **Single binary, embedded UI** — no nginx, no `static/` mount to forget about, no version-skew between API and UI.
- **Pure-Go SQLite** — no CGO means cross-compilation works for every release target (Linux amd64/arm64/armv7/armv6, macOS amd64/arm64, Windows amd64/arm64) without per-platform toolchains.
- **Distroless** — the container has no shell, no package manager, no network tools, no setuid binaries. Attack surface is the Bindery process and nothing else.
- **Stable public APIs only** for metadata — Bindery survives Goodreads outages, scraper bans, and cookie-wall changes because it never depended on any of them.
