package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// Bulk "change metadata provider" (#4231): "Find better metadata" over a
// selection of authors, in the background.
//
// A wrong author match is never applied without the person seeing it. The job
// writes only where the single author relink already links on a name alone: a
// placeholder identity (see canRelinkAuthorToUpstream) with exactly one same
// name record on the chosen provider. Everything else, including every author
// already linked to a real provider record, is listed with its candidates and
// resolved one at a time through POST /author/{id}/relink-upstream.
//
// Job state is in memory: a restart forgets it, and running the action again
// skips the authors that already moved.

const (
	bulkRelinkRunning   = "running"
	bulkRelinkCompleted = "completed"
	bulkRelinkCancelled = "cancelled"
	bulkRelinkFailed    = "failed"

	// Why an author is listed for review.
	relinkReviewConfirm   = "confirm"        // one same name record; a person must say it is the same author
	relinkReviewAmbiguous = "ambiguous"      // several same name records
	relinkReviewNoExact   = "no_exact_match" // only differently named records
	relinkReviewNoMatch   = "no_match"
	relinkReviewConflict  = "conflict" // the record or name belongs to another author
	relinkReviewError     = "error"

	bulkRelinkMaxCandidates = 5
)

var bulkRelinkProviders = []string{"openlibrary", "hardcover", "dnb", "nb", "bnf"}

// bulkRelinkPace is the pause between authors that cost a provider call, on
// top of each client's own limits. A var so tests can drop it.
var bulkRelinkPace = time.Second

type bulkRelinkCandidate struct {
	ForeignID      string `json:"foreignAuthorId"`
	Name           string `json:"authorName"`
	Disambiguation string `json:"disambiguation,omitempty"`
	BookCount      int    `json:"bookCount,omitempty"`
}

type bulkRelinkReview struct {
	AuthorID          int64                 `json:"authorId"`
	Name              string                `json:"authorName"`
	Reason            string                `json:"reason"`
	CanonicalAuthorID int64                 `json:"canonicalAuthorId,omitempty"`
	Candidates        []bulkRelinkCandidate `json:"candidates"`
}

type bulkRelinkLinked struct {
	AuthorID  int64  `json:"authorId"`
	Name      string `json:"authorName"`
	ForeignID string `json:"foreignAuthorId"`
}

type bulkRelinkStatus struct {
	Status   string `json:"status"` // "idle" or one of the bulkRelink* states
	Provider string `json:"provider,omitempty"`
	Total    int    `json:"total"`
	Done     int    `json:"done"`
	Skipped  int    `json:"skipped"` // already on the provider
	Failed   int    `json:"failed"`  // not found, or not the caller's to change
	// StopReason says why a failed run stopped early: a metadata.Failure*
	// category or "not_configured". Never provider error text.
	StopReason string             `json:"stopReason,omitempty"`
	Linked     []bulkRelinkLinked `json:"linked"`
	Review     []bulkRelinkReview `json:"review"`
}

type bulkRelinkJob struct {
	status bulkRelinkStatus
	cancel context.CancelFunc
}

// bulkRelinkJobs keeps the last job per list scope (0 is the instance), so
// under tenancy one user never reads another user's author names. Only one job
// runs at a time: they would share the same provider rate limits.
type bulkRelinkJobs struct {
	mu      sync.Mutex
	byScope map[int64]*bulkRelinkJob
}

func (j *bulkRelinkJobs) update(job *bulkRelinkJob, fn func(*bulkRelinkStatus)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	fn(&job.status)
}

// StartBulkRelink handles POST /author/bulk-relink.
func (h *AuthorHandler) StartBulkRelink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs      []int64 `json:"ids"`
		Provider string  `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	slices.Sort(req.IDs)
	ids := slices.Compact(req.IDs)
	if len(ids) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ids required"})
		return
	}
	if !slices.Contains(bulkRelinkProviders, req.Provider) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provider must be one of: " + strings.Join(bulkRelinkProviders, ", ")})
		return
	}
	if h.meta == nil {
		writeJSON(w, http.StatusFailedDependency, map[string]string{"error": errNoMetadataAggregator.Error()})
		return
	}

	// The job outlives the request but acts as its caller, and stops on
	// CancelBulkRelink or shutdown.
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	job := &bulkRelinkJob{cancel: cancel, status: bulkRelinkStatus{
		Status: bulkRelinkRunning, Provider: req.Provider, Total: len(ids),
		Linked: []bulkRelinkLinked{}, Review: []bulkRelinkReview{},
	}}
	j := &h.bulkRelinks
	j.mu.Lock()
	for _, other := range j.byScope {
		if other.status.Status == bulkRelinkRunning {
			j.mu.Unlock()
			cancel()
			writeJSON(w, http.StatusConflict, map[string]string{"error": "a metadata provider change is already running"})
			return
		}
	}
	if j.byScope == nil {
		j.byScope = map[int64]*bulkRelinkJob{}
	}
	j.byScope[auth.ListScopeUserID(r.Context())] = job
	j.mu.Unlock()

	run := func(lifetime context.Context) {
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		defer cancel()
		h.runBulkRelink(ctx, job, ids, req.Provider)
	}
	if h.jobs == nil {
		go run(h.bgCtx())
	} else if !h.jobs.Go("author-bulk-relink", run) {
		cancel()
		j.update(job, func(s *bulkRelinkStatus) { s.Status = bulkRelinkCancelled })
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"message": "metadata provider change started"})
}

// BulkRelinkStatus handles GET /author/bulk-relink. Once a run has ended,
// review entries resolved since (relinked or deleted) are left out.
func (h *AuthorHandler) BulkRelinkStatus(w http.ResponseWriter, r *http.Request) {
	scope := auth.ListScopeUserID(r.Context())
	j := &h.bulkRelinks
	j.mu.Lock()
	status := bulkRelinkStatus{Status: "idle", Linked: []bulkRelinkLinked{}, Review: []bulkRelinkReview{}}
	if job := j.byScope[scope]; job != nil {
		status = job.status
		status.Linked = slices.Clone(status.Linked)
		status.Review = slices.Clone(status.Review)
	}
	j.mu.Unlock()

	if status.Status != bulkRelinkRunning {
		open := status.Review[:0]
		for _, item := range status.Review {
			author, err := h.authors.GetByIDForUser(r.Context(), item.AuthorID, scope)
			if err != nil {
				writeServerError(w, r, err)
				return
			}
			if author != nil && !authorOnProvider(author, status.Provider) {
				open = append(open, item)
			}
		}
		status.Review = open
	}
	writeJSON(w, http.StatusOK, status)
}

// CancelBulkRelink handles DELETE /author/bulk-relink: it stops the caller's
// running job, keeping what it found, or dismisses a finished one.
func (h *AuthorHandler) CancelBulkRelink(w http.ResponseWriter, r *http.Request) {
	scope := auth.ListScopeUserID(r.Context())
	j := &h.bulkRelinks
	j.mu.Lock()
	defer j.mu.Unlock()
	if job := j.byScope[scope]; job != nil {
		if job.status.Status == bulkRelinkRunning {
			job.cancel()
		} else {
			delete(j.byScope, scope)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func authorOnProvider(author *models.Author, provider string) bool {
	return !canRelinkAuthorToUpstream(author) && models.AuthorProviderFromForeignID(author.ForeignID) == provider
}

// runBulkRelink works through ids one at a time. A rate limit, a rejected
// token or an unconfigured provider ends the run: every later author would
// fail the same way.
func (h *AuthorHandler) runBulkRelink(ctx context.Context, job *bulkRelinkJob, ids []int64, provider string) {
	end, stopReason := bulkRelinkCompleted, ""
	defer func() {
		if rec := recover(); rec != nil {
			end, stopReason = bulkRelinkFailed, metadata.FailureError
			slog.Error("bulk relink panicked", "panic", rec)
		}
		h.bulkRelinks.update(job, func(s *bulkRelinkStatus) { s.Status, s.StopReason = end, stopReason })
	}()

	for _, id := range ids {
		called, err := h.bulkRelinkOne(ctx, job, id, provider)
		if ctx.Err() != nil {
			end = bulkRelinkCancelled
			return
		}
		if err != nil {
			end = bulkRelinkFailed
			stopReason = metadata.FailureReason(err)
			if errors.Is(err, metadata.ErrProviderNotConfigured) {
				stopReason = "not_configured"
			}
			slog.Warn("bulk relink stopped", "provider", provider, "error", err)
			return
		}
		h.bulkRelinks.update(job, func(s *bulkRelinkStatus) { s.Done++ })
		if called {
			select {
			case <-ctx.Done():
				end = bulkRelinkCancelled
				return
			case <-time.After(bulkRelinkPace):
			}
		}
	}
}

// bulkRelinkOne handles one author. called reports whether a provider was
// asked; an error means the whole run must stop.
func (h *AuthorHandler) bulkRelinkOne(ctx context.Context, job *bulkRelinkJob, id int64, provider string) (called bool, stop error) {
	if ctx.Err() != nil {
		return false, nil
	}
	author, err := h.authors.GetByIDForUser(ctx, id, auth.ListScopeUserID(ctx))
	if err != nil || author == nil || !auth.CheckWriteOwnership(ctx, author.OwnerUserID) {
		h.bulkRelinks.update(job, func(s *bulkRelinkStatus) { s.Failed++ })
		return false, nil
	}
	if authorOnProvider(author, provider) {
		h.bulkRelinks.update(job, func(s *bulkRelinkStatus) { s.Skipped++ })
		return false, nil
	}

	item := bulkRelinkReview{AuthorID: author.ID, Name: author.Name, Candidates: []bulkRelinkCandidate{}}
	review := func(reason string, err error) (bool, error) {
		if err != nil {
			if errors.Is(err, metadata.ErrProviderNotConfigured) {
				return true, err
			}
			switch metadata.FailureReason(err) {
			case metadata.FailureRateLimited, metadata.FailureTokenRejected:
				return true, err
			}
			if ctx.Err() != nil {
				return true, nil
			}
			slog.Warn("bulk relink: author not changed", "author", author.Name, "authorId", author.ID, "error", err)
		}
		item.Reason = reason
		h.bulkRelinks.update(job, func(s *bulkRelinkStatus) { s.Review = append(s.Review, item) })
		return true, nil
	}

	candidates, exact, err := h.authorCandidatesOnProvider(ctx, author.Name, provider)
	if err != nil {
		return review(relinkReviewError, err)
	}
	for _, c := range candidates[:min(len(candidates), bulkRelinkMaxCandidates)] {
		row := bulkRelinkCandidate{ForeignID: c.ForeignID, Name: c.Name, Disambiguation: c.Disambiguation}
		if c.Statistics != nil {
			row.BookCount = c.Statistics.BookCount
		}
		item.Candidates = append(item.Candidates, row)
	}
	// A hand typed author is a placeholder too, but one typed in because no
	// provider knew it: a same name record is more likely someone else.
	manual := strings.HasPrefix(author.ForeignID, models.ManualForeignIDPrefix) || author.MetadataProvider == models.ManualMetadataProvider
	switch {
	case len(candidates) == 0:
		return review(relinkReviewNoMatch, nil)
	case exact == 0:
		return review(relinkReviewNoExact, nil)
	case exact > 1:
		return review(relinkReviewAmbiguous, nil)
	case manual || !canRelinkAuthorToUpstream(author):
		return review(relinkReviewConfirm, nil)
	}

	upstream, err := h.meta.GetAuthor(ctx, candidates[0].ForeignID)
	if err == nil && (upstream == nil || models.AuthorProviderFromForeignID(upstream.ForeignID) != provider) {
		err = errNoMetadataMatch
	}
	if err != nil {
		return review(relinkReviewError, err)
	}
	if ctx.Err() != nil {
		return true, nil
	}
	oldName := author.Name
	var refused *relinkConflict
	// A cancel arriving now must not leave the relink half written.
	switch err := h.applyAuthorRelink(context.WithoutCancel(ctx), author, upstream); {
	case errors.As(err, &refused):
		if refused.canonical != nil && auth.CheckOwnership(ctx, refused.canonical.OwnerUserID) {
			item.CanonicalAuthorID = refused.canonical.ID
		}
		return review(relinkReviewConflict, nil)
	case err != nil:
		return review(relinkReviewError, err)
	}
	h.bulkRelinks.update(job, func(s *bulkRelinkStatus) {
		s.Linked = append(s.Linked, bulkRelinkLinked{AuthorID: author.ID, Name: oldName, ForeignID: author.ForeignID})
	})
	return true, nil
}

// authorCandidatesOnProvider returns provider's records for name, those with
// the same normalised name first, and how many of those there are. It tries
// the same spellings as lookupUpstreamAuthorByName.
func (h *AuthorHandler) authorCandidatesOnProvider(ctx context.Context, name, provider string) ([]models.Author, int, error) {
	want := textutil.NormalizeAuthorName(name)
	var fallback []models.Author
	for _, query := range authorSearchQueries(name) {
		results, err := h.meta.SearchAuthorCandidatesFromProvider(ctx, provider, query)
		if err != nil {
			return nil, 0, err
		}
		var same, other []models.Author
		seen := map[string]bool{}
		for _, c := range results {
			if c.ForeignID == "" || seen[c.ForeignID] || models.AuthorProviderFromForeignID(c.ForeignID) != provider {
				continue
			}
			seen[c.ForeignID] = true
			if want != "" && textutil.NormalizeAuthorName(c.Name) == want {
				same = append(same, c)
			} else {
				other = append(other, c)
			}
		}
		if len(same) > 0 {
			return append(same, other...), len(same), nil
		}
		if len(fallback) == 0 {
			fallback = other
		}
	}
	return fallback, 0, nil
}
