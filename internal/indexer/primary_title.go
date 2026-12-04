package indexer

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// The main title reading (#3268, part 2).
//
// A "Main: Subtitle" book is also searched under its main title alone, because
// releases drop the subtitle ("The Hobbit" for "The Hobbit: Or There and Back
// Again"). That reading used to be judged only on the title words and the
// volume markers, so "Legion (2012)" satisfied "Legion: Skin Deep" and "The
// High Druid of Shannara 3 - Straken" satisfied "High Druid of Shannara: Jarka
// Ruus". Three rules now sit on top of it. All of them apply only to a release
// that carries the main title and NOT the subtitle: a release that names the
// subtitle too ("Prelude to Foundation") is not a main title only release.
//
//  1. The trailing title rules (series number, another library title) read
//     what follows the main title, exactly as they do for the full title.
//  2. When some other result in the same search carries the FULL title, is
//     approved on it, is the same media type and is the book itself (no
//     summary or study aid wording, only release furniture after the title),
//     a main title only release is its sibling and is dropped.
//     Only when nothing carries the full title is the main title reading used
//     at all. The exception is a subtitle that only numbers the book ("Dune:
//     Part One", "Foo: I", "Foo: 1"), because releases drop such a subtitle
//     and keep the main title.
//  3. A main title only release is dropped on two pieces of positive
//     evidence: the main title is itself the title of another of the author's
//     library books that is not the book's series ("Legion" for "Legion: Skin
//     Deep"), or the subtitle numbers the book 2 or more ("Dune: Part Two") and
//     the release names a different number. The release is kept if it carries
//     the wanted number right after the main title ("Legion 2"). A stored
//     series position of 2 or more is NOT evidence on its own: the plain
//     "Author - Main (epub)" release is the commonest form of a subtitled book
//     after the first.
//
// A lone main title release with no position, no library title to compare it
// with, and no full title in the batch stays approved. With a known position, a
// release that explicitly numbers another volume after the main title is
// rejected (#4076).

// FilterDebug reasons for the main title reading.
const (
	reasonMainTitleOnlyFullFound = "release carries only the main title, and another result carries the full title"
	reasonMainTitleOnlySequel    = "release carries only the main title, but this book is a later entry or the main title is another of the author's books"
	reasonMainTitleSibling       = "release carries only the main title, and names another of the author's books"
	reasonMainTitleRunsOn        = "release carries only the main title, and goes on into a different title by the same author"
	reasonSeriesNameOnly         = "release carries only the series name, not this book's title or series number"
)

// subtitleInfo describes the "Main: Subtitle" shape of the wanted title.
type subtitleInfo struct {
	has        bool
	ident      []string // identity words of the subtitle
	seriesLike bool     // the subtitle only numbers the book
	n          int      // the number it names, when seriesLike
	// known holds the release alphabet words that may follow the main title
	// without naming a different book: the subtitle's own words and the
	// primary series title's (see runsIntoOtherTitle).
	known map[string]bool
	// knownSeqs are the same words in title order, one slice per source, for
	// run together abbreviations (see abbreviates).
	knownSeqs [][]string
	// authorSets are the author token sets of the search, whose words are
	// release furniture after the main title.
	authorSets [][]string
	// seriesIdent are the identity words of the book's primary series title.
	seriesIdent []string
	// mainTail are the words that end the main title but are too short to be
	// identity words ("li" in "A Thousand Li"). The phrase match ends before
	// them, so the number readers skip them (see locateMain).
	mainTail []string
	// siblings are the phrases that name another of the author's library
	// books (#4230), see withLibrary.
	siblings []siblingPhrase
	// wantsSet is set when the wanted title names a set of books ("Mistborn:
	// The Original Trilogy", "The Expanse: Books 1-3"), whose releases list
	// the books it holds.
	wantsSet bool
	// pack is what the pack markers need to know about the wanted book (see
	// MultiBookPackMarkerFor).
	pack PackContext
}

// siblingPhrase is one way a release names another of the author's library
// books: its identity words, how many of them lead with the part it shares
// with the wanted title or series, and the ASCII words among them for a cheap
// pre-check before the phrase match.
type siblingPhrase struct {
	ident  []string
	shared int
	words  []string
	// key names the library book the phrase is for, so two library rows of
	// one book ("Fate of the Jedi: Vortex", "Star Wars: Fate of the Jedi:
	// Vortex") count as one book.
	key string
	// own are the book's own words, without the shared part, which a
	// contents listing names on their own ("Unsouled, Soulsmith").
	own []string
}

func newSubtitleInfo(title string) subtitleInfo {
	i := strings.Index(title, ":")
	if i <= 0 {
		return subtitleInfo{}
	}
	sub := strings.TrimSpace(title[i+1:])
	if sub == "" {
		return subtitleInfo{}
	}
	si := subtitleInfo{has: true, ident: titleIdentityKeywords(sub), known: map[string]bool{},
		wantsSet: isSetTitle(oneBookNumberRe.ReplaceAllStringFunc(title, dropOneBookNumber)), pack: PackContext{Title: title}}
	si.addKnown(sub)
	mainToks := strings.Fields(NormalizeRelease(title[:i]))
	j := len(mainToks)
	for j > 0 && !isAllDigits(mainToks[j-1]) && len(newznab.SigWords(mainToks[j-1])) == 0 {
		j--
	}
	if j > 0 {
		si.mainTail = mainToks[j:]
	}
	si.n, si.seriesLike = seriesLikeSubtitle(sub)
	return si
}

// withContext adds what the search knows beyond the title: the author token
// sets and the book's primary series title, whose words may follow the main
// title in a release of this book.
func (si subtitleInfo) withContext(authorSets [][]string, seriesTitle string) subtitleInfo {
	if !si.has {
		return si
	}
	si.authorSets = authorSets
	si.addKnown(seriesTitle)
	si.seriesIdent = titleIdentityKeywords(newznab.StripFormatQualifiers(newznab.NormalizeQueryTitle(seriesTitle)))
	si.pack.SeriesTitle = seriesTitle
	return si
}

// withLibrary records which of the author's other library titles name a
// different book, for the main title only reading (#4230). shared are the
// identity word lists of the wanted title's readings (full, main, series
// position); the series title is added from withContext. Call it after
// withContext.
func (si subtitleInfo) withLibrary(otherTitles []string, shared ...[]string) subtitleInfo {
	if !si.has || len(otherTitles) == 0 {
		return si
	}
	shared = append(slices.Clip(shared), si.seriesIdent)
	si.pack.AuthorTitles = otherTitles
	si.siblings = nil
	for _, raw := range otherTitles {
		cleaned := newznab.StripFormatQualifiers(newznab.NormalizeQueryTitle(raw))
		// "Fate of the Jedi, Book 6: Vortex" numbers one book; isSetTitle
		// reads "Book 6" as a set, so only the rest of the title is checked.
		if isSetTitle(oneBookNumberRe.ReplaceAllStringFunc(cleaned, dropOneBookNumber)) {
			continue
		}
		for _, sp := range si.siblingPhrases(titleIdentityKeywords(cleaned), shared) {
			for _, w := range sp.ident {
				if isASCII(w) && !newznab.IsVolumeMarker(w) {
					sp.words = append(sp.words, w)
				}
			}
			si.siblings = append(si.siblings, sp)
		}
	}
	return si
}

// siblingPhrases returns the phrases by which a release names the library
// title ident as a book other than the wanted one, or nil when it does not
// name one. A library title names a different book only when it carries a
// word of its own: one that is not part of the wanted title, its main title
// or its series, and is not release furniture (a number, a volume marker, an
// edition or format word, the author's name; see furnitureAfterMainTitle).
//
// When the library title contains a reading of the wanted title or the series
// ("Star Wars: Fate of the Jedi: Vortex"), only the words after it count. The
// words before it are a franchise or series label ("Star Wars: Fate of the
// Jedi", "Star Wars: X-Wing"), and "Mistborn 1", "Overlord, Vol. 1" and
// "Cradle 8" have nothing after it but a number: all of these are the wanted
// book's own series written another way, not another book. Such a title is
// then matched from the shared part on ("Fate of the Jedi Vortex"), and by its
// own part alone when that has two or more words ("Mercy Kill" from "X-Wing:
// Mercy Kill"), since releases put the series name before or after it. A
// title with no shared part needs two identity words and is matched whole,
// so a one word title ("Wayward", "Vortex") cannot match the ordinary words
// of every release. The phrases leave out series numbers and the volume word
// before one, so "Fate of the Jedi 6: Vortex" matches "Fate of the Jedi -
// Vortex" as well as "Fate of the Jedi 06 - Vortex".
func (si subtitleInfo) siblingPhrases(ident []string, shared [][]string) []siblingPhrase {
	if len(ident) < 2 {
		return nil
	}
	joined := strings.Join(ident, " ")
	start, end := -1, -1
	sharedWords := map[string]bool{}
	for _, s := range shared {
		if len(s) == 0 {
			continue
		}
		for _, w := range s {
			sharedWords[w] = true
		}
		for _, loc := range phraseRegex(s).FindAllStringIndex(joined, -1) {
			if e := len(strings.Fields(joined[:loc[1]])); e > end {
				start, end = len(strings.Fields(joined[:loc[0]])), e
			}
		}
	}
	rest := ident
	if end >= 0 {
		rest = ident[end:]
	}
	if end >= 0 && isEditionSuffix(rest) {
		// "Mistborn: Tenth Anniversary Edition" is the same book.
		return nil
	}
	own := false
	for _, w := range rest {
		if !sharedWords[w] && !si.furnitureAfterMainTitle(w) && !isRomanWord(w) {
			own = true
			break
		}
	}
	if !own {
		return nil
	}
	if end < 0 {
		if p := withoutSeriesNumbers(ident); len(p) >= 2 {
			return []siblingPhrase{{ident: p, key: strings.Join(p, " "), own: p}}
		}
		return nil
	}
	head := withoutSeriesNumbers(ident[start:end])
	tail := withoutSeriesNumbers(rest)
	key := strings.Join(tail, " ")
	out := []siblingPhrase{{ident: append(slices.Clip(head), tail...), shared: len(head), key: key, own: tail}}
	if len(tail) >= 2 {
		out = append(out, siblingPhrase{ident: tail, key: key, own: tail})
	}
	return out
}

// oneBookNumberRe finds a singular "Book 6" in a library title, with any range
// after it ("Book 1-3"), for dropOneBookNumber.
var oneBookNumberRe = regexp.MustCompile(`(?i)\bbook\s+\d+(?:\s*[-\x{2013}\x{2014}]\s*\d+)?\b`)

// dropOneBookNumber blanks a singular "Book 6", which numbers one book and does
// not make a title a set. "Book 1-3" is a range of books and is kept.
func dropOneBookNumber(m string) string {
	if strings.ContainsAny(m, dashRunes) {
		return m
	}
	return " "
}

// withoutSeriesNumbers returns words without their series numbers: digits,
// roman numerals, and a volume word standing before one ("Book 6").
func withoutSeriesNumbers(words []string) []string {
	out := make([]string, 0, len(words))
	for i, w := range words {
		if isAllDigits(w) || isRomanWord(w) {
			continue
		}
		if i+1 < len(words) && (seriesNumberMarkers[w] || newznab.IsVolumeMarker(w)) &&
			(isAllDigits(words[i+1]) || isRomanWord(words[i+1])) {
			continue
		}
		out = append(out, w)
	}
	return out
}

// isRomanWord reports whether a lowercase identity word is a roman numeral of
// 1 to 30 ("iii", "xii"), a series number and not a title word.
func isRomanWord(w string) bool {
	u := strings.ToUpper(w)
	if !romanRe.MatchString(u) {
		return false
	}
	v := romanValue(u)
	return v >= 1 && v <= 30
}

// namesSibling reports whether the release raw names another of the author's
// library books (see withLibrary). identity is the release's identity words
// joined, for the cheap word pre-check. An occurrence used as a series label
// ("Star Wars X-Wing (Rogue Squadron 6)" with "X-Wing: Rogue Squadron" in the
// library; see seriesLabel) does not count, and nothing is read from a
// release whose tokens cannot be trusted.
func (si subtitleInfo) namesSibling(raw, identity string) bool {
	if len(si.siblings) == 0 {
		return false
	}
	words := map[string]bool{}
	for _, w := range strings.Fields(identity) {
		words[w] = true
	}
	var toks []relTok
	haystack := ""
	for _, sp := range si.siblings {
		present := true
		for _, w := range sp.words {
			if !words[w] {
				present = false
				break
			}
		}
		if !present {
			continue
		}
		if toks == nil {
			var ok bool
			if toks, haystack, ok = releaseWords(raw); !ok {
				return false
			}
		}
		for _, loc := range phraseRegex(sp.ident).FindAllStringIndex(haystack, -1) {
			start := len(strings.Fields(haystack[:loc[0]]))
			end := len(strings.Fields(haystack[:loc[1]]))
			if !siblingIsLabel(toks, haystack, loc, start, end, sp) {
				return true
			}
		}
	}
	return false
}

// releaseWords tokenizes raw and joins the token texts, the haystack the
// sibling phrases are matched against. ok is false when the tokens cannot be
// trusted.
func releaseWords(raw string) (toks []relTok, haystack string, ok bool) {
	toks, ok = tokenizeRelease(raw)
	if !ok {
		return nil, "", false
	}
	texts := make([]string, len(toks))
	for i, t := range toks {
		texts[i] = t.text
	}
	return toks, strings.Join(texts, " "), true
}

// listsBooks reports whether the release is a contents listing: it names two
// or more different library books as items of a list ("Unsouled, Soulsmith,
// Blackflame", "Unsouled & Soulsmith"). Each book is found by its own words,
// since a listing names the series once, before the first item. An item needs
// a comma, ampersand or semicolon next to it, or an "and" beside it, and must
// not be a series label (see siblingIsLabel), so "Mercy Kill (Wraith
// Squadron)" or a word that merely occurs in the name does not count.
func (si subtitleInfo) listsBooks(raw string) bool {
	toks, haystack, ok := releaseWords(raw)
	if !ok {
		return false
	}
	listed := map[string]bool{}
	for _, sp := range si.siblings {
		if listed[sp.key] || len(sp.own) == 0 {
			continue
		}
		for _, loc := range phraseRegex(sp.own).FindAllStringIndex(haystack, -1) {
			start := len(strings.Fields(haystack[:loc[0]]))
			end := len(strings.Fields(haystack[:loc[1]]))
			if insideBracket(toks, start) || seriesLabel(toks, start, end) {
				continue
			}
			if listItem(toks, start, end) {
				listed[sp.key] = true
				break
			}
		}
	}
	return len(listed) >= 2
}

// listItem reports whether toks[start:end] stands as an item of a list: a
// comma, ampersand or semicolon separates it from what is before or after it,
// or "and" stands beside it.
func listItem(toks []relTok, start, end int) bool {
	if strings.ContainsAny(toks[start].sep, ",&;") || (start > 0 && toks[start-1].text == "and") {
		return true
	}
	return end < len(toks) && (strings.ContainsAny(toks[end].sep, ",&;") || toks[end].text == "and")
}

// bookRangeMarkers are the words that may stand between the main title and a
// range of books ("Cradle Books 1-3", "Overlord Vol 1-3"). A part, disc or
// episode word is a split recording of one book and is not read.
var bookRangeMarkers = map[string]bool{
	"book": true, "books": true, "bk": true, "vol": true, "vols": true, "volume": true,
	"volumes": true, "tome": true, "tomes": true, "band": true, "no": true, "number": true,
}

// rangeAfterMain reads a range of numbers right after the main title, behind
// any book or volume word: "[Cradle 01-03]", "Cradle Books 1-3". Both numbers
// have one or two digits, rise, and are joined by a dash with no space, and no
// further number follows ("03-08-2014" is a date).
//
// It is read only for a release that also names another library book (see
// siblingVerdict). On its own such a range is as often an audiobook's tracks
// ("The Hobbit 02-24 (mp3)", "Discworld 1-24 MP3"), which is why the pack
// markers refuse padded and long ranges after a title; a release that lists
// library books after it is a set of books.
func (si subtitleInfo) rangeAfterMain(raw, n string, primary ...[]string) (lo, hi int, ok bool) {
	toks, k, found := si.locateMain(raw, n, primary...)
	if !found {
		return 0, 0, false
	}
	for k < len(toks) && bookRangeMarkers[toks[k].text] {
		k++
	}
	if k+1 >= len(toks) {
		return 0, 0, false
	}
	a, b := toks[k], toks[k+1]
	if len(a.text) > 2 || !isAllDigits(a.text) || len(b.text) > 2 || !isAllDigits(b.text) ||
		!bareHyphen(b) || len([]rune(b.sep)) != 1 {
		return 0, 0, false
	}
	if k+2 < len(toks) && isAllDigits(toks[k+2].text) && strings.ContainsAny(toks[k+2].sep, dashRunes+".") &&
		!strings.ContainsAny(toks[k+2].sep, " ") {
		return 0, 0, false
	}
	lo, _ = strconv.Atoi(a.text)
	hi, _ = strconv.Atoi(b.text)
	return lo, hi, lo < hi
}

// siblingVerdict judges a main title only release that names another of the
// author's library books (#4230): a drop reason, or "" when the release may
// still be the wanted book. A release of several books is not one other book:
// the wanted book is itself a set or a range of positions, the release
// carries a range or a pack marker (judged by the pack rules, see
// MultiBookPackMarkerFor), or the release lists two or more library books and
// the wanted book has no single known position. A range that leaves that
// position out ("[Cradle 01-03] - Unsouled, Soulsmith, Blackflame" for book
// 8) is a set of other books.
func (si subtitleInfo) siblingVerdict(tr *trailingRules, raw, n string, primary ...[]string) string {
	if si.wantsBooks(tr) {
		return ""
	}
	if lo, hi, ranged := si.rangeAfterMain(raw, n, primary...); ranged {
		if tr.posKnown && (hi < tr.posLo || lo > tr.posHi) {
			return reasonLaterNumber
		}
		return ""
	}
	if MultiBookPackMarkerFor(raw, si.pack) != "" {
		return ""
	}
	single := tr.posKnown && tr.posLo == tr.posHi
	if !single && si.listsBooks(raw) {
		return ""
	}
	return reasonMainTitleSibling
}

// siblingIsLabel reports whether the sibling phrase sp, found at
// toks[start:end] (haystack bytes loc), is only a series label. It is judged
// on the sibling's own words, after any part it shares with the wanted title
// or series: they are a label when they sit inside a bracket that is still
// open ("(Rogue Squadron 6)", "(X-Wing Rogue Squadron)") or when seriesLabel
// reads them as one ("X-Wing Rogue Squadron 6"). A bracket that holds only the
// shared series does not make the name after it a label: "[Cradle 05] -
// Ghostwater" and "[Fate of the Jedi] - Vortex" name the book Ghostwater and
// the book Vortex.
func siblingIsLabel(toks []relTok, haystack string, loc []int, start, end int, sp siblingPhrase) bool {
	ownStart := start
	if sp.shared > 0 && sp.shared < len(sp.ident) {
		match := haystack[loc[0]:loc[1]]
		if own := phraseRegex(sp.ident[sp.shared:]).FindAllStringIndex(match, -1); len(own) > 0 {
			ownStart = len(strings.Fields(haystack[:loc[0]+own[len(own)-1][0]]))
		}
	}
	return insideBracket(toks, ownStart) || seriesLabel(toks, ownStart, end)
}

// insideBracket reports whether toks[i] sits inside a bracket opened before it
// and not yet closed: the nearest bracket in the separators at or before it is
// an opening one.
func insideBracket(toks []relTok, i int) bool {
	for ; i >= 0 && i < len(toks); i-- {
		sep := []rune(toks[i].sep)
		for k := len(sep) - 1; k >= 0; k-- {
			switch sep[k] {
			case '(', '[', '{':
				return true
			case ')', ']', '}':
				return false
			}
		}
	}
	return false
}

// wantsBooks reports whether the wanted book is itself several books: its title
// names a set, or its stored position is a range ("1-3"). Its releases list
// the books it holds, which are the author's other library books, so the
// sibling rule does not apply.
func (si subtitleInfo) wantsBooks(tr *trailingRules) bool {
	return si.wantsSet || (tr.posKnown && tr.posLo < tr.posHi)
}

// locateMain is locateTitle for the main title, moved past the short words
// that end it ("li" in "A Thousand Li") when the release repeats them.
func (si subtitleInfo) locateMain(raw, n string, primary ...[]string) ([]relTok, int, bool) {
	toks, k, found := locateTitle(raw, n, primary...)
	if !found {
		return nil, 0, false
	}
	if len(si.mainTail) > 0 && k+len(si.mainTail) <= len(toks) {
		for j, w := range si.mainTail {
			if toks[k+j].text != w {
				return toks, k, true
			}
		}
		k += len(si.mainTail)
	}
	return toks, k, true
}

// addKnown records the identity words of s as words that may follow the main
// title.
func (si *subtitleInfo) addKnown(s string) {
	words := titleIdentityWords(s)
	for _, w := range words {
		si.known[w] = true
	}
	if len(words) > 1 {
		si.knownSeqs = append(si.knownSeqs, words)
	}
}

// abbreviates reports whether tok is the leading words of seq run together,
// two or more of them, each cut to a prefix of at least two letters: "exforce"
// and "exfor" for "expeditionary force". The abbreviation must start with the
// first word and be at least five letters long, so a short ordinary word that
// happens to split into word prefixes does not pass: "risk" for "rise
// skywalker", "most" for "morning star", "fino" for "fireteam noble".
func abbreviates(tok string, seq []string) bool {
	if len(tok) < 5 {
		return false
	}
	var from func(rest string, j, parts int) bool
	from = func(rest string, j, parts int) bool {
		if rest == "" {
			return parts >= 2
		}
		if j >= len(seq) {
			return false
		}
		w := seq[j]
		for l := min(len(w), len(rest)); l >= 2; l-- {
			if rest[:l] == w[:l] && from(rest[l:], j+1, parts+1) {
				return true
			}
		}
		return false
	}
	return from(tok, 0, 0)
}

// languageCodes are the three letter codes releaseLanguageTags maps to
// ("eng", "ger"), which releases also carry on their own.
var languageCodes = func() map[string]bool {
	m := map[string]bool{}
	for _, code := range releaseLanguageTags {
		m[code] = true
	}
	return m
}()

// runsIntoOtherTitle reports whether a release that carries only the main
// title goes on into a different title by the wanted author (#3615): "Halo:
// Oblivion: A Master Chief Story by Troy Denning" for "Halo: Fireteam Noble",
// "Camp Half-Blood Confidential by Rick Riordan" for "Camp Half-Blood: From the
// World of Percy Jackson: The Rite of Aphrodite". Both credit the right author,
// so the author checks pass them, and the main title is all the two share.
//
// It fires only on that shape: words after the main title that are not known
// furniture, then a credit to the wanted author, either "by <author>" or a
// dash and the author. Unknown words alone are not enough. An allow list of
// what may follow a title can never be complete, and a release that names the
// book plus some unlisted word is far more often the book than another one. A
// credit to the author closing the run is what marks the words before it as a
// title. The words that do not count are furnitureAfterMainTitle's: release,
// edition and publisher furniture, numbers and number words, the wanted
// subtitle and series words and their run together abbreviations ("ExForce"
// for "Expeditionary Force").
//
// Known limits, both accepted because a same author sequel written "Main
// Other Title - Author" is the bug this exists for, and a release dropped here
// stays visible and grabbable in interactive search:
//   - the same book under a subtitle the library does not hold, credited the
//     same way ("Atomic Habits Tiny Changes Remarkable Results by James
//     Clear"): no string rule can tell that from another book;
//   - a narrator or co author between the main title and the credit with no
//     role word ("Project Hail Mary Ray Porter - Andy Weir"). A name cannot be
//     told from a title by its shape: "Halo Silent Storm - Troy Denning" is
//     two capitalised words before the dash too.
//
// Reading starts only when the main title is followed by a colon or plain
// spacing, dots or underscores. After a dash, comma or bracket what follows
// may be a series label, an author or a narrator, and nothing is read. A "by"
// that credits someone else ends the reading: that is conflictingTitleAuthor's
// to judge. A role word ("narrated by", "Translated Hazel E. Barnes") skips the
// contributor's name and reading goes on, so a title after the name still
// counts. A role word straight before a title ("Halo Narrated Silent Storm")
// reads that title as the name; that is a known limit.
func (si subtitleInfo) runsIntoOtherTitle(raw, n string, primary ...[]string) bool {
	toks, k, ok := locateTitleEnd(raw, n, primary...)
	if !ok {
		return false
	}
	if punctBefore(toks[k]) && !strings.Contains(toks[k].sep, ":") {
		return false
	}
	foreign := false
	for i := k; i < len(toks); i++ {
		t := toks[i]
		if t.text == "by" {
			if i > k && contributorRole(toks[i-1].text) {
				// "narrated by Jen Taylor": skip the name and read on.
				i = si.skipContributor(toks, i+1) - 1
				continue
			}
			return foreign && si.creditsWantedAuthor(toks[i+1:], false, false)
		}
		if contributorRole(t.text) {
			if i+1 < len(toks) && toks[i+1].text == "by" {
				continue
			}
			if namesWithoutBy[t.text] {
				// "narrated Ray Porter", "Translated Hazel E. Barnes".
				i = si.skipContributor(toks, i+1) - 1
				continue
			}
		}
		if i > k && dashBefore(t) && si.creditsWantedAuthor(toks[i:], true, bareHyphen(t)) {
			return foreign
		}
		if !isAllDigits(t.text) && len(newznab.SigWords(t.text)) == 0 {
			continue
		}
		// A word inside a hyphenated compound ("Sci-Fi", "WEB-DL",
		// "Holdbrook-Smith") is one unit with its neighbour, not a title word
		// of its own, unless it is the last word before a credit
		// ("Storm-Troy.Denning").
		if (i > k && bareHyphen(t)) ||
			(i+1 < len(toks) && bareHyphen(toks[i+1]) && !si.creditsWantedAuthor(toks[i+1:], true, true)) {
			continue
		}
		// A roman numeral is a series number, which the number rules below
		// judge ("Dune III" for "Dune: Part Two").
		if _, roman := readableRoman(t.raw); roman {
			continue
		}
		if !si.furnitureAfterMainTitle(t.text) {
			foreign = true
		}
	}
	return false
}

// runOnFurniture are words that follow a title in releases of the book itself
// and name a source, an edition, a publisher's line or a production rather
// than another title. They matter only to runsIntoOtherTitle, which reads them
// before a credit to the wanted author. The tens complete numberWords, so a
// title's numerals spelled out ("1984 Nineteen Eighty Four") do not count.
var runOnFurniture = map[string]bool{
	"audible": true, "libation": true, "repack": true, "kepub": true,
	"chapterized": true, "graphicaudio": true, "dramatized": true,
	"dramatised": true, "adaptation": true, "signed": true, "first": true,
	"full": true, "cast": true, "classics": true, "critical": true, "norton": true,
	"penguin": true, "oxford": true, "worlds": true, "folio": true, "text": true,
	"ungekuerzte": true, "ungekurzte": true, "ungekrzte": true, "lesung": true,
	"gekuerzte": true, "gekurzte": true, "gekrzte": true, "recorded": true,
	"books": true, "brilliance": true, "macmillan": true, "junior": true,
	"novel": true, "science": true, "fiction": true, "hugo": true, "nominee": true,
	"hoerspiel": true, "horspiel": true, "routledge": true,
	"thirty": true, "forty": true, "fifty": true, "sixty": true, "seventy": true,
	"eighty": true, "ninety": true, "hundred": true, "thousand": true,
}

// contributorRole reports whether tok names a contributor's role ("narrated",
// "translated", "illustrated"), whose name follows it. The uploader phrases
// "brought to you by" and "shared by" are credit role words for the "by"
// reading but not here: "Halo You Are Not Alone" and "Halo Shared Destiny"
// are titles.
func contributorRole(tok string) bool {
	return creditRoleWords[tok] && tok != "you" && tok != "shared"
}

// namesWithoutBy are the roles a release follows with the contributor's name
// and no "by" ("narrated Ray Porter", "Translated Hazel E. Barnes"). Other
// role words without a "by" are read as ordinary words: "Illustrated" there
// describes an edition.
var namesWithoutBy = map[string]bool{
	"read": true, "narrated": true, "narrator": true, "performed": true,
	"translated": true, "translation": true,
}

// maxContributorWords bounds each name skipContributor passes over, so a
// title after the name ("Narrated by Jen Taylor Silent Storm") is still read.
// Words of one or two letters ("R.", "Jo") do not count, so "Mary Jo Smith
// Jones" is one name.
const maxContributorWords = 3

// skipContributor returns the index of the first token after the
// contributors' names that start at toks[j]. It reads a list of names joined
// by "and", "&" or a comma ("Kate Reading and Michael Kramer", "Michael
// Kramer, Kate Reading"), each of at most maxContributorWords words, where a
// hyphenated name counts once. The list ends at a spaced dash, a "by", a
// bracket or other punctuation (but not the period after an initial, "Hazel
// E. Barnes"), at a bare hyphen that opens a credit to the wanted author
// ("Barnes-Jean-Paul Sartre"), at a function word no name carries ("Point
// of Light"), or at a word that would make a name too long.
func (si subtitleInfo) skipContributor(toks []relTok, j int) int {
	start, words := j, 0
	for ; j < len(toks); j++ {
		t := toks[j]
		if t.text == "by" || (dashBefore(t) && !bareHyphen(t)) {
			return j
		}
		if j > start && bareHyphen(t) {
			if si.creditsWantedAuthor(toks[j:], true, true) {
				return j
			}
			continue
		}
		if t.text == "and" {
			words = 0
			continue
		}
		if titleFunctionWords[t.text] {
			return j
		}
		if j > start && punctBefore(t) && len(toks[j-1].text) != 1 {
			if !strings.Contains(t.sep, ",") || strings.ContainsAny(t.sep, "()[]{}") {
				return j
			}
			words = 0
		} else if j > start && strings.Contains(t.sep, "&") {
			words = 0
		}
		if len(t.text) > 2 {
			if words == maxContributorWords {
				return j
			}
			words++
		}
	}
	return j
}

// titleFunctionWords are the short words a title is made with and a person's
// name is not, so meeting one ends the name skipContributor passes over.
var titleFunctionWords = map[string]bool{
	"of": true, "the": true, "a": true, "an": true, "in": true, "on": true,
	"to": true, "for": true, "with": true, "from": true, "at": true,
}

// dashRunes are hyphen, en dash and em dash, built from code points so the
// source carries no dash literally.
var dashRunes = string([]rune{'-', 0x2013, 0x2014})

// dashBefore reports whether a dash separates tok from the token before it. A
// bare hyphen counts too, because dotted release names join their fields with
// one ("Halo.Silent.Storm-Troy.Denning"); the caller then needs the wanted
// author's name to start right at tok (see bareHyphen).
func dashBefore(tok relTok) bool {
	return strings.ContainsAny(tok.sep, dashRunes)
}

// bareHyphen reports whether tok is joined to the token before it by a dash
// with no space, dot or underscore beside it: the hyphen of "Sci-Fi" or
// "Jean-Paul", and the field joint of "Storm-Troy.Denning". Such a hyphen only
// opens a credit when the author's name starts right after it.
func bareHyphen(tok relTok) bool {
	return strings.ContainsAny(tok.sep, dashRunes) && !strings.ContainsAny(tok.sep, " \t_.")
}

// creditsWantedAuthor reports whether toks open with a credit to the wanted
// author: the words up to the first attributionStopToken (or, when segment is
// set, up to the next punctuation other than a hyphen inside a name, so
// "Jean-Paul Sartre" is read whole) name one of the author token sets. With
// mustStart the first word must itself be one of the author's words, so a
// credit cannot begin inside "Sci-Fi Andy Weir" and pick the name up later.
func (si subtitleInfo) creditsWantedAuthor(toks []relTok, segment, mustStart bool) bool {
	var words []string
	for j, t := range toks {
		if attributionStopToken(t.text) || (segment && j > 0 && punctBefore(t) && !bareHyphen(t)) {
			break
		}
		words = append(words, t.text)
	}
	if len(words) == 0 {
		return false
	}
	credit := strings.Join(words, " ")
	for _, set := range si.authorSets {
		if len(set) == 0 || !authorMatchesRelease(credit, set) {
			continue
		}
		if !mustStart || startsWithAuthorWord(words[0], set) {
			return true
		}
	}
	return false
}

// startsWithAuthorWord reports whether word is one of the author tokens.
func startsWithAuthorWord(word string, set []string) bool {
	for _, a := range set {
		if WordBoundaryRegex(a).MatchString(word) {
			return true
		}
	}
	return false
}

// furnitureAfterMainTitle reports whether tok, a significant word after the
// main title, is known to be compatible with the release being the wanted
// book.
func (si subtitleInfo) furnitureAfterMainTitle(tok string) bool {
	if si.known[tok] || languageCodes[tok] || readMarkers[tok] || runOnFurniture[tok] ||
		editionWords[tok] || editionForms[tok] || editionLanguages[tok] {
		return true
	}
	if _, ok := numberWords[tok]; ok {
		return true
	}
	for _, seq := range si.knownSeqs {
		if abbreviates(tok, seq) {
			return true
		}
	}
	if benignTrailingToken(tok, nil) {
		return true
	}
	for _, set := range si.authorSets {
		if benignTrailingToken(tok, set) {
			return true
		}
	}
	return false
}

// mainTitleOnly judges a release that matched through the main title alone and
// returns the drop reason, or "" to keep it. identity is the release's identity
// words joined; anyFull reports whether another result of the given media
// type carries the full title (see fullTitleCounts).
func (si subtitleInfo) mainTitleOnly(tr *trailingRules, raw, n, identity string, anyFull func(mediaType string) bool, primary ...[]string) string {
	if !si.has {
		return ""
	}
	// The release names the subtitle as well, so it is not main title only.
	if len(si.ident) > 0 && ContainsPhrase(identity, si.ident) {
		return ""
	}
	// The release puts a different title where the subtitle would be.
	if si.runsIntoOtherTitle(raw, n, primary...) {
		return reasonMainTitleRunsOn
	}
	// The release names another of the author's library books next to the main
	// title ("Mercy Kill Star Wars X-Wing" for "X-Wing: Iron Fist"). It is
	// checked wherever the title sits, which runsIntoOtherTitle's credit
	// based reading cannot do (#4230).
	if si.namesSibling(raw, identity) {
		if reason := si.siblingVerdict(tr, raw, n, primary...); reason != "" {
			return reason
		}
	}
	// "[A Thousand Li 03.5]" is a novella between books 3 and 4, not book 4.
	if tr.posKnown {
		if whole, frac, ok := si.decimalAfterMain(raw, n, primary...); ok {
			if strings.Trim(frac, "0") == "" {
				// "08.0" is a whole number, written the way calibre writes a
				// series index, and is read as signal A reads "08".
				if whole >= 2 && (whole < tr.posLo || whole > tr.posHi) {
					return reasonLaterNumber
				}
			} else if whole < tr.posLo || whole >= tr.posHi {
				return reasonLaterNumber
			}
		}
	}
	// "Mistborn: Collected Tales" in the series "Mistborn" (#4273): the main
	// title says only which series, so it cannot say which volume.
	if reason := si.seriesNameOnly(tr, raw, n, primary...); reason != "" {
		return reason
	}
	// A subtitle that only numbers the book as the first ("Part One", "I")
	// is dropped by releases as a matter of course. A release that numbers a
	// later book right after the main title is still that book ("[Wayward
	// Pines 02]" for "Wayward Pines: osa I", #4230).
	if si.seriesLike && si.n <= 1 {
		if v := si.explicitVolumeAfterMain(raw, n, primary...); v >= 2 &&
			(!tr.posKnown || v < tr.posLo || v > tr.posHi) {
			return reasonLaterNumber
		}
		return ""
	}
	// An ordinary subtitle also distinguishes the first, unnumbered volume
	// from releases that explicitly number a later book after the main title:
	// "Mage Tank: A LitRPG Adventure" is not "Mage Tank 3".  Keep this on
	// positive evidence only. numbersAfter's guarded reading accepts a number
	// at the end, behind a volume marker, or before punctuation while ignoring
	// counts such as "24 bit" and "3 files". Indexers also commonly spell the
	// same case as "Mage Tank 3 by Author", where `by` is unambiguous release
	// furniture rather than a count.
	if !si.seriesLike && tr.posKnown {
		if volume := si.explicitVolumeAfterMain(raw, n, primary...); volume >= 2 &&
			(volume < tr.posLo || volume > tr.posHi) {
			return reasonLaterNumber
		}
	}
	if mt := releaseMediaType(raw); mt != "" && anyFull(mt) {
		return reasonMainTitleOnlyFullFound
	}
	// A subtitle that numbers the book 2 or more: a release that names a
	// DIFFERENT number is another book. A release that names no number is
	// not evidence of anything and is kept: a stored series position of 2 or
	// more is not evidence either, since the plain "Author - Main (epub)"
	// release is the commonest form of a subtitled book after the first.
	want := 0
	if si.seriesLike {
		want = si.n
		nums := numbersAfter(raw, n, true, primary...)
		if len(nums) > 0 && !containsInt(nums, want) {
			return reasonMainTitleOnlySequel
		}
	}
	// The main title is itself another of the author's library books (and not
	// the book's series): the release is that book, unless it carries the
	// wanted number right after the main title.
	for _, p := range primary {
		if len(p) > 0 && tr.otherFull[strings.Join(p, " ")] {
			if want == 0 && tr.posKnown && tr.posLo == tr.posHi {
				want = tr.posLo
			}
			if want > 0 && containsInt(numbersAfter(raw, n, false, primary...), want) {
				return ""
			}
			return reasonMainTitleOnlySequel
		}
	}
	return ""
}

// seriesNameOnly judges a main title only release of a book whose main title
// is the name of its own series, and returns the drop reason or "".
//
// With a stored position, a release that numbers a different volume is
// dropped, and one with no number after the name is dropped unless the book
// is the first: the bare series name is how the eponymous first book is released.
//
// With no stored position a number alone proves nothing (franchises number
// their books across series), so the release is dropped only when it also
// gives that number to a different title (see namesNumberedOtherTitle).
//
// A subtitle that only numbers the book and a wanted set of books are judged
// by their own rules.
func (si subtitleInfo) seriesNameOnly(tr *trailingRules, raw, n string, primary ...[]string) string {
	if si.seriesLike || si.wantsBooks(tr) || len(primary) == 0 {
		return ""
	}
	series := bareSeriesName(si.seriesIdent)
	if len(series) == 0 || !slices.Equal(bareSeriesName(primary[0]), series) {
		return ""
	}
	toks, k, found := si.locateMain(raw, n, primary...)
	if !found {
		return ""
	}
	if !tr.posKnown {
		if si.namesNumberedOtherTitle(toks, k-len(primary[0]), k) {
			return reasonSeriesNameOnly
		}
		return ""
	}
	// Read leniently to keep: the wanted number in any spelling.
	if containsInt(numbersAfterAt(toks, k, false), tr.posLo) || numberBeforeTitle(toks, n, primary...) {
		return ""
	}
	// Read guarded to reject, so "64 kbps" or "12 files" is no volume.
	if len(numbersAfterAt(toks, k, true)) > 0 {
		return reasonLaterNumber
	}
	for k < len(toks) && (readMarkers[toks[k].text] || bookRangeMarkers[toks[k].text]) {
		k++
	}
	if k < len(toks) && len(toks[k].text) <= 2 && isAllDigits(toks[k].text) {
		// A number that closes the series label, or stands before a bracketed
		// year, is the volume ("(Mistborn 1) (2012)", "Mistborn 5 (2015)").
		if k+1 < len(toks) && (strings.ContainsAny(toks[k+1].sep, ")]}") ||
			(len(toks[k+1].text) == 4 && isAllDigits(toks[k+1].text) && strings.ContainsAny(toks[k+1].sep, "([{"))) {
			return reasonLaterNumber
		}
		// A range or a count ("Cradle 01-05", "1.5 GB") says nothing certain
		// either way and is left to the other rules.
		return ""
	}
	if tr.posLo != 1 {
		return reasonSeriesNameOnly
	}
	return ""
}

// otherTitleWords is how many words in a row, none of them release furniture
// or the author's name, read as another book's title. Three, so a narrator's
// two word name does not.
const otherTitleWords = 3

// namesNumberedOtherTitle reports whether the release numbers the series name
// at toks[start:k] and gives that number to another title, in one of the two
// shapes releases use: "Series 3 - Another Title Here" or "Another Title Here
// (Series 3)". The caller has established that the subtitle is absent.
func (si subtitleInfo) namesNumberedOtherTitle(toks []relTok, start, k int) bool {
	for k < len(toks) && readMarkers[toks[k].text] {
		k++
	}
	if start < 0 || k >= len(toks) || len(toks[k].text) > 2 || !isAllDigits(toks[k].text) {
		return false
	}
	titleWord := func(i int) bool {
		w := toks[i].text
		return !isAllDigits(w) && !si.furnitureAfterMainTitle(w)
	}
	next := k + 1
	if next < len(toks) && strings.Contains(toks[next].sep, " ") && strings.ContainsAny(toks[next].sep, dashRunes) {
		run := 0
		for i := next; i < len(toks) && titleWord(i); i++ {
			if i > next && strings.ContainsAny(toks[i].sep, "([{)]}"+dashRunes) {
				break
			}
			run++
		}
		if run >= otherTitleWords {
			return true
		}
	}
	// The bracketed label: "(Series 3)" closed right after the number, with a
	// title before it.
	if !strings.ContainsAny(toks[start].sep, "([{") || (next < len(toks) && !strings.ContainsAny(toks[next].sep, ")]}")) {
		return false
	}
	run := 0
	for i := start - 1; i >= 0 && titleWord(i); i-- {
		run++
		if strings.ContainsAny(toks[i].sep, "([{)]}"+dashRunes) {
			break
		}
	}
	return run >= otherTitleWords
}

// bareSeriesName drops a leading "the" and a closing "series" or "saga", so
// the series "The Mistborn Saga" is read as the name "Mistborn".
func bareSeriesName(ident []string) []string {
	if len(ident) > 1 && ident[0] == "the" {
		ident = ident[1:]
	}
	if n := len(ident); n > 1 && (ident[n-1] == "series" || ident[n-1] == "saga") {
		ident = ident[:n-1]
	}
	return ident
}

// decimalAfterMain reads a decimal series number right after the main title,
// behind any marker words ("03.5", "Book 2.5", "08.0"), and returns its whole
// and fraction digits. The tokenizer splits "03.5" into two digit tokens
// joined by a bare dot. Not read: a fraction of more than one digit other
// than zeros, a date or version with a second dot ("12.05.2014"), and a
// number that does not stand as one ("1.5 GB"; see standsAsNumber).
func (si subtitleInfo) decimalAfterMain(raw, n string, primary ...[]string) (whole int, frac string, ok bool) {
	toks, k, found := si.locateMain(raw, n, primary...)
	if !found {
		return 0, "", false
	}
	viaMarker := false
	for k < len(toks) && readMarkers[toks[k].text] {
		k++
		viaMarker = true
	}
	if k+1 >= len(toks) {
		return 0, "", false
	}
	a, b := toks[k], toks[k+1]
	if len(a.text) > 2 || !isAllDigits(a.text) || b.sep != "." || !isAllDigits(b.text) ||
		len(b.text) > 2 || (len(b.text) > 1 && strings.Trim(b.text, "0") != "") {
		return 0, "", false
	}
	// standsAsNumber also refuses a date or version, whose next part is
	// digits again ("12.05.2014").
	if !standsAsNumber(toks, k+1, viaMarker || strings.Contains(a.sep, "#")) {
		return 0, "", false
	}
	whole, _ = strconv.Atoi(a.text)
	return whole, b.text, true
}

// explicitVolumeAfterMain returns the series number of 2 or more that a
// release names right after the title idents, read the guarded way (see
// numbersAfter), or written "Main 3 by Author". 0 when it names none.
func explicitVolumeAfterMain(raw, n string, idents ...[]string) int {
	return subtitleInfo{}.explicitVolumeAfterMain(raw, n, idents...)
}

// explicitVolumeAfterMain reads as the package function does, from past the
// short words that end the main title (see locateMain).
func (si subtitleInfo) explicitVolumeAfterMain(raw, n string, primary ...[]string) int {
	toks, k, found := si.locateMain(raw, n, primary...)
	if !found {
		return 0
	}
	for _, v := range numbersAfterAt(toks, k, true) {
		if v >= 2 {
			return v
		}
	}
	if k+1 >= len(toks) || toks[k+1].text != "by" {
		return 0
	}
	if len(toks[k].text) > 2 || !isAllDigits(toks[k].text) {
		return 0
	}
	v, _ := strconv.Atoi(toks[k].text)
	return v
}

func containsInt(xs []int, v int) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

var (
	// subtitleMarkers are the words that may precede the number in a subtitle
	// that only numbers the book.
	subtitleMarkers = map[string]bool{
		"book": true, "part": true, "volume": true, "vol": true, "episode": true,
		"ep": true, "chapter": true, "tome": true, "band": true, "no": true,
		"number": true, "issue": true,
		// The same words in the languages catalogues use: Finnish, German,
		// Dutch, Spanish and Italian ("Wayward Pines: osa I", #4230).
		"osa": true, "teil": true, "deel": true, "parte": true, "tomo": true,
	}
	romanRe = regexp.MustCompile(`^(?:M{0,3})(?:CM|CD|D?C{0,3})(?:XC|XL|L?X{0,3})(?:IX|IV|V?I{0,3})$`)
)

// seriesLikeSubtitle reports whether sub only numbers the book, and which
// number: a bare number ("3"), a roman numeral written in capitals ("II"), or a
// marker word and a number, roman numeral or number word ("Book 1", "Part
// One", "Volume 4", "Episode 5"). A roman numeral needs capitals so "Mix" and
// "Civil" are words; a number word needs a marker so "Two" alone is a title.
func seriesLikeSubtitle(sub string) (int, bool) {
	fields := strings.Fields(strings.NewReplacer(".", " ", ",", " ").Replace(sub))
	if len(fields) == 0 || len(fields) > 2 {
		return 0, false
	}
	marked := false
	if len(fields) == 2 {
		if !subtitleMarkers[strings.ToLower(fields[0])] {
			return 0, false
		}
		marked = true
	}
	tok := fields[len(fields)-1]
	if isAllDigits(tok) && len(tok) <= 3 {
		v, _ := strconv.Atoi(tok)
		return v, true
	}
	if marked {
		if v, ok := numberWords[strings.ToLower(tok)]; ok {
			return v, true
		}
	}
	if tok == strings.ToUpper(tok) && romanRe.MatchString(tok) {
		if v := romanValue(tok); v >= 1 && v <= 30 {
			return v, true
		}
	}
	return 0, false
}

func romanValue(s string) int {
	vals := map[byte]int{'I': 1, 'V': 5, 'X': 10, 'L': 50, 'C': 100, 'D': 500, 'M': 1000}
	total := 0
	for i := 0; i < len(s); i++ {
		v := vals[s[i]]
		if i+1 < len(s) && vals[s[i+1]] > v {
			total -= v
		} else {
			total += v
		}
	}
	return total
}

// releaseMediaType returns the media type a release names by its format words,
// or "" when it names none or names both kinds.
func releaseMediaType(title string) string {
	mt := ""
	for _, f := range ReleaseFormats(title) {
		t := MediaTypeForFormat(f)
		if t == "" {
			continue
		}
		if mt != "" && mt != t {
			return ""
		}
		mt = t
	}
	return mt
}

// derivativeWordRe finds the words of a summary, study aid or companion, which
// is about a book and is not the book.
var derivativeWordRe = regexp.MustCompile(`(?i)\b(?:summary|summaries|analysis|analyses|study\s+guide|workbook|companion|review|reviews|notes|guide|cheat\s*sheets?|cliffs?\s*notes|spark\s*notes|highlights|synopsis|key\s+takeaways|insights)\b`)

// fullTitleCounts reports whether a result that carries the full title is good
// evidence that a main title only sibling is not the book (the batch rule).
// It counts only when the text after the full title is empty or only release
// furniture (a format, a year, a bitrate, the author, a credit tag: what
// benignTrailingToken accepts) and no summary or study aid wording appears.
// Anything else, a title that cannot be located included, does not count, so
// the main title only release is kept.
func fullTitleCounts(raw, n string, authorSets [][]string, idents ...[]string) bool {
	if derivativeWordRe.MatchString(raw) {
		return false
	}
	toks, k, found := locateTitle(raw, n, idents...)
	if !found {
		return false
	}
	for _, t := range toks[k:] {
		if len(newznab.SigWords(t.text)) == 0 {
			continue
		}
		benign := benignTrailingToken(t.text, nil)
		for _, set := range authorSets {
			benign = benign || benignTrailingToken(t.text, set)
		}
		if !benign {
			return false
		}
	}
	return true
}
