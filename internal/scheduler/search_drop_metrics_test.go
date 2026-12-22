package scheduler

import (
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metrics/metricstest"
	"github.com/vavallee/bindery/internal/models"
)

// TestAutoGrab_CountsPackDropAndAutoSource covers #3455 on the automatic path:
// a multi book pack the decision list refuses counts once under stage
// pack-spec, and the grab of the release taken instead is source auto.
func TestAutoGrab_CountsPackDropAndAutoSource(t *testing.T) {
	packs := func() float64 {
		return metricstest.Value(t, "bindery_search_releases_dropped_total", map[string]string{"stage": "pack-spec", "reason": "multi_book_pack"})
	}
	grabs := func(source string) float64 {
		var n float64
		for _, result := range []string{"ok", "error"} {
			n += metricstest.Value(t, "bindery_grabs_total", map[string]string{"media_type": "ebook", "source": source, "result": result})
		}
		return n
	}
	s, _, book, ctx := packGrabFixture(t, []newznab.SearchResult{packRelease(), singleRelease()})
	packs0, auto0, manual0 := packs(), grabs("auto"), grabs("manual")

	s.searchAndGrabFormat(ctx, book, models.MediaTypeEbook, nil)

	if got := packs() - packs0; got != 1 {
		t.Errorf("pack-spec drops moved by %v, want 1", got)
	}
	if got := grabs("auto") - auto0; got != 1 {
		t.Errorf("auto grabs moved by %v, want 1", got)
	}
	if got := grabs("manual") - manual0; got != 0 {
		t.Errorf("an automatic grab moved the manual series by %v", got)
	}
}
