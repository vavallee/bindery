package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/models"
)

var healthNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

type fakeHealthIndexers struct {
	idxs []models.Indexer
	err  error
}

func (f fakeHealthIndexers) List(context.Context) ([]models.Indexer, error) { return f.idxs, f.err }

type fakeHealthCooldowns map[int64]time.Time

func (f fakeHealthCooldowns) Cooldown(idx models.Indexer) (time.Time, string, bool) {
	until, ok := f[idx.ID]
	return until, "rate limited", ok
}

type fakeHealthClients []models.DownloadClient

func (f fakeHealthClients) ListEnabled(context.Context) ([]models.DownloadClient, error) {
	return f, nil
}

type fakeHealthClientStatus map[int64]models.DownloadClientHealth

func (f fakeHealthClientStatus) Get(id int64) *models.DownloadClientHealth {
	h, ok := f[id]
	if !ok {
		return nil
	}
	return &h
}

type fakeHealthDownloads struct {
	n        int
	statuses []models.DownloadState
	userID   int64
}

func (f *fakeHealthDownloads) CountByStatuses(_ context.Context, userID int64, statuses ...models.DownloadState) (int, error) {
	f.userID, f.statuses = userID, statuses
	return f.n, nil
}

type fakeHealthRootFolders []models.RootFolder

func (f fakeHealthRootFolders) List(context.Context) ([]models.RootFolder, error) { return f, nil }

type fakeHealthJobs struct {
	started time.Time
	jobs    map[string]HealthJob
}

func (f fakeHealthJobs) HealthJobs() map[string]HealthJob { return f.jobs }
func (f fakeHealthJobs) StartedAt() time.Time             { return f.started }

func newTestHealth(deps SystemHealthDeps) *SystemHealthHandler {
	h := NewSystemHealthHandler(deps)
	h.now = func() time.Time { return healthNow }
	return h
}

func getHealth(t *testing.T, h *SystemHealthHandler) systemHealthResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Get(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp systemHealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Checks == nil {
		t.Fatal("checks is null, want an array")
	}
	if resp.Passing != resp.Total-len(resp.Checks) {
		t.Fatalf("passing %d, total %d, failing %d do not add up", resp.Passing, resp.Total, len(resp.Checks))
	}
	return resp
}

func healthCodes(t *testing.T, resp systemHealthResponse) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, c := range resp.Checks {
		out[c.Params["name"]+c.Params["path"]+c.Params["job"]+c.Code] = c.Severity
		if c.Message == "" || c.Fix == "" || c.Link == "" {
			t.Errorf("check %s lacks message, fix or link: %+v", c.Code, c)
		}
	}
	return out
}

func healthPtr[T any](v T) *T { return &v }

func TestSystemHealth_Indexers(tt *testing.T) {
	hour := time.Hour
	idxs := []models.Indexer{
		{ID: 1, Name: "healthy", Enabled: true, LastSuccessAt: healthPtr(healthNow.Add(-hour))},
		{ID: 2, Name: "never-searched", Enabled: true},
		{ID: 3, Name: "refused", Enabled: true, LastError: healthPtr("bad api key"), LastErrorCode: healthPtr(100),
			LastFailureAt: healthPtr(healthNow.Add(-72 * hour)), LastSuccessAt: healthPtr(healthNow.Add(-96 * hour))},
		{ID: 4, Name: "failing", Enabled: true, LastError: healthPtr("connection refused"),
			LastFailureAt: healthPtr(healthNow.Add(-hour)), LastSuccessAt: healthPtr(healthNow.Add(-5 * hour))},
		{ID: 5, Name: "old-failure", Enabled: true, LastError: healthPtr("timeout"),
			LastFailureAt: healthPtr(healthNow.Add(-30 * hour))},
		{ID: 6, Name: "recovered", Enabled: true, LastError: healthPtr("blip"),
			LastFailureAt: healthPtr(healthNow.Add(-2 * hour)), LastSuccessAt: healthPtr(healthNow.Add(-hour))},
		{ID: 7, Name: "cooling", Enabled: true, LastError: healthPtr("rate limited"), LastErrorCode: healthPtr(500),
			LastFailureAt: healthPtr(healthNow.Add(-hour))},
		{ID: 8, Name: "disabled", Enabled: false, LastError: healthPtr("boom"), LastFailureAt: healthPtr(healthNow)},
	}
	h := newTestHealth(SystemHealthDeps{
		Indexers:  fakeHealthIndexers{idxs: idxs},
		Cooldowns: fakeHealthCooldowns{7: healthNow.Add(30 * time.Minute)},
	})
	resp := getHealth(tt, h)
	got := healthCodes(tt, resp)
	want := map[string]string{
		"refusedindexer.refused":  HealthSeverityError,
		"failingindexer.failing":  HealthSeverityError,
		"coolingindexer.cooldown": HealthSeverityWarning,
	}
	if len(got) != len(want) {
		tt.Errorf("checks = %v, want %v", got, want)
	}
	for k, sev := range want {
		if got[k] != sev {
			tt.Errorf("%s = %q, want %q (all: %v)", k, got[k], sev, got)
		}
	}
	if resp.Total != 7 {
		tt.Errorf("total = %d, want 7 (enabled indexers only)", resp.Total)
	}
	if resp.Checks[0].Severity != HealthSeverityError {
		tt.Errorf("first check is %s, want errors listed first", resp.Checks[0].Severity)
	}
}

func TestSystemHealth_IndexerListErrorIsReported(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{Indexers: fakeHealthIndexers{err: errors.New("db gone")}})
	resp := getHealth(tt, h)
	if len(resp.Checks) != 1 || resp.Checks[0].Code != "indexer.unchecked" || resp.Total != 1 {
		tt.Fatalf("resp = %+v, want one indexer.unchecked error", resp)
	}
	if resp.Checks[0].Message == "" || resp.Checks[0].Link == "" {
		tt.Errorf("unchecked lacks message or link: %+v", resp.Checks[0])
	}
}

func TestSystemHealth_DownloadClients(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{
		Clients: fakeHealthClients{{ID: 1, Name: "qbit"}, {ID: 2, Name: "sab"}, {ID: 3, Name: "nzbget"}, {ID: 4, Name: "fresh"}, {ID: 5, Name: "probing"}},
		ClientHealth: fakeHealthClientStatus{
			1: {Status: downloader.HealthOK},
			2: {Status: downloader.HealthUnknown, Message: "cannot introspect"},
			3: {Status: downloader.HealthError, Message: "path not readable"},
			5: {Status: downloader.HealthChecking},
		},
	})
	resp := getHealth(tt, h)
	got := healthCodes(tt, resp)
	if len(got) != 1 || got["nzbgetdownloadClient.unhealthy"] != HealthSeverityError {
		tt.Fatalf("checks = %v, want only nzbget as an error", got)
	}
	if resp.Total != 5 || resp.Passing != 4 {
		tt.Errorf("passing/total = %d/%d, want 4/5", resp.Passing, resp.Total)
	}
	if resp.Checks[0].Params["error"] != "path not readable" {
		tt.Errorf("params = %v, want the health message carried", resp.Checks[0].Params)
	}
}

func TestSystemHealth_Queue(tt *testing.T) {
	clean := &fakeHealthDownloads{}
	resp := getHealth(tt, newTestHealth(SystemHealthDeps{Downloads: clean}))
	if len(resp.Checks) != 0 || resp.Total != 1 {
		tt.Fatalf("empty queue: %+v, want 1 passing check", resp)
	}
	if clean.userID != 0 || len(clean.statuses) != len(failedStates) {
		tt.Errorf("counted user %d states %v, want every owner and the failed states", clean.userID, clean.statuses)
	}

	failed := &fakeHealthDownloads{n: 3}
	resp = getHealth(tt, newTestHealth(SystemHealthDeps{Downloads: failed}))
	if len(resp.Checks) != 1 {
		tt.Fatalf("checks = %+v, want one", resp.Checks)
	}
	c := resp.Checks[0]
	if c.Code != "queue.failed" || c.Severity != HealthSeverityWarning || c.Params["count"] != "3" || c.Link != "/queue?view=failed" {
		tt.Errorf("check = %+v", c)
	}
	if c.Message != "3 failed downloads are waiting in the queue." {
		tt.Errorf("message = %q", c.Message)
	}

	resp = getHealth(tt, newTestHealth(SystemHealthDeps{Downloads: &fakeHealthDownloads{n: 1}}))
	if got := resp.Checks[0].Message; got != "1 failed download is waiting in the queue." {
		tt.Errorf("singular message = %q", got)
	}
}

func TestSystemHealth_RootFolders(tt *testing.T) {
	const gib = int64(1) << 30
	usage := map[string]diskUsage{
		"/big-plenty":   {free: 500 * gib, total: 16000 * gib, measured: true}, // 3%, but 500 GB free
		"/small-ok":     {free: 8 * gib, total: 64 * gib, measured: true},      // under 10 GB, but 12.5%
		"/low":          {free: 5 * gib, total: 200 * gib, measured: true},     // 2.5%, 5 GB
		"/critical":     {free: 1 * gib, total: 500 * gib, measured: true},     // 0.2%, 1 GB
		"/unmeasurable": {measured: false},
	}
	h := newTestHealth(SystemHealthDeps{RootFolders: fakeHealthRootFolders{
		{Path: "/big-plenty"}, {Path: "/small-ok"}, {Path: "/low"}, {Path: "/critical"}, {Path: "/unmeasurable"}, {Path: "/missing"},
	}})
	h.stat = func(path string) (diskUsage, error) {
		u, ok := usage[path]
		if !ok {
			return diskUsage{}, errors.New("no such file or directory")
		}
		return u, nil
	}
	resp := getHealth(tt, h)
	got := healthCodes(tt, resp)
	want := map[string]string{
		"/lowrootFolder.diskLow":           HealthSeverityWarning,
		"/criticalrootFolder.diskCritical": HealthSeverityError,
		"/missingrootFolder.unavailable":   HealthSeverityError,
	}
	if len(got) != len(want) {
		tt.Errorf("checks = %v, want %v", got, want)
	}
	for k, sev := range want {
		if got[k] != sev {
			tt.Errorf("%s = %q, want %q", k, got[k], sev)
		}
	}
	if resp.Total != 6 {
		tt.Errorf("total = %d, want 6", resp.Total)
	}
}

// TestSystemHealth_RootFolderRealStat runs the real stat on a temp dir and a
// path that does not exist, so the missing path error is not only a fake's.
func TestSystemHealth_RootFolderRealStat(tt *testing.T) {
	dir := tt.TempDir()
	h := newTestHealth(SystemHealthDeps{RootFolders: fakeHealthRootFolders{{Path: dir}, {Path: dir + "/nope"}}})
	resp := getHealth(tt, h)
	unavailable := 0
	for _, c := range resp.Checks {
		if c.Code == "rootFolder.unavailable" {
			unavailable++
			if c.Params["path"] != dir+"/nope" {
				tt.Errorf("unavailable path = %q", c.Params["path"])
			}
		}
	}
	if unavailable != 1 {
		tt.Errorf("checks = %+v, want exactly the missing path unavailable", resp.Checks)
	}
}

// TestSystemHealth_HungStatDoesNotBlock: a stat that never returns (a stale
// network mount) is reported as unavailable at the deadline, and a second
// request does not start another stat on the same path.
func TestSystemHealth_HungStatDoesNotBlock(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{RootFolders: fakeHealthRootFolders{{Path: "/nfs"}}})
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	h.stat = func(string) (diskUsage, error) {
		calls.Add(1)
		<-release
		return diskUsage{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	resp := h.evaluate(ctx)
	if len(resp.Checks) != 1 || resp.Checks[0].Code != "rootFolder.unavailable" {
		tt.Fatalf("checks = %+v, want the hung folder unavailable", resp.Checks)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	_ = h.evaluate(ctx2)
	if n := calls.Load(); n != 1 {
		tt.Errorf("stat called %d times, want 1 while the first is stuck", n)
	}
}

func TestSystemHealth_Scheduler(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{Jobs: fakeHealthJobs{
		started: healthNow.Add(-72 * time.Hour),
		jobs: map[string]HealthJob{
			"fresh":    {Interval: time.Hour, LastSuccess: healthNow.Add(-30 * time.Minute)},
			"stale":    {Interval: time.Hour, LastSuccess: healthNow.Add(-4 * time.Hour)},
			"never":    {Interval: 6 * time.Hour},
			"fast":     {Interval: 15 * time.Second, LastSuccess: healthNow.Add(-5 * time.Minute)}, // under the floor
			"disabled": {Interval: 0},
		},
	}})
	resp := getHealth(tt, h)
	got := healthCodes(tt, resp)
	want := map[string]string{
		"stalescheduler.stale":    HealthSeverityWarning,
		"neverscheduler.neverRan": HealthSeverityWarning,
	}
	if len(got) != len(want) {
		tt.Errorf("checks = %v, want %v", got, want)
	}
	for k, sev := range want {
		if got[k] != sev {
			tt.Errorf("%s = %q, want %q", k, got[k], sev)
		}
	}
	if resp.Total != 4 {
		tt.Errorf("total = %d, want 4 (interval 0 skipped)", resp.Total)
	}
}

// TestSystemHealth_SchedulerRestartGrace: right after a restart every job's
// last success is empty and an old one would look days stale. Neither may
// warn until the process has been up for three intervals.
func TestSystemHealth_SchedulerRestartGrace(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{Jobs: fakeHealthJobs{
		started: healthNow.Add(-2 * time.Hour),
		jobs: map[string]HealthJob{
			"search-wanted": {Interval: 12 * time.Hour},
			"hourly":        {Interval: time.Hour, LastSuccess: healthNow.Add(-90 * time.Minute)},
		},
	}})
	resp := getHealth(tt, h)
	if len(resp.Checks) != 0 {
		tt.Fatalf("checks = %+v, want none inside the restart grace", resp.Checks)
	}
	if resp.Total != 2 || resp.Passing != 2 {
		tt.Errorf("passing/total = %d/%d, want 2/2", resp.Passing, resp.Total)
	}
}

func TestSystemHealth_SchedulerNotStarted(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{Jobs: fakeHealthJobs{jobs: map[string]HealthJob{"x": {Interval: time.Hour}}}})
	if resp := getHealth(tt, h); resp.Total != 0 {
		tt.Errorf("total = %d, want 0 before the scheduler starts", resp.Total)
	}
}

func TestSystemHealth_AllPassing(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{
		Indexers:     fakeHealthIndexers{idxs: []models.Indexer{{ID: 1, Name: "a", Enabled: true}}},
		Clients:      fakeHealthClients{{ID: 1, Name: "c"}},
		ClientHealth: fakeHealthClientStatus{1: {Status: downloader.HealthOK}},
		Downloads:    &fakeHealthDownloads{},
	})
	resp := getHealth(tt, h)
	if len(resp.Checks) != 0 || resp.Passing != 3 || resp.Total != 3 {
		tt.Errorf("resp = %+v, want 3 of 3 passing", resp)
	}
}

// TestSystemHealth_RequiresAdmin mounts the handler behind RequireAdmin the
// way main.go does and checks a non admin is refused before it runs.
func TestSystemHealth_RequiresAdmin(tt *testing.T) {
	downloads := &fakeHealthDownloads{n: 2}
	h := newTestHealth(SystemHealthDeps{Downloads: downloads})
	handler := auth.RequireAdmin(http.HandlerFunc(h.Get))
	for role, want := range map[string]int{"user": http.StatusForbidden, "": http.StatusForbidden, "admin": http.StatusOK} {
		downloads.statuses = nil
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/health", nil)
		if role != "" {
			req = req.WithContext(auth.WithUserRole(req.Context(), role))
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			tt.Errorf("role %q: status = %d, want %d", role, rec.Code, want)
		}
		if want == http.StatusForbidden && downloads.statuses != nil {
			tt.Errorf("role %q: the handler ran", role)
		}
	}
}

// blockingIndexers holds the DB read until its context ends, as a SQLite
// connection held by another writer would.
type blockingIndexers struct{}

func (blockingIndexers) List(ctx context.Context) ([]models.Indexer, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func healthyStat(string) (diskUsage, error) {
	const gib = int64(1) << 30
	return diskUsage{free: 500 * gib, total: 1000 * gib, measured: true}, nil
}

// TestSystemHealth_HungFolderDoesNotFlagHealthyOnes: a hung mount must cost
// only its own check. Each folder has its own deadline, so a healthy folder
// listed after it never reports unavailable, on any poll.
func TestSystemHealth_HungFolderDoesNotFlagHealthyOnes(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{RootFolders: fakeHealthRootFolders{{Path: "/nfs"}, {Path: "/local"}}})
	h.statTimeout = 50 * time.Millisecond
	release := make(chan struct{})
	defer close(release)
	h.stat = func(path string) (diskUsage, error) {
		if path == "/nfs" {
			<-release
		}
		return healthyStat(path)
	}
	flagged := 0
	for range 20 {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		resp := h.evaluate(ctx)
		cancel()
		for _, c := range resp.Checks {
			if c.Params["path"] == "/local" {
				flagged++
			}
		}
	}
	if flagged != 0 {
		tt.Errorf("the healthy folder was flagged on %d of 20 polls while another mount hung", flagged)
	}
}

// TestSystemHealth_ConcurrentPollsShareOneStat: two dashboards polling a slow
// NAS a moment apart both get the real answer from one stat, rather than the
// second reporting a healthy folder as unavailable.
func TestSystemHealth_ConcurrentPollsShareOneStat(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{RootFolders: fakeHealthRootFolders{{Path: "/nas"}}})
	h.statTimeout = 2 * time.Second
	var calls atomic.Int32
	h.stat = func(path string) (diskUsage, error) {
		calls.Add(1)
		time.Sleep(150 * time.Millisecond)
		return healthyStat(path)
	}
	results := make(chan systemHealthResponse, 2)
	for i := range 2 {
		go func() {
			time.Sleep(time.Duration(i) * 10 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			results <- h.evaluate(ctx)
		}()
	}
	for range 2 {
		if resp := <-results; len(resp.Checks) != 0 {
			tt.Errorf("checks = %+v, want the slow but healthy folder passing", resp.Checks)
		}
	}
	if n := calls.Load(); n != 1 {
		tt.Errorf("stat ran %d times, want one shared stat", n)
	}
}

// TestSystemHealth_DBTimeoutOnlyMarksDBChecks: a held database connection
// fails the DB checks as unchecked and leaves the folder stats alone.
func TestSystemHealth_DBTimeoutOnlyMarksDBChecks(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{
		Indexers:    blockingIndexers{},
		RootFolders: fakeHealthRootFolders{{Path: "/local"}},
	})
	h.dbTimeout = 50 * time.Millisecond
	h.statTimeout = 2 * time.Second
	h.stat = healthyStat
	for range 10 {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		resp := h.evaluate(ctx)
		cancel()
		if len(resp.Checks) != 1 || resp.Checks[0].Code != "indexer.unchecked" {
			tt.Fatalf("checks = %+v, want only indexer.unchecked", resp.Checks)
		}
	}
}

// errHealthClients, errHealthDownloads and errHealthRootFolders fail their DB
// read, to reach each source's .unchecked path.
type errHealthClients struct{}

func (errHealthClients) ListEnabled(context.Context) ([]models.DownloadClient, error) {
	return nil, errors.New("db gone")
}

type errHealthDownloads struct{}

func (errHealthDownloads) CountByStatuses(context.Context, int64, ...models.DownloadState) (int, error) {
	return 0, errors.New("db gone")
}

type errHealthRootFolders struct{}

func (errHealthRootFolders) List(context.Context) ([]models.RootFolder, error) {
	return nil, errors.New("db gone")
}

// TestSystemHealth_UncheckedPerSource: a source whose own state cannot be read
// reports one <source>.unchecked error and counts as one check, so a database
// error never reads as "all passing".
func TestSystemHealth_UncheckedPerSource(tt *testing.T) {
	cases := []struct {
		name string
		deps SystemHealthDeps
		code string
	}{
		{"indexer", SystemHealthDeps{Indexers: fakeHealthIndexers{err: errors.New("db gone")}}, "indexer.unchecked"},
		{"downloadClient", SystemHealthDeps{Clients: errHealthClients{}}, "downloadClient.unchecked"},
		{"queue", SystemHealthDeps{Downloads: errHealthDownloads{}}, "queue.unchecked"},
		{"rootFolder", SystemHealthDeps{RootFolders: errHealthRootFolders{}}, "rootFolder.unchecked"},
		// Clients listed but nothing to ask about their state: not "passing".
		{"downloadClient without a health store", SystemHealthDeps{Clients: fakeHealthClients{{ID: 1, Name: "qb"}}}, "downloadClient.unchecked"},
	}
	for _, tc := range cases {
		tt.Run(tc.name, func(t *testing.T) {
			resp := getHealth(t, newTestHealth(tc.deps))
			if len(resp.Checks) != 1 || resp.Checks[0].Code != tc.code || resp.Checks[0].Severity != HealthSeverityError || resp.Total != 1 {
				t.Fatalf("resp = %+v, want one %s error", resp, tc.code)
			}
			if resp.Checks[0].Message == "" || resp.Checks[0].Link == "" {
				t.Errorf("unchecked lacks message or link: %+v", resp.Checks[0])
			}
		})
	}
}

// slowHealthIndexers and slowHealthClients answer after a delay, or give up
// when their context ends, as a busy SQLite connection would.
type slowHealthIndexers struct{ d time.Duration }

func (s slowHealthIndexers) List(ctx context.Context) ([]models.Indexer, error) {
	select {
	case <-time.After(s.d):
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type slowHealthClients struct{ d time.Duration }

func (s slowHealthClients) ListEnabled(ctx context.Context) ([]models.DownloadClient, error) {
	select {
	case <-time.After(s.d):
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TestSystemHealth_SlowSourceDoesNotUncheckTheNext: each source has its own
// deadline. The indexer read is slow but inside its budget; the client read
// after it is quick and must still be answered, not marked unchecked because
// the indexer used up a budget they shared.
func TestSystemHealth_SlowSourceDoesNotUncheckTheNext(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{
		Indexers: slowHealthIndexers{d: 150 * time.Millisecond},
		Clients:  slowHealthClients{d: 100 * time.Millisecond},
	})
	h.dbTimeout = 200 * time.Millisecond
	resp := getHealth(tt, h)
	for _, c := range resp.Checks {
		if c.Code != "indexer.none" && c.Code != "downloadClient.none" {
			tt.Fatalf("checks = %+v, want both sources answered (empty, so .none)", resp.Checks)
		}
	}
}

// TestSystemHealth_NothingEnabledIsAWarning: with no enabled indexer or
// download client the list says so, as the setup banner does, instead of
// "all passing". Disabled ones do not count.
func TestSystemHealth_NothingEnabledIsAWarning(tt *testing.T) {
	h := newTestHealth(SystemHealthDeps{
		Indexers:     fakeHealthIndexers{idxs: []models.Indexer{{ID: 1, Name: "off", Enabled: false}}},
		Clients:      fakeHealthClients{},
		ClientHealth: fakeHealthClientStatus{},
	})
	resp := getHealth(tt, h)
	got := healthCodes(tt, resp)
	want := map[string]string{
		"indexer.none":        HealthSeverityWarning,
		"downloadClient.none": HealthSeverityWarning,
	}
	if len(got) != len(want) {
		tt.Fatalf("checks = %v, want %v", got, want)
	}
	for k, sev := range want {
		if got[k] != sev {
			tt.Errorf("%s = %q, want %q (all: %v)", k, got[k], sev, got)
		}
	}
	if resp.Total != 2 || resp.Passing != 0 {
		tt.Errorf("passing/total = %d/%d, want 0/2", resp.Passing, resp.Total)
	}
}

// TestSystemHealth_UnreadableRootFolder: a directory Bindery can stat but not
// open (mode 000) passes os.Stat and statfs, yet an import into it fails, so
// it must be listed as unavailable.
func TestSystemHealth_UnreadableRootFolder(tt *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		tt.Skip("permission bits do not stop this user from reading the folder")
	}
	dir := filepath.Join(tt.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o755); err != nil {
		tt.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		tt.Fatal(err)
	}
	tt.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	resp := getHealth(tt, newTestHealth(SystemHealthDeps{RootFolders: fakeHealthRootFolders{{Path: dir}}}))
	if len(resp.Checks) != 1 || resp.Checks[0].Code != "rootFolder.unavailable" {
		tt.Fatalf("checks = %+v, want the unreadable folder unavailable", resp.Checks)
	}
}

// TestSystemHealth_ClipKeepsRunesWhole: truncation never splits a UTF-8 rune.
func TestSystemHealth_ClipKeepsRunesWhole(tt *testing.T) {
	// Three byte runes, so a cut at byte 200 lands inside one.
	if got := clip(strings.Repeat("€", 100)); !utf8.ValidString(got) {
		tt.Fatalf("clip produced invalid UTF-8: %q", got)
	}
	got := clip(strings.Repeat("é", 250))
	if n := utf8.RuneCountInString(got); n != healthMessageMax+3 {
		tt.Errorf("clip kept %d runes, want %d plus the ellipsis", n, healthMessageMax)
	}
	if short := "plain"; clip(short) != short {
		tt.Errorf("clip changed a short string")
	}
}

// TestSystemHealth_DiskUnitIsGiB: the thresholds are binary (1<<30), so the
// message says GiB and a 10 GiB threshold is not shown as GB.
func TestSystemHealth_DiskUnitIsGiB(tt *testing.T) {
	if got := formatGiB(3 << 30); got != "3.0 GiB" {
		tt.Errorf("formatGiB(3 GiB) = %q, want %q", got, "3.0 GiB")
	}
}
