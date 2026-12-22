package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metrics/metricstest"
	"github.com/vavallee/bindery/internal/models"
)

// The tests in this file cover #4604: an interactive search can be split in two
// with ?sources=defer (the indexers, no Soulseek) and ?sources=only (Soulseek
// alone), so the indexer results do not wait for slskd. Without the parameter
// nothing changes.

type splitBody struct {
	Results        []map[string]any `json:"results"`
	SourcesPending *bool            `json:"sourcesPending"`
	Debug          map[string]any   `json:"debug"`
}

func decodeSplit(t *testing.T, rec *httptest.ResponseRecorder) splitBody {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var b splitBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return b
}

func queryAt(h *IndexerHandler, url string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.SearchQuery(rec, httptest.NewRequest(http.MethodGet, url, nil))
	return rec
}

// With the split on, the first phase never reaches slskd and says there is more.
func TestSearchQuery_DeferDoesNotAskSlskdAndReportsPending(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	b := decodeSplit(t, queryAt(h, "/indexer/search?q=dune+herbert&sources=defer"))
	if len(b.Results) != 0 {
		t.Errorf("first phase returned %d results, want only indexer results (none configured)", len(b.Results))
	}
	if b.SourcesPending == nil || !*b.SourcesPending {
		t.Errorf("sourcesPending = %v, want true", b.SourcesPending)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("slskd received %d requests during the first phase", n)
	}
}

// The second phase returns the Soulseek results in the same shape and carries no
// pending flag.
func TestSearchQuery_OnlyReturnsSoulseekResults(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	rec := queryAt(h, "/indexer/search?q=dune+herbert&sources=only")
	b := decodeSplit(t, rec)
	if len(b.Results) != 1 || b.Results[0]["protocol"] != "soulseek" {
		t.Fatalf("results = %v, want the one Soulseek result", b.Results)
	}
	if b.SourcesPending != nil {
		t.Errorf("sourcesPending present on the second phase: %s", rec.Body.String())
	}
	if _, ok := h.searchResults.lookup(b.Results[0]["guid"].(string)); !ok {
		t.Error("the Soulseek result is not in the search registry, so it cannot be grabbed")
	}
}

// No slskd client: nothing is pending and the client skips the second request.
func TestSearchQuery_DeferWithoutSlskdIsNotPending(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, false, &requests)
	b := decodeSplit(t, queryAt(h, "/indexer/search?q=dune&sources=defer"))
	if b.SourcesPending == nil || *b.SourcesPending {
		t.Errorf("sourcesPending = %v, want false", b.SourcesPending)
	}
}

// A client that does not opt in gets the bare array with the Soulseek results in
// it, as before.
func TestSearchQuery_WithoutOptInStaysABareArrayWithSoulseekResults(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	rec := queryAt(h, "/indexer/search?q=dune+herbert")
	if !strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "[") {
		t.Fatalf("body is not an array: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"protocol":"soulseek"`) {
		t.Errorf("the Soulseek result is missing: %s", rec.Body.String())
	}
}

func TestSearchQuery_UnknownSourcesModeIsRejected(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	if rec := queryAt(h, "/indexer/search?q=dune&sources=later"); rec.Code != http.StatusBadRequest {
		t.Errorf("status %d, want 400", rec.Code)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("slskd received %d requests for a rejected search", n)
	}
}

// A slskd that never answers: its search is cancelled with the request, so
// leaving the page does not leave the second phase running.
func TestSearchQuery_OnlyEndsWhenTheRequestIsCancelled(t *testing.T) {
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	h := hangingSlskdHandler(t, hang)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/indexer/search?q=dune&sources=only", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		h.SearchQuery(httptest.NewRecorder(), req)
		close(done)
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the second phase kept running after its request was cancelled")
	}
}

// The first phase of a slow slskd returns at once.
func TestSearchQuery_DeferIsNotHeldBySlowSlskd(t *testing.T) {
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	h := hangingSlskdHandler(t, hang)
	start := time.Now()
	b := decodeSplit(t, queryAt(h, "/indexer/search?q=dune&sources=defer"))
	if time.Since(start) > 3*time.Second {
		t.Errorf("first phase took %s with a hung slskd", time.Since(start))
	}
	if b.SourcesPending == nil || !*b.SourcesPending {
		t.Error("sourcesPending not set")
	}
}

func hangingSlskdHandler(t *testing.T, hang chan struct{}) *IndexerHandler {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v0/searches", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"x","isComplete":false}`))
	})
	mux.HandleFunc("/api/v0/searches/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	host, port := testServerHostPort(t, srv.URL)
	clients := db.NewDownloadClientRepo(database)
	if err := clients.Create(t.Context(), &models.DownloadClient{
		Name: "slow slskd", Type: "slskd", Host: host, Port: port, APIKey: "k",
		Enabled: true, EnabledForBooks: true, EnabledForAudiobooks: true,
	}); err != nil {
		t.Fatal(err)
	}
	return NewIndexerHandler(db.NewIndexerRepo(database), db.NewBookRepo(database), db.NewAuthorRepo(database),
		db.NewMetadataProfileRepo(database), indexer.NewSearcher(), db.NewSettingsRepo(database), db.NewBlocklistRepo(database)).
		WithDownloadClients(clients).WithSearchResults(NewSearchResultRegistry())
}

// splitBook adds a book to h's database and returns its id. The title decides
// whether the fake slskd's "Frank Herbert - Dune" folder is relevant.
func splitBook(t *testing.T, h *IndexerHandler, title, author string) int64 {
	t.Helper()
	ctx := context.Background()
	a := &models.Author{ForeignID: "OLA" + author, Name: author, SortName: author, MetadataProvider: "openlibrary", Monitored: true}
	if err := h.authors.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := &models.Book{Title: title, ForeignID: "OLB" + title, AuthorID: a.ID, MediaType: models.MediaTypeEbook, Monitored: true}
	if err := h.books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	return b.ID
}

func bookSearchAt(h *IndexerHandler, id int64, query string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := withURLParam(httptest.NewRequest(http.MethodPost, "/book/"+strconv.FormatInt(id, 10)+"/search"+query, nil),
		"id", strconv.FormatInt(id, 10))
	h.SearchBook(rec, req)
	return rec
}

// The two phases together hold what one request without the parameter returns,
// and the Soulseek result goes through the same filters and the registry.
func TestSearchBook_SplitPhasesCoverTheFullSearch(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	id := splitBook(t, h, "Dune", "Frank Herbert")

	full := decodeSplit(t, bookSearchAt(h, id, ""))
	if len(full.Results) != 1 || full.Results[0]["protocol"] != "soulseek" {
		t.Fatalf("full search = %v, want the Soulseek result", full.Results)
	}
	if full.SourcesPending != nil {
		t.Error("sourcesPending present without the opt in")
	}
	requests.Store(0)

	first := decodeSplit(t, bookSearchAt(h, id, "?sources=defer"))
	if len(first.Results) != 0 || first.SourcesPending == nil || !*first.SourcesPending {
		t.Fatalf("first phase = %+v", first)
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("slskd got %d requests in the first phase", n)
	}
	second := decodeSplit(t, bookSearchAt(h, id, "?sources=only"))
	if len(second.Results) != 1 || second.Results[0]["guid"] != full.Results[0]["guid"] {
		t.Fatalf("second phase = %v, want the result the full search returned", second.Results)
	}
	if _, ok := h.searchResults.lookup(second.Results[0]["guid"].(string)); !ok {
		t.Error("the second phase result is not grabbable")
	}
}

// A Soulseek result the relevance filter drops is counted once across the two
// phases, and lands in the filtered section of the second one.
func TestSearchBook_SplitCountsSourceDropsOnce(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	id := splitBook(t, h, "Quantum Gardening", "Ada Smith")

	total := func() float64 {
		var sum float64
		for _, reason := range []string{"keywords_mismatch", "words_between", "different_author", "other", "another_title", "main_title_only"} {
			sum += metricstest.Value(t, "bindery_search_releases_dropped_total", map[string]string{"stage": "relevance", "reason": reason})
		}
		return sum
	}
	before := total()
	decodeSplit(t, bookSearchAt(h, id, "?sources=defer"))
	if got := total() - before; got != 0 {
		t.Fatalf("the first phase counted %v drops, it had no releases", got)
	}
	rec := bookSearchAt(h, id, "?sources=only")
	var out struct {
		Results       []any `json:"results"`
		Filtered      []any `json:"filtered"`
		FilteredTotal int   `json:"filteredTotal"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 0 || out.FilteredTotal != 1 {
		t.Fatalf("results %d, filteredTotal %d, want the folder in filtered: %s", len(out.Results), out.FilteredTotal, rec.Body.String())
	}
	if got := total() - before; got != 1 {
		t.Errorf("relevance drops moved by %v across both phases, want 1", got)
	}
}

// The second phase has no indexer rows, so it must not replace the debug record
// the first phase left for the panel.
func TestSearchBook_OnlyPhaseKeepsTheFirstPhasesDebugRecord(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	id := splitBook(t, h, "Dune", "Frank Herbert")
	decodeSplit(t, bookSearchAt(h, id, "?sources=defer"))
	decodeSplit(t, bookSearchAt(h, id, "?sources=only"))
	rec := httptest.NewRecorder()
	h.LastSearchDebug(rec, httptest.NewRequest(http.MethodGet, "/search/last-debug", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"sources"`) {
		t.Errorf("the second phase's debug replaced the first phase's: %s", rec.Body.String())
	}
}

// indexerAwareSearcher stands in for the indexers: a call that is given at
// least one indexer returns one canned usenet release and is counted, a call
// with none goes to the real searcher, which asks the Soulseek sources.
type indexerAwareSearcher struct {
	*indexer.Searcher
	indexerCalls atomic.Int32
}

func (s *indexerAwareSearcher) SearchBookWithDebug(ctx context.Context, idxs []models.Indexer, c indexer.MatchCriteria) ([]newznab.SearchResult, *indexer.SearchDebug) {
	if len(idxs) > 0 {
		s.indexerCalls.Add(1)
		return []newznab.SearchResult{{GUID: "usenet-1", Title: "Frank Herbert - Dune epub", Protocol: "usenet", NZBURL: "https://x/1"}}, &indexer.SearchDebug{Filters: []indexer.FilterDebug{}}
	}
	return s.Searcher.SearchBookWithDebug(ctx, idxs, c)
}

func (s *indexerAwareSearcher) SearchQuery(ctx context.Context, idxs []models.Indexer, q string) []newznab.SearchResult {
	if len(idxs) > 0 {
		s.indexerCalls.Add(1)
		return []newznab.SearchResult{{GUID: "usenet-1", Title: "Frank Herbert - Dune epub", Protocol: "usenet", NZBURL: "https://x/1"}}
	}
	return s.Searcher.SearchQuery(ctx, idxs, q)
}

// withFakeIndexer gives h one enabled indexer and the searcher above.
func withFakeIndexer(t *testing.T, h *IndexerHandler) *indexerAwareSearcher {
	t.Helper()
	s := &indexerAwareSearcher{Searcher: indexer.NewSearcher()}
	h.searcher = s
	if err := h.indexers.Create(context.Background(), &models.Indexer{Name: "ix", Type: "newznab", URL: "https://ix.example", Enabled: true, SupportsSearch: true}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSearchQuery_SplitPhasesAskIndexersAndSourcesSeparately(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	s := withFakeIndexer(t, h)

	first := decodeSplit(t, queryAt(h, "/indexer/search?q=dune+herbert&sources=defer"))
	if len(first.Results) != 1 || first.Results[0]["guid"] != "usenet-1" || first.SourcesPending == nil || !*first.SourcesPending {
		t.Fatalf("first phase = %+v, want the indexer row and sourcesPending", first)
	}
	if requests.Load() != 0 {
		t.Errorf("slskd got %d requests in the first phase", requests.Load())
	}
	calls := s.indexerCalls.Load()
	second := decodeSplit(t, queryAt(h, "/indexer/search?q=dune+herbert&sources=only"))
	if s.indexerCalls.Load() != calls {
		t.Error("the second phase asked the indexers again")
	}
	if len(second.Results) != 1 || second.Results[0]["protocol"] != "soulseek" {
		t.Errorf("second phase = %v, want the Soulseek row alone", second.Results)
	}
	if second.SourcesPending != nil {
		t.Error("the second phase carries sourcesPending")
	}
}

func TestSearchBook_SplitPhasesAskIndexersAndSourcesSeparately(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	s := withFakeIndexer(t, h)
	id := splitBook(t, h, "Dune", "Frank Herbert")

	first := decodeSplit(t, bookSearchAt(h, id, "?sources=defer"))
	if len(first.Results) != 1 || first.Results[0]["guid"] != "usenet-1" || first.SourcesPending == nil || !*first.SourcesPending {
		t.Fatalf("first phase = %+v, want the indexer row and sourcesPending", first)
	}
	if requests.Load() != 0 {
		t.Errorf("slskd got %d requests in the first phase", requests.Load())
	}
	calls := s.indexerCalls.Load()
	second := decodeSplit(t, bookSearchAt(h, id, "?sources=only"))
	if s.indexerCalls.Load() != calls {
		t.Error("the second phase asked the indexers again")
	}
	if len(second.Results) != 1 || second.Results[0]["protocol"] != "soulseek" {
		t.Errorf("second phase = %v, want the Soulseek row alone", second.Results)
	}
	if second.SourcesPending != nil {
		t.Error("the second phase carries sourcesPending")
	}
}

func TestSearchBook_DeferWithoutSlskdIsNotPending(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, false, &requests)
	id := splitBook(t, h, "Dune", "Frank Herbert")
	b := decodeSplit(t, bookSearchAt(h, id, "?sources=defer"))
	if b.SourcesPending == nil || *b.SourcesPending {
		t.Errorf("sourcesPending = %v, want false", b.SourcesPending)
	}
}

// A Soulseek release the relevance filter dropped in the second phase is marked
// as dropped, so grabbing it counts as a grab from Filtered.
func TestSearchBook_OnlyPhaseMarksFilteredSoulseekReleases(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, true, &requests)
	id := splitBook(t, h, "Quantum Gardening", "Ada Smith")
	rec := bookSearchAt(h, id, "?sources=only")
	var out struct {
		Filtered []struct {
			GUID string `json:"guid"`
		} `json:"filtered"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Filtered) != 1 {
		t.Fatalf("filtered = %+v, %v: %s", out.Filtered, err, rec.Body.String())
	}
	if stage := h.searchResults.filteredStage(0, out.Filtered[0].GUID); stage == "" {
		t.Error("the filtered Soulseek release has no filtered mark")
	}
}

// Only an enabled slskd client that is enabled for books or audiobooks is a
// Soulseek source: another client type, or a slskd client enabled for neither,
// leaves sourcesPending false and sends nothing.
func TestSearchBook_DeferIgnoresClientsThatAreNotUsableSlskd(t *testing.T) {
	var requests atomic.Int32
	h := soulseekSearchHandler(t, false, &requests)
	srv := slskdSearchServer(t, &requests)
	host, port := testServerHostPort(t, srv.URL)
	for _, c := range []models.DownloadClient{
		{Name: "sab", Type: "sabnzbd", Host: host, Port: port, APIKey: "k", Enabled: true, EnabledForBooks: true, EnabledForAudiobooks: true},
		{Name: "unused slskd", Type: "slskd", Host: host, Port: port, APIKey: "k", Enabled: true},
	} {
		if err := h.clients.Create(context.Background(), &c); err != nil {
			t.Fatal(err)
		}
	}
	id := splitBook(t, h, "Dune", "Frank Herbert")
	b := decodeSplit(t, bookSearchAt(h, id, "?sources=defer"))
	if b.SourcesPending == nil || *b.SourcesPending {
		t.Errorf("sourcesPending = %v, want false", b.SourcesPending)
	}
	decodeSplit(t, bookSearchAt(h, id, "?sources=only"))
	if n := requests.Load(); n != 0 {
		t.Errorf("slskd received %d requests from clients that are not usable sources", n)
	}
}
