package slskd

import (
	"context"
	"errors"
	"fmt"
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
	ID         string           `json:"id"`
	IsComplete bool             `json:"isComplete"`
	Responses  []SearchResponse `json:"responses"`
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
	defer func() { c.cleanup(path, !finished) }()

	interval := c.pollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	deadline := time.NewTimer(pollFor)
	defer deadline.Stop()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	// stopForPartial stops the search when the caller's deadline passed. A
	// caller's deadline is a budget, not a withdrawal: what peers already sent
	// is still read and returned.
	stopForPartial := func(ctx context.Context) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = c.do(cctx, http.MethodPut, path, 1<<10, nil)
	}
poll:
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				stopForPartial(ctx)
				finished = true
				break poll
			}
			return nil, ctx.Err()
		case <-deadline.C:
			// slskd never reported completion. Stop it and read what exists.
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = c.do(cctx, http.MethodPut, path, 1<<10, nil)
			cancel()
			finished = true // already cancelled just now
			break poll
		case <-tick.C:
			var st searchState
			if _, err := c.do(ctx, http.MethodGet, path, maxStateBytes, &st); err != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					stopForPartial(ctx)
					finished = true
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

	// The caller's context may be spent by now, so the final read has its own.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer rcancel()
	var final searchState
	if _, err := c.do(rctx, http.MethodGet, path+"?includeResponses=true", maxSearchBytes, &final); err != nil {
		return nil, fmt.Errorf("read slskd search responses: %w", err)
	}
	return capResponses(final.Responses), nil
}

// cleanup stops (optionally) and removes a search, best effort. It uses a short
// context detached from the caller's, because the caller's being cancelled is
// the usual reason to be here.
func (c *Client) cleanup(path string, stop bool) {
	cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if stop {
		_, _ = c.do(cctx, http.MethodPut, path, 1<<10, nil)
	}
	_, _ = c.do(cctx, http.MethodDelete, path, 1<<10, nil)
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
