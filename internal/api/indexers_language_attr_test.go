package api

import (
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// A release dropped on the indexer's language attribute says so under
// Filtered, and one dropped on its name keeps the name reason (#4273).
func TestCollectFiltered_LanguageAttrReason(t *testing.T) {
	got, _ := collectFiltered(nil, []newznab.SearchResult{
		{GUID: "attr", Title: "Writer - Titel MP3", Language: "German"},
		{GUID: "name", Title: "Writer - Titel GERMAN MP3"},
	}, "name reason", nil)
	if len(got) != 2 {
		t.Fatalf("got %d releases", len(got))
	}
	if !strings.Contains(got[0].Reason, "indexer reports the language as German") {
		t.Errorf("attribute drop reason = %q", got[0].Reason)
	}
	if got[1].Reason != "name reason" {
		t.Errorf("name drop reason = %q", got[1].Reason)
	}
}
