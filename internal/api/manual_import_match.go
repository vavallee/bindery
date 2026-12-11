package api

// "Match all" in Manual Import, From a folder (#4200). A background job looks
// up a proposal for each unresolved row and writes nothing. A book is created
// only when the person imports a row that carries a proposal, through
// ImportBatch.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/metadata/providerhttp"
	"github.com/vavallee/bindery/internal/models"
)

// proposalSource is what a Match all run asks the metadata providers.
type proposalSource interface {
	GetCanonicalBookByASIN(ctx context.Context, asin string) (*models.Book, error)
	SearchPrimaryBooks(ctx context.Context, query string) ([]models.Book, error)
	CheckQuota(ctx context.Context) error
}

// proposalBooks creates the book of an imported proposal and removes it again
// when the import fails. *AuthorHandler implements it.
type proposalBooks interface {
	addProposedBook(ctx context.Context, p addBookParams) (addBookResult, error)
	removeProposedBook(ctx context.Context, res addBookResult)
}

const (
	matchAllPacing = 400 * time.Millisecond
	// matchAllLookupTimeout bounds one provider call.
	matchAllLookupTimeout = 30 * time.Second
	// matchAllDeadline bounds a whole run.
	matchAllDeadline = time.Hour
	// matchAllHoldRetries and matchAllMaxHold bound waiting out a provider
	// that is holding requests.
	matchAllHoldRetries = 3
	matchAllMaxHold     = time.Minute
	// matchAllFailureLimit stops a run after this many rows in a row failed.
	matchAllFailureLimit = 5

	// maxProposedBooksPerBatch and proposedAddTimeout keep one batch request,
	// which adds its books before it answers, inside the server write timeout.
	maxProposedBooksPerBatch = 5
	proposedAddTimeout       = 20 * time.Second
)

// Match all job states.
const (
	matchAllIdle      = "idle"
	matchAllRunning   = "running"
	matchAllCompleted = "completed"
	// matchAllStopped is a run cut short; Message says why.
	matchAllStopped   = "stopped"
	matchAllCancelled = "cancelled"
)

// matchAllItem is one unresolved row, as the folder scan reported it. Path is
// only the row's key: the run never touches the filesystem.
type matchAllItem struct {
	Path   string `json:"path"`
	ASIN   string `json:"asin"`
	Title  string `json:"title"`
	Author string `json:"author"`
}

// matchProposal is what a run suggests for one row. LibraryBook is set when
// the proposed record is already in the library.
type matchProposal struct {
	Path            string `json:"path"`
	ForeignBookID   string `json:"foreignBookId"`
	ForeignAuthorID string `json:"foreignAuthorId"`
	AuthorName      string `json:"authorName"`
	Title           string `json:"title"`
	// Source is "asin" or "search".
	Source string `json:"source"`
	// Score is 0 to 1; 0 is an ASIN record that disagrees with the unit.
	Score       float64      `json:"score"`
	Confident   bool         `json:"confident"`
	LibraryBook *models.Book `json:"libraryBook,omitempty"`
	// LibraryHasFile reports that LibraryBook already has a file, so the row
	// must not start ticked.
	LibraryHasFile bool `json:"libraryHasFile,omitempty"`
}

type matchAllStatus struct {
	ID string `json:"id,omitempty"`
	// Folder is the scanned folder the run was started from, so a page that
	// lost the run can scan it again and pick the proposals up.
	Folder    string          `json:"folder,omitempty"`
	Status    string          `json:"status"`
	Total     int             `json:"total"`
	Done      int             `json:"done"`
	Failed    int             `json:"failed"`
	Message   string          `json:"message,omitempty"`
	Proposals []matchProposal `json:"proposals"`
}

type matchAllJob struct {
	status matchAllStatus
	cancel context.CancelFunc
}

// matchAllRuns holds each user's latest run in memory. One runs at a time,
// because the provider quota it spends is the whole install's.
type matchAllRuns struct {
	source proposalSource
	books  proposalBooks
	pacing time.Duration

	mu      sync.Mutex
	byUser  map[int64]*matchAllJob
	running bool
}

// WithMatchAll wires what Match all needs: the metadata lookups, and the
// author handler that adds a proposed book on import.
func (h *ManualImportHandler) WithMatchAll(source proposalSource, books proposalBooks) *ManualImportHandler {
	h.match = &matchAllRuns{source: source, books: books, pacing: matchAllPacing, byUser: map[int64]*matchAllJob{}}
	return h
}

// StartMatchAll handles POST /queue/manual-import/match-all.
func (h *ManualImportHandler) StartMatchAll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Folder string         `json:"folder"`
		Items  []matchAllItem `json:"items"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	m := h.match
	if m == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "matching is not available"})
		return
	}
	if len(req.Items) == 0 || len(req.Items) > maxBatchItems {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "send between 1 and 1000 rows to match"})
		return
	}

	userID := auth.UserIDFromContext(r.Context())
	// The run outlives the request but keeps its identity, which scopes the
	// library check.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), matchAllDeadline)
	job := &matchAllJob{cancel: cancel, status: matchAllStatus{
		ID: uuid.NewString(), Folder: req.Folder, Status: matchAllRunning, Total: len(req.Items), Proposals: []matchProposal{},
	}}
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		cancel()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a Match all run is already in progress"})
		return
	}
	m.running = true
	m.byUser[userID] = job
	started := job.status
	m.mu.Unlock()

	run := func(lifetime context.Context) {
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		h.runMatchAll(ctx, job, req.Items)
	}
	if !h.goBackground("manual-match-all", context.Background(), run) {
		cancel()
		m.finish(job, matchAllCancelled, "")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server is shutting down"})
		return
	}
	writeJSON(w, http.StatusAccepted, started)
}

// MatchAllStatus handles GET /queue/manual-import/match-all: the caller's run.
func (h *ManualImportHandler) MatchAllStatus(w http.ResponseWriter, r *http.Request) {
	status := matchAllStatus{Status: matchAllIdle, Proposals: []matchProposal{}}
	if m := h.match; m != nil {
		m.mu.Lock()
		if job := m.byUser[auth.UserIDFromContext(r.Context())]; job != nil {
			status = job.status
			status.Proposals = slices.Clone(job.status.Proposals)
		}
		m.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, status)
}

// CancelMatchAll handles DELETE /queue/manual-import/match-all: it stops the
// caller's running run, or forgets a finished one.
func (h *ManualImportHandler) CancelMatchAll(w http.ResponseWriter, r *http.Request) {
	if m := h.match; m != nil {
		userID := auth.UserIDFromContext(r.Context())
		m.mu.Lock()
		if job := m.byUser[userID]; job != nil {
			job.cancel()
			if job.status.Status != matchAllRunning {
				delete(m.byUser, userID)
			}
		}
		m.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *matchAllRuns) finish(job *matchAllJob, state, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job.status.Status, job.status.Message = state, message
	m.running = false
}

// matchKey is what two rows must share to be answered by one lookup.
type matchKey struct{ asin, title, author string }

func (h *ManualImportHandler) runMatchAll(ctx context.Context, job *matchAllJob, items []matchAllItem) {
	m := h.match
	state, message := matchAllCompleted, ""
	defer func() {
		if rec := recover(); rec != nil {
			state, message = matchAllStopped, "matching failed; see the log"
			slog.Error("match all: panicked", "panic", rec, "stack", string(debug.Stack()))
		}
		job.cancel()
		m.finish(job, state, message)
	}()

	// ASIN rows first: they are the cheap and certain ones.
	sort.SliceStable(items, func(i, j int) bool { return items[i].ASIN != "" && items[j].ASIN == "" })

	seen := map[matchKey]*matchProposal{}
	failures := 0
	for _, it := range items {
		if ctx.Err() != nil {
			break
		}
		key := matchKey{isbnutil.NormalizeASIN(it.ASIN), strings.TrimSpace(it.Title), strings.TrimSpace(it.Author)}
		if !validASIN(key.asin) {
			key.asin = ""
		}
		proposal, known := seen[key]
		var err error
		if !known && (key.asin != "" || key.title != "") {
			if err = m.source.CheckQuota(ctx); err == nil {
				proposal, err = m.propose(ctx, key)
			}
			if err == nil {
				seen[key] = proposal
				failures = 0
				select {
				case <-ctx.Done():
				case <-time.After(m.pacing):
				}
			}
		}
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			slog.Warn("match all: lookup failed", "path", it.Path, "error", err)
			failures++
			if metadata.IsProviderHold(err) || failures >= matchAllFailureLimit {
				state, message = matchAllStopped, upstreamErrorMessage(err)
				return
			}
		}
		var out matchProposal
		if proposal != nil {
			out = *proposal
			out.Path = it.Path
			h.stampProposal(ctx, &out)
		}
		m.mu.Lock()
		job.status.Done++
		if err != nil {
			job.status.Failed++
		}
		if proposal != nil {
			job.status.Proposals = append(job.status.Proposals, out)
		}
		m.mu.Unlock()
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		state, message = matchAllStopped, "matching took too long; run it again for the rest"
	case ctx.Err() != nil:
		state = matchAllCancelled
	}
}

// stampProposal points a proposal at the library row it already has.
func (h *ManualImportHandler) stampProposal(ctx context.Context, p *matchProposal) {
	book, err := h.books.GetByForeignIDVisibleTo(ctx, p.ForeignBookID, auth.ListScopeUserID(ctx))
	if err != nil {
		slog.Warn("match all: library check failed", "foreignBookId", p.ForeignBookID, "error", err)
		return
	}
	if book != nil {
		if book.Author == nil {
			book.Author = &models.Author{Name: p.AuthorName}
		}
		p.LibraryBook = proxiedBook(book)
		files, err := h.books.ListFiles(ctx, book.ID)
		if err != nil {
			slog.Warn("match all: library file check failed", "bookID", book.ID, "error", err)
		}
		// An unreadable list counts as having one: the row stays unticked.
		p.LibraryHasFile = err != nil || len(files) > 0
	}
}

// propose returns the proposal for one unit, or nil when nothing fits well
// enough. An ASIN is asked first; a miss or a failure there falls back to the
// title and author search, which needs a title.
func (m *matchAllRuns) propose(ctx context.Context, key matchKey) (*matchProposal, error) {
	var asinErr error
	if key.asin != "" {
		book, err := lookupWaitingOutHold(ctx, func(ctx context.Context) (*models.Book, error) {
			return m.source.GetCanonicalBookByASIN(ctx, key.asin)
		})
		if err == nil && book != nil && book.ForeignID != "" && book.Author != nil && book.Author.Name != "" {
			return asinProposal(key, book), nil
		}
		asinErr = err
	}
	if key.title == "" {
		return nil, asinErr
	}
	results, err := lookupWaitingOutHold(ctx, func(ctx context.Context) ([]models.Book, error) {
		return m.source.SearchPrimaryBooks(ctx, strings.TrimSpace(key.title+" "+key.author))
	})
	if err != nil {
		return nil, err
	}
	var best *matchProposal
	for i := range results {
		b := &results[i]
		if b.ForeignID == "" || b.Author == nil {
			continue
		}
		score, confident := importer.ProposalScore(key.title, key.author, b.Title, b.Author.Name)
		if score == 0 || (best != nil && score <= best.Score) {
			continue
		}
		best = newProposal(b, "search", score, confident)
	}
	return best, nil
}

// asinProposal is the record an ASIN named. It is confident unless it
// disagrees with what the unit says it is: a tag can be wrong or left over
// from a template.
func asinProposal(key matchKey, b *models.Book) *matchProposal {
	titleAgrees := importer.SameProposalTitle(key.title, b.Title) || importer.RecordAddsSubtitle(key.title, b.Title)
	authorAgrees := key.author == "" || importer.ProposalAuthorMatches(key.author, b.Author.Name)
	if titleAgrees && authorAgrees {
		return newProposal(b, "asin", 1, true)
	}
	return newProposal(b, "asin", 0, false)
}

func newProposal(b *models.Book, source string, score float64, confident bool) *matchProposal {
	return &matchProposal{
		ForeignBookID: b.ForeignID, ForeignAuthorID: b.Author.ForeignID,
		AuthorName: b.Author.Name, Title: b.Title,
		Source: source, Score: score, Confident: confident,
	}
}

// lookupWaitingOutHold runs one provider call under its own deadline, and
// waits and asks again while the provider is holding requests after a rate
// limit. A long hold (a daily quota) is returned at once.
func lookupWaitingOutHold[T any](ctx context.Context, call func(context.Context) (T, error)) (T, error) {
	for attempt := 0; ; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, matchAllLookupTimeout)
		v, err := call(callCtx)
		cancel()
		if err == nil || attempt == matchAllHoldRetries || metadata.IsProviderHold(err) {
			return v, err
		}
		var held *providerhttp.HeldError
		var wait time.Duration
		switch {
		case errors.As(err, &held):
			wait = time.Until(held.Until)
		case errors.Is(err, metadata.ErrRateLimited):
			wait = 2 * time.Second
		default:
			return v, err
		}
		if wait > matchAllMaxHold {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, err
		case <-time.After(max(wait, 0)):
		}
	}
}

// addProposedBook adds an imported proposal's book the way adoption from
// metadata does: unmonitored, with the media type of the files, no search and
// no catalogue sync. An author already in the library under another
// provider's ID is reused by name.
func (h *AuthorHandler) addProposedBook(ctx context.Context, p addBookParams) (addBookResult, error) {
	if err := h.meta.CheckQuota(ctx); err != nil {
		return addBookResult{}, &addBookLookupError{Err: err}
	}
	if p.AuthorName != "" {
		known, err := h.authors.GetByAnyForeignIDForUser(ctx, p.ForeignAuthorID, auth.ListScopeUserID(ctx))
		if err != nil {
			return addBookResult{}, err
		}
		if known == nil {
			if existing := h.findLibraryAuthorByName(ctx, p.AuthorName); existing != nil {
				p.ForeignAuthorID = existing.ForeignID
			}
		}
	}
	unmonitored := false
	p.Monitored, p.SearchOnAdd, p.SkipCatalogueSync = &unmonitored, false, true
	return h.addBookCore(ctx, p)
}

// removeProposedBook undoes addProposedBook after a failed import. It leaves
// a book that has a file or was monitored since, and an author with any book.
func (h *AuthorHandler) removeProposedBook(ctx context.Context, res addBookResult) {
	if !res.BookCreated || res.Book == nil {
		return
	}
	book, err := h.books.GetByID(ctx, res.Book.ID)
	if err != nil || book == nil || book.Monitored {
		return
	}
	files, err := h.books.ListFiles(ctx, book.ID)
	if err != nil || len(files) > 0 {
		return
	}
	if err := h.books.Delete(ctx, book.ID); err != nil {
		slog.Warn("manual import: could not remove the book of a failed import", "bookID", book.ID, "error", err)
		return
	}
	if !res.AuthorCreated || res.Author == nil {
		return
	}
	books, err := h.books.ListByAuthorIncludingExcluded(ctx, res.Author.ID)
	if err != nil || len(books) > 0 {
		return
	}
	if err := h.authors.Delete(ctx, res.Author.ID); err != nil {
		slog.Warn("manual import: could not remove the author of a failed import", "authorID", res.Author.ID, "error", err)
	}
}
