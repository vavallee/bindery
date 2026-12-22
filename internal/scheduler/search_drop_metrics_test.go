package scheduler

import (
	"context"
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

// TestAutoGrab_OnlyPackRejectionsCountAsPackSpec: a release another spec
// refuses (a torrent with no seeders) must not count under pack-spec, and a
// pack that is also refused for its seeders counts once, as a pack, because the
// pack check runs first and its rejection is the one recorded.
func TestAutoGrab_OnlyPackRejectionsCountAsPackSpec(t *testing.T) {
	packs := func() float64 {
		return metricstest.Value(t, "bindery_search_releases_dropped_total", map[string]string{"stage": "pack-spec", "reason": "multi_book_pack"})
	}
	zero := 0
	dead := singleRelease()
	dead.GUID, dead.NZBURL, dead.Seeders = "guid-dead", "magnet:?xt=dead", &zero
	deadPack := packRelease()
	deadPack.GUID, deadPack.NZBURL, deadPack.Seeders = "guid-dead-pack", "magnet:?xt=deadpack", &zero
	s, _, book, ctx := packGrabFixture(t, []newznab.SearchResult{dead, deadPack, singleRelease()})
	before := packs()

	s.searchAndGrabFormat(ctx, book, models.MediaTypeEbook, nil)

	if got := packs() - before; got != 1 {
		t.Errorf("pack-spec drops moved by %v, want 1 (a refused non pack must not count)", got)
	}
}

// TestAutoGrab_CountsLanguageDrops: the automatic search counts the releases
// the language filter removes, by name tag.
func TestAutoGrab_CountsLanguageDrops(t *testing.T) {
	tag := func() float64 {
		return metricstest.Value(t, "bindery_search_releases_dropped_total", map[string]string{"stage": "language", "reason": "language_tag"})
	}
	s, _, _, book := languageFixture(t, "eng", []newznab.SearchResult{
		{GUID: "en", Title: "Il.Libro.ENGLISH.epub", NZBURL: "http://127.0.0.1:1/1", Protocol: "usenet"},
		{GUID: "de", Title: "Il.Libro.GERMAN.epub", NZBURL: "http://127.0.0.1:1/2", Protocol: "usenet"},
	})
	before := tag()

	s.searchAndGrabFormat(context.Background(), book, models.MediaTypeEbook, nil)

	if got := tag() - before; got != 1 {
		t.Errorf("language_tag drops moved by %v, want 1", got)
	}
}
