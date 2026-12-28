package indexer

import (
	"strings"
	"testing"
	"time"
)

// "Title - Unabridged by Other Author": the text after the dash opens with
// release metadata, so it is not itself an author, but the credit that follows
// it is. The dash reading used to stop at the first benign token and keep the
// release without reading the "by". With a track number or "Book 1" before the
// title the release was dropped until the dash reading learned those prefixes;
// without one it was always kept. Both forms now read the credit.
func TestDashBenignTokensThenByCredit(t *testing.T) {
	const title = "The Name of the Wind"
	const author = "Patrick Rothfuss"

	type row struct {
		release string
		want    bool // kept
	}
	var rows []row
	// Every example in three dash styles, with and without a benign prefix,
	// crediting another author (dropped) and the wanted one (kept).
	tails := []string{
		"Unabridged by %s MP3",
		"2021 by %s",
		"Retail by %s EPUB",
		"German by %s EPUB",
		"M4B by %s",
		"Unabridged Retail 2021 MP3 64kbps by %s",
	}
	for _, prefix := range []string{"", "01 ", "Book 1 ", "Vol. 1 "} {
		for _, dash := range []string{" - ", " \u2013 ", " \u2014 "} {
			for _, tail := range tails {
				rows = append(rows,
					row{prefix + title + dash + strings.Replace(tail, "%s", "Mallory Evil", 1), false},
					row{prefix + title + dash + strings.Replace(tail, "%s", author, 1), true},
				)
			}
		}
	}
	rows = append(rows,
		// The rows as the security sweep reported them.
		row{"01 The Name of the Wind - Unabridged by Mallory Evil MP3", false},
		row{"01 The Name of the Wind - 2021 by Mallory Evil", false},
		row{"01 The Name of the Wind - Retail by Mallory Evil EPUB", false},
		row{"01 The Name of the Wind - German by Mallory Evil EPUB", false},
		row{"01 The Name of the Wind \u2013 M4B by Mallory Evil", false},
		row{"The Name of the Wind - Unabridged by Mallory Evil MP3", false},
		row{"01 The Name of the Wind - Unabridged by Patrick Rothfuss", true},
		row{"The Name of the Wind - Unabridged by Patrick Rothfuss", true},
		// A surname alone is still not a conflict, as for every other credit.
		row{"01 The Name of the Wind - Unabridged by Rothfuss MP3", true},
		// A narrator, translator or uploader credit is not the author.
		row{"01 The Name of the Wind - Unabridged read by Mallory Evil MP3", true},
		row{"01 The Name of the Wind - Unabridged narrated by Mallory Evil", true},
		row{"The Name of the Wind - Unabridged narrator by Mallory Evil", true},
		// No credit after the metadata: nothing to read, kept as before.
		row{"01 The Name of the Wind - Unabridged MP3", true},
		row{"The Name of the Wind - Retail EPUB 2021", true},
		row{"01 The Name of the Wind - Unabridged by", true},
		row{"01 The Name of the Wind - Unabridged by 2021 MP3", true},
		// Left alone on purpose: once another word follows the metadata the
		// rest is a subtitle or tagline and its "by" stays unread. Without a
		// prefix that was always so. With one, v1.58.0 dropped the first row
		// through the located title reading; that is a known gap, not a
		// verdict this test endorses.
		row{"01 The Name of the Wind - Unabridged Kingkiller by Mallory Evil", true},
		row{"The Name of the Wind - Unabridged translated by Mallory Evil", true},
	)

	for _, f := range relevanceFilters {
		for _, c := range rows {
			t.Run(f.name+"/"+c.release, func(t *testing.T) {
				got := f.fn(toResults(c.release), title, author, nil)
				if (len(got) == 1) != c.want {
					t.Fatalf("kept = %v, want %v", len(got) == 1, c.want)
				}
			})
		}
	}
	for _, c := range rows {
		t.Run("conflictingTitleAuthor/"+c.release, func(t *testing.T) {
			if got := conflictingTitleAuthor(c.release, title, [][]string{authorTokens(author)}); got == c.want {
				t.Fatalf("conflict = %v, want %v", got, !c.want)
			}
			// No author asked for, or one of the aliases matches: no conflict.
			if conflictingTitleAuthor(c.release, title, nil) {
				t.Fatal("conflict reported with no author to conflict with")
			}
			alias := [][]string{authorTokens(author), authorTokens("Mallory Evil")}
			if conflictingTitleAuthor(c.release, title, alias) {
				t.Fatal("conflict reported although the credit matches an alias")
			}
		})
	}
}

// The dropped rows give the author as the reason, not some other rule.
func TestDashBenignTokensThenByCreditReason(t *testing.T) {
	for _, release := range []string{
		"01 The Name of the Wind - Unabridged by Mallory Evil MP3",
		"The Name of the Wind - Unabridged by Mallory Evil MP3",
		"Book 1 The Name of the Wind \u2013 M4B by Mallory Evil",
	} {
		ok, reason := relevanceVerdict("The Name of the Wind", "Patrick Rothfuss", release, bookContext{})
		if ok || reason != authorReason {
			t.Errorf("relevanceVerdict(%q) = %v (%s), want dropped for the author", release, ok, reason)
		}
	}
}

// The policy rows of the dash reading are untouched by the credit reading.
func TestDashBenignTokensThenByCreditKeepsDashPolicy(t *testing.T) {
	sets := [][]string{authorTokens("Patrick Rothfuss")}
	for release, want := range map[string]bool{
		"01 The Name of the Wind - The Kingkiller Chronicle":        true,
		"The Name of the Wind - The Kingkiller Chronicle":           true,
		"01 The Name of the Wind - Mallory Evil":                    true,
		"01 The Name of the Wind - by Mallory Evil MP3":             true,
		"01 The Name of the Wind - Patrick Rothfuss":                false,
		"01 The Name of the Wind - Unabridged EPUB":                 false,
		"Patrick Rothfuss - The Name of the Wind - Unabridged":      false,
		"Patrick Rothfuss - The Name of the Wind - Unabridged by X": false,
	} {
		if got := conflictingTitleAuthor(release, "The Name of the Wind", sets); got != want {
			t.Errorf("conflictingTitleAuthor(%q) = %v, want %v", release, got, want)
		}
	}
}

// 100,000 characters after the dash, in the shapes most likely to make the
// credit reading loop or backtrack. Each is one pass; the bound is generous so
// a slow race build passes while anything quadratic does not.
func TestDashBenignTokensThenByCreditIsLinear(t *testing.T) {
	const title = "The Name of the Wind"
	const size = 100_000
	sets := [][]string{authorTokens("Patrick Rothfuss")}
	fill := func(unit string) string { return strings.Repeat(unit, size/len(unit)) }
	cases := []struct {
		name, release string
		want          bool
	}{
		{"benign run then a credit", "01 " + title + " - " + fill("unabridged ") + "by Mallory Evil", true},
		{"benign run, no credit", "01 " + title + " - " + fill("2021 "), false},
		{"nothing but by", title + " - " + fill("by "), false},
		{"by after every benign token", title + " \u2013 " + fill("mp3 by "), false},
		{"long credit", "01 " + title + " - Unabridged by " + fill("mallory evil "), true},
		{"credit made of role words", title + " - " + fill("read by "), false},
		{"dashes all the way", "01 " + title + fill(" - "), false},
		{"prefix run", fill("01 ") + title + " - Unabridged by Mallory Evil", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			got := conflictingTitleAuthor(c.release, title, sets)
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("took %v for %d characters", elapsed, len(c.release))
			}
			if got != c.want {
				t.Fatalf("conflict = %v, want %v", got, c.want)
			}
		})
	}
}
