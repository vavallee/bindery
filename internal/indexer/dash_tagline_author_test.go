package indexer

import (
	"strconv"
	"testing"
	"time"
)

const authorReason = "release names a different author for this title"

// The dash form of #4527: "Title - Tagline" with no author. conflictingTitleAuthor
// reads what follows the dash as an author, so a release that carries only the
// series tagline the library shares was dropped as naming a different author.
// Every row calls dashTaglineIsNotAuthor directly, so a reject row proves this
// rule says no and not that some other rule happened to reject the release.
func TestDashTaglineIsNotAnAuthor(t *testing.T) {
	ph := func(titles ...string) bookContext {
		return bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16", otherTitles: titles}
	}
	two := ph("The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure")
	one := ph("The Primal Hunter 15: A LitRPG Adventure")
	real := ph("The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure",
		"The Primal Hunter 17: Wrath of the Void")
	redRising := bookContext{seriesTitle: "Red Rising", seriesPosition: "1",
		otherTitles: []string{"Red Rising 2: Golden Son", "Red Rising 5: Golden Son"}}
	const title = "The Primal Hunter 16"
	const tag = "The Primal Hunter 16 - A LitRPG Adventure"
	cases := []struct {
		name, title, release string
		bc                   bookContext
		skip                 bool // the helper must say the text is no author
		verdictAuthor        bool // a reject row that the author rule itself rejects in the full verdict
	}{
		{"format tag", title, tag + " [M4B]", two, true, false},
		{"year and format", title, tag + " (2024) [M4B]", two, true, false},
		{"two formats", title, tag + " [MP3] [EPUB]", two, true, false},
		{"no furniture at all", title, tag, two, true, false},
		{"en dash", title, "The Primal Hunter 16 \u2013 A LitRPG Adventure [M4B]", two, true, false},
		{"em dash", title, "The Primal Hunter 16 \u2014 A LitRPG Adventure [M4B]", two, true, false},
		{"another volume also real titled", title, tag + " [M4B]", real, true, false},

		{"another person after the tagline", title, tag + " - Someone Else [M4B]", two, false, true},
		{"by another author", title, tag + " by Someone Else [M4B]", two, false, true},
		{"a name that is not a tagline", title, "The Primal Hunter 16 - Someone Else [M4B]", two, false, true},
		{"name before the tagline", title, "The Primal Hunter 16 - Someone Else A LitRPG Adventure [M4B]", two, false, true},
		{"two letter name Al Li", title, tag + " Al Li [M4B]", two, false, true},
		{"two letter name Jo Wu after by", title, tag + " by Jo Wu [M4B]", two, false, true},
		{"two letter name Xu Li", title, tag + " Xu Li", two, false, true},
		{"short name next to a format", title, tag + " Ed Mp3", two, false, true},
		{"short name after a format", title, tag + " M4B Al Li", two, false, true},
		{"first word only is furniture", title, tag + " M4B Someone Else", two, false, true},
		{"another volume by Book", title, tag + " Book 17 [M4B]", two, false, true},
		{"another volume by bare number", title, tag + " 17", two, false, true},
		{"Part", title, tag + " Part 2", two, false, true},
		{"Vol", title, tag + " Vol 3", two, false, true},
		{"whole set", title, tag + " 1-16 Complete [M4B]", two, false, true},
		{"Complete", title, tag + " Complete [M4B]", two, false, true},
		{"box set", title, tag + " Box Set [M4B]", two, false, true},
		{"language German", title, tag + " German", two, false, true},
		{"language English", title, tag + " English [M4B]", two, false, true},
		{"bare ENG tag", title, tag + " [ENG / M4B]", two, false, true},
		{"Unabridged", title, tag + " (Unabridged)", two, false, true},
		{"year in the next year", title, tag + " (" + strconv.Itoa(time.Now().Year()+1) + ")", two, false, true},
		{"year of this year", title, tag + " (" + strconv.Itoa(time.Now().Year()) + ")", two, true, false},
		{"format m4a", title, tag + " [M4A]", two, true, false},
		{"format pdf", title, tag + " [PDF]", two, true, false},
		{"format azw3", title, tag + " [AZW3]", two, true, false},
		{"format mobi", title, tag + " [MOBI]", two, true, false},
		{"format flac", title, tag + " [FLAC]", two, true, false},
		{"year in the future", title, tag + " (2999)", two, false, true},
		{"year before 1900", title, tag + " (1899)", two, false, true},
		{"tagline that is also a book of its own", title, tag + " [M4B]",
			ph("The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure", "A LitRPG Adventure"), false, false},
		{"tagline held by one sibling only", title, tag + " [M4B]", one, false, true},
		{"no sibling carries the tagline", title, tag + " [M4B]", ph(), false, true},
		{"tagline of a duplicated numbered row", "Red Rising 1", "Red Rising 1 - Golden Son [M4B]", redRising, false, true},
		{"series title only", title, "The Primal Hunter - A LitRPG Adventure [M4B]", two, false, false},

		{"tagline also on a later volume", title, tag + " [M4B]",
			ph("The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 18: A LitRPG Adventure"), false, true},
		{"range before the dash", title, "The Primal Hunter 16-17 - A LitRPG Adventure [M4B]", two, false, false},
		{"earlier volume", title, "The Primal Hunter 15 - A LitRPG Adventure [M4B]", two, false, false},
		{"later volume", title, "The Primal Hunter 17 - A LitRPG Adventure [M4B]", two, false, false},
		{"another volume's real title", title, "The Primal Hunter 16 - Wrath of the Void [M4B]", real, false, true},
		{"own number equals a sibling's", "The Primal Hunter 15", "The Primal Hunter 15 - A LitRPG Adventure [M4B]",
			ph("The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure", "The Primal Hunter 13: A LitRPG Adventure"), false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := newTrailingRules(c.title, c.bc, []string{"primal", "hunter", "16"})
			if got := tr.dashTaglineIsNotAuthor(c.release, c.title); got != c.skip {
				t.Fatalf("dashTaglineIsNotAuthor = %v, want %v: %q", got, c.skip, c.release)
			}
			kept, reason := relevanceVerdict(c.title, "Zogarth", c.release, c.bc)
			if c.skip && !kept {
				t.Fatalf("release dropped (%s): %q", reason, c.release)
			}
			if !c.skip && kept {
				t.Fatalf("release kept: %q", c.release)
			}
			if c.verdictAuthor && reason != authorReason {
				t.Fatalf("rejected for %q, want the author reason: %q", reason, c.release)
			}
		})
	}
}

// A tagline on a single numbered sibling cannot be told from that sibling's
// real title ("17: Wrath of the Void"), so it stays another title (#4527).
func TestSingleSiblingTaglineStaysAnotherTitle(t *testing.T) {
	bc := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure"}}
	kept, reason := relevanceVerdict("The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", bc)
	if kept || reason != reasonAnotherTitle {
		t.Fatalf("kept=%v reason=%q", kept, reason)
	}
}

// The helper alone, where the full verdict is rejected by another rule too.
func TestDashTaglineHelperNeedsAnOwnNumberInTheTitle(t *testing.T) {
	tr := newTrailingRules("The Primal Hunter", bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure"}},
		[]string{"primal", "hunter"})
	if tr.dashTaglineIsNotAuthor("The Primal Hunter - A LitRPG Adventure [M4B]", "The Primal Hunter") {
		t.Error("a title with no own number must not skip the attribution")
	}
	var nilRules *trailingRules
	if nilRules.dashTaglineIsNotAuthor("x - y", "x") {
		t.Error("nil rules must not skip")
	}
}

func TestDashTaglineHelperReadings(t *testing.T) {
	bc := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure"}}
	tr := newTrailingRules("The Primal Hunter 16", bc, []string{"primal", "hunter", "16"})
	const rel = "The Primal Hunter - A LitRPG Adventure [M4B]"
	if tr.dashTaglineIsNotAuthor(rel, "The Primal Hunter") {
		t.Error("the series title reading must not skip the attribution")
	}
	if !tr.dashTaglineIsNotAuthor("The Primal Hunter 16 - A LitRPG Adventure [M4B]", "The Primal Hunter 16") {
		t.Error("the full title reading should skip it")
	}
}

func TestOnlyFurniture(t *testing.T) {
	now := time.Now().Year()
	for _, ok := range [][]string{nil, {"m4b"}, {"m4a"}, {"mp3"}, {"epub"}, {"pdf"}, {"azw3"}, {"mobi"}, {"flac"},
		{"2024", "mp3", "epub"}, {"1900"}, {strconv.Itoa(now)}} {
		if !onlyFurniture(ok) {
			t.Errorf("%v should be furniture", ok)
		}
	}
	for _, bad := range [][]string{{"02024"}, {"+2024"}, {"1899"}, {"2999"}, {strconv.Itoa(now + 1)}, {"20"}, {"m4b", "al", "li"}, {"complete"}, {"17"}} {
		if onlyFurniture(bad) {
			t.Errorf("%v must not be furniture", bad)
		}
	}
}
