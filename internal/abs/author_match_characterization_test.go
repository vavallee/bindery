package abs

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/textutil"
)

// legacyAuthorNamesAutoMatch is the ABS rule as it stood before #3796: the
// shared matcher, or else its own initial prefix comparison.
func legacyAuthorNamesAutoMatch(a, b string) bool {
	if textutil.MatchAuthorName(a, b).Auto() {
		return true
	}
	for _, av := range textutil.NormalizeAuthorNameWithVariants(a) {
		for _, bv := range textutil.NormalizeAuthorNameWithVariants(b) {
			if legacyInitialVariantMatch(av, bv) {
				return true
			}
		}
	}
	return false
}

func legacyInitialVariantMatch(a, b string) bool {
	at, bt := strings.Fields(a), strings.Fields(b)
	if len(at) == 0 || len(at) != len(bt) {
		return false
	}
	saw := false
	for i := range at {
		switch {
		case at[i] == bt[i]:
		case len([]rune(at[i])) == 1 && strings.HasPrefix(bt[i], at[i]),
			len([]rune(bt[i])) == 1 && strings.HasPrefix(at[i], bt[i]):
			saw = true
		default:
			return false
		}
	}
	return saw
}

// Every pair of the hard names table that the ABS importer no longer trusts on
// the name alone. None is newly trusted.
func TestCharacterizeABSAuthorNamesAutoMatch(t *testing.T) {
	raw, err := os.ReadFile("../textutil/testdata/hard_author_names.json")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatal(err)
	}
	want := [][2]string{
		{"R", "R.R."},
		{"R", "Reid"},
		{"R.R.", "Rachel Reid"},
		{"Tolkien J.R.R.", "John Ronald Reuel Tolkien"},
		{"J. K. Rowling", "J. Rowling"},
		{"Лев Толстой", "Л. Толстой"},
		{"Толстой, Лев", "Л. Толстой"},
		{"John Smith", "John S"},
		{"John Smith", "John S."},
		{"John Smith", "J S"},
		{"Smith, John", "John S"},
		{"Smith, John", "John S."},
		{"Smith, John", "J S"},
		{"Smith John", "J. Smith"},
		{"Smith John", "Smith, J."},
		{"Smith John", "John S"},
		{"Smith John", "John S."},
		{"Smith John", "J S"},
		{"J. Smith", "John S"},
		{"J. Smith", "John S."},
		{"J. Smith", "J S"},
		{"Smith, J.", "John S"},
		{"Smith, J.", "John S."},
		{"Smith, J.", "J S"},
		{"John S", "John Smith V"},
		{"John S", "John Smith III"},
		{"John S.", "John Smith V"},
		{"John S.", "John Smith III"},
		{"J S", "Jane Smith"},
		{"J S", "John Smith V"},
		{"J S", "John Smith III"},
		{"N. Lane", "Nck Lane"},
		{"A. B. Smith", "A. Smith"},
		{"A. C. Smith", "A. Smith"},
		{"Л. Толстой", "Лев Толстой"},
		{"Ф. Достоевский", "Фёдор Достоевский"},
		{"R. Salvatore", "R.A. Salvatore"},
	}
	var got [][2]string
	for i, a := range names {
		for _, b := range names[i:] {
			old, now := legacyAuthorNamesAutoMatch(a, b), authorNamesAutoMatch(a, b)
			if now && !old {
				t.Errorf("looser than before: %q %q", a, b)
			}
			if now != old {
				got = append(got, [2]string{a, b})
			}
		}
	}
	if !slices.Equal(got, want) {
		for _, p := range got {
			t.Logf("{%q, %q},", p[0], p[1])
		}
		t.Errorf("changed pairs: got %d, want %d", len(got), len(want))
	}
}
