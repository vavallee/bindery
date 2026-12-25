package indexer

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// ParsedRelease holds metadata extracted from a release/NZB title.
type ParsedRelease struct {
	Normalized   string
	Year         int
	Format       string
	Retail       bool
	Unabridged   bool
	Abridged     bool
	ReleaseGroup string
	ISBN         string
	ASIN         string // Audible ASIN when embedded in the release title
}

var (
	multiSpaceRe = regexp.MustCompile(`\s{2,}`)
	articleRe    = regexp.MustCompile(`\b(a|an|the|and|or|of)\b`)

	releaseYearRe  = regexp.MustCompile(`\b(19|20)\d{2}\b`)
	releaseIsbnRe  = regexp.MustCompile(`\b97[89][\-\s]?\d[\-\s]?\d{3}[\-\s]?\d{5}[\-\s]?\d\b|\b97[89]\d{10}\b`)
	releaseAsinRe  = regexp.MustCompile(`\bB[0-9A-Z]{9}\b`)
	releaseGroupRe = regexp.MustCompile(`-([A-Za-z0-9]+)\s*$`)

	formatTokens = []string{"epub", "azw3", "azw", "mobi", "pdf", "djvu", "cbr", "cbz", "fb2", "lit", "rtf", "txt", "m4b", "m4a", "flac", "mp3", "ogg"}

	regexCache = newBoundedRegexCache(regexCacheMaxEntries)
	articleSet = map[string]bool{"a": true, "an": true, "the": true, "and": true, "or": true, "of": true}
)

// regexCacheMaxEntries caps the compiled-regex cache (#2344). It used to be an
// unbounded sync.Map keyed by title tokens and generated phrase patterns, so
// every distinct token an instance had ever searched stayed resident with its
// compiled regex for the life of the process. Every other cache in the tree is
// capped (internal/metadata/ttl_cache.go on entries,
// internal/indexer/newznab/querycache.go on bytes); this one was missed.
//
// 2048 comfortably covers the working set of a single sweep — one book
// contributes a handful of title/author tokens plus one phrase and one
// in-order pattern — so the cache still absorbs the repeats it exists for.
const regexCacheMaxEntries = 2048

// compileRegex is regexp.MustCompile behind a package variable so tests can
// count how often a compile actually happens. It exists because the bug in
// #2341 was invisible from the outside: LoadOrStore(pattern,
// regexp.MustCompile(pattern)) returns the cached value but compiles the
// pattern first, every time, so the cache hit rate looked perfect while every
// call paid full price.
var compileRegex = regexp.MustCompile

// boundedRegexCache memoises compiled regexes with a hard cap on entry count.
//
// Eviction is FIFO, not LRU: a miss costs one regexp compile, which is cheap
// enough that tracking recency is not worth the extra bookkeeping on a path
// that runs once per release in the search filter loop. The ring holds the
// insertion order of the keys currently in entries; once it is full, the
// oldest key is the one at next.
type boundedRegexCache struct {
	mu      sync.Mutex
	entries map[string]*regexp.Regexp
	ring    []string
	next    int
}

func newBoundedRegexCache(max int) *boundedRegexCache {
	return &boundedRegexCache{
		entries: make(map[string]*regexp.Regexp, max),
		ring:    make([]string, 0, max),
	}
}

func (c *boundedRegexCache) load(key string) (*regexp.Regexp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	re, ok := c.entries[key]
	return re, ok
}

func (c *boundedRegexCache) store(key string, re *regexp.Regexp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; ok {
		// Already cached (two goroutines missed on the same key and both
		// compiled). Keep the existing entry so its ring slot stays valid.
		return
	}
	if len(c.ring) < cap(c.ring) {
		c.ring = append(c.ring, key)
	} else {
		delete(c.entries, c.ring[c.next])
		c.ring[c.next] = key
		c.next = (c.next + 1) % len(c.ring)
	}
	c.entries[key] = re
}

// len reports the number of cached entries. Test helper.
func (c *boundedRegexCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// NormalizeRelease lowercases s and replaces every run of non-alphanumeric
// characters with a single space, so all punctuation (dots, dashes, brackets,
// pipes, and symbols like %, !, ?, #, $) collapses to word boundaries. This
// keeps the release side symmetric with SigWords (internal/indexer/newznab):
// whatever punctuation a metadata title carries, both sides reduce it to the
// same alphanumeric tokens. Unicode letters (\p{L}) and numbers (\p{N}) are
// preserved so CJK and accented-Latin release names survive.
// Apostrophes (both ASCII ' and the Unicode ’) are stripped first so possessive
// forms in book titles ("Ender's") match the corresponding release names which
// typically omit them ("Enders"). German umlauts are transliterated to their
// ASCII equivalents (ä→ae etc.) to match the convention used by German-language
// NZB indexers like Scenenzbs.
//
// The character rewriting itself lives in textutil.FoldForTitleMatch, which is
// the ONE place the title-comparison alphabet is defined — newznab.SigWords and
// the library-scan title matcher share it. It used to be copy-pasted per call
// site, which is how #1643 (and its ancestors) happened.
func NormalizeRelease(s string) string {
	return textutil.FoldForTitleMatch(s)
}

// StripArticles removes common English articles used as connectives from an
// already-normalized string. "the sparrow" → "sparrow".
func StripArticles(s string) string {
	s = articleRe.ReplaceAllString(s, "")
	s = multiSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// wordSep is the character class separating tokens in a NormalizeRelease
// haystack: anything that is not a Unicode letter or number. It replaces `\b`
// in every matcher below.
//
// Go's regexp is RE2, where `\b` is defined against ASCII `\w` ([0-9A-Za-z_]).
// NormalizeRelease deliberately PRESERVES \p{L}/\p{N} so CJK and accented-Latin
// survive, which makes the two mutually incompatible: a position next to a
// non-ASCII letter has a non-\w rune on both sides, so it is never an ASCII
// word boundary. Any keyword whose first or last rune was non-ASCII therefore
// compiled to a regex that could not match anything, ever — "åsa", "josé",
// "nesbø", "刘慈欣" and every Cyrillic/Greek/Hebrew/Arabic token (#1642).
// German was the one script that worked, purely because transliterateUmlauts
// converts ä/ö/ü/ß to ASCII before the pattern is built, which is why this went
// unnoticed. Diacritics INTERIOR to a token ("miéville", "stanisław") always
// worked, since only the edges touch a boundary.
//
// RE2 has no lookaround, so the boundary is matched by CONSUMING the separator
// rather than asserting on it. That is safe here because every haystack is
// NormalizeRelease output (single-space-separated \p{L}/\p{N} tokens) and each
// matcher only asks whether a match exists.
const wordSep = `[^\p{L}\p{N}]`

// umlautFlexReplacer rewrites a kept umlaut as its digraph with an optional
// second letter: ä→"ae?", ö→"oe?", ü→"ue?". Both cases are listed because the
// keyword is not always lowercased on the way in (the regexes are (?i)).
var umlautFlexReplacer = strings.NewReplacer(
	"ä", "ae?", "ö", "oe?", "ü", "ue?",
	"Ä", "ae?", "Ö", "oe?", "Ü", "ue?",
)

// umlautFlexRegex turns each ä, ö or ü in an already-QuoteMeta'd keyword into
// its digraph with the "e" optional, so one regex matches the expanded release
// spelling (ä→ae, which NormalizeRelease produces from both "Müller" and
// "Mueller") and the compact one (ä→a) some NZB uploaders use.
//
// Only a real umlaut is flexible. The keyword comes from newznab.SigWords or
// authorTokens, which keep ä/ö/ü (textutil.FoldForKeyword) precisely so this
// can tell them from a digraph that was ASCII all along. Flexing every "ue"
// let "michael" match "Michal" and "samuel" match "Samul" (#3123). The price
// is that a source typed as "Mueller" no longer matches a release that says
// "Muller": a typed digraph is taken at its word. Must be called AFTER
// regexp.QuoteMeta so the inserted "?" acts as a regex quantifier.
func umlautFlexRegex(kw string) string {
	return umlautFlexReplacer.Replace(kw)
}

// volumeMarkerPattern matches any spelling of a volume marker: vol, vols,
// volume, volumes. See keywordPattern.
const volumeMarkerPattern = `(?:vol(?:ume)?s?)`

// keywordPattern returns the regex fragment for one keyword, shared by every
// title matcher (WordBoundaryRegex, phraseRegex, inOrderRegex) so they agree.
//
// A volume marker keyword (newznab.IsVolumeMarker) matches any of its
// spellings, so a title saying "Volume 17" matches a release saying "Vol 17"
// and the other way round. The callers put a word boundary on both sides, so
// "vol" still cannot match inside "volcano" or "revolution". Which VOLUME a
// cross spelling match names is checked separately, see volumeNumberAgrees.
//
// A keyword made only of digits matches the same number with any zero
// padding: "7", "07" and "007" are one number, because release names pad
// series and volume positions ("Vol 07", "Book 07") while titles usually do
// not. The callers' word boundaries keep "7" from matching inside "17" or
// "70". This is the same rule sameVolumeNumber applies to volume numbers.
//
// Every other keyword is QuoteMeta'd with the umlaut flex, exactly as before.
// lower is the keyword lowercased for the marker lookup only; the fragment
// keeps the caller's own casing so the umlaut flex sees what it always saw.
func keywordPattern(kw, lower string) string {
	if newznab.IsVolumeMarker(lower) {
		return volumeMarkerPattern
	}
	if isAllDigits(kw) {
		if n := strings.TrimLeft(kw, "0"); n != "" {
			return `0*` + n
		}
		return `0+`
	}
	return umlautFlexRegex(regexp.QuoteMeta(kw))
}

// WordBoundaryRegex returns a cached case-insensitive regex matching kw as a
// whole token in a normalized haystack. Safe for concurrent use. An ä, ö or ü
// kept in kw (see newznab.SigWords) matches its expanded (ae) and compact (a)
// NZB-name conventions; a digraph typed as ae, oe or ue matches only itself
// (#3123). See wordSep for why this is not `\b` (#1642).
func WordBoundaryRegex(kw string) *regexp.Regexp {
	if re, ok := regexCache.load(kw); ok {
		return re
	}
	re := compileRegex(`(?i)(?:^|` + wordSep + `)` + keywordPattern(kw, strings.ToLower(kw)) + `(?:` + wordSep + `|$)`)
	regexCache.store(kw, re)
	return re
}

// phraseRegex returns the cached contiguous-phrase regex for the given words:
// each word at a boundary, separated only by non-word characters, with German
// umlauts matched flexibly (a kept ä/ö/ü matches ae/a, oe/o, ue/u).
// Callers needing the match position (see matchAnchored in title_match.go) share
// this instead of rebuilding the pattern.
func phraseRegex(phrase []string) *regexp.Regexp {
	parts := make([]string, len(phrase))
	for i, w := range phrase {
		lw := strings.ToLower(w)
		parts[i] = keywordPattern(lw, lw)
	}
	// wordSep rather than \b/\W so non-ASCII words match (#1642). The inner
	// separator also swallows any word SigWords itself dropped, see phraseGap.
	pattern := `(?i)(?:^|` + wordSep + `)` + strings.Join(parts, phraseGap()) + `(?:` + wordSep + `|$)`
	// Load then Store, matching WordBoundaryRegex above. The LoadOrStore form
	// this replaces compiled the pattern before the lookup and discarded the
	// result on a hit, so a 500-result search paid 500 compiles (#2341).
	if re, ok := regexCache.load(pattern); ok {
		return re
	}
	re := compileRegex(pattern)
	regexCache.store(pattern, re)
	return re
}

// phraseGap is the separator phraseRegex puts between the words of a phrase.
//
// It is a run of non-word characters, and then optionally a word that SigWords
// would have dropped followed by another such run, repeated.
//
// The optional words are the fix for #2465. SigWords removes stop words and
// anything under three bytes, so the phrase for both "Foundation & Empire" and
// "Foundation and Empire" is [foundation empire]. Nothing removed them from the
// haystack, and the separator was non-word characters only, so a release named
// Foundation.and.Empire.1952.RETAIL.EPUB-GRP failed the phrase against its own
// book while Foundation.&.Empire passed. Every stop word spelled out in a
// release name did this, so The.Rise.of.Endymion and Bury.My.Heart.at.Wounded.Knee
// were the same miss.
//
// It cost the phrase tier rather than the whole match, since titleMatchesResult
// falls back to unordered keywords, but the phrase tier is what separates a
// real match from an incidental keyword collision.
//
// Two classes, matching the two rules in SigWords. The stop words of three
// bytes or more come from newznab.LongStopWords so there is one list rather
// than a second copy here. Everything shorter is covered by a one or two
// character run, which also picks up the words SigWords drops purely on
// length: "my", "up", "no". That run is deliberately ASCII: SigWords measures
// bytes, so a two character Cyrillic or Greek word is four bytes and is kept,
// and allowing it here would let a real word sit inside a phrase.
//
// StripArticles nearby looks like the fix and is not. Its list is a different,
// smaller set, and stripping the haystack while the phrase keeps its own rules
// would put the asymmetry back in the other direction.
func phraseGap() string {
	phraseGapOnce.Do(func() {
		alts := append([]string{`[A-Za-z0-9]{1,2}`}, newznab.LongStopWords()...)
		phraseGapPattern = wordSep + `+(?:(?:` + strings.Join(alts, "|") + `)` + wordSep + `+)*`
	})
	return phraseGapPattern
}

var (
	phraseGapOnce    sync.Once
	phraseGapPattern string
)

// ContainsPhrase returns true if all words in phrase appear in haystack in the
// given order, separated only by non-word characters. haystack must already be
// normalized (lowercased, separators→space). A kept ä/ö/ü in a phrase word is
// matched flexibly (ae/a, oe/o, ue/u); a typed ae/oe/ue is not (#3123).
func ContainsPhrase(haystack string, phrase []string) bool {
	if len(phrase) == 0 {
		return true
	}
	return phraseRegex(phrase).MatchString(haystack)
}

// ParseRelease extracts structured metadata from an indexer result title.
func ParseRelease(title string) ParsedRelease {
	p := ParsedRelease{}
	p.Normalized = NormalizeRelease(title)

	// Group: trailing "-SOMEGROUP" at end of original title
	if m := releaseGroupRe.FindStringSubmatch(title); len(m) == 2 {
		p.ReleaseGroup = m[1]
	}

	// Year: prefer the first valid year
	if y := releaseYearRe.FindString(title); y != "" {
		if n, err := strconv.Atoi(y); err == nil {
			p.Year = n
		}
	}

	// ISBN: normalize to digits-only. The regex accepts any \s separator
	// (tab, CR, NBSP, …), so strip every non-digit rather than just "-" and
	// " " — otherwise an exotic separator survives into p.ISBN and breaks
	// downstream exact-match comparisons. Found by FuzzParseRelease.
	if isbn := releaseIsbnRe.FindString(title); isbn != "" {
		var b strings.Builder
		for _, r := range isbn {
			if r >= '0' && r <= '9' {
				b.WriteByte(byte(r))
			}
		}
		p.ISBN = b.String()
	}

	// ASIN (Audible identifier): an uppercase B and nine more letters or
	// digits, holding at least one digit. "BEGINNINGS" and "BARCHESTER" fit
	// the letter pattern and are title words, not ASINs (#4640), the rule
	// findASIN in the importer follows since #4623. The first match that
	// holds a digit wins, so a lookalike word ahead of a real ASIN does not
	// hide it.
	for _, m := range releaseAsinRe.FindAllString(title, -1) {
		if strings.ContainsAny(m, "0123456789") {
			p.ASIN = m
			break
		}
	}

	// Format: first recognised format token in the normalized title.
	//
	// "First" is in formatTokens order, NOT in the order the tokens appear in
	// the title, and formatTokens lists every ebook container ahead of every
	// audio one. A release carrying both — "… (Unabridged) M4B + PDF booklet" —
	// therefore parses to "pdf". Callers that must know which MEDIA TYPE a
	// release is for want ReleaseFormats, which reports all of them.
	for _, f := range formatTokens {
		if WordBoundaryRegex(f).MatchString(p.Normalized) {
			p.Format = f
			break
		}
	}

	upper := strings.ToUpper(title)
	p.Retail = strings.Contains(upper, "RETAIL")
	p.Unabridged = strings.Contains(upper, "UNABRIDGED")
	p.Abridged = !p.Unabridged && strings.Contains(upper, "ABRIDGED")

	return p
}

// AuthorSurname returns the last whitespace-separated token of author,
// lowercased. Returns "" for empty input.
//
// It deliberately does NOT go through NormalizeRelease, unlike its neighbour
// authorTokens (#1609). Its only consumer is the latin-alias gate in
// filterRelevant, which asks "is this surname non-ASCII, so should I also try
// romanised aliases?". Transliteration would answer that question wrongly in
// the direction that LOSES matches: "Böll" folds to the ASCII "boell", which
// would close the gate and stop trying a German author's latin aliases
// altogether. Answering with the raw form only ever opens the gate wider, and
// the gate only ever ADDS candidate token sets.
//
// So the inconsistency with authorTokens is real and intended. Do not "fix" it
// without moving the gate's ASCII test somewhere it can widen instead of
// narrow.
func AuthorSurname(author string) string {
	fields := strings.Fields(author)
	if len(fields) == 0 {
		return ""
	}
	return strings.ToLower(fields[len(fields)-1])
}

// IsArticle reports whether w is an English article/connective. Exported for
// tests; consumers generally call sigWords which already filters these.
func IsArticle(w string) bool { return articleSet[strings.ToLower(w)] }

// ReleaseFormats returns every recognised format token in title, in
// formatTokens order and without duplicates. ParsedRelease.Format keeps only
// the first, which is enough for the built in QualityRank fallback but wrong
// for deciding what KIND of release this is: a "… M4B + PDF" audiobook (an
// audio file plus a PDF booklet) reduces to "pdf" there, so a caller asking
// "ebook or audiobook?" gets "ebook" for an audiobook. Ranking by a quality
// profile's order and the profile allow list both judge every token through
// this function (quality_order.go, decision.QualityAllowed), so "azw3 epub"
// counts as azw3 when the profile prefers it.
func ReleaseFormats(title string) []string {
	normalized := NormalizeRelease(title)
	var out []string
	for _, f := range formatTokens {
		if WordBoundaryRegex(f).MatchString(normalized) {
			out = append(out, f)
		}
	}
	return out
}

// MediaTypeForFormat maps a release format token ("epub", "m4b", …) to the
// media type whose slot it belongs to, or "" when the token is empty or not a
// format Bindery recognises.
//
// This is the single source of truth for the token → media-type mapping.
// Duplicating the token lists elsewhere let them drift: a copy in the importer
// listed "opus" and "aac", which ParseRelease can never produce, and any token
// added here would have been invisible to it.
func MediaTypeForFormat(token string) string {
	t := strings.ToLower(strings.TrimSpace(token))
	if !slices.Contains(formatTokens, t) {
		return ""
	}
	if IsAudiobookFormat(t) {
		return models.MediaTypeAudiobook
	}
	return models.MediaTypeEbook
}
