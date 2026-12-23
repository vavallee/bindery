package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metrics"
	"github.com/vavallee/bindery/internal/metrics/metricstest"
)

// TestQueueGrab_CountsManualSourceAndGrabsFromFiltered covers #3455: a grab
// through the queue handler is source manual; one of a release the registry
// holds as a Filtered entry also counts in bindery_grabs_from_filtered_total
// under the stage that dropped it, taken from the server's record and not from
// the request; a later search that kept the same release clears the mark.
func TestQueueGrab_CountsManualSourceAndGrabsFromFiltered(t *testing.T) {
	defer httpsec.AllowLoopbackForTests()()
	_, srv := newCategoryRecorder(t)
	h, _, book, _ := categoryFixture(t, srv.URL)
	reg := NewSearchResultRegistry()
	h.WithSearchResults(reg)

	manual := func() float64 {
		return metricstest.Value(t, "bindery_grabs_total", map[string]string{"media_type": "ebook", "source": "manual", "result": "ok"})
	}
	auto := func() float64 {
		return metricstest.Value(t, "bindery_grabs_total", map[string]string{"media_type": "ebook", "source": "auto", "result": "ok"})
	}
	fromFiltered := func(stage string) float64 {
		return metricstest.Value(t, "bindery_grabs_from_filtered_total", map[string]string{"stage": stage})
	}
	grab := func(guid string, extra map[string]any) {
		t.Helper()
		body := map[string]any{
			"guid": guid, "title": "A Release", "nzbUrl": srv.URL + "/release.nzb",
			"size": 100, "bookId": book.ID, "protocol": "usenet", "mediaType": "ebook",
		}
		for k, v := range extra {
			body[k] = v
		}
		payload, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		h.Grab(w, httptest.NewRequest(http.MethodPost, "/api/v1/queue/grab", bytes.NewReader(payload)))
		if w.Code != http.StatusAccepted {
			t.Fatalf("grab %s: status %d: %s", guid, w.Code, w.Body.String())
		}
	}

	manual0, auto0, rel0, lang0 := manual(), auto(), fromFiltered("relevance"), fromFiltered("language")

	reg.remember(0, []newznab.SearchResult{{GUID: "kept-1", Title: "A Release", NZBURL: srv.URL + "/release.nzb"}})
	grab("kept-1", nil)
	if manual()-manual0 != 1 || fromFiltered("relevance")-rel0 != 0 {
		t.Fatalf("a kept release: manual moved %v, from filtered moved %v", manual()-manual0, fromFiltered("relevance")-rel0)
	}

	reg.rememberFiltered(0, []indexer.DroppedRelease{
		{Result: newznab.SearchResult{GUID: "dropped-1", Title: "A Release", NZBURL: srv.URL + "/release.nzb"}, Stage: indexer.StageRelevance, Reason: "x"},
		{Result: newznab.SearchResult{GUID: "dropped-2", Title: "A Release", NZBURL: srv.URL + "/release.nzb"}, Stage: indexer.StageLanguage, Reason: "x"},
	})
	// The request cannot claim or change the stage: a body field is ignored.
	grab("dropped-1", map[string]any{"fromFilteredStage": "language"})
	grab("dropped-2", nil)
	if got := fromFiltered("relevance") - rel0; got != 1 {
		t.Errorf("relevance grabs from filtered moved by %v, want 1", got)
	}
	if got := fromFiltered("language") - lang0; got != 1 {
		t.Errorf("language grabs from filtered moved by %v, want 1", got)
	}
	if got := manual() - manual0; got != 3 {
		t.Errorf("manual ok grabs moved by %v, want 3", got)
	}
	if got := auto() - auto0; got != 0 {
		t.Errorf("a manual grab moved the auto series by %v", got)
	}

	// A later search keeps the release it once dropped: grabbing it is then an
	// ordinary grab.
	reg.rememberFiltered(0, []indexer.DroppedRelease{{Result: newznab.SearchResult{GUID: "dropped-3", Title: "A Release", NZBURL: srv.URL + "/release.nzb"}, Stage: indexer.StageRelevance}})
	reg.remember(0, []newznab.SearchResult{{GUID: "dropped-3", Title: "A Release", NZBURL: srv.URL + "/release.nzb"}})
	grab("dropped-3", nil)
	if got := fromFiltered("relevance") - rel0; got != 1 {
		t.Errorf("a release a later search kept still counted from filtered: moved by %v, want it to stay 1", got)
	}
	for _, v := range metricstest.LabelValues(t, "bindery_grabs_from_filtered_total", "stage") {
		if metrics.DropStageLabel(v) != v {
			t.Errorf("stage label %q is outside the fixed set", v)
		}
	}
}
