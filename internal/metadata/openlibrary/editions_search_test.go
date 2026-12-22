package openlibrary

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

const searchPath = "/search/editions.json"

func TestSearchEditions_QueryUsesBareWorkIDAndLanguageFilter(t *testing.T) {
	var got *http.Request
	c := newClientWithPaths(t, map[string]interface{}{
		searchPath: func(r *http.Request) string {
			got = r
			return `{"numFound":0,"docs":[]}`
		},
	})
	if _, err := c.SearchEditions(context.Background(), "OL45804W", "dut", 50); err != nil {
		t.Fatalf("SearchEditions: %v", err)
	}
	q := got.URL.Query()
	if want := "work_key:OL45804W language:dut"; q.Get("q") != want {
		t.Errorf("q = %q, want %q", q.Get("q"), want)
	}
	if strings.Contains(q.Get("q"), "/works/") || strings.Contains(q.Get("q"), `"`) {
		t.Errorf("q must use the bare id, got %q", q.Get("q"))
	}
	if q.Get("limit") != "50" {
		t.Errorf("limit = %q, want 50", q.Get("limit"))
	}
}

func TestSearchEditions_RejectsUnsafeInput(t *testing.T) {
	c := newClientWithPaths(t, map[string]interface{}{searchPath: `{"docs":[]}`})
	for _, tc := range []struct{ work, lang string }{
		{"/works/OL45804W", "dut"},
		{`"OL45804W"`, "dut"},
		{"OL45804W", "dut OR language:eng"},
		{"OL45804W", "du"},
		{"OL45804W", ""},
		{"", "dut"},
	} {
		if _, err := c.SearchEditions(context.Background(), tc.work, tc.lang, 10); err == nil {
			t.Errorf("SearchEditions(%q, %q): want error", tc.work, tc.lang)
		}
	}
}

func TestSearchEditions_ParsesFieldsAndDedupesByKey(t *testing.T) {
	body := `{"numFound":3,"docs":[
	 {"key":"/books/OL1M","title":"Trots en vooroordeel","language":["dut"],"isbn":["9789000000001","9000000001"],"cover_i":123,"publish_year":[1999]},
	 {"key":"/books/OL1M","title":"Trots en vooroordeel","language":["dut"]},
	 {"key":"/books/OL2M","language":["dut","eng"],"isbn":["9789000000002"]},
	 {"key":"/books/OL3M"}
	]}`
	c := newClientWithPaths(t, map[string]interface{}{searchPath: body})
	eds, err := c.SearchEditions(context.Background(), "OL66554W", "dut", 100)
	if err != nil {
		t.Fatalf("SearchEditions: %v", err)
	}
	if len(eds) != 3 {
		t.Fatalf("got %d editions, want 3 after de-duplicating OL1M", len(eds))
	}
	a := eds[0]
	if a.ForeignID != "OL1M" || a.Title != "Trots en vooroordeel" || a.Language != "dut" {
		t.Errorf("first edition = %+v", a)
	}
	if a.ISBN13 == nil || *a.ISBN13 != "9789000000001" || a.ISBN10 == nil || *a.ISBN10 != "9000000001" {
		t.Errorf("mixed isbn list not split into isbn13 and isbn10: %v %v", a.ISBN13, a.ISBN10)
	}
	if a.ImageURL != coverURL+"/b/id/123-L.jpg" {
		t.Errorf("ImageURL = %q", a.ImageURL)
	}
	// Bilingual: counts as the wanted language and reports it.
	if eds[1].Language != "dut" {
		t.Errorf("bilingual [dut eng] edition Language = %q, want dut", eds[1].Language)
	}
	// Absent language, isbn and cover_i stay empty.
	if e := eds[2]; e.Language != "" || e.ISBN13 != nil || e.ISBN10 != nil || e.ImageURL != "" {
		t.Errorf("edition with absent fields = %+v", e)
	}
}

func TestSearchEditions_ErrorsOnBadResponses(t *testing.T) {
	cases := map[string]struct {
		body   string
		status int
	}{
		"server error":    {"oops", http.StatusInternalServerError},
		"not found":       {`{"error":"x"}`, http.StatusNotFound},
		"malformed body":  {`{"docs":`, http.StatusOK},
		"docs wrong type": {`{"docs":"nope"}`, http.StatusOK},
		"language string": {`{"docs":[{"key":"/books/OL1M","language":"dut"}]}`, http.StatusOK},
		"cover string":    {`{"docs":[{"key":"/books/OL1M","cover_i":"x"}]}`, http.StatusOK},
		"missing key":     {`{"docs":[{"title":"x"}]}`, http.StatusOK},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := newClientWithStatus(t,
				map[string]interface{}{searchPath: tc.body},
				map[string]int{searchPath: tc.status})
			if _, err := c.SearchEditions(context.Background(), "OL1W", "dut", 10); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

// capHandlers serves a work of `total` editions through editions.json and the
// given search body, counting search requests.
func capHandlers(total int, searchBody string, searches *int) map[string]interface{} {
	return map[string]interface{}{
		"/works/OL66554W/editions.json": pagedEditionsHandler(editionCorpus(total), nil),
		searchPath: func(*http.Request) string {
			*searches++
			return searchBody
		},
	}
}

const dutchHit = `{"numFound":1,"docs":[{"key":"/books/OL9999999M","title":"Trots en vooroordeel","language":["dut"]}]}`

func TestGetEditionsForLanguage_CapHitAddsMissingLanguageEdition(t *testing.T) {
	var searches int
	c := newClientWithPaths(t, capHandlers(editionsMaxFetch+500, dutchHit, &searches))
	eds, err := c.GetEditionsForLanguage(context.Background(), "OL66554W", "dut")
	if err != nil {
		t.Fatal(err)
	}
	if searches != 1 {
		t.Fatalf("search requests = %d, want 1", searches)
	}
	if len(eds) != editionsMaxFetch+1 {
		t.Fatalf("got %d editions, want %d", len(eds), editionsMaxFetch+1)
	}
	if last := eds[len(eds)-1]; last.ForeignID != "OL9999999M" || last.Language != "dut" {
		t.Errorf("appended edition = %+v", last)
	}
}

func TestGetEditionsForLanguage_DoesNotDuplicateEditionsAlreadyListed(t *testing.T) {
	var searches int
	body := `{"docs":[{"key":"/books/OL0007M","language":["dut"]}]}`
	c := newClientWithPaths(t, capHandlers(editionsMaxFetch+10, body, &searches))
	eds, _ := c.GetEditionsForLanguage(context.Background(), "OL66554W", "dut")
	if len(eds) != editionsMaxFetch {
		t.Errorf("got %d editions, want %d (OL0007M already listed)", len(eds), editionsMaxFetch)
	}
}

func TestGetEditionsForLanguage_FallsBackToCappedListWhenSearchFails(t *testing.T) {
	var searches int
	h := capHandlers(editionsMaxFetch+500, "boom", &searches)
	c := &Client{http: &http.Client{Transport: &pathTransport{
		t: t, handlers: h, status: map[string]int{searchPath: http.StatusBadGateway},
	}}}
	eds, err := c.GetEditionsForLanguage(context.Background(), "OL66554W", "dut")
	if err != nil {
		t.Fatalf("a failed search must not fail the call: %v", err)
	}
	if len(eds) != editionsMaxFetch {
		t.Errorf("got %d editions, want the capped %d", len(eds), editionsMaxFetch)
	}
}

func TestGetEditionsForLanguage_CapNotHitIsUnchangedAndMakesNoSearch(t *testing.T) {
	var searches int
	c := newClientWithPaths(t, capHandlers(editionsMaxFetch-1, dutchHit, &searches))
	got, err := c.GetEditionsForLanguage(context.Background(), "OL66554W", "dut")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := c.GetEditions(context.Background(), "OL66554W")
	if searches != 0 {
		t.Errorf("search requests = %d, want 0 below the cap", searches)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d editions, GetEditions gives %d", len(got), len(want))
	}
	for i := range got {
		if got[i].ForeignID != want[i].ForeignID {
			t.Fatalf("edition %d differs: %q vs %q", i, got[i].ForeignID, want[i].ForeignID)
		}
	}
}

func TestGetEditionsForLanguage_NoLanguageNeverSearches(t *testing.T) {
	var searches int
	c := newClientWithPaths(t, capHandlers(editionsMaxFetch+500, dutchHit, &searches))
	eds, err := c.GetEditionsForLanguage(context.Background(), "OL66554W", "")
	if err != nil || len(eds) != editionsMaxFetch || searches != 0 {
		t.Errorf("len=%d searches=%d err=%v, want %d, 0, nil", len(eds), searches, err, editionsMaxFetch)
	}
}

func TestGetEditionsForLanguage_EditionsErrorIsReturned(t *testing.T) {
	c := newClientWithPaths(t, map[string]interface{}{})
	if _, err := c.GetEditionsForLanguage(context.Background(), "OL66554W", "dut"); err == nil {
		t.Fatal("want the GetEditions error")
	}
}
