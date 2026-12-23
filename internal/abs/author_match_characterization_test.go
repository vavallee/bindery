package abs

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/vavallee/bindery/internal/textutil"
)

// Every pair of the hard names table where a new pairing (a secondary author
// recorded as an alias) and what is already stored are judged differently:
// stored names are still trusted, new ones need the shared matcher. #3796 left
// the first as it was and moved the second.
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
			old, now := storedNameTrusted(a, b), textutil.MatchAuthorName(a, b).Auto()
			if now && !old {
				t.Errorf("a new pairing is looser than the stored rule: %q %q", a, b)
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
