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
// name record on OpenLibrary or Hardcover, from a search that was not cut off.
// Everything else, including every author already linked to a real provider
// record, is listed with its candidates and resolved one at a time through
// POST /author/{id}/relink-upstream.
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
	// bulkRelinkSearchCap is the page size of the OpenLibrary and Hardcover
	// author searches. A full page may have left namesakes behind.
	bulkRelinkSearchCap = 20
)

// bulkRelinkProviders are the providers an author can be moved to. DNB is not
// one: the ids its author search returns are book record numbers, which its
// GetAuthor refuses.
var bulkRelinkProviders = []string{"openlibrary", "hardcover", "nb", "bnf", "bne"}

// bulkRelinkAutoProviders may be linked without a person confirming. The NB,
// BnF and BNE searches read one page and do not say when namesakes were left out,
// so "exactly one" cannot be trusted there.
var bulkRelinkAutoProviders = []string{"openlibrary", "hardcover"}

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
	// MoreCandidates: the provider has records that Candidates leaves out.
	MoreCandidates bool `json:"moreCandidates,omitempty"`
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
	// Providers are those this install can move authors to now. OtherRunning
	// tells an admin that another user's job is running, without its names.
	// Both are filled by BulkRelinkStatus only.
	Providers    []string `json:"providers,omitempty"`
	OtherRunning bool     `json:"otherRunning,omitempty"`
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

// availableBulkRelinkProviders are the bulkRelinkProviders that are wired up:
// a disabled or unchosen provider is not registered, and Hardcover is
// registered without a token but cannot answer.
func (h *AuthorHandler) availableBulkRelinkProviders(ctx context.Context) []string {
	if h.meta == nil {
		return nil
	}
	wired := h.meta.ProviderNames()
	var out []string
	for _, p := range bulkRelinkProviders {
		if !slices.Contains(wired, p) || (p == "hardcover" && h.settings != nil && GetHardcoverAPIToken(ctx, h.settings) == "") {
			continue
		}
		out = append(out, p)
	}
	return out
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
	if h.meta == nil {
		writeJSON(w, http.StatusFailedDependency, map[string]string{"error": errNoMetadataAggregator.Error()})
		return
	}
	if available := h.availableBulkRelinkProviders(r.Context()); !slices.Contains(available, req.Provider) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "provider must be one of those set up here: " + strings.Join(available, ", ")})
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
	// Scope 0 is an admin, or everyone when tenancy is off (one shared job).
	for other, job := range j.byScope {
		status.OtherRunning = status.OtherRunning || (scope == 0 && other != 0 && job.status.Status == bulkRelinkRunning)
	}
	j.mu.Unlock()
	status.Providers = h.availableBulkRelinkProviders(r.Context())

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
// running job, keeping what it found, or dismisses a finished one. With
// ?other=true an admin instead stops whichever job is running, since one
// user's run holds up everyone else's.
func (h *AuthorHandler) CancelBulkRelink(w http.ResponseWriter, r *http.Request) {
	scope := auth.ListScopeUserID(r.Context())
	j := &h.bulkRelinks
	j.mu.Lock()
	defer j.mu.Unlock()
	if r.URL.Query().Get("other") == "true" {
		if scope != 0 {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "only an admin can cancel another user's run"})
			return
		}
		for _, job := range j.byScope {
			job.cancel()
		}
	} else if job := j.byScope[scope]; job != nil {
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

	candidates, exact, truncated, err := h.authorCandidatesOnProvider(ctx, author.Name, provider)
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
	item.MoreCandidates = truncated || len(candidates) > bulkRelinkMaxCandidates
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
	case manual || !canRelinkAuthorToUpstream(author) || truncated || !slices.Contains(bulkRelinkAutoProviders, provider):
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
// the same normalised name first, and how many of those there are. truncated
// reports that a search came back full, so there may be more. It tries the
// same spellings as lookupUpstreamAuthorByName.
func (h *AuthorHandler) authorCandidatesOnProvider(ctx context.Context, name, provider string) (candidates []models.Author, exact int, truncated bool, err error) {
	want := textutil.NormalizeAuthorName(name)
	for _, query := range authorSearchQueries(name) {
		results, err := h.meta.SearchAuthorCandidatesFromProvider(ctx, provider, query)
		if err != nil {
			return nil, 0, false, err
		}
		truncated = truncated || len(results) >= bulkRelinkSearchCap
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
			return append(same, other...), len(same), truncated, nil
		}
		if len(candidates) == 0 {
			candidates = other
		}
	}
	return candidates, 0, truncated, nil
}
