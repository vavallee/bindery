package slskd

import (
	"context"
	"net/http"
	"time"
)

// maxSettleInterval caps the gap between reads while waiting for a stopped
// search, so the default one second poll interval still gets several looks
// inside settleBudget.
const maxSettleInterval = 500 * time.Millisecond

func settleInterval(poll time.Duration) time.Duration {
	if poll > maxSettleInterval {
		return maxSettleInterval
	}
	return poll
}

// waitComplete polls the search's state, without its responses, until slskd
// reports isComplete or ctx ends, and says which. slskd's PUT /searches/{id}
// only signals the cancel (SearchService.TryCancel); the search task then
// finishes on its own and the record is finalised, so a read right after the
// stop can see a search that is still running. A false result is not an
// error: the caller reads once anyway and uses whatever is there.
func (c *Client) waitComplete(ctx context.Context, path string, poll time.Duration) bool {
	tick := time.NewTicker(settleInterval(poll))
	defer tick.Stop()
	for {
		var st searchState
		if _, err := c.do(ctx, http.MethodGet, path, maxStateBytes, &st); err != nil {
			return false
		}
		if st.IsComplete {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

// readSettled reads the search with its responses. slskd persists the
// Completed state before it attaches the responses to the record
// (SearchService.StartAsync runs the stateChanged callback, then sets
// search.Responses and updates once more), so a record can say it is complete
// with a response count above zero and no responses yet. In that case the read
// is repeated until the responses show up or settleBy passes. If a repeat
// fails, the earlier read is returned.
func (c *Client) readSettled(ctx context.Context, path string, poll time.Duration, settleBy time.Time) (searchState, error) {
	step := settleInterval(poll)
	var last searchState
	for first := true; ; first = false {
		var st searchState
		if _, err := c.do(ctx, http.MethodGet, path+"?includeResponses=true", maxSearchBytes, &st); err != nil {
			if first {
				return st, err
			}
			return last, nil
		}
		last = st
		if len(st.Responses) > 0 || st.ResponseCount == 0 || !time.Now().Add(step).Before(settleBy) {
			return st, nil
		}
		select {
		case <-ctx.Done():
			return last, nil
		case <-time.After(step):
		}
	}
}
