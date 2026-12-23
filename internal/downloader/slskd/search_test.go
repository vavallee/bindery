package slskd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// searchFake is a slskd that serves the search endpoints.
type searchFake struct {
	mu         sync.Mutex
	posts      []searchRequest
	deletes    int
	cancels    int
	polls      int
	completeAt int    // poll count at which isComplete turns true; <0 never
	responses  string // JSON array for "responses"
	rawFinal   string // when set, the body of the includeResponses read
	postStatus int    // 0 means 200
	postDelay  time.Duration
	putStatus  int           // 0 means 204
	putDelay   time.Duration // slows the stop request
	getDelay   time.Duration // slows the state poll
	dropPost   bool          // close the connection after recording the POST
	order      []string

	active, maxActive atomic.Int32
}

func (f *searchFake) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v0/searches", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != testKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		n := f.active.Add(1)
		defer f.active.Add(-1)
		if n > f.maxActive.Load() {
			f.maxActive.Store(n)
		}
		if n > 1 {
			// What real slskd does with a second concurrent search.
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var req searchRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.posts = append(f.posts, req)
		f.mu.Unlock()
		time.Sleep(f.postDelay)
		if f.dropPost {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
			return
		}
		if f.postStatus != 0 {
			w.WriteHeader(f.postStatus)
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + req.ID + `","isComplete":false}`))
	})
	mux.HandleFunc("/api/v0/searches/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != testKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPut {
			time.Sleep(f.putDelay)
		}
		if r.Method == http.MethodGet && r.URL.Query().Get("includeResponses") != "true" {
			time.Sleep(f.getDelay)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method {
		case http.MethodDelete:
			f.order = append(f.order, "DELETE")
			f.deletes++
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPut:
			f.order = append(f.order, "PUT")
			f.cancels++
			if f.putStatus != 0 {
				w.WriteHeader(f.putStatus)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			if r.URL.Query().Get("includeResponses") == "true" {
				if f.rawFinal != "" {
					_, _ = w.Write([]byte(f.rawFinal))
					return
				}
				_, _ = w.Write([]byte(`{"isComplete":true,"responses":` + f.responses + `}`))
				return
			}
			f.polls++
			// A search that was stopped finishes, as it does on slskd.
			done := (f.completeAt >= 0 && f.polls >= f.completeAt) || f.cancels > 0
			_, _ = fmt.Fprintf(w, `{"isComplete":%t}`, done)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	return mux
}

func newSearchClient(t *testing.T, f *searchFake) *Client {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	c := New(u.Hostname(), port, testKey, "", false)
	c.pollInterval = 5 * time.Millisecond
	c.searchTimeout = 200 * time.Millisecond
	c.searchGrace = 100 * time.Millisecond
	return c
}

const oneResponse = `[{"username":"peer1","hasFreeUploadSlot":true,"queueLength":0,"uploadSpeed":1048576,
 "files":[{"filename":"Books\\Dune.epub","size":1000,"extension":"epub"}]}]`

func TestSearchSuccess(t *testing.T) {
	f := &searchFake{completeAt: 2, responses: oneResponse}
	c := newSearchClient(t, f)
	got, err := c.Search(context.Background(), "dune herbert")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Username != "peer1" || !got[0].HasFreeUploadSlot || got[0].UploadSpeed != 1048576 {
		t.Fatalf("responses = %+v", got)
	}
	if len(got[0].Files) != 1 || got[0].Files[0].Filename != `Books\Dune.epub` || got[0].Files[0].Size != 1000 {
		t.Fatalf("files = %+v", got[0].Files)
	}
	if f.deletes != 1 {
		t.Errorf("search deleted %d times, want 1", f.deletes)
	}
	if f.cancels != 0 {
		t.Errorf("a completed search was cancelled")
	}
	p := f.posts[0]
	if p.SearchText != "dune herbert" || p.SearchTimeout != 200 || p.ResponseLimit != maxResponses || p.FileLimit != maxFiles || p.ID == "" {
		t.Errorf("post body = %+v", p)
	}
}

func TestSearchEmptyResults(t *testing.T) {
	f := &searchFake{completeAt: 1, responses: `[]`}
	c := newSearchClient(t, f)
	got, err := c.Search(context.Background(), "nothing here")
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	if f.deletes != 1 {
		t.Errorf("empty search not deleted")
	}
}

func TestSearchEmptyTextRefused(t *testing.T) {
	f := &searchFake{completeAt: 1, responses: `[]`}
	c := newSearchClient(t, f)
	if _, err := c.Search(context.Background(), "   "); err == nil {
		t.Fatal("empty text accepted")
	}
	if len(f.posts) != 0 {
		t.Error("an empty search reached slskd")
	}
}

func TestSearchTimeoutCancelsAndReadsWhatExists(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: oneResponse}
	c := newSearchClient(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	got, err := c.Search(ctx, "slow search")
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < c.searchTimeout {
		t.Error("returned before the search timeout")
	}
	if len(got) != 1 {
		t.Fatalf("partial responses = %v", got)
	}
	if f.cancels != 1 || f.deletes != 1 {
		t.Errorf("cancels=%d deletes=%d, want 1 and 1", f.cancels, f.deletes)
	}
}

func TestSearchContextCancelStillDeletes(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: `[]`}
	c := newSearchClient(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	if _, err := c.Search(ctx, "cancelled"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	// DELETE alone leaves the search running in slskd for its whole timeout, so
	// a search that did not finish is cancelled (PUT) first, then removed.
	if got := strings.Join(f.order, ","); got != "PUT,DELETE" {
		t.Errorf("cleanup calls = %q, want PUT,DELETE", got)
	}
}

func TestSearchStateReadErrorCancelsThenDeletes(t *testing.T) {
	f := &searchFake{completeAt: -1}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Query().Get("includeResponses") == "" && strings.Count(r.URL.Path, "/") == 4 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		f.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	c := New(u.Hostname(), port, testKey, "", false)
	c.pollInterval = 5 * time.Millisecond
	if _, err := c.Search(context.Background(), "state error"); err == nil {
		t.Fatal("state error not reported")
	}
	if got := strings.Join(f.order, ","); got != "PUT,DELETE" {
		t.Errorf("cleanup calls = %q, want PUT,DELETE", got)
	}
}

func TestSearchCompletedIsDeletedWithoutCancel(t *testing.T) {
	f := &searchFake{completeAt: 1, responses: `[]`}
	c := newSearchClient(t, f)
	if _, err := c.Search(context.Background(), "done"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.order, ","); got != "DELETE" {
		t.Errorf("cleanup calls = %q, want DELETE only", got)
	}
}

func TestSearchPostLostOnTheWireIsStillCleanedUp(t *testing.T) {
	f := &searchFake{completeAt: 1, dropPost: true}
	c := newSearchClient(t, f)
	if _, err := c.Search(context.Background(), "lost post"); err == nil {
		t.Fatal("expected an error")
	}
	if got := strings.Join(f.order, ","); got != "PUT,DELETE" {
		t.Errorf("cleanup calls = %q, want PUT,DELETE for a search slskd may have started", got)
	}
}

func TestTruncateRunesKeepsRunesWhole(t *testing.T) {
	s := strings.Repeat("é", 150) // 2 bytes each
	got := truncateRunes(s, 201)
	if !utf8.ValidString(got) || len(got) > 201 || len(got) != 200 {
		t.Errorf("len %d valid %v", len(got), utf8.ValidString(got))
	}
	if truncateRunes("short", 200) != "short" {
		t.Error("short string changed")
	}
}

func TestSearchSerialisesConcurrentCallers(t *testing.T) {
	f := &searchFake{completeAt: 1, responses: oneResponse, postDelay: 20 * time.Millisecond}
	c := newSearchClient(t, f)
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.Search(context.Background(), "same time")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("a queued search failed: %v", err)
		}
	}
	if m := f.maxActive.Load(); m != 1 {
		t.Errorf("slskd saw %d concurrent POST /searches, want 1 (a second one is a 429)", m)
	}
	if len(f.posts) != 6 {
		t.Errorf("posts = %d, want 6", len(f.posts))
	}
}

func TestSearchBoundedWaitBehindAnotherSearch(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: `[]`}
	c := newSearchClient(t, f)
	c.searchWait = 50 * time.Millisecond
	c.searchTimeout = 2 * time.Second
	started := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		defer cancel()
		close(started)
		_, _ = c.Search(ctx, "long one")
	}()
	<-started
	time.Sleep(20 * time.Millisecond)
	if _, err := c.Search(context.Background(), "impatient"); !errors.Is(err, ErrSearchBusy) {
		t.Fatalf("err = %v, want ErrSearchBusy", err)
	}
}

func TestSearch429IsBusy(t *testing.T) {
	f := &searchFake{completeAt: 1, postStatus: http.StatusTooManyRequests}
	c := newSearchClient(t, f)
	if _, err := c.Search(context.Background(), "busy"); !errors.Is(err, ErrSearchBusy) {
		t.Fatalf("err = %v, want ErrSearchBusy", err)
	}
	if f.deletes != 0 {
		t.Error("deleted a search that never started")
	}
}

func TestSearchRefusedKey(t *testing.T) {
	f := &searchFake{completeAt: 1}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	c := New(u.Hostname(), port, "wrong-key", "", false)
	_, err := c.Search(context.Background(), "x y")
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want a 401 StatusError", err)
	}
	if strings.Contains(err.Error(), "wrong-key") {
		t.Error("the key leaked into the error")
	}
}

func TestSearchMalformedJSON(t *testing.T) {
	f := &searchFake{completeAt: 1, rawFinal: `<html>not slskd</html>`}
	c := newSearchClient(t, f)
	_, err := c.Search(context.Background(), "garbage")
	if err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatalf("err = %v", err)
	}
	if f.deletes != 1 {
		t.Error("search not deleted after a malformed answer")
	}
}

func TestSearchOversizedBody(t *testing.T) {
	big := `{"isComplete":true,"responses":[],"pad":"` + strings.Repeat("a", maxSearchBytes+10) + `"}`
	f := &searchFake{completeAt: 1, rawFinal: big}
	c := newSearchClient(t, f)
	_, err := c.Search(context.Background(), "huge")
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err = %v", err)
	}
	if f.deletes != 1 {
		t.Error("search not deleted after an oversized answer")
	}
}

func TestCapResponsesBoundsMemory(t *testing.T) {
	var in []SearchResponse
	for i := 0; i < maxResponses+50; i++ {
		files := make([]SearchFile, 100)
		for j := range files {
			files[j] = SearchFile{Filename: "a.epub", Size: 1}
		}
		in = append(in, SearchResponse{Username: "u" + strconv.Itoa(i), Files: files})
	}
	in = append(in, SearchResponse{Username: "", Files: []SearchFile{{Filename: "x"}}})
	out := capResponses(in)
	if len(out) > maxResponses {
		t.Errorf("kept %d responses, cap is %d", len(out), maxResponses)
	}
	total := 0
	for _, r := range out {
		total += len(r.Files)
	}
	if total > maxFiles {
		t.Errorf("kept %d files, cap is %d", total, maxFiles)
	}
	if got := capResponses([]SearchResponse{{Username: " ", Files: []SearchFile{{}}}, {Username: "u"}}); len(got) != 0 {
		t.Errorf("responses with no user or no files kept: %v", got)
	}
}

// #4519: a caller's deadline that falls while the search is running used to
// discard what peers had already sent.
func TestSearchCallerDeadlineKeepsPartialResultsAndDeletes(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: oneResponse}
	c := newSearchClient(t, f)
	c.searchTimeout = 10 * time.Second
	c.searchGrace = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	got, err := c.Search(ctx, "slow search")
	if err != nil {
		t.Fatalf("deadline discarded the search: %v", err)
	}
	if len(got) != 1 || got[0].Username != "peer1" {
		t.Fatalf("partial responses = %+v", got)
	}
	if f.cancels != 1 || f.deletes != 1 {
		t.Errorf("cancels=%d deletes=%d, want 1 and 1", f.cancels, f.deletes)
	}
}

func TestSearchCallerCancelIsStillAnError(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: oneResponse}
	c := newSearchClient(t, f)
	c.searchTimeout = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if _, err := c.Search(ctx, "abandoned"); err == nil {
		t.Fatal("a withdrawn search returned results")
	}
	if f.deletes != 1 {
		t.Errorf("deletes=%d, want 1", f.deletes)
	}
}

func TestSearchWithinStopsAtTheWaitWithPartialResults(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: oneResponse}
	c := newSearchClient(t, f)
	c.searchTimeout = 10 * time.Second
	c.searchGrace = 100 * time.Millisecond
	start := time.Now()
	got, err := c.SearchWithin(context.Background(), "slow search", 1500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 1400*time.Millisecond || d > 3*time.Second {
		t.Errorf("took %s, want about the 1.5 s wait", d)
	}
	if len(got) != 1 {
		t.Fatalf("partial responses = %v", got)
	}
	if f.cancels != 1 || f.deletes != 1 {
		t.Errorf("cancels=%d deletes=%d, want 1 and 1", f.cancels, f.deletes)
	}
	if p := f.posts[0]; p.SearchTimeout < 1300 || p.SearchTimeout > 1400 {
		t.Errorf("slskd was asked to collect %d ms, want about 1400 (the wait minus the grace)", p.SearchTimeout)
	}
}

func TestSearchWithinLongWaitKeepsSlskdDefaultCollectTime(t *testing.T) {
	f := &searchFake{completeAt: 1, responses: oneResponse}
	c := newSearchClient(t, f)
	c.searchTimeout = 0
	c.searchGrace = 0
	if _, err := c.SearchWithin(context.Background(), "dune", 45*time.Second); err != nil {
		t.Fatal(err)
	}
	if p := f.posts[0]; p.SearchTimeout != int(DefaultSearchTimeout/time.Millisecond) {
		t.Errorf("slskd asked to collect %d ms, want the 15 s default", p.SearchTimeout)
	}
}

func TestSearchWithinCountsQueueTimeAgainstTheWait(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: oneResponse}
	c := newSearchClient(t, f)
	c.searchSem <- struct{}{} // another search holds the slot
	start := time.Now()
	_, err := c.SearchWithin(context.Background(), "queued", 300*time.Millisecond)
	if !errors.Is(err, ErrSearchBusy) {
		t.Fatalf("err = %v, want ErrSearchBusy", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("queued for %s past a 300 ms wait", d)
	}
}

// A stop that fails must not be treated as done: the search is stopped again
// before it is deleted, and the failure is logged with the search id.
func TestSearchStopFailureIsRetriedLoggedAndStillDeleted(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	f := &searchFake{completeAt: -1, responses: oneResponse, putStatus: http.StatusInternalServerError}
	c := newSearchClient(t, f)
	c.searchTimeout = 10 * time.Second
	c.searchGrace = 100 * time.Millisecond
	got, err := c.SearchWithin(context.Background(), "stuck", 1200*time.Millisecond)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v, want the partial results", got, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cancels != 2 {
		t.Errorf("stop sent %d times, want 2 (the wait, then the cleanup retry)", f.cancels)
	}
	if f.deletes != 1 {
		t.Errorf("deletes=%d, want 1 even though the stop failed", f.deletes)
	}
	id := f.posts[0].ID
	out := buf.String()
	if !strings.Contains(out, "could not stop slskd search") || !strings.Contains(out, id) {
		t.Errorf("log does not report the failed stop with the search id: %q", out)
	}
	if strings.Contains(out, testKey) {
		t.Error("the API key reached the log")
	}
}

// Time spent queued behind another search is taken off the poll.
func TestSearchWithinPollEndsAtTheWaitMinusQueueTime(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: oneResponse}
	c := newSearchClient(t, f)
	c.searchTimeout = 10 * time.Second
	c.searchGrace = 100 * time.Millisecond
	c.searchSem <- struct{}{}
	go func() { time.Sleep(600 * time.Millisecond); <-c.searchSem }()
	start := time.Now()
	if _, err := c.SearchWithin(context.Background(), "queued", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	d := time.Since(start)
	if d < 1900*time.Millisecond || d > 2300*time.Millisecond {
		t.Errorf("took %s, want about 2 s in all, queueing included", d)
	}
	if p := f.posts[0].SearchTimeout; p < 1200 || p > 1400 {
		t.Errorf("slskd asked to collect %d ms, want about 1300 (wait minus queue minus grace)", p)
	}
}

// A wait shorter than grace plus the minimum collect time still asks slskd to
// collect for the minimum, never for zero.
func TestSearchWithinSmallWaitStillCollects(t *testing.T) {
	f := &searchFake{completeAt: 1, responses: oneResponse}
	c := newSearchClient(t, f)
	c.searchTimeout = 0
	c.searchGrace = 0
	if _, err := c.SearchWithin(context.Background(), "dune", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if p := f.posts[0].SearchTimeout; p != int(minCollect/time.Millisecond) {
		t.Errorf("slskd asked to collect %d ms, want %d", p, minCollect/time.Millisecond)
	}
}

// The work after the wait ends has its own budget: a stop that hangs cannot
// hold the search slot for the old 5 s plus 10 s plus 5 s.
func TestSearchPostWaitWorkIsBounded(t *testing.T) {
	oldS, oldR, oldC := postStopBudget, postReadBudget, cleanupBudget
	postStopBudget, postReadBudget, cleanupBudget = 100*time.Millisecond, 100*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { postStopBudget, postReadBudget, cleanupBudget = oldS, oldR, oldC })

	f := &searchFake{completeAt: -1, responses: oneResponse, putDelay: 1500 * time.Millisecond}
	c := newSearchClient(t, f)
	c.searchTimeout = 10 * time.Second
	c.searchGrace = 100 * time.Millisecond
	start := time.Now()
	_, _ = c.SearchWithin(context.Background(), "hung", 1200*time.Millisecond)
	if d := time.Since(start); d > 1200*time.Millisecond+PostWaitMargin()+500*time.Millisecond {
		t.Errorf("took %s, the work after the wait was not bounded", d)
	}
}

// The stop, the final read and the delete have separate budgets, so a stop that
// times out still leaves the partial results readable and the row deleted.
func TestSearchStopTimeoutStillReadsAndDeletes(t *testing.T) {
	oldS, oldR, oldC := postStopBudget, postReadBudget, cleanupBudget
	postStopBudget, postReadBudget, cleanupBudget = 100*time.Millisecond, 2*time.Second, 400*time.Millisecond
	t.Cleanup(func() { postStopBudget, postReadBudget, cleanupBudget = oldS, oldR, oldC })

	f := &searchFake{completeAt: -1, responses: oneResponse, putDelay: 300 * time.Millisecond}
	c := newSearchClient(t, f)
	c.searchTimeout = 10 * time.Second
	c.searchGrace = 100 * time.Millisecond
	got, err := c.SearchWithin(context.Background(), "slow stop", 1200*time.Millisecond)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v, want the partial results despite the stop timing out", got, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deletes != 1 {
		t.Errorf("deletes=%d, want 1: a slow stop must not leave the row undeleted", f.deletes)
	}
}

// A caller deadline that falls while the state is being read still stops the
// search and returns what exists.
func TestSearchCallerDeadlineDuringStateReadKeepsPartialResults(t *testing.T) {
	f := &searchFake{completeAt: -1, responses: oneResponse, getDelay: 800 * time.Millisecond}
	c := newSearchClient(t, f)
	c.searchTimeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	got, err := c.Search(ctx, "slow state")
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v, want the partial results", got, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cancels != 1 || f.deletes != 1 {
		t.Errorf("cancels=%d deletes=%d, want 1 and 1", f.cancels, f.deletes)
	}
}
