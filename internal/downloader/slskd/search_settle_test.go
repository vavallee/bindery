package slskd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// settleFake is a slskd whose stopped search settles after a delay, the way the
// slskd source reads: PUT only signals the cancel, the record is marked
// Completed first and the responses are attached to it afterwards.
type settleFake struct {
	mu            sync.Mutex
	putAt         time.Time
	completeAfter time.Duration // after the PUT; <0 never
	attachAfter   time.Duration // after the PUT; <0 never
	countEarly    bool          // report responseCount before the responses are attached
	putStatus     int
	stateDelay    time.Duration // slows the state read without responses
	statePolls    int
	reads         int
	deletes       int
}

func (f *settleFake) since() (time.Duration, bool) {
	if f.putAt.IsZero() {
		return 0, false
	}
	return time.Since(f.putAt), true
}

func (f *settleFake) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v0/searches", func(w http.ResponseWriter, r *http.Request) {
		var req searchRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, _ = w.Write([]byte(`{"id":"` + req.ID + `","isComplete":false}`))
	})
	mux.HandleFunc("/api/v0/searches/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Query().Get("includeResponses") != "true" {
			f.mu.Lock()
			stopped := !f.putAt.IsZero()
			f.mu.Unlock()
			if stopped {
				time.Sleep(f.stateDelay)
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			if f.putStatus != 0 {
				w.WriteHeader(f.putStatus)
				return
			}
			if f.putAt.IsZero() {
				f.putAt = time.Now()
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete:
			f.deletes++
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			el, stopped := f.since()
			complete := stopped && f.completeAfter >= 0 && el >= f.completeAfter
			attached := stopped && f.attachAfter >= 0 && el >= f.attachAfter
			if r.URL.Query().Get("includeResponses") != "true" {
				f.statePolls++
				_, _ = fmt.Fprintf(w, `{"isComplete":%t}`, complete)
				return
			}
			f.reads++
			count, resp := 0, "[]"
			if attached {
				count, resp = 1, oneResponse
			} else if f.countEarly {
				count = 1
			}
			_, _ = fmt.Fprintf(w, `{"isComplete":%t,"responseCount":%d,"responses":%s}`, complete, count, resp)
		}
	})
	return mux
}

func newSettleClient(t *testing.T, f *settleFake) *Client {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	c := New(u.Hostname(), port, testKey, "", false)
	c.pollInterval = 10 * time.Millisecond
	// slskd is asked to stop after 100ms and Bindery stops it 50ms later.
	c.searchTimeout = 100 * time.Millisecond
	c.searchGrace = 50 * time.Millisecond
	return c
}

func shortSettle(t *testing.T, d time.Duration) {
	t.Helper()
	old := settleBudget
	settleBudget = d
	t.Cleanup(func() { settleBudget = old })
}

// A stopped search that only reports complete, with its responses, a while
// after the PUT is read after it settles. The count is not yet known, so only
// the wait for isComplete protects this read.
func TestSearchStoppedWaitsForCompletionBeforeReading(t *testing.T) {
	shortSettle(t, time.Second)
	f := &settleFake{completeAfter: 250 * time.Millisecond, attachAfter: 250 * time.Millisecond}
	c := newSettleClient(t, f)
	got, err := c.Search(context.Background(), "late")
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v, want the response that arrived after the stop", got, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deletes != 1 {
		t.Errorf("deletes=%d, want 1", f.deletes)
	}
}

// slskd persists Completed before it attaches the responses, so a record can be
// complete, count a response, and still hold none.
func TestSearchReadsAgainWhenCompleteButResponsesNotAttachedYet(t *testing.T) {
	shortSettle(t, time.Second)
	f := &settleFake{completeAfter: 0, attachAfter: 300 * time.Millisecond, countEarly: true}
	c := newSettleClient(t, f)
	got, err := c.Search(context.Background(), "attach late")
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v, want the late attached response", got, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads < 2 {
		t.Errorf("reads=%d, want a second read after the first came back empty", f.reads)
	}
}

// A slskd that never reports completion costs the grace and no more, and the
// read still happens.
func TestSearchStoppedNeverCompletesEndsAfterTheGrace(t *testing.T) {
	shortSettle(t, 300*time.Millisecond)
	f := &settleFake{completeAfter: -1, attachAfter: -1}
	c := newSettleClient(t, f)
	start := time.Now()
	got, err := c.Search(context.Background(), "never")
	d := time.Since(start)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v, want no responses and no error", got, err)
	}
	if want := c.searchTimeout + c.searchGrace + settleBudget; d < want-20*time.Millisecond {
		t.Errorf("took %s, want at least %s: the grace was not used", d, want)
	}
	if d > c.searchTimeout+c.searchGrace+settleBudget+time.Second {
		t.Errorf("took %s, the grace was not bounded", d)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads != 1 || f.deletes != 1 {
		t.Errorf("reads=%d deletes=%d, want one read and one delete", f.reads, f.deletes)
	}
}

// A search that is already settled when the stop lands is not made to wait.
func TestSearchStoppedAlreadySettledReturnsAtOnce(t *testing.T) {
	shortSettle(t, 2*time.Second)
	f := &settleFake{completeAfter: 0, attachAfter: 0}
	c := newSettleClient(t, f)
	start := time.Now()
	got, err := c.Search(context.Background(), "early")
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	if d := time.Since(start); d > c.searchTimeout+c.searchGrace+time.Second {
		t.Errorf("took %s, a settled search must not use the grace", d)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads != 1 {
		t.Errorf("reads=%d, want 1", f.reads)
	}
}

// When the stop itself failed there is nothing to wait for: the search is read
// once and the deferred cleanup retries the stop.
func TestSearchStopFailureSkipsTheSettleWait(t *testing.T) {
	shortSettle(t, 2*time.Second)
	f := &settleFake{completeAfter: -1, attachAfter: -1, putStatus: http.StatusInternalServerError}
	c := newSettleClient(t, f)
	start := time.Now()
	if _, err := c.Search(context.Background(), "stop fails"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > c.searchTimeout+c.searchGrace+time.Second {
		t.Errorf("took %s, a failed stop must not wait for the search to settle", d)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statePolls > 20 {
		t.Errorf("statePolls=%d, the settle poll ran although the stop failed", f.statePolls)
	}
}

// A caller deadline that expires is the normal slow search path: the settle wait
// runs on a detached context, so the late response is still found.
func TestSearchCallerDeadlineStillSettlesBeforeReading(t *testing.T) {
	shortSettle(t, time.Second)
	f := &settleFake{completeAfter: 200 * time.Millisecond, attachAfter: 200 * time.Millisecond}
	c := newSettleClient(t, f)
	c.searchTimeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	got, err := c.Search(ctx, "caller deadline")
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v, want the late response", got, err)
	}
}

// A caller that cancels outright gets its error and no settle wait.
func TestSearchCallerCancelDoesNotSettle(t *testing.T) {
	shortSettle(t, 2*time.Second)
	f := &settleFake{completeAfter: -1, attachAfter: -1}
	c := newSettleClient(t, f)
	c.searchTimeout = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(60*time.Millisecond, cancel)
	start := time.Now()
	if _, err := c.Search(ctx, "cancelled"); err == nil {
		t.Fatal("want the cancel as an error")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %s, a cancelled search must not wait", d)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deletes != 1 {
		t.Errorf("deletes=%d, want 1", f.deletes)
	}
}

// A slskd that answers the state read only very slowly still ends within the
// wait plus PostWaitMargin, and nothing keeps running afterwards.
func TestSearchSettleKeepsToThePostWaitMargin(t *testing.T) {
	oldS, oldR, oldC := postStopBudget, postReadBudget, cleanupBudget
	postStopBudget, postReadBudget, cleanupBudget = 100*time.Millisecond, 100*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { postStopBudget, postReadBudget, cleanupBudget = oldS, oldR, oldC })
	shortSettle(t, 200*time.Millisecond)

	f := &settleFake{completeAfter: -1, attachAfter: -1, stateDelay: 2 * time.Second}
	c := newSettleClient(t, f)
	c.searchTimeout = 10 * time.Second
	c.searchGrace = 100 * time.Millisecond
	start := time.Now()
	_, _ = c.SearchWithin(context.Background(), "hung", 600*time.Millisecond)
	if d := time.Since(start); d > 600*time.Millisecond+PostWaitMargin()+300*time.Millisecond {
		t.Errorf("took %s, want at most the wait plus PostWaitMargin %s", d, PostWaitMargin())
	}
	// Connection goroutines of the test server and client stay up for a while
	// by design, so look for the settle code's own frames instead of a count.
	leaked := func() bool {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		return strings.Contains(stacks, "slskd.(*Client).waitComplete") || strings.Contains(stacks, "slskd.(*Client).readSettled")
	}
	deadline := time.Now().Add(5 * time.Second)
	for leaked() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if leaked() {
		t.Error("a settle goroutine is still running after SearchWithin returned")
	}
}
