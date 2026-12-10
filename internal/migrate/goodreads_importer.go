package migrate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/metadata"
)

// goodreadsPreviewTTL is how long a finished preview is held in memory before
// it is evicted. A user inspects the preview and clicks Commit within a few
// minutes; an abandoned preview should not pin resolved books forever.
const goodreadsPreviewTTL = 30 * time.Minute

// goodreadsMaxFinished bounds how many finished jobs are held at once. There
// is at most one per user and only admins import, so this is rarely reached.
const goodreadsMaxFinished = 4

// Preview job states.
const (
	GoodreadsIdle      = "idle"
	GoodreadsRunning   = "running"
	GoodreadsCompleted = "completed"
	GoodreadsFailed    = "failed"
	GoodreadsCancelled = "cancelled"
)

// Sentinel errors for the Goodreads import flow. The API layer maps these to
// HTTP status codes without string-matching.
var (
	// ErrGoodreadsPreviewNotFound is returned by Commit when the token is
	// unknown: never issued, already committed, expired or another user's.
	ErrGoodreadsPreviewNotFound = errors.New("goodreads import preview not found or expired")
	// ErrGoodreadsRunning is returned when a preview is already being
	// resolved; only one resolution pass runs at a time.
	ErrGoodreadsRunning = errors.New("a goodreads import is already being prepared")
)

// GoodreadsStatus is the poll shape of a user's preview job.
type GoodreadsStatus struct {
	Status string `json:"status"`
	// Total and Done count the rows on the selected shelves.
	Total int `json:"total"`
	Done  int `json:"done"`
	// Preview is set once Status is completed.
	Preview *GoodreadsPreview `json:"preview,omitempty"`
	// ExpiresAt is when a completed preview is dropped.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// OtherRunning reports that another user's preview is running, which
	// blocks starting one. It carries nothing else about that job.
	OtherRunning bool `json:"otherRunning,omitempty"`
}

type goodreadsJob struct {
	status GoodreadsStatus
	cancel context.CancelFunc
	// finishedAt orders eviction; expire is the TTL timer. Both are set when
	// the run ends.
	finishedAt time.Time
	expire     *time.Timer
}

// GoodreadsImporter coordinates the two-step Goodreads CSV import: a dry-run
// preview (resolve, no writes) that runs in the background, followed by a
// Commit that persists the already-resolved books. Each user has at most one
// job, so one user never sees or commits another's preview. Jobs are in memory
// only: a restart forgets them.
//
// A single instance is shared across HTTP handlers; the mutex guards the jobs.
type GoodreadsImporter struct {
	authors  *db.AuthorRepo
	settings *db.SettingsRepo
	books    *db.BookRepo
	meta     *metadata.Aggregator
	group    *jobs.Group

	mu     sync.Mutex
	byUser map[int64]*goodreadsJob
	// resolving stays true until the running goroutine has returned.
	resolving bool

	// pacing is the gap between provider lookups. Defaults to
	// goodreadsResolvePacing; tests override it to 0.
	pacing time.Duration
	// ttl defaults to goodreadsPreviewTTL; tests shorten it.
	ttl time.Duration

	// resolveFn does the per-row resolution. Indirected so tests can swap in
	// a deterministic resolver without a live metadata provider.
	resolveFn func(ctx context.Context, rows []GoodreadsRow, opts GoodreadsImportOptions, pacing time.Duration) []GoodreadsResolvedRow
}

// NewGoodreadsImporter wires the repos and metadata aggregator the import
// needs. meta may be nil only in tests that inject resolveFn.
func NewGoodreadsImporter(authors *db.AuthorRepo, settings *db.SettingsRepo, books *db.BookRepo, meta *metadata.Aggregator) *GoodreadsImporter {
	imp := &GoodreadsImporter{
		authors:  authors,
		settings: settings,
		books:    books,
		meta:     meta,
		byUser:   map[int64]*goodreadsJob{},
		pacing:   goodreadsResolvePacing,
		ttl:      goodreadsPreviewTTL,
	}
	imp.resolveFn = func(ctx context.Context, rows []GoodreadsRow, opts GoodreadsImportOptions, pacing time.Duration) []GoodreadsResolvedRow {
		return ResolveGoodreadsRows(ctx, rows, opts, imp.meta, imp.books, pacing)
	}
	return imp
}

// WithPacing overrides the inter-lookup delay. Tests pass 0.
func (imp *GoodreadsImporter) WithPacing(d time.Duration) *GoodreadsImporter {
	imp.pacing = d
	return imp
}

// WithJobs runs previews on g, which stops and drains them on shutdown.
func (imp *GoodreadsImporter) WithJobs(g *jobs.Group) *GoodreadsImporter {
	imp.group = g
	return imp
}

// withResolveFn swaps the resolution function. Test-only.
func (imp *GoodreadsImporter) withResolveFn(fn func(ctx context.Context, rows []GoodreadsRow, opts GoodreadsImportOptions, pacing time.Duration) []GoodreadsResolvedRow) *GoodreadsImporter {
	imp.resolveFn = fn
	return imp
}

// Start resolves rows in the background as userID's preview job, replacing
// that user's previous one. No data is written. ctx must outlive the request
// that started it (pass context.WithoutCancel); the run stops on Cancel or
// shutdown. Returns ErrGoodreadsRunning while any preview is running.
func (imp *GoodreadsImporter) Start(ctx context.Context, userID int64, rows []GoodreadsRow, opts GoodreadsImportOptions) error {
	ctx, cancel := context.WithCancel(ctx)
	job := &goodreadsJob{cancel: cancel, status: GoodreadsStatus{Status: GoodreadsRunning, Total: opts.inScope(rows)}}

	imp.mu.Lock()
	if imp.resolving {
		imp.mu.Unlock()
		cancel()
		return ErrGoodreadsRunning
	}
	imp.resolving = true
	imp.dropLocked(userID)
	imp.byUser[userID] = job
	imp.mu.Unlock()

	opts.progress = func(done int) {
		imp.mu.Lock()
		defer imp.mu.Unlock()
		job.status.Done = done
	}
	if imp.group == nil {
		go imp.run(ctx, userID, job, rows, opts)
		return nil
	}
	launched := imp.group.Go("goodreads-preview", func(lifetime context.Context) {
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		imp.run(ctx, userID, job, rows, opts)
	})
	if !launched {
		cancel()
		imp.mu.Lock()
		defer imp.mu.Unlock()
		imp.finishLocked(userID, job, GoodreadsCancelled, nil)
	}
	return nil
}

func (imp *GoodreadsImporter) run(ctx context.Context, userID int64, job *goodreadsJob, rows []GoodreadsRow, opts GoodreadsImportOptions) {
	end := GoodreadsFailed
	var preview *GoodreadsPreview
	defer func() {
		if rec := recover(); rec != nil {
			end, preview = GoodreadsFailed, nil
			slog.Error("goodreads import: preview panicked", "panic", rec, "stack", string(debug.Stack()))
		}
		job.cancel()
		imp.mu.Lock()
		defer imp.mu.Unlock()
		imp.finishLocked(userID, job, end, preview)
	}()

	resolved := imp.resolveFn(ctx, rows, opts, imp.pacing)
	if ctx.Err() != nil {
		end = GoodreadsCancelled
		return
	}
	preview = &GoodreadsPreview{
		Token:       newGoodreadsToken(),
		TotalRows:   len(rows),
		ShelfFilter: opts.shelfList(),
		Rows:        resolved,
	}
	summarisePreview(preview)
	end = GoodreadsCompleted
}

// finishLocked records how a run ended, starts its TTL and frees the run slot.
// Caller holds imp.mu.
func (imp *GoodreadsImporter) finishLocked(userID int64, job *goodreadsJob, end string, preview *GoodreadsPreview) {
	imp.resolving = false
	job.status.Status = end
	job.status.Preview = preview
	job.finishedAt = time.Now()
	if end == GoodreadsCompleted {
		job.status.Done = job.status.Total
		expires := job.finishedAt.Add(imp.ttl)
		job.status.ExpiresAt = &expires
	}
	job.expire = time.AfterFunc(imp.ttl, func() {
		imp.mu.Lock()
		defer imp.mu.Unlock()
		if imp.byUser[userID] == job {
			imp.dropLocked(userID)
		}
	})

	// Only the job that just ended can take the count past the bound.
	var oldest int64
	var oldestAt time.Time
	finished := 0
	for id, j := range imp.byUser {
		if j.status.Status == GoodreadsRunning {
			continue
		}
		finished++
		if oldestAt.IsZero() || j.finishedAt.Before(oldestAt) {
			oldest, oldestAt = id, j.finishedAt
		}
	}
	if finished > goodreadsMaxFinished {
		imp.dropLocked(oldest)
	}
}

// dropLocked forgets userID's job and stops its timer, so nothing keeps the
// preview alive. Caller holds imp.mu.
func (imp *GoodreadsImporter) dropLocked(userID int64) {
	if job := imp.byUser[userID]; job != nil {
		if job.expire != nil {
			job.expire.Stop()
		}
		delete(imp.byUser, userID)
	}
}

// Status returns userID's job, or an idle status when there is none.
func (imp *GoodreadsImporter) Status(userID int64) GoodreadsStatus {
	imp.mu.Lock()
	defer imp.mu.Unlock()
	status := GoodreadsStatus{Status: GoodreadsIdle}
	if job := imp.byUser[userID]; job != nil {
		status = job.status
	}
	for other, job := range imp.byUser {
		status.OtherRunning = status.OtherRunning || (other != userID && job.status.Status == GoodreadsRunning)
	}
	return status
}

// Cancel stops userID's running preview, or discards a finished one.
func (imp *GoodreadsImporter) Cancel(userID int64) {
	imp.mu.Lock()
	defer imp.mu.Unlock()
	job := imp.byUser[userID]
	switch {
	case job == nil:
	case job.status.Status == GoodreadsRunning:
		job.cancel()
	default:
		imp.dropLocked(userID)
	}
}

// CancelOthers stops a preview another user is running, since it holds up
// everyone else's.
func (imp *GoodreadsImporter) CancelOthers(userID int64) {
	imp.mu.Lock()
	defer imp.mu.Unlock()
	for other, job := range imp.byUser {
		if other != userID && job.status.Status == GoodreadsRunning {
			job.cancel()
		}
	}
}

// Commit persists the resolved books of userID's completed preview. The
// preview is consumed so a second commit cannot double-add. Returns
// ErrGoodreadsPreviewNotFound for an unknown, expired or foreign token.
func (imp *GoodreadsImporter) Commit(ctx context.Context, userID int64, token string) (*GoodreadsCommitResult, error) {
	imp.mu.Lock()
	var preview *GoodreadsPreview
	if job := imp.byUser[userID]; job != nil && job.status.Preview != nil && job.status.Preview.Token == token {
		preview = job.status.Preview
		imp.dropLocked(userID)
	}
	imp.mu.Unlock()

	if preview == nil {
		return nil, ErrGoodreadsPreviewNotFound
	}

	result := CommitGoodreadsImport(ctx, preview.Rows, imp.authors, imp.settings, imp.books)
	return &result, nil
}

// newGoodreadsToken returns a random hex token for a preview. Collision odds
// are negligible; a clash would only ever shadow one stale preview.
func newGoodreadsToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure is effectively impossible on supported
		// platforms; fall back to a timestamp so the flow still works.
		return "gr-" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(b[:])
}

// compile-time assertion that the aggregator satisfies the resolver contract.
var _ goodreadsResolver = (*metadata.Aggregator)(nil)
