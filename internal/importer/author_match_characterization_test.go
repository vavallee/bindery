package importer

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/textutil"
)

// Characterization of the author matching this package had before #3796 put
// Lookup on textutil.MatchAuthorName alone, over the table of hard names in
// internal/textutil/testdata.

func hardAuthorNames(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../textutil/testdata/hard_author_names.json")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatal(err)
	}
	return names
}

// legacyLookupAuthorKind is the Lookup matcher as it stood before #3796.
func legacyLookupAuthorKind(parsed, catalogue string) textutil.AuthorMatchKind {
	invert := func(name string) string {
		if i := strings.Index(name, ","); i > 0 {
			last := strings.TrimSpace(name[:i])
			first := strings.TrimSpace(name[i+1:])
			if first != "" {
				return first + " " + last
			}
		}
		return name
	}
	p := strings.ToLower(strings.TrimSpace(parsed))
	c := strings.ToLower(strings.TrimSpace(catalogue))
	if p == "" || c == "" {
		return textutil.AuthorMatchNone
	}
	if p == c || invert(p) == c || invert(c) == p {
		return textutil.AuthorMatchExact
	}
	return textutil.MatchAuthorName(parsed, catalogue).Kind
}

// Only a "name" with no letter or digit in it, compared with itself, changed:
// the old string equality shortcut matched it and MatchAuthorName does not.
func TestCharacterizeLookupAuthorMatch(t *testing.T) {
	want := []string{`"???" "???"`, `"---" "---"`, `"," ","`}
	var got []string
	names := hardAuthorNames(t)
	for _, a := range names {
		for _, b := range names {
			old := legacyLookupAuthorKind(a, b)
			oldAny := old != textutil.AuthorMatchNone
			oldAuto := old == textutil.AuthorMatchExact || old == textutil.AuthorMatchFuzzyAuto
			anyNow, autoNow := lookupAuthorMatch(a, b), confidentAuthorMatch(a, b)
			if anyNow && !oldAny || autoNow && !oldAuto {
				t.Errorf("looser than before: %q %q", a, b)
			}
			if anyNow != oldAny || autoNow != oldAuto {
				got = append(got, `"`+a+`" "`+b+`"`)
			}
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("changed pairs:\n got %q\nwant %q", got, want)
	}
}

// The library scan keeps its own filter. These are the ways it and the shared
// matcher disagree, in both directions.
func TestCharacterizeScanFilterAgainstSharedMatcher(t *testing.T) {
	for _, tc := range []struct {
		book, parsed string
		scan, shared bool
	}{
		// Swapping the shared matcher in would newly attach these.
		{"J. R. R. Tolkien", "John Ronald Reuel Tolkien", false, true},
		{"J. R. R. Tolkien", "JRR Tolkien", false, true},
		{"Heinrich Böll", "Heinrich Boell", false, true},
		{"John Smith", "John Smith III", false, true},
		// And would stop matching these.
		{"Rachel Reid", "Reid", true, false},
		{"Rachel Reid", "", true, false},
		{"J. R. R. Tolkien", "R.R.", true, false},
		{"John Smith", "Smith John", true, false},
		// The scan drops initials, so a conflicting one does not veto. A known
		// weakness, unchanged here.
		{"Kevin Smith", "J. Smith", true, false},
		// Both take this one, so it is not a difference to fix here.
		{"Jane Smith", "J. Smith", true, true},
	} {
		if got := authorMatch(tc.book, tc.parsed); got != tc.scan {
			t.Errorf("authorMatch(%q, %q) = %v, want %v", tc.book, tc.parsed, got, tc.scan)
		}
		if got := textutil.MatchAuthorName(tc.book, tc.parsed).Auto(); got != tc.shared {
			t.Errorf("MatchAuthorName(%q, %q).Auto() = %v, want %v", tc.book, tc.parsed, got, tc.shared)
		}
	}
}
