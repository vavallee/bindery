package indexer

import (
	"regexp"
	"strings"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/textutil"
)

// filterRelevant removes results that don't plausibly match the requested book.
// Strategy:
//   - Multi-significant-word titles: try a contiguous phrase match first; if
//     the phrase fails, accept the result if every significant keyword appears
//     at a word boundary (handles titles like "The Name of the Wind" where stop
//     words between sigWords prevent a direct phrase hit on the release title).
//   - Single-significant-word titles: require the word AND the author surname
//     at word boundaries (prevents "sparrow" alone from matching noise).
//   - Titles with no significant words: fall back to the author surname alone.
//   - Subtitle handling: if the title has "primary: subtitle", results matching
//     either the primary-only or the full title form are accepted.
//
// Each result is evaluated independently. The previous batch-level
// anyPhraseMatch gate (which disabled keyword fallback for the whole batch if
// any result happened to phrase-match) caused correctly-titled releases to be
// dropped when an abbreviated result set the gate — e.g. "Name.Wind.epub"
// enabling strict mode that then rejected "Name.of.the.Wind.epub".
func filterRelevant(results []newznab.SearchResult, title, author string, aliases []string) []newznab.SearchResult {
	kept, _ := filterRelevantDetailed(results, title, author, aliases)
	return kept
}

// filterRelevantDetailed is the one implementation of the relevance filter,
// returning the kept results and a record of each result it dropped and why.
// filterRelevant and filterRelevantDebug are both thin wrappers over it.
//
// There used to be two copies, and they drifted. The guards added for #2502
// (a release naming a different author for the same title, and title words
// that match only when scattered through a longer title) went into
// filterRelevant alone. But every production search runs the other copy:
// the scheduler reaches SearchBookWithOutcomes, which projects
// SearchBookWithDebug, and the interactive search calls SearchBookWithDebug
// directly. filterRelevant was reached only by the scheduler's fallback for
// searchers that cannot report outcomes, which in practice means test stubs.
// So #2502's fix was pinned by tests that never ran the production path, and
// automatic search kept grabbing the exact releases it was written to reject.
// The author guard was later copied across by hand (#2863); the title
// identity gate never was, so a same spelling "Volume 16" release was still
// kept for a "Volume 17" title (#2921). One implementation means a guard
// cannot land in one path and miss the other.
func filterRelevantDetailed(results []newznab.SearchResult, title, author string, aliases []string) ([]newznab.SearchResult, []FilterDebug) {
	return filterRelevantWithContext(results, title, author, aliases, bookContext{})
}

// filterRelevantWithContext is filterRelevantDetailed given what the library
// knows about the wanted book (see bookContext). A zero bookContext is
// filterRelevantDetailed exactly.
func filterRelevantWithContext(results []newznab.SearchResult, title, author string, aliases []string, bc bookContext) ([]newznab.SearchResult, []FilterDebug) {
	kept, dropped := filterRelevantKeepDropped(results, title, author, aliases, bc)
	return kept, droppedFilterDebug(dropped)
}

// filterRelevantKeepDropped is the relevance filter itself. It returns the
// dropped releases whole (not just a FilterDebug summary) so the interactive
// search can offer them for a deliberate grab (#2334). Every other form of the
// filter is a projection of this one, so the kept set cannot differ between
// the scheduler and the interactive path.
func filterRelevantKeepDropped(results []newznab.SearchResult, title, author string, aliases []string, bc bookContext) ([]newznab.SearchResult, []DroppedRelease) {
	// Operator rejected words come first and use their own reason (#3416). They
	// are a relevance stage drop so the release is still offered for a grab by
	// hand, and both the scheduler and the interactive search reach this.
	if len(bc.rejectWords) > 0 {
		rest, rejected := splitRejectedWords(results, bc.rejectWords, append([]string{title, author}, aliases...))
		bc.rejectWords = nil
		kept, dropped := filterRelevantKeepDropped(rest, title, author, aliases, bc)
		return kept, append(rejected, dropped...)
	}
	// "Book One" and "Book 1" are the same position (#3476). Both the wanted
	// title and every release name are read with a spelled out number after a
	// volume word as digits, so the two spellings compare equal everywhere
	// below while "Book 10" and "Book 2" still differ. The judgement runs on
	// the folded copy; what is returned is always the release as the indexer
	// named it.
	orig := results
	results = foldResultTitles(results)
	title = newznab.FoldNumberWords(title)
	// The library titles the trailing rules compare against are read the same
	// way, or a spelled out series title would never equal the folded release.
	// Author aliases are names, not titles, and are deliberately not folded.
	bc.seriesTitle = newznab.FoldNumberWords(bc.seriesTitle)
	bc.authorNames = append([]string{author}, aliases...)
	if len(bc.otherTitles) > 0 {
		folded := make([]string, len(bc.otherTitles))
		for i, t := range bc.otherTitles {
			folded[i] = newznab.FoldNumberWords(t)
		}
		bc.otherTitles = folded
	}
	// Strip edition qualifiers ("(German Edition)" etc.) and normalize
	// smart quotes before tokenizing, so they don't become spurious keywords.
	// Format qualifiers mid title ("(Light Novel)") go too, matching what the
	// query sent to the indexer (see newznab.StripFormatQualifiers).
	title = newznab.StripFormatQualifiers(newznab.NormalizeQueryTitle(title))
	// Strip possessive author prefix before keyword extraction.
	// "Tom Clancy's Rainbow Six" → "Rainbow Six" when author is "Tom Clancy",
	// preventing "clancys" from becoming a keyword that fails to match releases
	// like "Tom Clancy - Rainbow Six". See issue #409.
	title = stripPossessivePrefix(title, author)
	fullKws := newznab.SigWords(title)
	primaryKws := newznab.SigWords(primaryTitle(title))
	// Elision fallback (see newznab.SigWordsElided): an elided title folds to
	// a single token no release name contains, because release names keep the
	// separator ("L'Outsider" vs "L.Outsider"). Tried only after the strict
	// set fails, so possessive matching ("Ender's Game" vs "Enders.Game") is
	// untouched.
	fullElided := newznab.SigWordsElided(title)
	primaryElided := newznab.SigWordsElided(primaryTitle(title))
	fullIdentity := titleIdentityKeywords(title)
	primaryIdentity := titleIdentityKeywords(primaryTitle(title))
	fullIdentityElided := titleIdentityKeywords(newznab.ElideApostrophes(title))
	primaryIdentityElided := titleIdentityKeywords(newznab.ElideApostrophes(primaryTitle(title)))
	authorKws := newznab.SigWords(author)
	var stemIdentity []string
	if stem, _, ok := trailingVolume(title); ok && stem != primaryTitle(title) {
		stemIdentity = titleIdentityKeywords(stem)
	}
	// A "Series N: Title" name also gets the book's own title as a reading,
	// because releases name the book, not its series position ("The Mining
	// Company Contract" for "Feral Mage 4: The Mining Company Contract"). It
	// needs two significant words so a one word title cannot turn the author's
	// whole catalogue into matches, and it is tried only after the full and
	// primary readings both fail. See newznab.SeriesPositionTitle.
	seriesTitle := newznab.SeriesPositionTitle(title)
	seriesKws := newznab.SigWords(seriesTitle)
	if len(seriesKws) < 2 || sameKws(seriesKws, fullKws) || sameKws(seriesKws, primaryKws) {
		seriesTitle, seriesKws = "", nil
	}
	seriesIdentity := titleIdentityKeywords(seriesTitle)

	authorTokenSets := latinAliasTokenSets(author, aliases)

	tryMatch := func(raw, n string, kws []string) bool {
		for _, toks := range authorTokenSets {
			if titleMatchesResult(raw, n, kws, toks, bc.otherTitles, true) {
				return true
			}
		}
		return false
	}

	// tryMatchElided retries a FAILED strict match with the apostrophe-
	// separated reading of the same title. Never tried first, and skipped
	// when the two readings are identical, so every result that matches today
	// still matches for the same reason.
	tryMatchElided := func(raw, n string, elided, kws []string) bool {
		if len(elided) == 0 || sameKws(elided, kws) {
			return false
		}
		return tryMatch(raw, n, elided)
	}

	// identityOK applies the title-identity gate, accepting the elided reading
	// as well. "Sac d'os" folds to the identity words [sac dos], which
	// "Sac.d.os.2015.FR" ([sac 2015]) cannot satisfy; the separated reading
	// yields [sac], which it can.
	identityOK := func(haystack string, ident, elided []string) bool {
		if len(ident) < 2 {
			return true
		}
		if ContainsPhrase(haystack, ident) {
			return true
		}
		return len(elided) > 0 && ContainsPhrase(haystack, elided)
	}

	if len(fullKws) == 0 && len(primaryKws) == 0 && len(authorKws) == 0 {
		return orig, nil
	}

	// Pre-normalize all result titles once.
	normTitles := make([]string, len(results))
	for i, r := range results {
		normTitles[i] = NormalizeRelease(r.Title)
	}

	drop := func(r newznab.SearchResult, reason string) DroppedRelease {
		return DroppedRelease{Result: r, Stage: StageRelevance, Reason: reason}
	}
	// originalOf returns the release as the indexer named it, for the kept and
	// dropped lists; results holds the folded copy the judgement reads.
	originalOf := func(i int) newznab.SearchResult { return orig[i] }

	rules := newTrailingRules(title, bc, fullIdentity, fullIdentityElided, primaryIdentity, primaryIdentityElided, seriesIdentity)
	subtitle := newSubtitleInfo(title).withContext(authorTokenSets, bc.seriesTitle).
		withLibrary(bc.otherTitles, fullIdentity, fullIdentityElided, primaryIdentity, primaryIdentityElided, seriesIdentity)

	derivative := derivativeOfRe(title)

	// The readings of the title may skip their dash attribution (#4527, see
	// trailingRules.dashTaglineIsNotAuthor). The series title reading never
	// does: it carries no book number, so a release naming only the series
	// stays an author conflict.
	conflicts := func(r newznab.SearchResult, t string) bool {
		return conflictingTitleAuthor(r.Title, t, authorTokenSets) && !rules.dashTaglineIsNotAuthor(r.Title, t)
	}
	fullTitle := foldTitleTokens(NormalizeRelease(title))
	mainTitle := primaryTitle(title)
	normalizedMainTitle := foldTitleTokens(NormalizeRelease(mainTitle))
	authorConflict := func(r newznab.SearchResult) bool {
		if conflicts(r, title) {
			return true
		}
		// When the release names the complete "Main: Subtitle" title, read its
		// attribution against that title. The main-title reading is only for
		// releases that omit the subtitle; otherwise the subtitle can turn a
		// format-only narrator credit into a conflicting author (#4775).
		checkMain := true
		if mainTitle != title && fullTitle != "" && normalizedMainTitle != "" {
			n := " " + foldTitleTokens(NormalizeRelease(r.Title)) + " "
			fullAt := strings.Index(n, " "+fullTitle+" ")
			mainAt := strings.Index(n, " "+normalizedMainTitle+" ")
			checkMain = fullAt < 0 || fullAt != mainAt
		}
		return (checkMain && conflicts(r, mainTitle)) ||
			(seriesTitle != "" && conflictingTitleAuthor(r.Title, seriesTitle, authorTokenSets))
	}

	// evalFull reads one result against the whole title: whether its keywords
	// and identity match, whether it is approved on them, and why not when
	// the trailing rules (#3268) reject it. The title is whole in the release
	// but the release may go on to name another book; a release that carries
	// the full title and is rejected there is not retried under the shorter
	// readings, which would only match the same words again.
	evalFull := func(i int) (keywords, ok bool, trailing string) {
		r, n := results[i], normTitles[i]
		identity := strings.Join(titleIdentityWords(r.Title), " ")
		keywords = tryMatch(r.Title, n, fullKws) || tryMatchElided(r.Title, n, fullElided, fullKws)
		ok = keywords &&
			identityOK(identity, fullIdentity, fullIdentityElided) &&
			volumeNumberAgrees(n, title)
		if ok {
			if trailing = rules.check(r.Title, n, fullIdentity, fullIdentityElided); trailing != "" {
				ok = false
			}
		}
		return keywords, ok, trailing
	}

	// fullTitleTypes is the set of media types for which some result in the
	// batch carries the whole title, is approved on it, is the same book (no
	// summary or study aid wording, nothing but release furniture after the
	// title) and has a determinable media type. The main title reading is
	// judged against it (see subtitleInfo.mainTitleOnly): a release that names
	// only the main title is a sibling of one that names the book, but only a
	// sibling of the same media type. Computed on first use, so a batch that
	// never reaches the main title reading pays nothing.
	var fullTitleTypes map[string]bool
	anyFullInBatch := func(mediaType string) bool {
		if fullTitleTypes == nil {
			fullTitleTypes = map[string]bool{}
			for i, r := range results {
				if authorConflict(r) {
					continue
				}
				if _, ok, _ := evalFull(i); !ok {
					continue
				}
				if mt := releaseMediaType(r.Title); mt != "" &&
					fullTitleCounts(r.Title, normTitles[i], authorTokenSets, fullIdentity, fullIdentityElided) {
					fullTitleTypes[mt] = true
				}
			}
		}
		return fullTitleTypes[mediaType]
	}

	filtered := make([]newznab.SearchResult, 0, len(results))
	var dropped []DroppedRelease
	for i, r := range results {
		n := normTitles[i]
		if authorConflict(r) {
			dropped = append(dropped, drop(originalOf(i), reasonDifferentAuthor))
			continue
		}
		if derivative != nil && derivative.MatchString(n) {
			dropped = append(dropped, drop(originalOf(i), reasonSummaryGuide))
			continue
		}
		// Only insignificant connecting words may separate title keywords.
		// Author corroboration cannot make inserted title words disappear.
		identity := strings.Join(titleIdentityWords(r.Title), " ")

		// allowFallback=true: each result gets phrase match first, then keyword
		// fallback if the phrase fails.
		fullKeywords, fullOK, trailing := evalFull(i)
		primaryKeywords, primaryOK := false, false
		if !fullOK && trailing == "" && len(primaryKws) > 0 && !sameKws(primaryKws, fullKws) {
			primaryKeywords = tryMatch(r.Title, n, primaryKws) || tryMatchElided(r.Title, n, primaryElided, primaryKws)
			primaryOK = primaryKeywords &&
				identityOK(identity, primaryIdentity, primaryIdentityElided) &&
				volumeNumberAgrees(n, primaryTitle(title))
			if primaryOK {
				if trailing = rules.check(r.Title, n, primaryIdentity, primaryIdentityElided); trailing == "" {
					// The release carries the main title and not the whole
					// one; is it still this book (#3268, part 2)?
					trailing = subtitle.mainTitleOnly(rules, r.Title, n, identity, anyFullInBatch, primaryIdentity, primaryIdentityElided)
				}
				if trailing == "" && stemIdentity != nil {
					// "Series: Subtitle, Book 2" reads on its primary title;
					// the number that matters follows the subtitle (#4173).
					trailing = rules.volumeAfter(r.Title, n, stemIdentity)
				}
				if trailing != "" {
					primaryOK = false
				}
			}
		}
		seriesKeywords, seriesOK := false, false
		if !fullOK && !primaryOK && trailing == "" && len(seriesKws) > 0 {
			seriesKeywords = tryMatch(r.Title, n, seriesKws)
			seriesOK = seriesKeywords &&
				(len(seriesIdentity) < 2 || ContainsPhrase(identity, seriesIdentity)) &&
				volumeNumberAgrees(n, seriesTitle)
			if seriesOK {
				if trailing = rules.check(r.Title, n, seriesIdentity); trailing != "" {
					seriesOK = false
				}
			}
		}
		if fullOK || primaryOK || seriesOK {
			filtered = append(filtered, originalOf(i))
			continue
		}
		reason := reasonKeywordsMismatch
		if trailing != "" {
			reason = trailing
		} else if fullKeywords || primaryKeywords || seriesKeywords {
			// The keywords are all there but the release's title is not this
			// one: other words sit between them, as "12 Rules for Life" inside
			// "12 More Rules for Life", or a number differs, as "Volume 16"
			// for "Volume 17".
			reason = reasonWordsBetween
		}
		dropped = append(dropped, drop(originalOf(i), reason))
	}
	return filtered, dropped
}

// derivativeOfRe matches a normalised release name that opens by saying it is
// a summary or study guide OF the wanted title ("Summary of Dune by Frank
// Herbert"). Only that shape is read: the words alone ("guide", "analysis",
// "summary") occur in real titles and edition notes. nil when the wanted title
// itself uses such a word.
func derivativeOfRe(title string) *regexp.Regexp {
	if derivativeWordRe.MatchString(title) {
		return nil
	}
	words := strings.Fields(NormalizeRelease(primaryTitle(title)))
	if len(words) > 1 && (words[0] == "the" || words[0] == "a" || words[0] == "an") {
		words = words[1:]
	}
	if len(words) == 0 {
		return nil
	}
	return regexp.MustCompile(`^(?:summary(?: and)?(?: analysis)? of|study guide (?:for|to|of)|workbook for) (?:(?:the|a|an) )?` +
		regexp.QuoteMeta(strings.Join(words, " ")) + `(?: |$)`)
}

// foldResultTitles returns results with each Title run through
// newznab.FoldNumberWords. The slice is copied only when a title changes, so the
// common search allocates nothing.
func foldResultTitles(results []newznab.SearchResult) []newznab.SearchResult {
	var out []newznab.SearchResult
	for i, r := range results {
		folded := newznab.FoldNumberWords(r.Title)
		if folded == r.Title {
			continue
		}
		if out == nil {
			out = make([]newznab.SearchResult, len(results))
			copy(out, results)
		}
		out[i].Title = folded
	}
	if out == nil {
		return results
	}
	return out
}

// latinAliasTokenSets builds the candidate author token sets used to anchor a
// release against its author. The primary set is always `author` itself. When
// the author's name is written in a non-latin script (e.g. "村上春樹"), the
// token sets of any latin-script aliases (e.g. "Haruki Murakami") are added so
// release names romanised by indexers are not filtered out. Each set is used
// independently: a release matching any one alias' tokens is accepted.
//
// The decision of which aliases qualify is textutil.LatinAliasBinds, shared
// with the alias write path and the Calibre import path. It used to be a
// surname-only test here, which disagreed with the other two for any author
// whose given name and surname are in different scripts (#2419).
func latinAliasTokenSets(author string, aliases []string) [][]string {
	sets := [][]string{authorTokens(author)}
	for _, alias := range aliases {
		if !textutil.LatinAliasBinds(author, alias) {
			continue
		}
		if toks := authorTokens(alias); len(toks) > 0 {
			sets = append(sets, toks)
		}
	}
	return sets
}

func sameKws(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
