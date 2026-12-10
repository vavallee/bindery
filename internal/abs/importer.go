// Package abs provides Audiobookshelf client, normalization, and import logic.
package abs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

var ErrAlreadyRunning = errors.New("abs import already running")

// ErrShuttingDown is returned by Start when the import could not be launched
// because the process is already draining its background jobs. The running flag
// and progress snapshot are rolled back before it is returned, so a restarted
// process starts clean. Matches hardcoverlistsyncer.ErrShuttingDown.
var ErrShuttingDown = errors.New("server is shutting down")

// ErrOtherImportRunning is returned by Start and Run when a different importer
// sharing this one's RunGate is mid run. It wraps ErrAlreadyRunning so callers
// that only know that sentinel still answer "busy" rather than "broken".
var ErrOtherImportRunning = fmt.Errorf("%w: another library import is in progress", ErrAlreadyRunning)

// RunGate serialises importers that write the same catalogue through separate
// Importer values. Each run loads the author list once and matches against that
// snapshot, so two runs side by side can each miss the author the other just
// created and create it twice. A nil gate allows everything, which is what an
// importer built without WithRunGate gets.
type RunGate struct {
	mu   sync.Mutex
	held bool
}

func NewRunGate() *RunGate { return &RunGate{} }

func (g *RunGate) tryAcquire() bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.held {
		return false
	}
	g.held = true
	return true
}

func (g *RunGate) release() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.held = false
	g.mu.Unlock()
}

// EnumerateFunc walks one library of a source and hands each item to fn in
// turn. Returning an error from fn stops the walk.
type EnumerateFunc = enumerateFunc

// WithEnumerator replaces the Audiobookshelf enumerator with fn, so another
// source that can describe its books as NormalizedLibraryItem values gets the
// same author, book and series matching, the same file registration and the
// same run records. The BookOrbit importer is built this way. Such a source
// must use its own ImportConfig.SourceID and library ids that cannot collide
// with Audiobookshelf's, since both feed the same provenance table and the
// same placeholder ids.
func (i *Importer) WithEnumerator(fn EnumerateFunc) *Importer {
	i.enumerateFn = fn
	return i
}

// WithRunGate makes this importer refuse to start while another importer
// holding the same gate is running, and the other way round.
func (i *Importer) WithRunGate(gate *RunGate) *Importer {
	i.gate = gate
	return i
}

// WithRunSource limits RunsPage to runs recorded under sourceID. Without it
// RunsPage lists every source's runs.
func (i *Importer) WithRunSource(sourceID string) *Importer {
	i.runSourceID = strings.TrimSpace(sourceID)
	return i
}

func NewImporter(
	authors *db.AuthorRepo,
	aliases *db.AuthorAliasRepo,
	books *db.BookRepo,
	editions *db.EditionRepo,
	series *db.SeriesRepo,
	settings *db.SettingsRepo,
	runs *db.ABSImportRunRepo,
	runEntities *db.ABSImportRunEntityRepo,
	provenance *db.ABSProvenanceRepo,
	reviews *db.ABSReviewItemRepo,
	conflicts *db.ABSMetadataConflictRepo,
) *Importer {
	importer := &Importer{
		authors:     authors,
		aliases:     aliases,
		books:       books,
		editions:    editions,
		series:      series,
		settings:    settings,
		runs:        runs,
		runEntities: runEntities,
		provenance:  provenance,
		reviews:     reviews,
		conflicts:   conflicts,
		userAgent:   UserAgent(""),
	}
	importer.newClient = importer.defaultClient
	return importer
}

func (i *Importer) defaultClient(baseURL, apiKey string) (enumerationClient, error) {
	client, err := NewClient(baseURL, apiKey)
	if err != nil {
		return nil, err
	}
	return client.WithUserAgent(i.userAgent), nil
}

func (i *Importer) WithMetadata(meta *metadata.Aggregator) *Importer {
	i.meta = meta
	return i
}

func (i *Importer) WithEnhancedHardcoverSeriesEnabled(enabled func(context.Context) bool) *Importer {
	i.hardcoverSeriesEnabled = enabled
	return i
}

// WithJobs registers the process-wide background-jobs group so a Start()-launched
// import is tracked and drained on shutdown before the database closes (#1458).
func (i *Importer) WithJobs(g *jobs.Group) *Importer {
	i.jobs = g
	return i
}

func (i *Importer) WithVersion(version string) *Importer {
	i.userAgent = UserAgent(version)
	return i
}

func (i *Importer) WithUserAgent(userAgent string) *Importer {
	userAgent = strings.TrimSpace(userAgent)
	if userAgent == "" {
		userAgent = UserAgent("")
	}
	i.userAgent = userAgent
	return i
}

func (i *Importer) WithStoragePaths(libraryDir, audiobookDir string, rootFolders *db.RootFolderRepo) *Importer {
	i.libraryDir = filepath.Clean(strings.TrimSpace(libraryDir))
	i.audiobookDir = filepath.Clean(strings.TrimSpace(audiobookDir))
	if i.audiobookDir == "." || i.audiobookDir == "" {
		i.audiobookDir = i.libraryDir
	}
	i.rootFolders = rootFolders
	return i
}

func (i *Importer) enhancedHardcoverSeriesEnabled(ctx context.Context) bool {
	return i.hardcoverSeriesEnabled != nil && i.hardcoverSeriesEnabled(ctx)
}

func (i *Importer) Progress() ImportProgress {
	i.mu.Lock()
	defer i.mu.Unlock()
	progress := i.progress
	if len(progress.Results) > 0 {
		progress.Results = append([]ImportItemResult(nil), progress.Results...)
	}
	return progress
}

func (i *Importer) Running() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.running
}

func (i *Importer) ResumeInterrupted(ctx context.Context, fallback ImportConfig) (bool, error) {
	if i.runs == nil {
		return false, nil
	}
	run, err := i.runs.LatestRunningWithCheckpoint(ctx)
	if err != nil {
		return false, err
	}
	if run == nil {
		return false, nil
	}
	checkpoint, err := decodeImportCheckpoint(run.CheckpointJSON)
	if err != nil {
		return true, fmt.Errorf("decode interrupted abs import checkpoint: %w", err)
	}
	if checkpoint == nil {
		return false, nil
	}
	if i.settings != nil {
		if err := i.settings.Set(ctx, SettingABSImportCheckpoint, strings.TrimSpace(run.CheckpointJSON)); err != nil {
			return true, fmt.Errorf("restore abs import checkpoint: %w", err)
		}
	}

	cfg := resumeConfigFromRun(*run, fallback)
	if err := i.runs.Finish(ctx, run.ID, runStatusFailed, ImportSummary{
		DryRun:                run.DryRun,
		ResumedFromCheckpoint: true,
		Checkpoint:            checkpoint,
		Error:                 "interrupted by process restart; resumed from checkpoint",
	}); err != nil {
		return true, fmt.Errorf("mark interrupted abs import run %d failed: %w", run.ID, err)
	}
	if err := cfg.Validate(); err != nil {
		return true, fmt.Errorf("resume abs import run %d: %w", run.ID, err)
	}
	if err := i.Start(context.WithoutCancel(ctx), cfg); err != nil {
		return true, err
	}
	return true, nil
}

type reviewRequiredError struct {
	Reason string
}

func (e reviewRequiredError) Error() string {
	switch e.Reason {
	case reviewReasonAmbiguousAuthor:
		return "author match is ambiguous"
	case reviewReasonUnmatchedAuthor:
		return "author match not found"
	case reviewReasonAmbiguousBook:
		return "book match is ambiguous"
	case reviewReasonUnmatchedBook:
		return "book match not found"
	default:
		return "review required"
	}
}

func (i *Importer) ImportReview(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem) (ImportItemResult, error) {
	stats := &ImportStats{}
	matcher, err := i.newAuthorMatcher(ctx)
	if err != nil {
		return ImportItemResult{
			ItemID:  item.ItemID,
			Title:   item.Title,
			Outcome: itemOutcomeFailed,
			Message: err.Error(),
		}, err
	}
	result := i.importOne(ctx, cfg, 0, item, stats, true, matcher)
	if result.Outcome == itemOutcomeFailed {
		if result.Message == "" {
			return result, errors.New("review import failed")
		}
		return result, errors.New(result.Message)
	}
	return result, nil
}

func (i *Importer) ReviewFileMapping(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem) ReviewFileMapping {
	var messages []string
	if path := strings.TrimSpace(item.EbookPath); path != "" {
		ok, message := i.inspectFormatPath(ctx, cfg, models.MediaTypeEbook, path)
		if ok {
			return ReviewFileMapping{Found: true, Message: "ebook file is visible to Bindery"}
		}
		if message != "" {
			messages = append(messages, message)
		}
	}
	if path := strings.TrimSpace(item.Path); path != "" && len(item.AudioFiles) > 0 {
		ok, message := i.inspectFormatPath(ctx, cfg, models.MediaTypeAudiobook, path)
		if ok {
			return ReviewFileMapping{Found: true, Message: "audiobook path is visible to Bindery"}
		}
		if message != "" {
			messages = append(messages, message)
		}
	}
	if len(messages) == 0 {
		return ReviewFileMapping{Message: "no ABS file paths available"}
	}
	return ReviewFileMapping{Message: strings.Join(messages, "; ")}
}

func (i *Importer) Start(ctx context.Context, cfg ImportConfig) error {
	i.mu.Lock()
	if i.running {
		i.mu.Unlock()
		return ErrAlreadyRunning
	}
	if !i.gate.tryAcquire() {
		i.mu.Unlock()
		return ErrOtherImportRunning
	}
	i.running = true
	i.progress = ImportProgress{
		Running:   true,
		DryRun:    cfg.DryRun,
		StartedAt: time.Now().UTC(),
		Message:   importStartMessage(cfg),
	}
	i.mu.Unlock()

	// When a jobs group is wired, launch through it so the import runs on the
	// shutdown-scoped context (cancelled on SIGTERM, drained before the DB
	// closes) rather than the caller's WithoutCancel(request) context, which
	// nothing ever cancels. Fall back to an untracked goroutine otherwise so
	// tests and non-wired callers keep the previous behaviour (#1458).
	if i.jobs != nil {
		// Go is a documented no-op once the group has begun shutting down. The
		// gate and the Running progress snapshot are published above, so a
		// dropped launch has to be undone here or Progress() keeps describing
		// an import that will never finish (#2372).
		if !i.jobs.Go("abs-import", func(ctx context.Context) { i.run(ctx, cfg) }) {
			i.abandonStart(ErrShuttingDown)
			return ErrShuttingDown
		}
		return nil
	}
	go i.run(ctx, cfg)
	return nil
}

// abandonStart rolls back the running flag and progress snapshot Start
// published, for a background import that was never launched.
func (i *Importer) abandonStart(err error) {
	now := time.Now().UTC()
	i.mu.Lock()
	defer i.mu.Unlock()
	i.running = false
	i.gate.release()
	i.progress.Running = false
	i.progress.FinishedAt = &now
	i.progress.Error = err.Error()
	i.progress.Message = "import not started"
}

func (i *Importer) Run(ctx context.Context, cfg ImportConfig) (*ImportStats, error) {
	i.mu.Lock()
	if i.running {
		i.mu.Unlock()
		return nil, ErrAlreadyRunning
	}
	if !i.gate.tryAcquire() {
		i.mu.Unlock()
		return nil, ErrOtherImportRunning
	}
	i.running = true
	i.progress = ImportProgress{
		Running:   true,
		DryRun:    cfg.DryRun,
		StartedAt: time.Now().UTC(),
		Message:   importStartMessage(cfg),
	}
	i.mu.Unlock()

	stats := i.run(ctx, cfg)
	progress := i.Progress()
	if progress.Error != "" {
		return stats, errors.New(progress.Error)
	}
	return stats, nil
}

func (i *Importer) run(ctx context.Context, cfg ImportConfig) *ImportStats {
	stats := &ImportStats{}
	cfg = cfg.normalized()
	i.resetUpstreamAuthorCache()
	defer func() {
		now := time.Now().UTC()
		i.mu.Lock()
		i.running = false
		i.gate.release()
		i.progress.Running = false
		i.progress.FinishedAt = &now
		i.progress.Stats = stats
		i.mu.Unlock()
	}()

	if err := cfg.Validate(); err != nil {
		i.fail(err)
		return stats
	}

	if !cfg.DryRun {
		removedAliases, err := i.cleanupABSSourcedAliases(ctx)
		if err != nil {
			i.fail(fmt.Errorf("cleanup abs-sourced author aliases: %w", err))
			return stats
		}
		if removedAliases > 0 {
			slog.Info("abs import: cleaned stale abs-sourced author aliases", "removed", removedAliases)
		}
	}

	authorMatcher, err := i.newAuthorMatcher(ctx)
	if err != nil {
		i.fail(err)
		return stats
	}

	libraryIDs := cfg.LibraryIDs
	startLibraryID := resumeLibraryIDFromCheckpoint(ctx, i.settings, libraryIDs, cfg.LibraryID)
	startIndex := libraryStartIndex(libraryIDs, startLibraryID)
	for idx := startIndex; idx < len(libraryIDs); idx++ {
		libCfg := cfg
		libCfg.LibraryID = libraryIDs[idx]
		libCfg.LibraryIDs = libraryIDs
		if _, err := i.runLibrary(ctx, libCfg, authorMatcher, stats); err != nil {
			i.fail(err)
			return stats
		}
	}

	// Every library was walked to the end, so the next run starts afresh.
	i.clearItemProgress(ctx, cfg)
	if i.settings != nil && !cfg.DryRun {
		if err := i.settings.Set(ctx, SettingABSLastImportAt, time.Now().UTC().Format(time.RFC3339)); err != nil {
			slog.Warn("abs import: persist last_import_at failed", "error", err)
		}
	}
	i.setProgress(func(p *ImportProgress) {
		p.Checkpoint = nil
		p.ResumedFromCheckpoint = false
		p.Message = importDoneMessage(cfg.DryRun)
	})
	return stats
}

func (i *Importer) runLibrary(ctx context.Context, cfg ImportConfig, authorMatcher *authorMatcher, totalStats *ImportStats) (*ImportStats, error) {
	before := snapshotImportStats(totalStats)
	summary := ImportSummary{DryRun: cfg.DryRun}
	if checkpoint, err := loadImportCheckpoint(ctx, i.settings); err == nil && checkpoint != nil && checkpoint.LibraryID == cfg.LibraryID {
		i.setProgress(func(p *ImportProgress) {
			p.ResumedFromCheckpoint = true
			p.Checkpoint = checkpoint
			if checkpoint.LastItemID != "" {
				p.Message = fmt.Sprintf("resuming from page %d after %s", checkpoint.Page, checkpoint.LastItemID)
			} else {
				p.Message = fmt.Sprintf("resuming from page %d", checkpoint.Page)
			}
		})
		summary.ResumedFromCheckpoint = true
		summary.Checkpoint = checkpoint
	}

	sourceConfigJSON, err := encodeJSON(sourceSnapshot(cfg))
	if err != nil {
		return diffImportStats(before, totalStats), fmt.Errorf("encode abs import source config: %w", err)
	}
	checkpointJSON, err := encodeJSON(summary.Checkpoint)
	if err != nil {
		return diffImportStats(before, totalStats), fmt.Errorf("encode abs import checkpoint: %w", err)
	}
	run := &models.ABSImportRun{
		SourceID:         cfg.SourceID,
		SourceLabel:      cfg.Label,
		BaseURL:          cfg.BaseURL,
		LibraryID:        cfg.LibraryID,
		Status:           runStatusRunning,
		DryRun:           cfg.DryRun,
		SourceConfigJSON: sourceConfigJSON,
		CheckpointJSON:   checkpointJSON,
		SummaryJSON:      "{}",
	}
	if i.runs != nil {
		if err := i.runs.Create(ctx, run); err != nil {
			return diffImportStats(before, totalStats), err
		}
		i.setProgress(func(p *ImportProgress) { p.RunID = run.ID })
	}

	enumFn, err := i.resolveEnumerator(cfg, run.ID)
	if err != nil {
		if run.ID != 0 && i.runs != nil {
			summary.Error = err.Error()
			summary.Stats = *diffImportStats(before, totalStats)
			_ = i.runs.Finish(ctx, run.ID, runStatusFailed, summary)
		}
		return diffImportStats(before, totalStats), err
	}

	var matchedItemIDs []string
	enumStats, err := enumFn(ctx, cfg.LibraryID, func(ctx context.Context, item NormalizedLibraryItem) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i.meta != nil {
			if err := i.meta.CheckQuota(ctx); err != nil {
				return err
			}
		}
		i.setProgress(func(p *ImportProgress) {
			p.Message = importItemMessage(cfg.DryRun, firstNonEmpty(item.Title, item.ItemID))
		})
		// A full run starts over, and what it records is its own progress.
		// Not before an item arrives: a run that cannot read its source must
		// leave an earlier run's progress alone.
		if cfg.Full && !totalStats.progressRestarted {
			i.clearItemProgress(ctx, cfg)
			totalStats.progressRestarted = true
		}
		if book := i.itemAlreadyImported(ctx, cfg, item); book != nil {
			i.reconcileResumedItem(ctx, cfg, run.ID, book, item, totalStats)
			totalStats.ResumeSkipped++
			i.setProgress(func(p *ImportProgress) { p.Processed++ })
			return nil
		}
		// Bound each item. Nothing below has a deadline of its own beyond the
		// per-request HTTP timeouts, so an item whose upstream work never
		// converges used to hold the whole run at "importing <title>" with no
		// log line, and a restart resumed straight back into it (#2578).
		timeout := i.effectiveItemTimeout()
		itemCtx, cancelItem := context.WithTimeout(ctx, timeout)
		seriesFailedBefore := totalStats.SeriesLinkFailed
		result := i.importOne(itemCtx, cfg, run.ID, item, totalStats, allowImmediateImport(item), authorMatcher)
		itemErr := itemCtx.Err()
		cancelItem()
		if i.meta != nil {
			if err := i.meta.CheckQuota(ctx); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			// The run itself was cancelled (shutdown) while this item was in
			// flight. Returning here, before the enumerator records the item
			// as done, leaves the checkpoint on the previous item so a resume
			// retries this one instead of skipping it.
			return err
		}
		if errors.Is(itemErr, context.DeadlineExceeded) {
			result = markItemTimedOut(result, totalStats, timeout)
			slog.Warn("abs import: item timed out, skipping it and continuing",
				"runID", run.ID,
				"libraryID", cfg.LibraryID,
				"itemID", item.ItemID,
				"title", item.Title,
				"timeout", timeout)
		}
		// Returning nil for a timed-out item is what moves the checkpoint past
		// it: the enumerator offers a checkpoint after every item the callback
		// accepts, so a restart does not resume into the same item.
		//
		// A failed item used to leave nothing behind (#4077): the status
		// endpoint only keeps the last 100 results and the run entities
		// only stored outcomes that succeeded, so after a big run there
		// was no list of what failed. Record the failure on the run, with
		// its message, so the run itself shows it. The row carries no
		// local id: the failure produced no book, and a timeout that lands
		// after a successful link must not overwrite that link's outcome
		// — the two rows share the item, never the local id. Rollback
		// ignores failed rows: nothing was written to undo. Dry-run-only
		// wrinkle: a dry-run item that plans a book (created, local id 0)
		// and then fails records its failure under the same key, and the
		// merge lets "created" win, so the run entity reads created with
		// the failure message in its metadata. Stats and progress still
		// show the failure; only the persisted dry-run outcome is wrong.
		if result.Outcome == itemOutcomeFailed {
			_ = i.recordRunEntity(ctx, run.ID, cfg, item.LibraryID, item.ItemID, entityTypeBook, item.ItemID, 0, itemOutcomeFailed, map[string]string{"message": result.Message})
		}
		if isMatchedOutcome(result.Outcome) {
			matchedItemIDs = append(matchedItemIDs, item.ItemID)
			// Anything that failed is left unrecorded and tried again.
			if totalStats.SeriesLinkFailed == seriesFailedBefore {
				i.recordItemImported(ctx, cfg, item)
			}
		}
		i.setProgress(func(p *ImportProgress) {
			p.Processed++
			p.Results = appendImportProgressResult(p.Results, result)
		})
		return nil
	})
	if err != nil {
		if run.ID != 0 && i.runs != nil {
			if checkpoint, checkpointErr := loadImportCheckpoint(ctx, i.settings); checkpointErr == nil {
				summary.Checkpoint = checkpoint
			}
			summary.Stats = *diffImportStats(before, totalStats)
			summary.Error = err.Error()
			_ = i.runs.Finish(ctx, run.ID, runStatusFailed, summary)
		}
		return diffImportStats(before, totalStats), err
	}

	totalStats.LibrariesScanned++
	totalStats.PagesScanned += enumStats.PagesScanned
	totalStats.ItemsSeen += enumStats.ItemsSeen
	totalStats.ItemsNormalized += enumStats.ItemsNormalized
	totalStats.ItemsDetailFetched += enumStats.ItemsDetailFetched

	summary.Checkpoint = nil
	libStats := diffImportStats(before, totalStats)
	summary.Stats = *libStats
	if !cfg.DryRun && i.reviews != nil && len(matchedItemIDs) > 0 {
		// A book that previously fell into the no-match review queue can be
		// matched on a later rescan once the user fixes its ABS metadata
		// (e.g. adds an ISBN). Without this reconcile the old pending row
		// lingers forever alongside genuine no-matches — see issue #767.
		resolved, err := i.reviews.MarkResolvedByItemIDs(ctx, cfg.SourceID, cfg.LibraryID, matchedItemIDs)
		if err != nil {
			slog.Warn("abs import: auto-reconcile review items failed", "runID", run.ID, "libraryID", cfg.LibraryID, "error", err)
		} else if resolved > 0 {
			slog.Info("abs import: auto-reconciled stale review items", "runID", run.ID, "libraryID", cfg.LibraryID, "resolved", resolved)
		}
	}
	if run.ID != 0 && i.runs != nil {
		if err := i.runs.Finish(ctx, run.ID, runStatusCompleted, summary); err != nil {
			slog.Warn("abs import: finish run failed", "runID", run.ID, "error", err)
		}
	}
	slog.Info("abs import complete",
		"libraryID", cfg.LibraryID,
		"dryRun", cfg.DryRun,
		"pagesScanned", libStats.PagesScanned,
		"itemsSeen", libStats.ItemsSeen,
		"authorsCreated", libStats.AuthorsCreated,
		"booksCreated", libStats.BooksCreated,
		"booksLinked", libStats.BooksLinked,
		"booksUpdated", libStats.BooksUpdated,
		"seriesCreated", libStats.SeriesCreated,
		"seriesLinked", libStats.SeriesLinked,
		"editionsAdded", libStats.EditionsAdded,
		"skipped", libStats.Skipped,
		"failed", libStats.Failed,
		"resumeSkipped", libStats.ResumeSkipped,
		"seriesLinkFailed", libStats.SeriesLinkFailed)
	return libStats, nil
}

// defaultItemTimeout bounds the work for one ABS item. A normal item takes
// seconds, and even OpenLibrary's largest author catalogues page in within a
// minute, so this is a backstop against an item that never converges rather
// than a budget any healthy item approaches (#2578).
const defaultItemTimeout = 10 * time.Minute

func (i *Importer) effectiveItemTimeout() time.Duration {
	if i.itemTimeout > 0 {
		return i.itemTimeout
	}
	return defaultItemTimeout
}

// markItemTimedOut turns the result of an item whose deadline expired into a
// failure. Whatever importOne wrote before the deadline stays written, so the
// message says so and points at the way to retry.
func markItemTimedOut(result ImportItemResult, stats *ImportStats, timeout time.Duration) ImportItemResult {
	if result.Outcome != itemOutcomeFailed {
		stats.Failed++
	}
	result.Outcome = itemOutcomeFailed
	result.Message = fmt.Sprintf("timed out after %s and was skipped so the rest of the import could continue; changes made before the timeout were kept, import again to retry it", timeout)
	return result
}

func isMatchedOutcome(outcome string) bool {
	switch outcome {
	case itemOutcomeCreated, itemOutcomeLinked, itemOutcomeUpdated:
		return true
	default:
		return false
	}
}

func libraryStartIndex(libraryIDs []string, current string) int {
	current = strings.TrimSpace(current)
	if current == "" {
		return 0
	}
	for idx, libraryID := range libraryIDs {
		if libraryID == current {
			return idx
		}
	}
	return 0
}

func resumeLibraryIDFromCheckpoint(ctx context.Context, settings *db.SettingsRepo, libraryIDs []string, fallback string) string {
	checkpoint, err := loadImportCheckpoint(ctx, settings)
	if err != nil || checkpoint == nil {
		return fallback
	}
	checkpointLibraryID := strings.TrimSpace(checkpoint.LibraryID)
	if checkpointLibraryID == "" {
		return fallback
	}
	for _, libraryID := range libraryIDs {
		if libraryID == checkpointLibraryID {
			return checkpointLibraryID
		}
	}
	return fallback
}

func snapshotImportStats(stats *ImportStats) ImportStats {
	if stats == nil {
		return ImportStats{}
	}
	return *stats
}

func diffImportStats(before ImportStats, after *ImportStats) *ImportStats {
	if after == nil {
		return &ImportStats{}
	}
	return &ImportStats{
		LibrariesScanned:     after.LibrariesScanned - before.LibrariesScanned,
		PagesScanned:         after.PagesScanned - before.PagesScanned,
		ItemsSeen:            after.ItemsSeen - before.ItemsSeen,
		ItemsNormalized:      after.ItemsNormalized - before.ItemsNormalized,
		ItemsDetailFetched:   after.ItemsDetailFetched - before.ItemsDetailFetched,
		AuthorsCreated:       after.AuthorsCreated - before.AuthorsCreated,
		AuthorsLinked:        after.AuthorsLinked - before.AuthorsLinked,
		BooksCreated:         after.BooksCreated - before.BooksCreated,
		BooksLinked:          after.BooksLinked - before.BooksLinked,
		BooksUpdated:         after.BooksUpdated - before.BooksUpdated,
		SeriesCreated:        after.SeriesCreated - before.SeriesCreated,
		SeriesLinked:         after.SeriesLinked - before.SeriesLinked,
		EditionsAdded:        after.EditionsAdded - before.EditionsAdded,
		OwnedMarked:          after.OwnedMarked - before.OwnedMarked,
		PendingManual:        after.PendingManual - before.PendingManual,
		ReviewQueued:         after.ReviewQueued - before.ReviewQueued,
		MetadataMatched:      after.MetadataMatched - before.MetadataMatched,
		MetadataRelinked:     after.MetadataRelinked - before.MetadataRelinked,
		MetadataConflicts:    after.MetadataConflicts - before.MetadataConflicts,
		MetadataAutoResolved: after.MetadataAutoResolved - before.MetadataAutoResolved,
		Skipped:              after.Skipped - before.Skipped,
		Failed:               after.Failed - before.Failed,
		SeriesLinkFailed:     after.SeriesLinkFailed - before.SeriesLinkFailed,
		ResumeSkipped:        after.ResumeSkipped - before.ResumeSkipped,
	}
}

func (i *Importer) resolveEnumerator(cfg ImportConfig, runID int64) (enumerateFunc, error) {
	if i.enumerateFn != nil {
		return i.enumerateFn, nil
	}
	client, err := i.newClient(cfg.BaseURL, cfg.APIKey)
	if err != nil {
		return nil, err
	}
	enumerator := NewEnumerator(client, i.settings, 50).WithCheckpointObserver(func(checkpoint ImportCheckpoint) {
		cp := checkpoint
		i.setProgress(func(p *ImportProgress) {
			p.Checkpoint = &cp
		})
		if i.runs != nil && runID != 0 {
			if err := i.runs.UpdateCheckpoint(context.Background(), runID, checkpoint); err != nil {
				slog.Warn("abs import: persist checkpoint failed", "runID", runID, "error", err)
			}
		}
	})
	return enumerator.Enumerate, nil
}

func (i *Importer) importOne(ctx context.Context, cfg ImportConfig, runID int64, item NormalizedLibraryItem, stats *ImportStats, allowCreate bool, matcher *authorMatcher) ImportItemResult {
	result := ImportItemResult{
		ItemID:  item.ItemID,
		Title:   item.Title,
		Outcome: itemOutcomeUpdated,
	}
	// A file already tracked on a book under a different author (#4077):
	// resolveAuthor would create a new author for the item's spelling and
	// upsertBook a new wanted book that can never take the file, so check
	// before either runs. Whether the two spellings name one person is a
	// human call, so the item is parked for review and nothing is created.
	// A manually resolved item skips the check: the human has already
	// decided, and the manual paths own that decision — otherwise approving
	// a queued item would re-queue it forever.
	if !hasManualResolution(item) {
		if conflictBook, conflictAuthor, err := i.conflictingTrackedBook(ctx, cfg, item, matcher); err != nil {
			stats.Failed++
			result.Outcome = itemOutcomeFailed
			result.Message = err.Error()
			return result
		} else if conflictBook != nil {
			detail := fmt.Sprintf("file already tracked on %q (book %d) under a different author (%q)", conflictBook.Title, conflictBook.ID, conflictAuthor.Name)
			if queueErr := i.queueReviewItem(ctx, runID, cfg, item, reviewReasonAmbiguousBook); queueErr != nil {
				stats.Failed++
				result.Outcome = itemOutcomeFailed
				result.Message = queueErr.Error()
				// A source with no review queue (BookOrbit) fails the item
				// with the bare reason; name the conflicting book instead
				// (#4189) so the failure can be fixed without a database dig.
				var reviewErr reviewRequiredError
				if errors.As(queueErr, &reviewErr) {
					result.Message = fmt.Sprintf("%s; %s", queueErr.Error(), detail)
					slog.Info("import: item failed, file already tracked on a book under a different author",
						"itemID", item.ItemID, "title", item.Title, "bookID", conflictBook.ID,
						"bookTitle", conflictBook.Title, "bookAuthor", conflictAuthor.Name)
				}
				return result
			}
			stats.ReviewQueued++
			result.Outcome = itemOutcomeSkipped
			result.Message = fmt.Sprintf("%s; %s", reviewQueueMessage(reviewReasonAmbiguousBook, item), detail)
			return result
		}
	}
	author, authorCreated, authorMatchedBy, authorMeta, err := i.resolveAuthor(ctx, cfg, runID, item, allowCreate, matcher, stats)
	if err != nil {
		var reviewErr reviewRequiredError
		if errors.As(err, &reviewErr) {
			if queueErr := i.queueReviewItem(ctx, runID, cfg, item, reviewErr.Reason); queueErr != nil {
				stats.Failed++
				result.Outcome = itemOutcomeFailed
				result.Message = queueErr.Error()
				return result
			}
			stats.ReviewQueued++
			result.Outcome = itemOutcomeSkipped
			result.Message = reviewQueueMessage(reviewErr.Reason, item)
			return result
		}
		stats.Failed++
		result.Outcome = itemOutcomeFailed
		result.Message = err.Error()
		return result
	}
	stats.MetadataMatched += authorMeta.Matched
	stats.MetadataRelinked += authorMeta.Relinked
	stats.MetadataConflicts += authorMeta.Conflicts
	stats.MetadataAutoResolved += authorMeta.AutoResolved
	result.AuthorID = author.ID
	// A dry run creates nothing, so the next book by the same new author
	// finds no row and reports the author as created again. Count the author
	// once, as the real run will.
	if authorCreated && cfg.DryRun && stats.dryRunAuthorAlreadyPlanned(author.Name) {
		authorCreated = false
	}
	if authorCreated {
		stats.AuthorsCreated++
	} else {
		stats.AuthorsLinked++
	}
	result.MatchedBy = authorMatchedBy

	if !cfg.DryRun {
		i.recordSecondaryAuthors(ctx, author.ID, item.Authors[1:], matcher)
	}

	bookResult, created, linked, bookMeta, err := i.upsertBook(ctx, cfg, runID, author, item, allowCreate, stats)
	if err != nil {
		var reviewErr reviewRequiredError
		if errors.As(err, &reviewErr) {
			if queueErr := i.queueReviewItem(ctx, runID, cfg, item, reviewErr.Reason); queueErr != nil {
				stats.Failed++
				result.Outcome = itemOutcomeFailed
				result.Message = queueErr.Error()
				return result
			}
			stats.ReviewQueued++
			result.Outcome = itemOutcomeSkipped
			result.Message = reviewQueueMessage(reviewErr.Reason, item)
			return result
		}
		stats.Failed++
		result.Outcome = itemOutcomeFailed
		result.Message = err.Error()
		return result
	}
	stats.MetadataMatched += bookMeta.Matched
	stats.MetadataRelinked += bookMeta.Relinked
	stats.MetadataConflicts += bookMeta.Conflicts
	stats.MetadataAutoResolved += bookMeta.AutoResolved
	result.BookID = bookResult.row.ID
	if created {
		stats.BooksCreated++
		result.Outcome = itemOutcomeCreated
	} else if linked {
		stats.BooksLinked++
		result.Outcome = itemOutcomeLinked
	} else {
		stats.BooksUpdated++
		result.Outcome = itemOutcomeUpdated
	}
	if result.MatchedBy == "" {
		result.MatchedBy = bookResult.matchedBy
	}
	if !cfg.DryRun {
		i.enrichAudiobookFromASIN(ctx, bookResult.row)
	}

	seriesMemberships := map[string]struct{}{}
	for _, series := range item.Series {
		seriesResult, err := i.upsertSeries(ctx, cfg, runID, bookResult.row.ID, item.ItemID, series, stats)
		if err != nil {
			slog.Warn("abs import: series upsert failed", "itemID", item.ItemID, "series", series.Name, "error", err)
			stats.SeriesLinkFailed++
			continue
		}
		if seriesResult.Linked && seriesResult.CountKey != "" {
			seriesMemberships[seriesResult.CountKey] = struct{}{}
		}
		if seriesResult.CreatedSeries {
			stats.SeriesCreated++
		} else if seriesResult.MembershipCreated {
			stats.SeriesLinked++
		}
	}
	seriesMeta := metadataMergeResult{}
	if i.enhancedHardcoverSeriesEnabled(ctx) {
		var hardcoverSeriesResult seriesUpsertResult
		seriesMeta, hardcoverSeriesResult = i.matchHardcoverSeries(ctx, cfg, runID, author, bookResult.row, item, stats)
		stats.MetadataMatched += seriesMeta.Matched
		stats.MetadataRelinked += seriesMeta.Relinked
		stats.MetadataConflicts += seriesMeta.Conflicts
		stats.MetadataAutoResolved += seriesMeta.AutoResolved
		if hardcoverSeriesResult.Linked && hardcoverSeriesResult.CountKey != "" {
			seriesMemberships[hardcoverSeriesResult.CountKey] = struct{}{}
		}
		if hardcoverSeriesResult.CreatedSeries {
			stats.SeriesCreated++
		} else if hardcoverSeriesResult.MembershipCreated {
			stats.SeriesLinked++
		}
	}
	result.SeriesCount = len(seriesMemberships)

	addedEditions, err := i.upsertEditions(ctx, cfg, runID, bookResult.row.ID, item)
	if err != nil {
		slog.Warn("abs import: edition upsert failed", "itemID", item.ItemID, "error", err)
	} else {
		stats.EditionsAdded += addedEditions
	}

	reconcile := i.reconcileOwnedState(ctx, cfg, author, bookResult.row, item)
	stats.OwnedMarked += reconcile.OwnedMarked
	stats.PendingManual += reconcile.PendingManual
	messages := append([]string{}, authorMeta.Messages...)
	messages = append(messages, bookMeta.Messages...)
	messages = append(messages, seriesMeta.Messages...)
	if reconcile.Message != "" {
		messages = append(messages, reconcile.Message)
	}
	if len(messages) > 0 {
		result.Message = strings.Join(messages, "; ")
	}
	if !cfg.DryRun && !created {
		data := map[string]any{}
		if result.MatchedBy != "" {
			data["matchedBy"] = result.MatchedBy
		}
		if err := i.recordBookAfterSnapshot(ctx, runID, cfg, item, bookResult.row.ID, result.Outcome, data); err != nil {
			slog.Warn("abs import: persist book rollback snapshot failed", "bookID", bookResult.row.ID, "runID", runID, "error", err)
		}
	}

	return result
}

func reviewQueueMessage(reason string, item NormalizedLibraryItem) string {
	switch reason {
	case reviewReasonUnmatchedAuthor:
		return fmt.Sprintf("queued for review: no confident author match for %q", primaryAuthorName(item))
	case reviewReasonAmbiguousAuthor:
		return fmt.Sprintf("queued for review: multiple author matches for %q", primaryAuthorName(item))
	case reviewReasonUnmatchedBook:
		return fmt.Sprintf("queued for review: no confident book match for %q", strings.TrimSpace(item.Title))
	case reviewReasonAmbiguousBook:
		return fmt.Sprintf("queued for review: multiple book matches for %q", strings.TrimSpace(item.Title))
	default:
		return "queued for review"
	}
}

func (i *Importer) enrichAudiobookFromASIN(ctx context.Context, book *models.Book) {
	if i.meta == nil || i.books == nil || book == nil {
		return
	}
	if strings.TrimSpace(book.ASIN) == "" {
		return
	}
	if book.MediaType != models.MediaTypeAudiobook && book.MediaType != models.MediaTypeBoth {
		return
	}
	// Guard the write on the row as it was before the Audnex call, so an edit
	// made during the call wins (#2926), as hydration does (#2758).
	expectedUpdatedAt := book.UpdatedAtRaw
	if err := i.meta.EnrichAudiobook(ctx, book); err != nil {
		slog.Debug("abs import: audnex enrichment skipped", "bookID", book.ID, "asin", book.ASIN, "error", err)
		return
	}
	updated, err := i.books.UpdateHydratedMetadata(ctx, book, expectedUpdatedAt)
	if err != nil {
		slog.Warn("abs import: persisting audnex enrichment failed", "bookID", book.ID, "asin", book.ASIN, "error", err)
		return
	}
	if !updated {
		// book now holds the concurrent edit; the rest of the import uses it.
		slog.Debug("abs import: audnex enrichment discarded after concurrent book update", "bookID", book.ID, "asin", book.ASIN)
	}
}

func (i *Importer) queueReviewItem(ctx context.Context, runID int64, cfg ImportConfig, item NormalizedLibraryItem, reason string) error {
	if i.reviews == nil {
		return reviewRequiredError{Reason: reason}
	}
	payloadJSON, err := encodeJSON(item)
	if err != nil {
		return fmt.Errorf("encode abs review payload: %w", err)
	}
	review := &models.ABSReviewItem{
		SourceID:      cfg.SourceID,
		LibraryID:     item.LibraryID,
		ItemID:        item.ItemID,
		Title:         strings.TrimSpace(item.Title),
		PrimaryAuthor: primaryAuthorName(item),
		ASIN:          isbnutil.NormalizeASIN(item.ASIN),
		MediaType:     deriveMediaType(item),
		ReviewReason:  reason,
		PayloadJSON:   payloadJSON,
		Status:        "pending",
	}
	if runID != 0 {
		review.LatestRunID = ptrInt64(runID)
	}
	return i.reviews.UpsertPending(ctx, review)
}

func (i *Importer) recordRunEntity(ctx context.Context, runID int64, cfg ImportConfig, libraryID, itemID, entityType, externalID string, localID int64, outcome string, metadata any) error {
	if runID == 0 || i.runEntities == nil {
		return nil
	}
	metadataJSON, err := encodeJSON(metadata)
	if err != nil {
		err = fmt.Errorf("encode abs import run entity metadata: %w", err)
		slog.Warn("abs import: encode run entity metadata failed",
			"runID", runID,
			"libraryID", libraryID,
			"itemID", itemID,
			"entityType", entityType,
			"externalID", externalID,
			"localID", localID,
			"error", err)
		return err
	}
	return i.runEntities.Record(ctx, &models.ABSImportRunEntity{
		RunID:        runID,
		SourceID:     cfg.SourceID,
		LibraryID:    libraryID,
		ItemID:       itemID,
		EntityType:   entityType,
		ExternalID:   externalID,
		LocalID:      localID,
		Outcome:      outcome,
		MetadataJSON: metadataJSON,
	})
}

func (i *Importer) fail(err error) {
	slog.Error("abs import failed", "error", err)
	i.setProgress(func(p *ImportProgress) {
		p.Error = err.Error()
		p.Message = "failed"
	})
}

func (i *Importer) setProgress(mutate func(*ImportProgress)) {
	i.mu.Lock()
	defer i.mu.Unlock()
	mutate(&i.progress)
}

func appendImportProgressResult(results []ImportItemResult, result ImportItemResult) []ImportItemResult {
	if len(results) < importProgressResultsLimit {
		return append(results, result)
	}
	copy(results, results[len(results)-importProgressResultsLimit+1:])
	results[importProgressResultsLimit-1] = result
	return results[:importProgressResultsLimit]
}

func sourceSnapshot(cfg ImportConfig) ImportSourceSnapshot {
	cfg = cfg.normalized()
	return ImportSourceSnapshot{
		SourceID:   cfg.SourceID,
		Label:      cfg.Label,
		BaseURL:    cfg.BaseURL,
		LibraryID:  cfg.LibraryID,
		LibraryIDs: cfg.LibraryIDs,
		PathRemap:  cfg.PathRemap,
		Enabled:    cfg.Enabled,
		DryRun:     cfg.DryRun,
		Full:       cfg.Full,
	}
}

func encodeJSON(value any) (string, error) {
	if value == nil {
		return "{}", nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("json marshal produced empty payload")
	}
	return string(data), nil
}

func loadImportCheckpoint(ctx context.Context, settings *db.SettingsRepo) (*ImportCheckpoint, error) {
	if settings == nil {
		return nil, nil
	}
	setting, err := settings.Get(ctx, SettingABSImportCheckpoint)
	if err != nil || setting == nil || strings.TrimSpace(setting.Value) == "" {
		return nil, err
	}
	return decodeImportCheckpoint(setting.Value)
}

func decodeImportCheckpoint(raw string) (*ImportCheckpoint, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" || raw == "null" {
		return nil, nil
	}
	var checkpoint ImportCheckpoint
	if err := json.Unmarshal([]byte(raw), &checkpoint); err != nil {
		return nil, err
	}
	return &checkpoint, nil
}

func resumeConfigFromRun(run models.ABSImportRun, fallback ImportConfig) ImportConfig {
	cfg := fallback.normalized()
	var source ImportSourceSnapshot
	rawSource := strings.TrimSpace(run.SourceConfigJSON)
	hasSource := rawSource != "" && rawSource != "{}" && rawSource != "null"
	if hasSource {
		if err := json.Unmarshal([]byte(rawSource), &source); err != nil {
			hasSource = false
		}
	}
	if hasSource {
		cfg.SourceID = firstNonEmpty(source.SourceID, run.SourceID, cfg.SourceID)
		cfg.BaseURL = firstNonEmpty(source.BaseURL, run.BaseURL, cfg.BaseURL)
		cfg.LibraryID = firstNonEmpty(run.LibraryID, source.LibraryID, cfg.LibraryID)
		cfg.LibraryIDs = normalizeLibraryIDs(cfg.LibraryID, source.LibraryIDs)
		cfg.Label = firstNonEmpty(source.Label, run.SourceLabel, cfg.Label)
		cfg.PathRemap = source.PathRemap
		cfg.Full = source.Full
	} else {
		cfg.SourceID = firstNonEmpty(run.SourceID, cfg.SourceID)
		cfg.BaseURL = firstNonEmpty(run.BaseURL, cfg.BaseURL)
		cfg.LibraryID = firstNonEmpty(run.LibraryID, cfg.LibraryID)
		cfg.Label = firstNonEmpty(run.SourceLabel, cfg.Label)
	}
	cfg.DryRun = run.DryRun
	return cfg.normalized()
}

func importStartMessage(cfg ImportConfig) string {
	// Audiobookshelf keeps its short name. Any other source feeding this
	// importer (see WithEnumerator) is named by its label.
	name := "ABS"
	if source := strings.TrimSpace(cfg.SourceID); source != "" && source != DefaultSourceID {
		name = firstNonEmpty(cfg.Label, source)
	}
	if cfg.DryRun {
		return "starting " + name + " dry-run…"
	}
	return "starting " + name + " import…"
}

func importItemMessage(dryRun bool, label string) string {
	if dryRun {
		return fmt.Sprintf("previewing %s", label)
	}
	return fmt.Sprintf("importing %s", label)
}

func importDoneMessage(dryRun bool) string {
	if dryRun {
		return "dry-run complete"
	}
	return "done"
}
