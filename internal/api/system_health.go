package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/models"
)

// The dashboard health list (GET /system/health). It answers "does anything
// need me" for an admin who runs no Prometheus: only failing checks are
// listed, each with fix text and a link, and everything else is a count. It
// reads state Bindery already holds (indexer rows, the download client health
// store, the downloads table, the scheduler's in memory last success map) and
// stats the root folders; it never calls out to an indexer or a client.
//
// Thresholds, all in one place so the docs and the PR table can point here.
const (
	// Every source has its own budget, so one cannot starve another.
	// healthDBTimeout is each source's DB read deadline (one SQLite
	// connection held by a writer can stall them); a read that misses it
	// reports only its own source as unchecked. healthStatTimeout is each
	// root folder's own deadline: the folders are probed concurrently, so a
	// stale network mount costs only its own check. Worst case is about four
	// DB deadlines plus one probe deadline.
	healthDBTimeout   = 2 * time.Second
	healthStatTimeout = 2 * time.Second

	// healthIndexerFailureWindow is how recent a failure with no success
	// since must be to list the indexer. Older failures age out so an
	// indexer that is simply no longer searched does not stay red forever;
	// a 1xx refusal (bad key, suspended account) is listed whatever its age,
	// because it never clears on its own.
	healthIndexerFailureWindow = 24 * time.Hour

	// Free space. A folder warns when free space is under BOTH 10 GiB and 5%
	// of the filesystem, and errors when under BOTH 2 GiB and 1%. Requiring
	// both keeps a 16 TB array from warning at 800 GB free (5%) and a 32 GB
	// SD card from warning at 10 GB free (31%).
	healthDiskWarnBytes   = 10 << 30
	healthDiskWarnPercent = 5
	healthDiskErrBytes    = 2 << 30
	healthDiskErrPercent  = 1

	// healthJobStaleFactor: a job warns once its last clean run is older
	// than this many intervals, and only when the process has been up that
	// long too, so a restart never raises a false alarm.
	healthJobStaleFactor = 3
	// healthJobStaleFloor is the least staleness that warns. The 15 second
	// download check runs under SkipIfStillRunning, so one long import holds
	// it for minutes; three intervals (45s) would flap on every big file.
	healthJobStaleFloor = 15 * time.Minute
)

// Check sources and severities, the stable vocabulary of the response.
const (
	HealthSourceIndexer        = "indexer"
	HealthSourceDownloadClient = "downloadClient"
	HealthSourceQueue          = "queue"
	HealthSourceRootFolder     = "rootFolder"
	HealthSourceScheduler      = "scheduler"
	HealthSourceBackup         = "backup"

	HealthSeverityWarning = "warning"
	HealthSeverityError   = "error"
)

// HealthCheck is one failing check. Code is stable and translatable
// ("indexer.failing"); Params carries the values the translation needs.
// Message and Fix are the English fallback.
type HealthCheck struct {
	Source   string            `json:"source"`
	Code     string            `json:"code"`
	Severity string            `json:"severity"`
	Message  string            `json:"message"`
	Fix      string            `json:"fix"`
	Link     string            `json:"link"`
	Params   map[string]string `json:"params,omitempty"`
}

type systemHealthResponse struct {
	Checks  []HealthCheck `json:"checks"`
	Passing int           `json:"passing"`
	Total   int           `json:"total"`
}

// Narrow dependencies, so tests run on fakes. Each is optional: a nil source
// is not checked and adds nothing to the total.
type (
	healthIndexerLister interface {
		List(ctx context.Context) ([]models.Indexer, error)
	}
	healthIndexerCooldowns interface {
		Cooldown(idx models.Indexer) (until time.Time, reason string, held bool)
	}
	healthClientLister interface {
		ListEnabled(ctx context.Context) ([]models.DownloadClient, error)
	}
	healthClientStatus interface {
		Get(id int64) *models.DownloadClientHealth
	}
	healthDownloadCounter interface {
		CountByStatuses(ctx context.Context, userID int64, statuses ...models.DownloadState) (int, error)
	}
	healthRootFolderLister interface {
		List(ctx context.Context) ([]models.RootFolder, error)
	}
	healthJobSource interface {
		HealthJobs() map[string]HealthJob
		StartedAt() time.Time
	}
)

// HealthJob is one scheduler job as the health list sees it. Defined here
// rather than taken from the scheduler package because the scheduler's tests
// import this package; main.go adapts scheduler.JobStatus into it.
type HealthJob struct {
	Interval    time.Duration
	LastSuccess time.Time
}

// diskUsage is what a root folder stat returns.
type diskUsage struct {
	free, total int64
	// measured is false where free space cannot be read (Windows); the
	// folder is still checked for existence.
	measured bool
}

// SystemHealthDeps wires the health handler. Any field may be nil.
type SystemHealthDeps struct {
	Indexers     healthIndexerLister
	Cooldowns    healthIndexerCooldowns
	Clients      healthClientLister
	ClientHealth healthClientStatus
	Downloads    healthDownloadCounter
	RootFolders  healthRootFolderLister
	Jobs         healthJobSource
	Backups      healthBackupStatus
}

// SystemHealthHandler serves GET /system/health. Admin only: it names
// indexers, clients and server paths.
type SystemHealthHandler struct {
	deps SystemHealthDeps
	now  func() time.Time
	stat func(path string) (diskUsage, error)

	// inflight holds the root folder stats that have not returned, by
	// path. A hung network mount blocks statfs in the kernel where no
	// context reaches it, so a later poll joins the stat already running
	// (and waits on it within its own deadline) instead of starting
	// another: no pile of stuck goroutines, and two dashboards polling a
	// slow NAS at once both get its real answer.
	mu       sync.Mutex
	inflight map[string]*statCall

	statTimeout time.Duration
	dbTimeout   time.Duration
}

// NewSystemHealthHandler builds the handler.
func NewSystemHealthHandler(deps SystemHealthDeps) *SystemHealthHandler {
	return &SystemHealthHandler{
		deps: deps, now: time.Now, stat: statRootFolder, inflight: map[string]*statCall{},
		statTimeout: healthStatTimeout, dbTimeout: healthDBTimeout,
	}
}

// statCall is one root folder stat in flight, shared by every poll that
// asks for the same path before it returns.
type statCall struct {
	done chan struct{}
	u    diskUsage
	err  error
}

// statRootFolder checks the path exists, is a directory that can be opened
// and listed, and measures its filesystem. stat and statfs succeed on a
// directory the process may not read (mode 000), where every import into it
// fails, so it also opens the directory and reads one name. It runs inside
// statWithin, so the probe shares that call's deadline and in flight entry:
// a hung mount cannot pile up goroutines.
func statRootFolder(path string) (diskUsage, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return diskUsage{}, err
	}
	if !fi.IsDir() {
		return diskUsage{}, errors.New("not a directory")
	}
	f, err := os.Open(path)
	if err != nil {
		return diskUsage{}, err
	}
	_, err = f.Readdirnames(1)
	_ = f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return diskUsage{}, err
	}
	free, total, supported, err := statDiskUsage(path)
	if err != nil {
		return diskUsage{}, err
	}
	return diskUsage{free: free, total: total, measured: supported && total > 0}, nil
}

// Get answers GET /system/health.
func (h *SystemHealthHandler) Get(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.evaluate(r.Context()))
}

func (h *SystemHealthHandler) evaluate(ctx context.Context) systemHealthResponse {
	var checks []HealthCheck
	total := 0
	add := func(c []HealthCheck, n int) {
		checks = append(checks, c...)
		total += n
	}
	// A fresh deadline per source: a slow but successful read must not leave
	// the next source with the dregs of a shared budget.
	within := func(f func(context.Context) ([]HealthCheck, int)) ([]HealthCheck, int) {
		c, cancel := context.WithTimeout(ctx, h.dbTimeout)
		defer cancel()
		return f(c)
	}
	add(within(h.checkIndexers))
	add(within(h.checkDownloadClients))
	add(within(h.checkQueue))
	add(within(func(c context.Context) ([]HealthCheck, int) { return h.checkRootFolders(c, ctx) }))
	add(h.checkScheduler())
	add(within(h.checkBackups))

	// Errors before warnings, then by source, so the list reads worst first
	// and does not reshuffle between polls.
	sort.SliceStable(checks, func(i, j int) bool {
		if checks[i].Severity != checks[j].Severity {
			return checks[i].Severity == HealthSeverityError
		}
		return checks[i].Source < checks[j].Source
	})
	if checks == nil {
		checks = []HealthCheck{}
	}
	return systemHealthResponse{Checks: checks, Passing: total - len(checks), Total: total}
}

// unchecked is the check a source gets when its own state could not be read:
// one error, counted as one check, rather than a silent gap.
func unchecked(source string, err error) ([]HealthCheck, int) {
	slog.Warn("system health: source unavailable", "source", source, "error", err)
	return []HealthCheck{{
		Source:   source,
		Code:     source + ".unchecked",
		Severity: HealthSeverityError,
		Message:  "Bindery could not read the " + uncheckedNoun[source] + " to check " + uncheckedPronoun(source) + ".",
		Fix:      "Check the logs for a database error.",
		Link:     "/settings?tab=logs",
	}}, 1
}

var uncheckedNoun = map[string]string{
	HealthSourceIndexer:        "indexers",
	HealthSourceDownloadClient: "download clients",
	HealthSourceQueue:          "queue",
	HealthSourceRootFolder:     "root folders",
}

func uncheckedPronoun(source string) string {
	if source == HealthSourceQueue {
		return "it"
	}
	return "them"
}

const healthMessageMax = 200

func clip(s string) string {
	if len(s) <= healthMessageMax { // bytes >= runes, so this is a cheap exit
		return s
	}
	r := []rune(s)
	if len(r) <= healthMessageMax {
		return s
	}
	return string(r[:healthMessageMax]) + "..."
}

func (h *SystemHealthHandler) checkIndexers(ctx context.Context) ([]HealthCheck, int) {
	if h.deps.Indexers == nil {
		return nil, 0
	}
	const link = "/settings?tab=indexers"
	idxs, err := h.deps.Indexers.List(ctx)
	if err != nil {
		return unchecked(HealthSourceIndexer, err)
	}
	now := h.now()
	var out []HealthCheck
	n := 0
	for i := range idxs {
		idx := idxs[i]
		if !idx.Enabled {
			continue
		}
		n++
		failedLast := idx.LastError != nil && idx.LastFailureAt != nil &&
			(idx.LastSuccessAt == nil || idx.LastFailureAt.After(*idx.LastSuccessAt))
		lastErr := ""
		if idx.LastError != nil {
			lastErr = clip(*idx.LastError)
		}
		params := map[string]string{"name": idx.Name, "error": lastErr}
		switch {
		case failedLast && idx.NeedsAttention():
			out = append(out, HealthCheck{
				Source: HealthSourceIndexer, Code: "indexer.refused", Severity: HealthSeverityError,
				Message: fmt.Sprintf("Indexer %s refused Bindery: %s", idx.Name, lastErr),
				Fix:     "Check the API key and that the account is active, then test the indexer.",
				Link:    link, Params: params,
			})
		case h.inCooldown(idx, params):
			out = append(out, HealthCheck{
				Source: HealthSourceIndexer, Code: "indexer.cooldown", Severity: HealthSeverityWarning,
				Message: fmt.Sprintf("Indexer %s is rate limiting Bindery; searches skip it until %s.", idx.Name, params["until"]),
				Fix:     "This clears on its own. If it keeps happening, lower the daily query limit or the search frequency.",
				Link:    link, Params: params,
			})
		case failedLast && now.Sub(*idx.LastFailureAt) <= healthIndexerFailureWindow:
			out = append(out, HealthCheck{
				Source: HealthSourceIndexer, Code: "indexer.failing", Severity: HealthSeverityError,
				Message: fmt.Sprintf("Indexer %s failed its last search: %s", idx.Name, lastErr),
				Fix:     "Test the saved indexer in Settings; a passing test clears this. If it fails, check its URL and that it is reachable from Bindery.",
				Link:    link, Params: params,
			})
		}
	}
	if n == 0 {
		// A warning, not an error: a catalogue only install is supported.
		return []HealthCheck{{
			Source: HealthSourceIndexer, Code: "indexer.none", Severity: HealthSeverityWarning,
			Message: "No indexer is enabled, so nothing can be searched.",
			Fix:     "Add or enable an indexer in Settings.",
			Link:    link,
		}}, 1
	}
	return out, n
}

// inCooldown reports whether the searcher is holding off on idx and, if so,
// records when it resumes in params.
func (h *SystemHealthHandler) inCooldown(idx models.Indexer, params map[string]string) bool {
	if h.deps.Cooldowns == nil {
		return false
	}
	until, _, held := h.deps.Cooldowns.Cooldown(idx)
	if !held {
		return false
	}
	params["until"] = until.UTC().Format(time.RFC3339)
	return true
}

func (h *SystemHealthHandler) checkDownloadClients(ctx context.Context) ([]HealthCheck, int) {
	if h.deps.Clients == nil {
		return nil, 0
	}
	const link = "/settings?tab=clients"
	clients, err := h.deps.Clients.ListEnabled(ctx)
	if err != nil {
		return unchecked(HealthSourceDownloadClient, err)
	}
	if len(clients) == 0 {
		// A warning, not an error: a catalogue only install is supported.
		return []HealthCheck{{
			Source: HealthSourceDownloadClient, Code: "downloadClient.none", Severity: HealthSeverityWarning,
			Message: "No download client is enabled, so nothing can be downloaded or imported.",
			Fix:     "Add or enable a download client in Settings.",
			Link:    link,
		}}, 1
	}
	var out []HealthCheck
	if len(clients) > 0 && h.deps.ClientHealth == nil {
		// Nothing to ask about their state: say so rather than count every
		// client as passing.
		return unchecked(HealthSourceDownloadClient, errors.New("no client health store"))
	}
	for i := range clients {
		c := clients[i]
		// Only an error is listed. "checking" is a probe in flight and
		// "unknown" means the client type exposes nothing to probe; neither
		// is something the admin can act on.
		st := h.deps.ClientHealth.Get(c.ID)
		if st == nil || st.Status != downloader.HealthError {
			continue
		}
		msg := clip(st.Message)
		out = append(out, HealthCheck{
			Source: HealthSourceDownloadClient, Code: "downloadClient.unhealthy", Severity: HealthSeverityError,
			Message: fmt.Sprintf("Download client %s has a problem: %s", c.Name, msg),
			Fix:     "Open the client in Settings and run Test; check its address, credentials and path mapping.",
			Link:    link, Params: map[string]string{"name": c.Name, "error": msg},
		})
	}
	return out, len(clients)
}

func (h *SystemHealthHandler) checkQueue(ctx context.Context) ([]HealthCheck, int) {
	if h.deps.Downloads == nil {
		return nil, 0
	}
	const link = "/queue?view=failed"
	// Every owner: the list is admin only, and the count matches the nav
	// badge's admin view.
	n, err := h.deps.Downloads.CountByStatuses(ctx, 0, failedStates...)
	if err != nil {
		return unchecked(HealthSourceQueue, err)
	}
	if n == 0 {
		return nil, 1
	}
	return []HealthCheck{{
		Source: HealthSourceQueue, Code: "queue.failed", Severity: HealthSeverityWarning,
		Message: queueFailedMessage(n),
		Fix:     "Retry or remove them from the queue's failed view.",
		Link:    link, Params: map[string]string{"count": strconv.Itoa(n)},
	}}, 1
}

func queueFailedMessage(n int) string {
	if n == 1 {
		return "1 failed download is waiting in the queue."
	}
	return fmt.Sprintf("%d failed downloads are waiting in the queue.", n)
}

// checkRootFolders lists the folders under dbCtx and stats them
// concurrently, each on its own deadline; ctx only stops the wait early when
// the client has gone.
func (h *SystemHealthHandler) checkRootFolders(dbCtx, ctx context.Context) ([]HealthCheck, int) {
	if h.deps.RootFolders == nil {
		return nil, 0
	}
	const link = "/settings?tab=rootfolders"
	folders, err := h.deps.RootFolders.List(dbCtx)
	if err != nil {
		return unchecked(HealthSourceRootFolder, err)
	}
	type statResult struct {
		u   diskUsage
		err error
	}
	results := make([]statResult, len(folders))
	var wg sync.WaitGroup
	for i, rf := range folders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, err := h.statWithin(ctx, rf.Path)
			results[i] = statResult{u, err}
		}()
	}
	wg.Wait()
	var out []HealthCheck
	for i, rf := range folders {
		usage, err := results[i].u, results[i].err
		params := map[string]string{"path": rf.Path}
		if err != nil {
			params["error"] = clip(err.Error())
			out = append(out, HealthCheck{
				Source: HealthSourceRootFolder, Code: "rootFolder.unavailable", Severity: HealthSeverityError,
				Message: fmt.Sprintf("Root folder %s cannot be read: %s", rf.Path, params["error"]),
				Fix:     "Check the folder exists and is mounted, and that Bindery's user can read it.",
				Link:    link, Params: params,
			})
			continue
		}
		if c, ok := diskCheck(rf.Path, usage, link, params); ok {
			out = append(out, c)
		}
	}
	return out, len(folders)
}

// diskCheck applies the free space thresholds to one measured folder.
func diskCheck(path string, u diskUsage, link string, params map[string]string) (HealthCheck, bool) {
	if !u.measured {
		return HealthCheck{}, false
	}
	pct := float64(u.free) * 100 / float64(u.total)
	var severity, code string
	switch {
	case u.free < healthDiskErrBytes && pct < healthDiskErrPercent:
		severity, code = HealthSeverityError, "rootFolder.diskCritical"
	case u.free < healthDiskWarnBytes && pct < healthDiskWarnPercent:
		severity, code = HealthSeverityWarning, "rootFolder.diskLow"
	default:
		return HealthCheck{}, false
	}
	params["free"] = formatGiB(u.free)
	params["percent"] = strconv.FormatFloat(pct, 'f', 1, 64)
	return HealthCheck{
		Source: HealthSourceRootFolder, Code: code, Severity: severity,
		Message: fmt.Sprintf("Root folder %s has %s free (%s%%).", path, params["free"], params["percent"]),
		Fix:     "Free up space on that disk or add a root folder on another one.",
		Link:    link, Params: params,
	}, true
}

func formatGiB(b int64) string {
	return strconv.FormatFloat(float64(b)/float64(1<<30), 'f', 1, 64) + " GiB"
}

var errStatTimeout = errors.New("the folder did not answer in time; a network mount may be stale")

// statWithin stats path, joining a stat of the same path already in
// flight, and stops waiting at the handler's per folder deadline or when ctx
// ends. A result that is ready when the wait ends is always used, so a
// healthy folder is never reported as timed out by a race.
func (h *SystemHealthHandler) statWithin(ctx context.Context, path string) (diskUsage, error) {
	h.mu.Lock()
	c := h.inflight[path]
	if c == nil {
		c = &statCall{done: make(chan struct{})}
		h.inflight[path] = c
		go func() {
			u, err := h.stat(path)
			h.mu.Lock()
			c.u, c.err = u, err
			delete(h.inflight, path)
			h.mu.Unlock()
			close(c.done)
		}()
	}
	h.mu.Unlock()

	timer := time.NewTimer(h.statTimeout)
	defer timer.Stop()
	select {
	case <-c.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	select {
	case <-c.done:
		return c.u, c.err
	default:
		return diskUsage{}, errStatTimeout
	}
}

func (h *SystemHealthHandler) checkScheduler() ([]HealthCheck, int) {
	if h.deps.Jobs == nil {
		return nil, 0
	}
	started := h.deps.Jobs.StartedAt()
	if started.IsZero() {
		return nil, 0
	}
	now := h.now()
	uptime := now.Sub(started)
	statuses := h.deps.Jobs.HealthJobs()
	names := make([]string, 0, len(statuses))
	for name := range statuses {
		names = append(names, name)
	}
	sort.Strings(names)

	var out []HealthCheck
	n := 0
	for _, name := range names {
		st := statuses[name]
		if st.Interval <= 0 {
			continue
		}
		n++
		stale := time.Duration(healthJobStaleFactor) * st.Interval
		if stale < healthJobStaleFloor {
			stale = healthJobStaleFloor
		}
		// The restart guard: the last success map is in memory, so after a
		// restart every job reads "never succeeded". A job cannot be overdue
		// by three intervals in a process younger than three intervals.
		if uptime <= stale {
			continue
		}
		if !st.LastSuccess.IsZero() && now.Sub(st.LastSuccess) <= stale {
			continue
		}
		params := map[string]string{"job": name, "interval": st.Interval.String()}
		code := "scheduler.neverRan"
		msg := fmt.Sprintf("Background job %s has not completed since Bindery started.", name)
		if !st.LastSuccess.IsZero() {
			code = "scheduler.stale"
			params["lastSuccess"] = st.LastSuccess.UTC().Format(time.RFC3339)
			msg = fmt.Sprintf("Background job %s last completed at %s; it should run every %s.", name, params["lastSuccess"], params["interval"])
		}
		out = append(out, HealthCheck{
			Source: HealthSourceScheduler, Code: code, Severity: HealthSeverityWarning,
			Message: msg,
			Fix:     "Check the logs for errors or a panic from this job; a restart clears a stuck run.",
			Link:    "/settings?tab=logs", Params: params,
		})
	}
	return out, n
}
