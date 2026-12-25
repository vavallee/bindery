package indexer

import (
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// #4273, the indexer language attribute in the allowed language filter.
func TestSplitByAllowedLanguages_IndexerAttribute(t *testing.T) {
	// An untagged name with no function word either (#4273 reads those), so
	// the attribute alone decides.
	const plain = "Brandon Sanderson - Mistborn Nebel (2012) MP3"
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
		{"english attribute never drops, german profile", plain, "English", []string{"ger"}, true},
		{"english code never drops, french profile", plain, "eng", []string{"fre"}, true},
		{"english region never drops, dutch profile", plain, "en-US", []string{"dut"}, true},
		{"other attribute still drops, german profile", plain, "French", []string{"ger"}, false},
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

// A code the detectors do not read still states the language, so a foreign
// attribute does not overrule it.
func TestSplitByAllowedLanguages_NameCodeBeatsAttribute(t *testing.T) {
	for allowed, titles := range map[string][]string{
		"ger": {"Writer - Titel [GER / EPUB]", "Writer - Titel [DE] epub", "Writer - Titel (DE)", "Writer - Titel DE EPUB", "Writer - Titel ger epub"},
		"fre": {"Auteur - Titre [FRE]"},
		"eng": {"Author - Title [ENG / EPUB]", "Author - Title (EN)", "Author - Title ENG EPUB", "Author - Title eBook-ENG"},
	} {
		attr := "Spanish"
		for _, title := range titles {
			r := newznab.SearchResult{GUID: "g", Title: title, Language: attr}
			if _, dropped := SplitByAllowedLanguages([]newznab.SearchResult{r}, []string{allowed}); len(dropped) != 0 {
				t.Errorf("%q with attribute %s under %s: dropped, want kept", title, attr, allowed)
			}
		}
	}
}

// Releases an earlier draft of #4273 dropped by reading the series name, which
// must stay accepted.
func TestFilterRelevant_SeriesNamedBookKeepsSpellings(t *testing.T) {
	for position, releases := range map[string][]string{
		"7": {"Mistborn Saga 07 (epub)", "The Mistborn Saga Book 7", "Mistborn Saga, Book 7", "Mistborn Teil 7",
			"Mistborn Folge 7", "Mistborn Bd. 7", "Mistborn Bk7", "Mistborn 007", "Mistborn 7th Book"},
		"3": {"Mistborn Saga 03"},
		"":  {"Mistborn 1 - Kate Reading Michael Kramer"},
	} {
		for _, release := range releases {
			r := newznab.SearchResult{GUID: "g", Title: "Brandon Sanderson - " + release}
			_, dropped := filterRelevantKeepDropped([]newznab.SearchResult{r}, "Mistborn: Collected Tales", "Brandon Sanderson", nil,
				bookContext{seriesTitle: "Mistborn", seriesPosition: position})
			if len(dropped) != 0 {
				t.Errorf("%q at position %q: dropped (%s), want kept", r.Title, position, dropped[0].Reason)
			}
		}
	}
}
