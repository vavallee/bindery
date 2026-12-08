package indexer

import (
	"regexp"
	"slices"
	"strings"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/textutil"
)

// primaryTitle returns the portion of title before the first colon (used for
// subtitle handling — "Dune: Messiah" → "Dune"). If there's no colon the full
// title is returned.
func primaryTitle(title string) string {
	if i := strings.Index(title, ":"); i > 0 {
		return strings.TrimSpace(title[:i])
	}
	return title
}

// volumeNumberAgrees keeps the cross spelling volume match (keywordPattern)
// from accepting a different volume.
//
// The volume number is under three bytes for volumes 1 to 99, so SigWords
// drops it and the keyword matchers never compare it. Before volume markers
// matched across spellings, a "Vol 16" release for a "Volume 17" title was
// rejected purely because "volume" was missing from it. That was an accident,
// but it was a rejection, and the cross spelling match must not turn it into
// an accept.
//
// So: when title names a volume marker followed by a number, and the release
// does not carry that exact marker spelling (so any keyword hit on the marker
// came through the cross spelling match), the release must carry some
// spelling of the marker followed by the same number. A release that carries
// the title's own spelling is left exactly as it was judged before. title is
// the raw title string the keywords came from; normRelease is NormalizeRelease
// output.
func volumeNumberAgrees(normRelease, title string) bool {
	tt := strings.Fields(NormalizeRelease(title))
	spelling, number := "", ""
	for i, tok := range tt {
		if newznab.IsVolumeMarker(tok) {
			spelling = tok
			if i+1 < len(tt) {
				number = tt[i+1]
			}
			break
		}
	}
	if spelling == "" || number == "" {
		return true
	}
	rt := strings.Fields(normRelease)
	for _, tok := range rt {
		if tok == spelling {
			return true
		}
	}
	for i, tok := range rt {
		if newznab.IsVolumeMarker(tok) && i+1 < len(rt) && sameVolumeNumber(rt[i+1], number) {
			return true
		}
	}
	return false
}

// sameVolumeNumber compares two volume tokens, ignoring zero padding when both
// are numbers ("07" is "7"). Anything else must match exactly.
func sameVolumeNumber(a, b string) bool {
	if isAllDigits(a) && isAllDigits(b) {
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	}
	return a == b
}

// stripPossessivePrefix removes a leading "Author's " possessive from a book
// title when the author's name (or a portion of it) forms the possessive
// opener. For example, "Tom Clancy's Rainbow Six" with author "Tom Clancy"
// returns "Rainbow Six". This prevents "clancys" from appearing as a keyword
// and failing to match releases named "Tom Clancy - Rainbow Six".
//
// The comparison is case-insensitive. Both ASCII apostrophes (') and Unicode
// right-single-quotation-marks (’) are recognised as the possessive
// marker. The function tries the full author name first, then each leading
// prefix (first name, first+second name, etc.) in descending length order,
// accepting the longest match. If no possessive prefix is found the original
// title is returned unchanged.
func stripPossessivePrefix(title, author string) string {
	if title == "" || author == "" {
		return title
	}
	// Normalise apostrophe variants so we only need to test one form.
	normTitle := strings.ReplaceAll(title, "’", "'")
	lowerTitle := strings.ToLower(normTitle)

	authorFields := strings.Fields(author)
	// Try longest prefix down to a single word (must be ≥ 2 chars to avoid
	// matching short words that happen to be possessive).
	for n := len(authorFields); n >= 1; n-- {
		prefix := strings.ToLower(strings.Join(authorFields[:n], " ")) + "'s "
		if strings.HasPrefix(lowerTitle, prefix) {
			// Slice normTitle (not title): both use ASCII apostrophe, so
			// len(prefix) is a valid byte offset into normTitle. Slicing the
			// original title mis-aligns when it contains a Unicode
			// right-single-quotation-mark (3 bytes vs ASCII 1 byte).
			stripped := strings.TrimSpace(normTitle[len(prefix):])
			if stripped != "" {
				return stripped
			}
		}
	}
	return title
}

// authorTokens splits an author name into a (significant, all-lowercased)
// token list suitable for word-boundary matching. The name is passed through
// NormalizeRelease first so the tokens live in the same alphabet as the
// normalized release strings they are matched against: interior punctuation
// becomes a token boundary exactly as it does on the release side. Previously
// only edge punctuation was trimmed, so "J.R.R. Tolkien" produced the token
// "j.r.r" — which can never occur in a NormalizeRelease haystack (dots
// collapse to spaces there), making every all-tokens author match fail and
// zeroing out single-keyword-title searches for such authors (#1608).
// Hyphenated first names ("Mary-Kate") had the same defect.
//
// Significant means >=3 chars of letters/digits; shorter tokens (typically
// initials like "R." or "R") are treated as optional and dropped, so the
// compact dotted form decomposes exactly like the spaced "J. R. R. Tolkien".
// Umlauts are KEPT (textutil.FoldForKeyword, not NormalizeRelease): "Müller"
// yields "müller", which keywordPattern matches as mueller, muller or müller,
// while the ASCII "Mueller" yields "mueller" and means that spelling only. A
// token is a keyword, not a release string; see conflictingTitleAuthor for the
// one place that compares one to a release word. Returns nil for
// empty / all-initials input — the caller should fall back to surname-only
// behaviour.
func authorTokens(author string) []string {
	if author == "" {
		return nil
	}
	var out []string
	for _, w := range strings.Fields(textutil.FoldForKeyword(author)) {
		if len(w) >= 3 {
			out = append(out, w)
		}
	}
	return out
}

// authorMatchesRelease reports whether the normalized release plausibly
// belongs to the requested author. The check is:
//   - Empty author tokens: caller-defined; this function returns false.
//   - 1 significant token (single-name pseudonym, e.g. "Plato"): word-boundary
//     match on that token.
//   - 2+ significant tokens: accept a contiguous "first ... last" phrase
//     match (preferred), or — as a fallback — every significant token at a
//     word boundary anywhere in the release.
//
// Initials (tokens <3 chars like "R." in "George R. R. Martin") have already
// been stripped by authorTokens, so they are effectively optional: a release
// named "George Martin ..." matches "George R. R. Martin".
func authorMatchesRelease(normResult string, tokens []string) bool {
	switch len(tokens) {
	case 0:
		return false
	case 1:
		return WordBoundaryRegex(tokens[0]).MatchString(normResult)
	default:
		// Prefer contiguous "first ... last" phrase.
		if ContainsPhrase(normResult, tokens) {
			return true
		}
		// Fallback: every significant token must appear at a word boundary.
		for _, tok := range tokens {
			if !WordBoundaryRegex(tok).MatchString(normResult) {
				return false
			}
		}
		return true
	}
}

// seriesMarkerTokens are words that legitimately sit before the title in a
// release name as part of a series/sequence label ("Book 1 - Title",
// "Vol. 2 Title", German "Band 3 Titel"). They carry no evidence that the
// phrase belongs to a different work, so matchAnchored treats them as benign
// prefix filler alongside numbers and stop words.
var seriesMarkerTokens = map[string]bool{
	"book": true, "vol": true, "volume": true, "part": true, "tome": true, "band": true,
}

// isAllDigits reports whether s is non-empty and consists only of ASCII digits.
func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

// benignPrefixToken reports whether tok, appearing before the matched title in
// a release name, is compatible with the release actually BEING that title:
// the requested author's tokens, bare numbers (series indices, years), tokens
// SigWords itself would discard (stop words, initials, "01"), and generic
// series markers ("book", "vol", …). Anything else is a real foreign word —
// most likely part of a different work's longer title.
func benignPrefixToken(tok string, authorToks []string) bool {
	if isAllDigits(tok) {
		return true
	}
	if len(newznab.SigWords(tok)) == 0 {
		return true
	}
	if seriesMarkerTokens[tok] {
		return true
	}
	for _, a := range authorToks {
		if WordBoundaryRegex(a).MatchString(tok) {
			return true
		}
	}
	return false
}

// matchAnchored reports whether re's leftmost match in normResult is preceded
// only by benign tokens (see benignPrefixToken). Legitimate release naming
// puts the author, a series label, or nothing before the title; a title
// embedded mid-way through a longer different title ("Reborn as an Assassin's
// Apprentice" for "Assassin's Apprentice") has that other work's words in
// front. Checking the leftmost match is sufficient: prefixes only grow, so a
// foreign word before the first match precedes every later match too.
func matchAnchored(normResult string, re *regexp.Regexp, authorToks []string) bool {
	loc := re.FindStringIndex(normResult)
	if loc == nil {
		return false
	}
	for _, tok := range strings.Fields(normResult[:loc[0]]) {
		if !benignPrefixToken(tok, authorToks) {
			return false
		}
	}
	return true
}

// titleExtensionConnectives are the words that, sitting immediately AFTER a
// single-word title inside a release name, carry it on into a longer, different
// title: "Treasure" -> "The Treasure of Khan" (#1731).
//
// Articles ("a", "an", "the") are deliberately excluded, and so is "by". An
// article that belongs to a longer title sits BEFORE the requested word ("The
// Treasure of Khan"), where the prefix check already looks; AFTER the word it
// almost always opens a trailing descriptor that a release appends to the real
// title -- "Outliers: The Story of Success", "Treasure - A Dirk Pitt Novel".
// Treating those as extensions would reject the correct release for a large
// class of one-word titles. "by" introduces the author, for the same reason.
// An "or" that opens the book's alternate title does not extend it either
// (see opensAlternateTitle).
var titleExtensionConnectives = map[string]bool{
	"of": true, "and": true, "or": true, "in": true, "on": true,
	"at": true, "to": true, "for": true, "from": true,
}

// releaseMetaTokens are release-name words that describe the FILE rather than
// the work: bitrate/encoding markers, edition and narration qualifiers. Like
// years, formats and series markers they carry no evidence that the release is
// a different book, so they are benign wherever they trail a title.
var releaseMetaTokens = map[string]bool{
	"kbps": true, "kbit": true, "vbr": true, "abr": true,
	"khz": true, "mono": true, "stereo": true, "bitrate": true,
	"retail": true, "unabridged": true, "abridged": true, "complete": true,
	"audiobook": true, "audio": true, "ebook": true, "edition": true,
	"read": true, "narrated": true, "narrator": true, "novel": true,
}

// benignTrailingToken reports whether tok, appearing after a connective that
// follows the matched title, is compatible with the release still BEING that
// title. It extends benignPrefixToken (author tokens, bare numbers, stop words,
// series markers) with the vocabulary that only ever trails a title: file
// formats, the bitrate/edition markers above, and release language tags. A word
// outside all of those is a real foreign word -- the rest of a longer title.
func benignTrailingToken(tok string, authorToks []string) bool {
	if benignPrefixToken(tok, authorToks) {
		return true
	}
	if releaseMetaTokens[tok] {
		return true
	}
	// Digit-led tokens are sizes, bitrates and disc counts ("64kbps", "128k",
	// "3cd"); benignPrefixToken already covers the bare-number form. No title
	// word starts with a digit.
	if tok[0] >= '0' && tok[0] <= '9' {
		return true
	}
	if _, ok := releaseLanguageTags[tok]; ok {
		return true
	}
	for _, f := range formatTokens {
		if tok == f {
			return true
		}
	}
	return false
}

// keywordExtendsIntoLongerTitle reports whether every occurrence of kw in
// normResult is immediately followed by a connective plus a further significant
// word, i.e. the release title does not stop at kw but runs on into a longer,
// different work: "the treasure of khan" for the book "Treasure" (#1731).
//
// This is the right-hand counterpart to matchAnchored, and it exists because
// author corroboration structurally cannot separate these two: "The Treasure of
// Khan" is by the same Clive Cussler as "Treasure", so the author check added
// by #1539 and #1063 passes for both. A single-word title carries no phrase
// context either, so without this it matches every longer title in its author's
// catalogue that happens to contain that word.
//
// The scan stops at the FIRST significant word after the connective and asks
// only whether that word is benign (see benignTrailingToken); it deliberately
// does not read on to the end of the release. Reading further would find the
// narrator, release group or scene tag of a perfectly correct release and
// reject it.
//
// Only a release where EVERY occurrence extends is rejected: one clean
// occurrence of the word is enough to believe the release names the book.
//
// raw is the release name normResult was folded from. It is read only to tell
// an alternate title ("Frankenstein; or, The Modern Prometheus") from a longer
// title (see opensAlternateTitle). otherTitles are the author's other library
// books: an "or" followed by one of their names is a different book, however
// it is punctuated (see namesOtherTitle).
func keywordExtendsIntoLongerTitle(raw, normResult, kw string, authorToks, otherTitles []string) bool {
	re := WordBoundaryRegex(kw)
	toks := strings.Fields(normResult)
	found := false
	for i, tok := range toks {
		if !re.MatchString(tok) {
			continue
		}
		found = true
		if !extendsAfter(toks, i, authorToks) {
			return false
		}
		// Only an occurrence that would otherwise be rejected needs the raw
		// punctuation, so the release is tokenised here and not before.
		if rawToks, rawOK := tokenizeRelease(raw); rawOK && opensAlternateTitle(rawToks, i+1) &&
			!namesOtherTitle(toks, i, kw, otherTitles) {
			return false
		}
	}
	return found
}

// opensAlternateTitle reports whether the token at index i is an "or" that
// opens the book's alternate title rather than a longer, different title:
// "Frankenstein; or, The Modern Prometheus", "The Hobbit, or There and Back
// Again", "Frankenstein or The Modern Prometheus". The "or" counts when a comma
// or semicolon sits right before it, or an article right after it. A bare
// "or" between two words ("Truth or Dare") still extends the title.
func opensAlternateTitle(toks []relTok, i int) bool {
	if i >= len(toks) || toks[i].text != "or" {
		return false
	}
	if strings.ContainsAny(toks[i].sep, ",;") {
		return true
	}
	if i+1 < len(toks) {
		switch toks[i+1].text {
		case "the", "a", "an":
			return true
		}
	}
	return false
}

// namesOtherTitle reports whether the words after the "or" at toks[i+1] spell
// out another of the author's library books that begins with the wanted
// keyword: "Truth or The Consequences" and "Truth, or Dare" for Truth, "Dune
// or the Messiah" for a library holding "Dune Messiah". It compares what the
// other title carries after the keyword, with "or" and articles dropped, to
// what the release carries after its "or", articles dropped, as a prefix. It
// vetoes the alternate title reading, so such a release stays rejected.
func namesOtherTitle(toks []string, i int, kw string, otherTitles []string) bool {
	if len(otherTitles) == 0 || i+2 >= len(toks) {
		return false
	}
	after := dropOrArticles(toks[i+2:], false)
	if len(after) == 0 {
		return false
	}
	re := WordBoundaryRegex(kw)
	for _, o := range otherTitles {
		ot := strings.Fields(NormalizeRelease(o))
		if len(ot) < 2 || !re.MatchString(ot[0]) {
			continue
		}
		rest := dropOrArticles(ot[1:], true)
		if len(rest) > 0 && len(after) >= len(rest) && slices.Equal(after[:len(rest)], rest) {
			return true
		}
	}
	return false
}

// dropOrArticles removes articles, and the word "or" when dropOr is set, so
// "or the consequences" and "consequences" compare equal.
func dropOrArticles(toks []string, dropOr bool) []string {
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		if t == "the" || t == "a" || t == "an" || (dropOr && t == "or") {
			continue
		}
		out = append(out, t)
	}
	return out
}

// extendsAfter reports whether the token at index i is followed by a
// title-extending connective and then a significant, non-benign word.
// Insignificant words between the two ("of the khan") are skipped.
func extendsAfter(toks []string, i int, authorToks []string) bool {
	if i+1 >= len(toks) || !titleExtensionConnectives[toks[i+1]] {
		return false
	}
	for _, tok := range toks[i+2:] {
		if len(newznab.SigWords(tok)) == 0 {
			continue
		}
		return !benignTrailingToken(tok, authorToks)
	}
	// The connective ends the release name; there is nothing to extend into.
	return false
}

// titleMatchesResult returns true if the normalized result contains the
// significant words of the title either as a contiguous phrase or (for
// multi-word titles as a fallback) with every significant word appearing at
// a word boundary. A single-significant-word title additionally requires the
// author to be present (first+last for multi-token authors, surname-only for
// single-token authors; see authorMatchesRelease) and requires the release
// title not to run PAST that word into a longer, different title (see
// keywordExtendsIntoLongerTitle).
//
// A phrase or in-order hit alone is only trusted when it is ANCHORED (see
// matchAnchored): a release whose title merely embeds the requested title
// inside a longer, different one ("Reborn as an Assassin's Apprentice, Vol. 1
// by okiuta" for Robin Hobb's "Assassin's Apprentice", #1539) must name the
// requested author somewhere to be accepted. Requiring the author on EVERY
// phrase hit was considered and rejected — releases titled with just the book
// title and no author are a large legitimate class — so the author demand
// kicks in only when foreign words precede the phrase. Known tradeoff: a
// "SeriesName 01 - Title" release that names neither the author nor a bare
// series marker is now rejected; a wrong grab imports the wrong book, a missed
// grab retries on another release.
func titleMatchesResult(raw, normResult string, titleKws []string, authorToks, otherTitles []string, allowKwFallback bool) bool {
	switch len(titleKws) {
	case 0:
		return authorMatchesRelease(normResult, authorToks)
	case 1:
		if !WordBoundaryRegex(titleKws[0]).MatchString(normResult) {
			return false
		}
		// The word is present, but does the release title stop there? If it
		// runs on into a longer title the release is a different book by (very
		// often) the same author, which no amount of author checking can catch
		// (#1731). See keywordExtendsIntoLongerTitle.
		if keywordExtendsIntoLongerTitle(raw, normResult, titleKws[0], authorToks, otherTitles) {
			return false
		}
		if len(authorToks) == 0 {
			// No author tokens to anchor on — accept (can't do better).
			return true
		}
		return authorMatchesRelease(normResult, authorToks)
	default:
		if ContainsPhrase(normResult, titleKws) {
			if len(authorToks) == 0 {
				// No author tokens to corroborate with — accept (can't do better).
				return true
			}
			return matchAnchored(normResult, phraseRegex(titleKws), authorToks) ||
				authorMatchesRelease(normResult, authorToks)
		}
		if !allowKwFallback {
			return false
		}
		for _, kw := range titleKws {
			if !WordBoundaryRegex(kw).MatchString(normResult) {
				return false
			}
		}
		// All title words are present but not contiguous. Weak evidence: a
		// different work can contain the same words REORDERED ("Keep Your Doors
		// Locked" vs "Locked Doors"; "Secrets of the Human Body" vs "Body of
		// Secrets"). Accept only if the author anchors it, or the words appear in
		// title order (legit stop-word-separated titles like "The Lord of the
		// Rings") — and, mirroring the phrase branch, the in-order hit itself
		// must be anchored so an embedded title can't sneak back in through
		// this weaker path.
		if len(authorToks) > 0 && authorMatchesRelease(normResult, authorToks) {
			return true
		}
		if !containsInOrder(normResult, titleKws) {
			return false
		}
		return len(authorToks) == 0 || matchAnchored(normResult, inOrderRegex(titleKws), authorToks)
	}
}
