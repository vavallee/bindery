package slskd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Search limits. A search sends the wanted title to the Soulseek network and
// reads what peers answer, so every number here bounds either how long a user
// waits or how much memory a hostile peer population can make Bindery hold.
const (
	// DefaultSearchTimeout is how long slskd is asked to collect responses.
	DefaultSearchTimeout = 15 * time.Second
	// searchGrace is how long past the timeout Bindery waits for slskd to
	// report the search complete before it cancels and reads what exists.
	searchGrace = 5 * time.Second
	// DefaultSearchWait bounds how long a caller queues behind another search,
	// since slskd runs one at a time.
	DefaultSearchWait = 30 * time.Second
	// defaultPollInterval is how often the search state is read.
	defaultPollInterval = time.Second
	// minCollect is the least a bounded search asks slskd to collect for.
	minCollect = time.Second

	// maxResponses and maxFiles cap what is kept from one search, after the
	// same limits were asked of slskd.
	maxResponses = 100
	maxFiles     = 5000
	// maxSearchBytes caps the response body of the final read.
	maxSearchBytes = 16 << 20
	maxStateBytes  = 1 << 20
	maxSearchText  = 200
)

// Budgets for the work after the wait ends, vars so tests can shorten them.
// The stop and the final read each get their own context, so a stop that times
// out does not take the read with it. The final cleanup gives its retried stop
// and its delete half of cleanupBudget each, so a slow stop cannot leave the row
// undeleted. Their sum, PostWaitMargin, is the margin the search source keeps
// past its wait.
var (
	postStopBudget = 2 * time.Second
	postReadBudget = 3 * time.Second
	cleanupBudget  = 3 * time.Second
	// settleBudget is how long after a successful stop Bindery waits for slskd
	// to report the search complete, and for the responses to be attached to
	// it, before it reads whatever is there. See waitComplete and readSettled.
	settleBudget = 3 * time.Second
)

// PostWaitMargin is the most a search can take after its wait runs out: stopping
// it, waiting for it to settle, reading what peers sent, and the final stop and
// delete.
func PostWaitMargin() time.Duration {
	return postStopBudget + settleBudget + postReadBudget + cleanupBudget
}

// ErrSearchBusy is returned when slskd refuses a search because another one is
// already running (HTTP 429), or when a caller waited too long for its turn.
var ErrSearchBusy = errors.New("slskd is busy with another search, so this one was skipped")

// SearchFile is one file a peer offers.
type SearchFile struct {
	Filename  string `json:"filename"`
	Size      int64  `json:"size"`
	Extension string `json:"extension"`
	BitRate   *int   `json:"bitRate"`
	Length    *int   `json:"length"`
}

// SearchResponse is one peer's answer to a search.
type SearchResponse struct {
	Username          string       `json:"username"`
	HasFreeUploadSlot bool         `json:"hasFreeUploadSlot"`
	QueueLength       int          `json:"queueLength"`
	UploadSpeed       int64        `json:"uploadSpeed"`
	Files             []SearchFile `json:"files"`
}

type searchState struct {
	ID         string `json:"id"`
	IsComplete bool   `json:"isComplete"`
	// ResponseCount is slskd's own count of the responses the search received.
	// It is set before the responses themselves are attached to the record.
	ResponseCount int              `json:"responseCount"`
	Responses     []SearchResponse `json:"responses"`
}

type searchRequest struct {
	ID            string `json:"id"`
	SearchText    string `json:"searchText"`
	SearchTimeout int    `json:"searchTimeout"` // milliseconds
	ResponseLimit int    `json:"responseLimit"`
	FileLimit     int    `json:"fileLimit"`
}

// Search runs one Soulseek search and returns the peers' responses, capped.
// slskd allows one search at a time, so callers queue behind each other for up
// to DefaultSearchWait. The search is deleted from slskd afterwards so queries
// do not pile up in its database. Peer content is untrusted: nothing returned
// here is ever joined to a local path.
func (c *Client) Search(ctx context.Context, text string) ([]SearchResponse, error) {
	return c.SearchWithin(ctx, text, 0)
}

// SearchWithin is Search with a ceiling on the whole call. wait covers the
// queue behind another search and the search itself. When it runs out, the
// search is stopped on slskd and whatever peers had answered by then is
// returned, not discarded. slskd is asked to collect for at most
// DefaultSearchTimeout, or for less when wait leaves no room for that. A wait
// of zero or less keeps the old limits: the queue wait plus the search timeout
// and grace.
func (c *Client) SearchWithin(ctx context.Context, text string, wait time.Duration) ([]SearchResponse, error) {
	start := time.Now()
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("slskd search text is empty")
	}
	text = truncateRunes(text, maxSearchText)

	queueWait := c.searchWait
	if queueWait <= 0 {
		queueWait = DefaultSearchWait
	}
	if wait > 0 && wait < queueWait {
		queueWait = wait
	}
	timer := time.NewTimer(queueWait)
	defer timer.Stop()
	select {
	case c.searchSem <- struct{}{}:
		defer func() { <-c.searchSem }()
	case <-timer.C:
		return nil, ErrSearchBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	id, err := randomGUID()
	if err != nil {
		return nil, err
	}
	timeout := c.searchTimeout
	if timeout <= 0 {
		timeout = DefaultSearchTimeout
	}
	grace := c.searchGrace
	if grace <= 0 {
		grace = searchGrace
	}
	pollFor := timeout + grace
	if wait > 0 {
		// The caller's ceiling counts from the start of the call, so time
		// spent queued is already used up.
		pollFor = wait - time.Since(start)
		if pollFor < grace+minCollect {
			pollFor = grace + minCollect
		}
		if timeout+grace > pollFor {
			timeout = pollFor - grace
		}
	}
	status, err := c.doBody(ctx, http.MethodPost, "/api/v0/searches", searchRequest{
		ID:            id,
		SearchText:    text,
		SearchTimeout: int(timeout / time.Millisecond),
		ResponseLimit: maxResponses,
		FileLimit:     maxFiles,
	}, maxStateBytes, &searchState{})
	path := "/api/v0/searches/" + url.PathEscape(id)
	if status == http.StatusTooManyRequests {
		return nil, ErrSearchBusy
	}
	if err != nil {
		// Bindery picked the id, so a request that failed on the wire (no
		// status: a timeout, a reset after slskd already accepted it) can still
		// be stopped and removed. An answered error means slskd refused it and
		// there is nothing to clean up.
		var se *StatusError
		if !errors.As(err, &se) {
			c.cleanup(path, true)
		}
		return nil, fmt.Errorf("start slskd search: %w", err)
	}
	// Whatever happens next, remove the search. DELETE only removes the row:
	// slskd's DeleteAsync does not stop a running search (PUT does), so a
	// search that did not finish is cancelled first, or it keeps running for
	// its whole timeout after Bindery has gone.
	finished := false
	stopSent := false
	defer func() { c.cleanup(path, !finished) }()

	interval := c.pollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	deadline := time.NewTimer(pollFor)
	defer deadline.Stop()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	// Everything after the poll ends runs on contexts detached from the
	// caller's, which may be spent, and each step has its own budget.
	// stopForPartial stops the search so the read that follows sees a settled
	// result. If the stop fails the search is not marked finished, so the
	// deferred cleanup tries the stop again before it deletes: DELETE alone
	// does not stop a running search on slskd.
	stopForPartial := func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postStopBudget)
		defer cancel()
		if _, err := c.do(sctx, http.MethodPut, path, 1<<10, nil); err != nil {
			slog.Warn("could not stop slskd search, will retry before deleting it", "searchId", id, "error", err)
			return
		}
		finished = true
		stopSent = true
	}
poll:
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				stopForPartial()
				break poll
			}
			return nil, ctx.Err()
		case <-deadline.C:
			// slskd never reported completion. Stop it and read what exists.
			stopForPartial()
			break poll
		case <-tick.C:
			var st searchState
			if _, err := c.do(ctx, http.MethodGet, path, maxStateBytes, &st); err != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					stopForPartial()
					break poll
				}
				return nil, fmt.Errorf("read slskd search state: %w", err)
			}
			if st.IsComplete {
				finished = true
				break poll
			}
		}
	}

	// slskd's PUT only signals the cancel; the search finishes a moment later.
	// Give it a bounded time to say so before the read.
	settleBy := time.Now().Add(settleBudget)
	if stopSent {
		wctx, wcancel := context.WithDeadline(context.WithoutCancel(ctx), settleBy)
		c.waitComplete(wctx, path, interval)
		wcancel()
	}

	// The caller's context may be spent by now, so the final read has its own.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), postReadBudget)
	defer rcancel()
	final, err := c.readSettled(rctx, path, interval, settleBy)
	if err != nil {
		return nil, fmt.Errorf("read slskd search responses: %w", err)
	}
	return capResponses(final.Responses), nil
}

// cleanup stops (optionally) and removes a search, best effort. It uses a short
// context detached from the caller's, because the caller's being cancelled is
// the usual reason to be here.
func (c *Client) cleanup(path string, stop bool) {
	if stop {
		sctx, cancel := context.WithTimeout(context.Background(), cleanupBudget/2)
		_, _ = c.do(sctx, http.MethodPut, path, 1<<10, nil)
		cancel()
	}
	dctx, cancel := context.WithTimeout(context.Background(), cleanupBudget/2)
	defer cancel()
	_, _ = c.do(dctx, http.MethodDelete, path, 1<<10, nil)
}

// truncateRunes cuts s to at most n bytes without splitting a rune.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// capResponses enforces maxResponses and maxFiles and drops responses with no
// username or no files.
func capResponses(in []SearchResponse) []SearchResponse {
	out := make([]SearchResponse, 0, min(len(in), maxResponses))
	files := 0
	for _, r := range in {
		if len(out) >= maxResponses || files >= maxFiles {
			break
		}
		if strings.TrimSpace(r.Username) == "" || len(r.Files) == 0 {
			continue
		}
		if room := maxFiles - files; len(r.Files) > room {
			r.Files = r.Files[:room]
		}
		files += len(r.Files)
		out = append(out, r)
	}
	return out
}
