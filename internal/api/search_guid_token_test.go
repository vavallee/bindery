package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// #4827: a Torznab feed whose GUIDs are download URLs that differ only by a
// `token` parameter. Redaction strips `token`, so every GUID showed the same
// string, the registry kept one entry for all of them, and grabbing any result
// downloaded whichever release the registry held. Grabbing each result the
// search returned must fetch that result's own URL, and nothing secret may be
// in a response.
func TestSearchAndGrab_GUIDsDifferingOnlyByTokenStayDistinct(t *testing.T) {
	for _, role := range []string{auth.RoleUser, auth.RoleAdmin} {
		t.Run(role, func(t *testing.T) {
			f := newGrabSecFixture(t)
			mk := func(token, title string) newznab.SearchResult {
				raw := f.indexerURL + "/dl/jackett?t=get&token=" + token + "&jackett_apikey=REALSECRET&passkey=REALSECRET"
				return newznab.SearchResult{GUID: raw, InfoURL: raw, IndexerID: &f.indexerID, Title: title, NZBURL: raw, Protocol: "usenet"}
			}
			f.searcher.results = []newznab.SearchResult{
				mk("TOKENAAAA", "Lee Child - One Shot (epub)"),
				mk("TOKENBBBB", "Lee Child - One Shot (mp3)"),
			}

			rec := httptest.NewRecorder()
			f.search.SearchQuery(rec, asRole(httptest.NewRequest(http.MethodGet, "/api/v1/indexer/search?q=one+shot", nil), f.bob, role))
			if rec.Code != http.StatusOK {
				t.Fatalf("search: got %d: %s", rec.Code, rec.Body.String())
			}
			for _, secret := range []string{"REALSECRET", "TOKENAAAA", "TOKENBBBB"} {
				if strings.Contains(rec.Body.String(), secret) {
					t.Fatalf("search response carries %s: %s", secret, rec.Body.String())
				}
			}
			var results []newznab.SearchResult
			if err := json.Unmarshal(rec.Body.Bytes(), &results); err != nil || len(results) != 2 {
				t.Fatalf("decode search response: %v (%s)", err, rec.Body.String())
			}
			if results[0].GUID == results[1].GUID {
				t.Fatalf("two releases share the GUID %q", results[0].GUID)
			}

			// Grab the second result, the one a keyed-by-redacted-GUID registry
			// would have overwritten with the first.
			for i, want := range []string{"token=TOKENAAAA", "token=TOKENBBBB"} {
				grab := f.grabAs(f.bob, role, map[string]any{
					"guid": results[i].GUID, "title": results[i].Title, "nzbUrl": results[i].NZBURL, "indexerId": f.indexerID,
				})
				if grab.Code != http.StatusAccepted {
					t.Fatalf("grab %d: got %d: %s", i, grab.Code, grab.Body.String())
				}
				for _, secret := range []string{"REALSECRET", "TOKENAAAA", "TOKENBBBB"} {
					if strings.Contains(grab.Body.String(), secret) {
						t.Fatalf("grab response carries %s: %s", secret, grab.Body.String())
					}
				}
				select {
				case q := <-f.jackettQueries:
					if !strings.Contains(q, want) {
						t.Errorf("grab %d fetched %q, want it to contain %q", i, q, want)
					}
				default:
					t.Fatalf("grab %d never fetched its download URL", i)
				}
			}
		})
	}
}

// registryKey: shown and raw forms agree, the key is stable when fed its own
// output, and releases that differ only in a credential get different keys.
func TestRegistryKey_DistinguishesCredentialOnlyDifferences(t *testing.T) {
	a := "http://idx.example/api?t=get&token=AAAA&apikey=K"
	b := "http://idx.example/api?t=get&token=BBBB&apikey=K"
	if registryKey(a) == registryKey(b) {
		t.Fatalf("GUIDs differing only by token share key %q", registryKey(a))
	}
	if registryKey(registryKey(a)) != registryKey(a) {
		t.Errorf("registryKey is not idempotent: %q", registryKey(registryKey(a)))
	}
	if registryKey(a) != registryKey(a) {
		t.Errorf("registryKey is not deterministic")
	}
	if strings.Contains(registryKey(a), "AAAA") || strings.Contains(registryKey(a), "apikey") {
		t.Errorf("key leaks a credential: %q", registryKey(a))
	}
	if got := registryKey("plain-guid-1"); got != "plain-guid-1" {
		t.Errorf("a GUID with no credential changed: %q", got)
	}
}

// The de-duplication keeps two genuinely different releases apart, including
// ones that differ only by a credential, and merges the same release returned
// twice.
func TestCollectFiltered_DedupeKeepsDistinctReleases(t *testing.T) {
	a := "http://idx.example/api?t=get&token=AAAA&apikey=K"
	b := "http://idx.example/api?t=get&token=BBBB&apikey=K"
	drop := func(guid string) indexer.DroppedRelease {
		return indexer.DroppedRelease{Result: newznab.SearchResult{GUID: guid}, Stage: indexer.StageRelevance}
	}
	got, total := collectFiltered(nil, nil, "", []indexer.DroppedRelease{drop(a), drop(b), drop(a), drop("other")})
	if total != 3 || len(got) != 3 {
		t.Fatalf("got %d releases (total %d), want a, b and other", len(got), total)
	}
	// A dropped copy of a kept release is not repeated.
	got, _ = collectFiltered([]newznab.SearchResult{{GUID: a}}, nil, "", []indexer.DroppedRelease{drop(a), drop(b)})
	if len(got) != 1 || got[0].Result.GUID != b {
		t.Fatalf("got %+v, want only b", got)
	}
}
