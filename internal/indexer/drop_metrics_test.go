package indexer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metrics"
	"github.com/vavallee/bindery/internal/metrics/metricstest"
	"github.com/vavallee/bindery/internal/models"
)

func dropCount(t *testing.T, stage, reason string) float64 {
	t.Helper()
	return metricstest.Value(t, "bindery_search_releases_dropped_total", map[string]string{"stage": stage, "reason": reason})
}

// dropsServer serves one release per filter stage plus the wanted book for
// every query.
func dropsServer(t *testing.T, titles ...string) *httptest.Server {
	t.Helper()
	var items strings.Builder
	for i, title := range titles {
		fmt.Fprintf(&items, `<item><title>%s</title><guid>g%d</guid><enclosure url="https://fake/dl/%d" length="1000" type="application/x-nzb"/></item>`, title, i, i)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="%d"/>%s</channel></rss>`, len(titles), items.String())
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSearchBookWithDebug_CountsDropsPerStage runs a search whose indexer
// returns one release for each filter stage and checks each counter moves by
// one, under the stage and reason that dropped it, and that the kept release
// counts nowhere.
func TestSearchBookWithDebug_CountsDropsPerStage(t *testing.T) {
	srv := dropsServer(t,
		`Post [1/5] - "chunk" yEnc`,
		"Dune 1080p x264 BluRay",
		"Completely Different Novel - Someone Else (epub)",
		"Frank Herbert - Dune (epub)",
	)
	cases := []struct{ stage, reason string }{
		{metrics.DropStageUsenetJunk, metrics.DropReasonRawPosting},
		{metrics.DropStageNonBook, metrics.DropReasonVideoMarkers},
		{metrics.DropStageRelevance, metrics.DropReasonKeywordsMismatch},
	}
	before := make([]float64, len(cases))
	for i, c := range cases {
		before[i] = dropCount(t, c.stage, c.reason)
	}
	idxs := []models.Indexer{{ID: 1, Name: "fake", URL: srv.URL, Enabled: true, Categories: []int{7020}}}
	results, _ := newTestSearcher().SearchBookWithDebug(context.Background(), idxs, MatchCriteria{
		Title: "Dune", Author: "Frank Herbert", MediaType: models.MediaTypeEbook,
	})
	if len(results) != 1 {
		t.Fatalf("kept %d releases, want 1", len(results))
	}
	for i, c := range cases {
		if got := dropCount(t, c.stage, c.reason) - before[i]; got != 1 {
			t.Errorf("%s/%s moved by %v, want 1", c.stage, c.reason, got)
		}
	}
}

// TestObserveLanguageDrops_SplitsAttrFromTag checks the two language reasons.
func TestObserveLanguageDrops_SplitsAttrFromTag(t *testing.T) {
	attr0 := dropCount(t, metrics.DropStageLanguage, metrics.DropReasonLanguageAttr)
	tag0 := dropCount(t, metrics.DropStageLanguage, metrics.DropReasonLanguageTag)
	ObserveLanguageDrops([]newznab.SearchResult{
		{Title: "Der Name der Rose GERMAN epub"},
		{Title: "Name of the Rose", Language: "German"},
		{Title: "Name of the Rose 2", Language: "German"},
	})
	if got := dropCount(t, metrics.DropStageLanguage, metrics.DropReasonLanguageTag) - tag0; got != 1 {
		t.Errorf("language_tag moved by %v, want 1", got)
	}
	if got := dropCount(t, metrics.DropStageLanguage, metrics.DropReasonLanguageAttr) - attr0; got != 2 {
		t.Errorf("language_attr moved by %v, want 2", got)
	}
}

// TestDropReasonCode_NeverEscapesTheFixedSet is the cardinality guard: the
// reason of every release the corpus drops, every constant reason, and text
// built to look like a title, an author, a URL or an operator's rejected word
// all map to a code inside the fixed set, and none of them leaks into it.
func TestDropReasonCode_NeverEscapesTheFixedSet(t *testing.T) {
	stages := []string{StageUsenetJunk, StageNonBook, StageRelevance, StageLanguage, "decision", "", "a title"}
	reasons := []string{
		reasonRawPosting, reasonChapterFragment, reasonLoneAudioPart,
		reasonVideoMarkers, reasonWebRipTag, reasonNonBookCategoryPrefix + "5030)",
		reasonKeywordsMismatch, reasonWordsBetween, reasonDifferentAuthor, reasonSummaryGuide,
		rejectedWordReason("Frank Herbert"), reasonAnotherTitle, reasonLaterNumber,
		reasonMainTitleOnlyFullFound, reasonMainTitleSibling, reasonRunsOn, reasonSeriesNameOnly,
		"Dune by Frank Herbert", "https://indexer.example/api?apikey=secret", "my private indexer", "",
	}
	for _, c := range loadSearchCorpus(t) {
		if stage, reason := runSearchCorpusCase(c); stage != "" {
			stages = append(stages, stage)
			reasons = append(reasons, reason)
		}
	}
	for _, st := range stages {
		for _, re := range reasons {
			code := dropReasonCode(st, re)
			if code != metrics.DropReasonLabel(code) {
				t.Errorf("dropReasonCode(%q, %q) = %q, outside the fixed set", st, re, code)
			}
			if code != metrics.LabelOther && strings.ContainsAny(code, " /:\"'") {
				t.Errorf("code %q looks like free text", code)
			}
		}
	}
	// The bounding helpers collapse anything else.
	for _, v := range []string{"Dune", "https://x", "rejected word Dune"} {
		if metrics.DropStageLabel(v) != metrics.LabelOther || metrics.DropReasonLabel(v) != metrics.LabelOther {
			t.Errorf("%q was not collapsed to other", v)
		}
	}
}

// TestDropReasonCode_RecognisesEveryProducedReason fails when a stage starts
// producing a reason text no code covers, so a new rule cannot silently pile
// up under other. It runs the corpus, which covers each stage's real reasons.
func TestDropReasonCode_RecognisesEveryProducedReason(t *testing.T) {
	for _, c := range loadSearchCorpus(t) {
		stage, reason := runSearchCorpusCase(c)
		if stage == "" || stage == stagePackSpec {
			continue
		}
		if code := dropReasonCode(stage, reason); code == metrics.DropReasonOther {
			t.Errorf("stage %s reason %q has no reason code", stage, reason)
		}
	}
}

// TestDropMetrics_LabelValuesStayBounded drives a search, then reads every
// stage and reason value on the counter.
func TestDropMetrics_LabelValuesStayBounded(t *testing.T) {
	srv := dropsServer(t, "Some Title (epub)", `Post [1/5] - "x" yEnc`, "Dune 1080p x264")
	idxs := []models.Indexer{{ID: 1, Name: "an indexer name", URL: srv.URL, Enabled: true, Categories: []int{7020}}}
	newTestSearcher().SearchBookWithDebug(context.Background(), idxs, MatchCriteria{Title: "Dune", Author: "Frank Herbert", MediaType: models.MediaTypeEbook})
	for _, v := range metricstest.LabelValues(t, "bindery_search_releases_dropped_total", "stage") {
		if metrics.DropStageLabel(v) != v {
			t.Errorf("stage label %q is outside the fixed set", v)
		}
	}
	for _, v := range metricstest.LabelValues(t, "bindery_search_releases_dropped_total", "reason") {
		if metrics.DropReasonLabel(v) != v {
			t.Errorf("reason label %q is outside the fixed set", v)
		}
	}
}

// BenchmarkObserveDrops is the per search cost of the counters: one pass over
// the drops of a corpus sized batch, tallied and flushed once.
func BenchmarkObserveDrops(b *testing.B) {
	var dropped []DroppedRelease
	for _, c := range loadSearchCorpus(b) {
		if stage, reason := runSearchCorpusCase(c); stage != "" && stage != stagePackSpec {
			dropped = append(dropped, DroppedRelease{Stage: stage, Reason: reason})
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		observeDroppedReleases(dropped)
	}
}

// BenchmarkFiltersOverCorpus is the filter work the counters sit next to: the
// same corpus through the three filters, for comparison with BenchmarkObserveDrops.
func BenchmarkFiltersOverCorpus(b *testing.B) {
	cases := loadSearchCorpus(b)
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		for _, c := range cases {
			runSearchCorpusCase(c)
		}
	}
}
