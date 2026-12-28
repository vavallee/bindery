package indexer

import (
	"strings"
	"testing"
)

// FuzzConflictingTitleAuthor feeds arbitrary release names to the attribution
// readings. Nothing may panic, a release cannot conflict when no author was
// asked for, and the credit read after benign tokens is always a run of the
// input's own words that holds no "stop" token.
func FuzzConflictingTitleAuthor(f *testing.F) {
	for _, seed := range []string{
		"",
		"01 The Name of the Wind - Unabridged by Mallory Evil MP3",
		"The Name of the Wind - Unabridged by Patrick Rothfuss",
		"01 The Name of the Wind \u2013 M4B by Mallory Evil",
		"Book 1 The Name of the Wind \u2014 German by Mallory Evil EPUB",
		"The Name of the Wind - 2021 by",
		"The Name of the Wind - by by by",
		"The Name of the Wind - Unabridged read by John Lee",
		"The Name of the Wind by Mallory Evil",
		"The Name of the Wind - - - ",
		"The Name of the Wind - \xff\xfe by \x00",
		strings.Repeat("unabridged by ", 200),
	} {
		f.Add(seed)
	}
	const title = "The Name of the Wind"
	sets := [][]string{authorTokens("Patrick Rothfuss")}
	f.Fuzz(func(t *testing.T, release string) {
		conflictingTitleAuthor(release, title, sets) // must not panic
		if conflictingTitleAuthor(release, title, nil) {
			t.Fatalf("conflict with no author requested: %q", release)
		}
		normalized := NormalizeRelease(release)
		credit := creditAfterBenignTokens(normalized)
		if credit == "" {
			return
		}
		if !strings.Contains(" "+strings.Join(strings.Fields(normalized), " ")+" ", " by "+credit+" ") {
			t.Fatalf("credit %q is not a run of words after a by in %q", credit, normalized)
		}
		for _, tok := range strings.Fields(credit) {
			if attributionStopToken(tok) {
				t.Fatalf("credit %q holds the stop token %q", credit, tok)
			}
		}
	})
}
