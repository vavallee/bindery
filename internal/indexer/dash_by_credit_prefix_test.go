package indexer

import (
	"strings"
	"testing"
	"time"
)

// The shape this fix is about, by name: a benign prefix, the title, a dash,
// release details, then a credit for someone else. Dropped for the author, and
// kept when the credit is the wanted author, a surname, or has a role word.
func TestPrefixedDashReleaseDetailsThenByCredit(t *testing.T) {
	const title, author = "The Name of the Wind", "Patrick Rothfuss"
	for _, release := range []string{
		"01 The Name of the Wind - Unabridged by Mallory Evil MP3",
		"01 The Name of the Wind - 2021 by Mallory Evil",
		"01 The Name of the Wind - Retail by Mallory Evil EPUB",
		"01 The Name of the Wind - German by Mallory Evil EPUB",
		"01 The Name of the Wind \u2013 M4B by Mallory Evil",
		"Book 1 The Name of the Wind \u2013 M4B by Mallory Evil",
		"Vol. 1 The Name of the Wind \u2014 Unabridged by Mallory Evil MP3",
	} {
		if ok, reason := relevanceVerdict(title, author, release, bookContext{}); ok || reason != authorReason {
			t.Errorf("relevanceVerdict(%q) = %v (%s), want dropped for the author", release, ok, reason)
		}
		if !conflictingTitleAuthor(release, title, [][]string{authorTokens(author)}) {
			t.Errorf("conflictingTitleAuthor(%q) = false, want true", release)
		}
		if conflictingTitleAuthor(release, title, nil) {
			t.Errorf("conflictingTitleAuthor(%q) = true with no author to conflict with", release)
		}
		alias := [][]string{authorTokens(author), authorTokens("Mallory Evil")}
		if conflictingTitleAuthor(release, title, alias) {
			t.Errorf("conflictingTitleAuthor(%q) = true although the credit matches an alias", release)
		}
	}
	for _, release := range []string{
		"01 The Name of the Wind - Unabridged by Patrick Rothfuss MP3",
		"01 The Name of the Wind \u2013 M4B by Patrick Rothfuss",
		"01 The Name of the Wind - Unabridged by Rothfuss MP3",
		"01 The Name of the Wind - Unabridged read by Mallory Evil MP3",
		"01 The Name of the Wind - Unabridged MP3",
		// Without a prefix the dash reading stops at the release detail.
		"The Name of the Wind - Unabridged by Mallory Evil MP3",
		"The Name of the Wind \u2013 M4B by Mallory Evil",
		"The Name of the Wind - Unabridged by Nick Podehl",
	} {
		if conflictingTitleAuthor(release, title, [][]string{authorTokens(author)}) {
			t.Errorf("conflictingTitleAuthor(%q) = true, want false", release)
		}
	}
}

// 100,000 characters around the dash, in the shapes most likely to make the
// readings loop or backtrack. The bound is generous so a slow race build
// passes while anything quadratic does not.
func TestPrefixedDashByCreditIsLinear(t *testing.T) {
	const title = "The Name of the Wind"
	const size = 100_000
	sets := [][]string{authorTokens("Patrick Rothfuss")}
	fill := func(unit string) string { return strings.Repeat(unit, size/len(unit)) }
	cases := []struct {
		name, release string
		want          bool
	}{
		{"credit right after the detail", "01 " + title + " - Unabridged by Mallory Evil " + fill("mp3 "), true},
		{"long credit", "01 " + title + " - Unabridged by " + fill("mallory evil "), true},
		{"benign run, credit out of reach", "01 " + title + " - " + fill("unabridged ") + "by Mallory Evil", false},
		{"benign run, no credit", "01 " + title + " - " + fill("2021 "), false},
		{"nothing but by", "01 " + title + " - " + fill("by "), false},
		{"by after every format", "01 " + title + " \u2013 " + fill("mp3 by "), false},
		{"role word credits", "01 " + title + " - " + fill("read by "), false},
		{"dashes all the way", "01 " + title + fill(" - "), false},
		{"prefix run", fill("01 ") + title + " - Unabridged by Mallory Evil", true},
		{"no prefix, benign run then a credit", title + " - " + fill("unabridged ") + "by Mallory Evil", false},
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

// FuzzConflictingTitleAuthor feeds arbitrary release names to the attribution
// readings. Nothing may panic, a release cannot conflict when no author was
// asked for, and without a benign prefix a release detail right after the dash
// keeps the release whatever follows it.
func FuzzConflictingTitleAuthor(f *testing.F) {
	for _, seed := range []string{
		"",
		"01 The Name of the Wind - Unabridged by Mallory Evil MP3",
		"The Name of the Wind - Unabridged by Mallory Evil MP3",
		"The Name of the Wind - Unabridged by Patrick Rothfuss",
		"01 The Name of the Wind \u2013 M4B by Mallory Evil",
		"Book 1 The Name of the Wind \u2014 German by Mallory Evil EPUB",
		"01 The Name of the Wind - 2021 by",
		"01 The Name of the Wind - by by by",
		"01 The Name of the Wind - Unabridged read by John Lee",
		"The Name of the Wind by Mallory Evil",
		"01 The Name of the Wind - - - ",
		"01 The Name of the Wind - \xff\xfe by \x00",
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
		unprefixed := title + " - Unabridged " + release
		if strings.Contains(release, " - ") || strings.Contains(release, " \u2013 ") || strings.Contains(release, " \u2014 ") {
			return
		}
		if conflictingTitleAuthor(unprefixed, title, sets) {
			t.Fatalf("unprefixed release with a release detail after the dash conflicts: %q", unprefixed)
		}
	})
}
