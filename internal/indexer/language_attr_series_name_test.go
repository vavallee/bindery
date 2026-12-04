package indexer

import (
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// #4273, the indexer language attribute in the allowed language filter.
func TestSplitByAllowedLanguages_IndexerAttribute(t *testing.T) {
	const plain = "Brandon Sanderson - Kinder des Nebels (2012) MP3"
	cases := []struct {
		name, title, attr string
		allowed           []string
		kept              bool
	}{
		{"foreign name", plain, "German", []string{"eng"}, false},
		{"foreign code", plain, "GER", []string{"eng"}, false},
		{"foreign two letter", plain, "nl", []string{"eng"}, false},
		{"foreign with region", plain, "de-DE", []string{"eng"}, false},
		{"allowed name", plain, "English", []string{"eng"}, true},
		{"allowed region", plain, "en-US", []string{"eng"}, true},
		{"allowed other", plain, "German", []string{"eng", "ger"}, true},
		{"empty", plain, "", []string{"eng"}, true},
		{"unknown word", plain, "Unknown", []string{"eng"}, true},
		{"undetermined", plain, "und", []string{"eng"}, true},
		{"multi word", plain, "Multi", []string{"eng"}, true},
		{"not applicable", plain, "N/A", []string{"eng"}, true},
		{"na", plain, "na", []string{"eng"}, true},
		{"numeric id", plain, "3", []string{"eng"}, true},
		{"comma list", plain, "English, Japanese", []string{"eng"}, true},
		{"comma list none allowed", plain, "German, French", []string{"eng"}, true},
		{"spaced dash list", plain, "German - English", []string{"eng"}, true},
		{"hyphen list", plain, "ger-eng", []string{"eng"}, true},
		{"slash list", plain, "ger/eng", []string{"eng"}, true},
		{"no restriction", plain, "German", []string{"any"}, true},
		{"empty profile", plain, "German", nil, true},
		{"name tag beats attribute", "Author - Titel GERMAN MP3", "English", []string{"ger"}, true},
		{"name tag still drops", "Author - Titel GERMAN MP3", "English", []string{"eng"}, false},
		{"allowed name tag beats foreign attribute", "Author - Title ENGLISH EPUB", "German", []string{"eng"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newznab.SearchResult{GUID: "g", Title: c.title, Language: c.attr}
			kept, dropped := SplitByAllowedLanguages([]newznab.SearchResult{r}, c.allowed)
			if got := len(kept) == 1; got != c.kept || len(kept)+len(dropped) != 1 {
				t.Fatalf("attr %q title %q allowed %v: kept=%v, want %v", c.attr, c.title, c.allowed, got, c.kept)
			}
		})
	}
}

func TestLanguageAttrDropReason(t *testing.T) {
	got := LanguageAttrDropReason(newznab.SearchResult{Title: "Writer - Titel MP3", Language: "ger"})
	if !strings.Contains(got, "reports the language as German") {
		t.Errorf("reason = %q", got)
	}
	for _, r := range []newznab.SearchResult{
		{Title: "Writer - Titel GERMAN MP3", Language: "German"},
		{Title: "Writer - Titel MP3"},
		{Title: "Writer - Titel MP3", Language: "German, French"},
	} {
		if got := LanguageAttrDropReason(r); got != "" {
			t.Errorf("%+v: reason = %q, want none", r, got)
		}
	}
}

// #4273, a book whose main title is the name of its series.
func TestFilterRelevant_MainTitleIsSeriesName(t *testing.T) {
	const author = "Brandon Sanderson"
	cases := []struct {
		name, title, series, position, release string
		kept                                   bool
	}{
		// Another volume.
		{"no position, title before label", "Mistborn: Collected Tales", "Mistborn", "", "Brandon Sanderson - Kinder des Nebels (Mistborn 1) (2012) MP3", false},
		{"no position, numbered", "Mistborn: Collected Tales", "Mistborn", "", "Brandon Sanderson - Mistborn 3 - Herrscher des Lichts (2012) MP3", false},
		{"no position, numbered 07", "Mistborn: Collected Tales", "Mistborn", "", "Brandon Sanderson - Mistborn 07 - Metall der Götter MP3", false},
		{"no position, bracketed number", "Mistborn: Collected Tales", "The Mistborn Saga", "", "Brandon Sanderson - Bänder der Trauer (Mistborn 6) (2017) MP3", false},
		{"first volume wanted, later", "Mistborn: The Final Empire", "Mistborn", "1", "Brandon Sanderson - Mistborn 2 (epub)", false},
		{"later wanted, book one", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - Kinder des Nebels (Mistborn 1) (2012) MP3", false},
		{"later wanted, bare series", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - Mistborn (2012) MP3", false},
		{"later wanted, other subtitle", "Mistborn: The Hero of Ages", "Mistborn Series", "3", "Brandon Sanderson - Mistborn - Kinder des Nebels MP3", false},

		{"later wanted, number then year", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - Mistborn 5 (2015) MP3", false},

		// Good releases that must stay.
		{"wanted number then year", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - Mistborn 3 (2015) MP3", true},
		{"full title", "Mistborn: Collected Tales", "Mistborn", "", "Brandon Sanderson - Mistborn Collected Tales (epub)", true},
		{"full title later volume", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - Mistborn - The Hero of Ages (epub)", true},
		{"subtitle only after number", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - [Mistborn 03] - The Hero of Ages (epub)", true},
		{"wanted number", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - Mistborn 03 (epub)", true},
		{"wanted number in words", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - Mistborn Book Three (epub)", true},
		{"wanted number before", "Mistborn: The Hero of Ages", "Mistborn", "3", "Brandon Sanderson - 03 - Mistborn (epub)", true},
		{"first book bare", "Mistborn: The Final Empire", "Mistborn", "1", "Brandon Sanderson - Mistborn (2006) (epub)", true},
		{"first book numbered", "Mistborn: The Final Empire", "Mistborn", "1", "Brandon Sanderson - Mistborn 01 (epub)", true},
		{"first book bitrate", "Mistborn: The Final Empire", "Mistborn", "1", "Brandon Sanderson - Mistborn 64 kbps MP3", true},
		{"no position, number only", "Mistborn: Collected Tales", "Mistborn", "", "Brandon Sanderson - Mistborn 3 (2012) MP3", true},
		{"no position, narrator after number", "Mistborn: Collected Tales", "Mistborn", "", "Brandon Sanderson - Mistborn 3 - Michael Kramer", true},
		{"no position, author after number", "Mistborn: Collected Tales", "Mistborn", "", "Mistborn Book 3 - Brandon Sanderson (epub)", true},
		{"no position, author before label", "Mistborn: Collected Tales", "Mistborn", "", "Brandon Sanderson (Mistborn 3) (epub)", true},
		{"no position bare", "Mistborn: Collected Tales", "Mistborn", "", "Brandon Sanderson - Mistborn (2012) MP3", true},
		{"main title is not the series", "Elantris: Tenth Anniversary Edition", "Cosmere", "3", "Brandon Sanderson - Elantris (epub)", true},
		{"no series", "Sapiens: A Brief History of Humankind", "", "", "Brandon Sanderson - Sapiens (epub)", true},
		{"subtitle numbers the book", "Mistborn: Part Two", "Mistborn", "2", "Brandon Sanderson - Mistborn (epub)", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newznab.SearchResult{GUID: "g", Title: c.release}
			kept, dropped := filterRelevantKeepDropped([]newznab.SearchResult{r}, c.title, author, nil,
				bookContext{seriesTitle: c.series, seriesPosition: c.position})
			if got := len(kept) == 1; got != c.kept {
				reason := ""
				if len(dropped) > 0 {
					reason = dropped[0].Reason
				}
				t.Fatalf("%q for %q (#%s of %q): kept=%v, want %v (%s)", c.release, c.title, c.position, c.series, got, c.kept, reason)
			}
		})
	}
}
