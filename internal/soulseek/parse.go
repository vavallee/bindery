package soulseek

import (
	"regexp"
	"strings"
	"unicode"
)

// Wanted is the book a search is for. Both fields are empty for a free text
// search, which then has nothing to tell the sides of "A - B" apart.
type Wanted struct{ Title, Author string }

// nameParts is what a release name was read as. An empty field means the name
// did not say, not that it is missing.
type nameParts struct{ author, title string }

// Peers name folders "Author - Title" and "Title - Author" about equally, so
// the order cannot be assumed. parseName reads a folder or file name against
// the wanted book: a side that carries the wanted author's words is the
// author, a side that carries the wanted title's words is the title. When
// neither side can be tied to the wanted book it leaves author and title empty
// rather than guess; the whole name is still in the result's Title, which is
// what the relevance filter and the ranker read.
func parseName(name string, w Wanted) nameParts {
	s := normalizeName(name)
	groups, s := stripGroups(s)
	segs := splitSegments(s)
	switch len(segs) {
	case 0:
		return nameParts{}
	case 1:
		return parseSingle(segs[0], groups, w)
	}
	return orient(segs, w)
}

var (
	dashVariants = strings.NewReplacer("\u2010", "-", "\u2011", "-", "\u2012", "-", "\u2013", "-", "\u2014", "-", "\u2015", "-")
	groupRe      = regexp.MustCompile(`[\[\(\{]([^\[\]\(\)\{\}]*)[\]\)\}]`)
	segmentSplit = regexp.MustCompile(`\s+-\s+`)
	bySplit      = regexp.MustCompile(`(?i)^(.+?)\s+by\s+(.+)$`)
	multiSpace   = regexp.MustCompile(`\s+`)
	yearRe       = regexp.MustCompile(`^(19|20)\d{2}$`)
	bitrateRe    = regexp.MustCompile(`(?i)^\d{2,4}\s*(kbps|kbit|k)$`)
	trailingTag  = regexp.MustCompile(`(?i)[\s,]+(\d{2,4}\s*kbps|vbr|cbr|unabridged|abridged|audiobook|ebook|retail|mp3|m4b|m4a|ogg|opus|epub|azw3|azw|mobi|pdf|djvu|fb2)$`)
)

// tagWords are the words of a name part that describe the file, not the book.
var tagWords = map[string]bool{
	"unabridged": true, "abridged": true, "audiobook": true, "audio": true, "book": true, "ebook": true,
	"retail": true, "vbr": true, "cbr": true, "mp3": true, "m4b": true, "m4a": true, "ogg": true, "opus": true,
	"epub": true, "azw3": true, "azw": true, "mobi": true, "pdf": true, "djvu": true, "fb2": true,
}

func normalizeName(s string) string {
	s = dashVariants.Replace(s)
	s = strings.ReplaceAll(s, "_", " ")
	// A release style name has dots for spaces and no spaces at all. A name with
	// spaces keeps its dots, which are initials ("J.R.R. Tolkien").
	if !strings.Contains(s, " ") && strings.Count(s, ".") >= 2 {
		s = dropTrailingYear(strings.ReplaceAll(s, ".", " "))
	}
	return strings.TrimSpace(multiSpace.ReplaceAllString(s, " "))
}

// stripGroups removes every bracketed group and returns the ones that are not
// tags. A group that holds a tag (year, bitrate, format) is dropped.
func stripGroups(s string) ([]string, string) {
	var groups []string
	s = groupRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := strings.TrimSpace(m[1 : len(m)-1])
		if inner != "" && !isTag(inner) {
			groups = append(groups, inner)
		}
		return " "
	})
	return groups, strings.TrimSpace(multiSpace.ReplaceAllString(s, " "))
}

// partMarkerRe is a segment that only says which part or disc of a book a file
// is ("Part One", "Disc A", "Pt II").
var partMarkerRe = regexp.MustCompile(`(?i)^(cd|disc|disk|part|pt|vol|volume)[\s._-]*(` + markerNumber + `)$`)

func isTag(s string) bool {
	if partMarkerRe.MatchString(strings.TrimSpace(s)) {
		return true
	}
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return unicode.IsSpace(r) || r == ',' })
	if len(fields) == 0 {
		return true
	}
	for _, f := range fields {
		if !yearRe.MatchString(f) && !bitrateRe.MatchString(f) && !tagWords[f] {
			return false
		}
	}
	return true
}

// splitSegments splits a name on " - ", drops the segments that are tags and
// strips trailing tag words from the rest.
func splitSegments(s string) []string {
	var out []string
	for _, seg := range segmentSplit.Split(s, -1) {
		seg = strings.TrimSpace(seg)
		for {
			t := strings.TrimSpace(trailingTag.ReplaceAllString(seg, ""))
			if t == seg {
				break
			}
			seg = t
		}
		seg = strings.Trim(seg, " -,")
		if seg == "" || isTag(seg) {
			continue
		}
		out = append(out, seg)
	}
	return out
}

// parseSingle reads a name with no " - " in it. The author can still be named
// in parentheses, joined with underscores, or after "by".
func parseSingle(whole string, groups []string, w Wanted) nameParts {
	if w.Author != "" {
		for _, g := range groups {
			if authorMatch(g, w.Author) {
				return nameParts{author: g, title: whole}
			}
		}
	}
	if m := bySplit.FindStringSubmatch(whole); m != nil {
		if p, ok := confirmed([]string{m[1], m[2]}, w); ok {
			return p
		}
	}
	if w.Author != "" {
		if p, ok := splitAuthorEdge(whole, w); ok {
			return p
		}
	}
	return nameParts{title: whole}
}

// splitAuthorEdge finds the wanted author's words at the start or the end of a
// name that has no separator ("Andy Weir Project Hail Mary").
func splitAuthorEdge(whole string, w Wanted) (nameParts, bool) {
	fields := strings.Fields(whole)
	want := tokenSet(tokens(w.Author))
	if len(want) == 0 {
		return nameParts{}, false
	}
	for k := 1; k < len(fields) && k <= 6; k++ {
		for _, front := range []bool{true, false} {
			var head, rest []string
			if front {
				head, rest = fields[:k], fields[k:]
			} else {
				head, rest = fields[len(fields)-k:], fields[:len(fields)-k]
			}
			if !sameSet(tokenSet(tokens(strings.Join(head, " "))), want) {
				continue
			}
			title := strings.Join(rest, " ")
			if w.Title != "" && !titleMatch(title, w.Title) {
				continue
			}
			return nameParts{author: strings.Join(head, " "), title: title}, true
		}
	}
	return nameParts{}, false
}

// orient reads two or more sides of a name against the wanted book.
func orient(segs []string, w Wanted) nameParts {
	p, _ := confirmed(segs, w)
	return p
}

// confirmed returns the reading of segs the wanted book supports, and false
// when it supports none, in which case the returned parts are empty.
func confirmed(segs []string, w Wanted) (nameParts, bool) {
	// Score every side as a title and as an author, then take the pair of two
	// different sides that fits best. "Robert Jordan - Jordan" has the title
	// word in both sides; only one reading gives the whole author name to the
	// author and the whole title to the title.
	tScore := make([]int, len(segs))
	aScore := make([]int, len(segs))
	for i, s := range segs {
		if w.Title != "" {
			tScore[i] = titleScore(s, w.Title)
		}
		if w.Author != "" {
			aScore[i] = authorScore(s, w.Author)
		}
	}
	ti, ai, best := -1, -1, 0
	for i := range segs {
		for j := range segs {
			if i != j && tScore[i] > 0 && aScore[j] > 0 && tScore[i]+aScore[j] > best {
				ti, ai, best = i, j, tScore[i]+aScore[j]
			}
		}
	}
	if ti < 0 {
		// One side only is tied to the wanted book.
		for i := range segs {
			if tScore[i] > 0 && (ti < 0 || tScore[i] > tScore[ti]) {
				ti = i
			}
		}
		for i := range segs {
			if i != ti && aScore[i] > 0 && (ai < 0 || aScore[i] > aScore[ai]) {
				ai = i
			}
		}
	}
	others := func() []string {
		var o []string
		for i, s := range segs {
			if i != ti && i != ai {
				o = append(o, s)
			}
		}
		return o
	}
	switch {
	case ti >= 0 && ai >= 0:
		return nameParts{author: segs[ai], title: segs[ti]}, true
	case ai >= 0:
		if o := others(); len(o) == 1 {
			return nameParts{author: segs[ai], title: o[0]}, true
		}
		return nameParts{author: segs[ai]}, true
	case ti >= 0:
		if o := others(); len(o) == 1 {
			return nameParts{author: o[0], title: segs[ti]}, true
		}
		return nameParts{title: segs[ti]}, true
	}
	return nameParts{}, false
}

// titleScore is 0 when seg lacks a word of the wanted title (before its
// subtitle), 2 when it is exactly those words and 1 when it holds more.
func titleScore(seg, title string) int {
	if !titleMatch(seg, title) {
		return 0
	}
	if i := strings.Index(title, ":"); i > 0 {
		title = title[:i]
	}
	if sameSet(tokenSet(tokens(seg)), tokenSet(tokens(title))) {
		return 2
	}
	return 1
}

// authorScore is 0 when seg is not the wanted author, 2 for every word of the
// name and 1 for the surname alone.
func authorScore(seg, author string) int {
	if !authorMatch(seg, author) {
		return 0
	}
	if containsAll(tokenSet(tokens(seg)), tokens(author)) {
		return 2
	}
	return 1
}

// titleMatch reports whether seg holds every word of the wanted title before
// its subtitle.
func titleMatch(seg, title string) bool {
	if i := strings.Index(title, ":"); i > 0 {
		title = title[:i]
	}
	want := tokens(title)
	return len(want) > 0 && containsAll(tokenSet(tokens(seg)), want)
}

// authorMatch reports whether seg is the wanted author: all the author's words,
// in any order and with or without a comma, or the surname alone.
func authorMatch(seg, author string) bool {
	want := tokens(author)
	if len(want) == 0 {
		return false
	}
	have := tokenSet(tokens(seg))
	if containsAll(have, want) {
		return true
	}
	wantSet := tokenSet(want)
	return len(have) > 0 && have[want[len(want)-1]] && containsAll(wantSet, keys(have))
}

func tokens(s string) []string {
	s = strings.NewReplacer("'", "", "\u2019", "").Replace(strings.ToLower(s))
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func tokenSet(t []string) map[string]bool {
	m := make(map[string]bool, len(t))
	for _, x := range t {
		m[x] = true
	}
	return m
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func containsAll(have map[string]bool, want []string) bool {
	for _, x := range want {
		if !have[x] {
			return false
		}
	}
	return true
}

func sameSet(a, b map[string]bool) bool {
	return len(a) == len(b) && containsAll(a, keys(b))
}

// dropTrailingYear removes a year that sits among the closing tag words of a
// dotted release name ("Andy.Weir.Project.Hail.Mary.2021.M4B"). A year inside a
// spaced name is left alone, because it can be the title ("Blade Runner 2049").
func dropTrailingYear(s string) string {
	f := strings.Fields(s)
	i := len(f)
	for i > 1 && isTag(f[i-1]) && !yearRe.MatchString(f[i-1]) {
		i--
	}
	if i > 1 && yearRe.MatchString(f[i-1]) {
		f = append(f[:i-1], f[i:]...)
	}
	return strings.Join(f, " ")
}
