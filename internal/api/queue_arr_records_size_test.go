package api

import (
	"testing"

	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/models"
)

func TestQueueSortArrQueueRecordsByEveryKey(t *testing.T) {
	base := []arrQueueRecord{
		{ID: 2, Title: "beta", Status: "queued", Size: 20, SizeLeft: 5, DownloadClient: "Zed", Protocol: "usenet"},
		{ID: 1, Title: "Alpha", Status: "completed", Size: 30, SizeLeft: 1, DownloadClient: "alpha", Protocol: "torrent"},
		{ID: 3, Title: "gamma", Status: "paused", Size: 10, SizeLeft: 9, DownloadClient: "mid", Protocol: "usenet"},
	}
	ids := func(rs []arrQueueRecord) []int64 {
		out := make([]int64, len(rs))
		for i, r := range rs {
			out[i] = r.ID
		}
		return out
	}
	cases := []struct {
		key, dir string
		want     []int64
	}{
		{"id", "ascending", []int64{1, 2, 3}},
		{"ID", "desc", []int64{3, 2, 1}},
		{"title", "", []int64{1, 2, 3}},
		{"status", "", []int64{1, 3, 2}},
		{"size", "descending", []int64{1, 2, 3}},
		{"sizeleft", "", []int64{1, 2, 3}},
		{"downloadClient", "", []int64{1, 3, 2}},
		{"protocol", "", []int64{1, 2, 3}},
		// An unknown key compares nothing, so the stable sort keeps input order.
		{"bogus", "", []int64{2, 1, 3}},
		// No key leaves the slice untouched.
		{"", "descending", []int64{2, 1, 3}},
	}
	for _, c := range cases {
		rs := append([]arrQueueRecord(nil), base...)
		sortArrQueueRecords(rs, c.key, c.dir)
		got := ids(rs)
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("sort %q %q = %v, want %v", c.key, c.dir, got, c.want)
				break
			}
		}
	}
}

func TestQueuePaginateArrQueueRecordsEdges(t *testing.T) {
	recs := []arrQueueRecord{{ID: 1}, {ID: 2}, {ID: 3}}
	if got := paginateArrQueueRecords(recs, 1, 0); len(got) != 3 {
		t.Errorf("pageSize 0 should return everything, got %d", len(got))
	}
	if got := paginateArrQueueRecords(recs, 0, 2); len(got) != 2 || got[0].ID != 1 {
		t.Errorf("page 0 should be treated as page 1, got %+v", got)
	}
	if got := paginateArrQueueRecords(nil, 1, 2); got == nil || len(got) != 0 {
		t.Errorf("empty input should be a non-nil empty page, got %#v", got)
	}
	if got := paginateArrQueueRecords(recs, 2, 2); len(got) != 1 || got[0].ID != 3 {
		t.Errorf("last partial page = %+v, want [3]", got)
	}
	if got := paginateArrQueueRecords(recs, 5, 2); got == nil || len(got) != 0 {
		t.Errorf("page past the end should be an empty page, got %#v", got)
	}
}

func TestQueueSizeLeftFromPercentage(t *testing.T) {
	cases := []struct {
		size   int64
		pct    string
		want   int64
		wantOK bool
	}{
		{0, "50", 0, false},
		{100, "", 0, false},
		{100, " % ", 0, false},
		{100, "abc", 0, false},
		{100, "0", 100, true},
		{100, "-5", 100, true},
		{100, "100%", 0, true},
		{100, "150", 0, true},
		{200, "25%", 150, true},
		{1000, " 33.3 ", 667, true},
	}
	for _, c := range cases {
		got, ok := sizeLeftFromPercentage(c.size, c.pct)
		if got != c.want || ok != c.wantOK {
			t.Errorf("sizeLeftFromPercentage(%d, %q) = (%d, %v), want (%d, %v)", c.size, c.pct, got, ok, c.want, c.wantOK)
		}
	}
}

func TestQueueItemSizeLeftPrefersLiveData(t *testing.T) {
	dl := models.Download{Size: 400, Status: models.StateDownloading}
	cases := []struct {
		name string
		item enrichedQueueItem
		want int64
	}{
		{"live size left", enrichedQueueItem{Download: dl, HasLive: true, Live: downloader.LiveStatus{SizeLeft: 7}}, 7},
		{"live size with nothing left", enrichedQueueItem{Download: dl, HasLive: true, Live: downloader.LiveStatus{Size: 400}}, 0},
		{"live percentage only", enrichedQueueItem{Download: dl, HasLive: true, Live: downloader.LiveStatus{Percentage: "75%"}}, 100},
		{"live with nothing usable falls back to stored size", enrichedQueueItem{Download: dl, HasLive: true}, 400},
		{"no live, downloading", enrichedQueueItem{Download: dl}, 400},
		{"no live, completed", enrichedQueueItem{Download: models.Download{Size: 400, Status: models.StateCompleted}}, 0},
		{"no live, import failed", enrichedQueueItem{Download: models.Download{Size: 400, Status: models.StateImportFailed}}, 0},
	}
	for _, c := range cases {
		if got := queueItemSizeLeft(c.item); got != c.want {
			t.Errorf("%s: sizeLeft = %d, want %d", c.name, got, c.want)
		}
	}
}
