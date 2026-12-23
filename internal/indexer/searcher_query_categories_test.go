package indexer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func TestSearchQueryCategories(t *testing.T) {
	tests := []struct {
		name    string
		cats    []int
		optin   bool
		want    []int
		comment string
	}{
		{
			name:  "opted-in indexer gets the books parent prepended",
			cats:  []int{7020, 3030},
			optin: true,
			// 7000 first, because Nyaa's Torznab mapping answers 7000 and not 7020.
			want: []int{7000, 3000, 7020, 3030},
		},
		{
			name:  "books only",
			cats:  []int{7020},
			optin: true,
			want:  []int{7000, 7020},
		},
		{
			name:  "audio only",
			cats:  []int{3030},
			optin: true,
			want:  []int{3000, 3030},
		},
		{
			name:  "no opt-in leaves the list untouched",
			cats:  []int{7020, 3030},
			optin: false,
			want:  []int{7020, 3030},
		},
		{
			name:  "empty stays empty rather than inventing a fallback",
			cats:  nil,
			optin: true,
			want:  nil,
		},
		{
			name:  "a parent already configured is not duplicated",
			cats:  []int{7000, 7020},
			optin: true,
			want:  []int{7000, 7020},
		},
		{
			// An ID above 9999 addresses an extended tree, so a standard parent
			// does not name anything on that indexer: pass through untouched.
			name:  "non-standard taxonomy never gets a parent",
			cats:  []int{7020, 140679},
			optin: true,
			want:  []int{7020, 140679},
		},
		{
			name:  "categories outside both buckets get no parent",
			cats:  []int{8000},
			optin: true,
			want:  []int{8000},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := searchQueryCategories(tc.cats, tc.optin)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("searchQueryCategories(%v, %v) = %v, want %v", tc.cats, tc.optin, got, tc.want)
			}
		})
	}
}

// parentOnlyIndexer answers only when the request carries the broad parent
// category 7000, the way Nyaa.si does through Prowlarr: its Torznab mapping
// advertises Literature/Comics as 7000 and has no 7020 entry, so a leaf-only
// query returns an empty feed instead of an error.
func parentOnlyIndexer(t *testing.T, seen *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cat := r.URL.Query().Get("cat")
		*seen = append(*seen, cat)
		w.Header().Set("Content-Type", "application/xml")
		if !strings.Contains(cat, "7000") {
			_, _ = w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
			return
		}
		_, _ = w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="1"/>` +
			`<item><title>Shokupan Recipe (epub)</title><guid>g1</guid><link>https://fake/x</link>` +
			`<enclosure url="https://fake/dl/1" length="1000" type="application/x-bittorrent"/><category>7020</category></item>` +
			`</channel></rss>`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSearchQueryAsksForTheParentCategory is the behavioural pin for the
// ad-hoc search finding nothing on an indexer the book page searches fine: the
// configured leaf category alone returned an empty feed, and the parent the
// indexer actually maps was never sent.
func TestSearchQueryAsksForTheParentCategory(t *testing.T) {
	var seen []string
	srv := parentOnlyIndexer(t, &seen)
	s := newTestSearcher()
	idxs := []models.Indexer{{
		ID: 2, Name: "Nyaa.si", URL: srv.URL, Enabled: true,
		Categories: []int{7020, 3030}, IncludeParentCategories: true,
	}}

	results := s.SearchQuery(context.Background(), idxs, "パン")
	if len(results) != 1 {
		t.Fatalf("SearchQuery returned %d results, want 1 (categories sent: %v)", len(results), seen)
	}
	if len(seen) == 0 || !strings.Contains(seen[0], "7000") {
		t.Fatalf("indexer was asked with cat=%q, want a list containing 7000", strings.Join(seen, " | "))
	}
}
