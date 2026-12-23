package indexer

import (
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// Marker words whose accented letters arrived as Latin-1 mojibake (#4273).
func TestSplitByAllowedLanguages_Mojibake(t *testing.T) {
	cases := []struct {
		release, allowed string
		kept             bool
	}{
		{`[1/9] "Brandon Sanderson - Mistborn 07 - Metall der GÃ¶tter (UngekÃ¼rzt).par2" yEnc`, "eng", false},
		{"Writer - Titel (GekÃ¼rzt) MP3", "eng", false},
		{"Writer - Titel HÃ¶rbuch", "eng", false},
		{"Writer - Titulo (EspaÃ±ol)", "eng", false},
		{"Writer - Titel (UngekÃ¼rzt)", "ger", true},
		// Garbled letters in a name that carries no marker say nothing.
		{"Jo NesbÃ¸ - The Snowman (epub)", "eng", true},
		{"Charlotte BrontÃ« - Jane Eyre (epub)", "eng", true},
		{"JOÃO - Title (epub)", "eng", true},
	}
	for _, tc := range cases {
		r := newznab.SearchResult{GUID: "g", Title: tc.release}
		kept, _ := SplitByAllowedLanguages([]newznab.SearchResult{r}, []string{tc.allowed})
		if got := len(kept) == 1; got != tc.kept {
			t.Errorf("%q under %s: kept = %v, want %v", tc.release, tc.allowed, got, tc.kept)
		}
		if len(kept) == 1 && kept[0].Title != tc.release {
			t.Errorf("%q: release name was rewritten to %q", tc.release, kept[0].Title)
		}
	}
}
