package metrics_test

import (
	"errors"
	"testing"

	"github.com/vavallee/bindery/internal/metrics"
	"github.com/vavallee/bindery/internal/metrics/metricstest"
)

func grabCount(t *testing.T, mediaType, source, result string) float64 {
	return metricstest.Value(t, "bindery_grabs_total", map[string]string{"media_type": mediaType, "source": source, "result": result})
}

// TestObserveGrab_SourceLabel checks auto and manual grabs land on their own
// series, an unknown source is other, and a sum over the old labels still
// adds them up.
func TestObserveGrab_SourceLabel(t *testing.T) {
	a0, m0, o0 := grabCount(t, "ebook", "auto", "ok"), grabCount(t, "ebook", "manual", "ok"), grabCount(t, "ebook", "other", "ok")
	e0 := grabCount(t, "ebook", "manual", "error")
	metrics.ObserveGrab("ebook", metrics.GrabSourceAuto, nil)
	metrics.ObserveGrab("ebook", metrics.GrabSourceManual, nil)
	metrics.ObserveGrab("ebook", metrics.GrabSourceManual, nil)
	metrics.ObserveGrab("ebook", "someone@example.com", nil)
	metrics.ObserveGrab("ebook", metrics.GrabSourceManual, errors.New("boom"))
	if got := grabCount(t, "ebook", "auto", "ok") - a0; got != 1 {
		t.Errorf("auto ok moved by %v, want 1", got)
	}
	if got := grabCount(t, "ebook", "manual", "ok") - m0; got != 2 {
		t.Errorf("manual ok moved by %v, want 2", got)
	}
	if got := grabCount(t, "ebook", "other", "ok") - o0; got != 1 {
		t.Errorf("unknown source moved other by %v, want 1", got)
	}
	if got := grabCount(t, "ebook", "manual", "error") - e0; got != 1 {
		t.Errorf("manual error moved by %v, want 1", got)
	}
	for _, v := range metricstest.LabelValues(t, "bindery_grabs_total", "source") {
		if metrics.GrabSourceLabel(v) != v {
			t.Errorf("source label %q is outside the fixed set", v)
		}
	}
}

// TestObserveGrabFromFiltered_BoundsStage checks the stage label is bounded.
func TestObserveGrabFromFiltered_BoundsStage(t *testing.T) {
	r0 := metricstest.Value(t, "bindery_grabs_from_filtered_total", map[string]string{"stage": "relevance"})
	o0 := metricstest.Value(t, "bindery_grabs_from_filtered_total", map[string]string{"stage": "other"})
	metrics.ObserveGrabFromFiltered(metrics.DropStageRelevance)
	metrics.ObserveGrabFromFiltered("Dune by Frank Herbert")
	if got := metricstest.Value(t, "bindery_grabs_from_filtered_total", map[string]string{"stage": "relevance"}) - r0; got != 1 {
		t.Errorf("relevance moved by %v, want 1", got)
	}
	if got := metricstest.Value(t, "bindery_grabs_from_filtered_total", map[string]string{"stage": "other"}) - o0; got != 1 {
		t.Errorf("other moved by %v, want 1", got)
	}
}

// TestAddSearchDrops_IgnoresEmptyAndBounds covers n <= 0 and unknown labels.
func TestAddSearchDrops_IgnoresEmptyAndBounds(t *testing.T) {
	v := func() float64 {
		return metricstest.Value(t, "bindery_search_releases_dropped_total", map[string]string{"stage": "other", "reason": "other"})
	}
	before := v()
	metrics.AddSearchDrops("a title", "an author", 0)
	metrics.AddSearchDrops("a title", "an author", -3)
	if v() != before {
		t.Error("a non positive count recorded a drop")
	}
	metrics.AddSearchDrops("a title", "an author", 2)
	if got := v() - before; got != 2 {
		t.Errorf("unknown labels moved other/other by %v, want 2", got)
	}
}
