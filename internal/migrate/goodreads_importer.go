package migrate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/metadata"
)

// Preview job states.
const (
	GoodreadsIdle      = JobIdle
	GoodreadsRunning   = JobRunning
	GoodreadsCompleted = JobCompleted
	GoodreadsFailed    = JobFailed
	GoodreadsCancelled = JobCancelled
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

// GoodreadsStatus is the poll shape of a user's preview job. Total and Done
// count the rows on the selected shelves.
type GoodreadsStatus struct {
	JobState
	// Preview is set once Status is completed.
	Preview *GoodreadsPreview `json:"preview,omitempty"`
}

// GoodreadsImporter coordinates the two-step Goodreads CSV import: a dry-run
// preview (resolve, no writes) that runs in the background, followed by a
// Commit that persists the already-resolved books. Each user has at most one
// job, so one user never sees or commits another's preview.
//
// A single instance is shared across HTTP handlers.
type GoodreadsImporter struct {
	authors  *db.AuthorRepo
	settings *db.SettingsRepo
	books    *db.BookRepo
	meta     *metadata.Aggregator
	jobs     *userJobs[*GoodreadsPreview]

	// pacing is the gap between provider lookups. Defaults to
	// goodreadsResolvePacing; tests override it to 0.
	pacing time.Duration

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
		jobs:     newUserJobs[*GoodreadsPreview]("goodreads-preview"),
		pacing:   goodreadsResolvePacing,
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
	imp.jobs.group = g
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
	started := imp.jobs.start(ctx, userID, opts.inScope(rows), func(ctx context.Context, progress func(int)) (*GoodreadsPreview, string) {
		opts.progress = progress
		resolved := imp.resolveFn(ctx, rows, opts, imp.pacing)
		if ctx.Err() != nil {
			return nil, GoodreadsCancelled
		}
		preview := &GoodreadsPreview{
			Token:       newGoodreadsToken(),
			TotalRows:   len(rows),
			ShelfFilter: opts.shelfList(),
			Rows:        resolved,
		}
		summarisePreview(preview)
		return preview, GoodreadsCompleted
	})
	if !started {
		return ErrGoodreadsRunning
	}
	return nil
}

// Status returns userID's job, or an idle status when there is none.
func (imp *GoodreadsImporter) Status(userID int64) GoodreadsStatus {
	state, preview := imp.jobs.status(userID)
	return GoodreadsStatus{JobState: state, Preview: preview}
}

// Cancel stops userID's running preview, or discards a finished one.
func (imp *GoodreadsImporter) Cancel(userID int64) { imp.jobs.stopOrDiscard(userID) }

// CancelOthers stops a preview another user is running, since it holds up
// everyone else's.
func (imp *GoodreadsImporter) CancelOthers(userID int64) { imp.jobs.stopOthers(userID) }

// Commit persists the resolved books of userID's completed preview. The
// preview is consumed so a second commit cannot double-add. Returns
// ErrGoodreadsPreviewNotFound for an unknown, expired or foreign token.
func (imp *GoodreadsImporter) Commit(ctx context.Context, userID int64, token string) (*GoodreadsCommitResult, error) {
	preview, ok := imp.jobs.take(userID, func(p *GoodreadsPreview) bool { return p != nil && p.Token == token })
	if !ok {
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
