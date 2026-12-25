package indexer

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// releaseLanguageTags maps release-name language markers to the ISO 639-2/B
// code of the language they indicate. Matched at word boundaries against the
// normalized title — so "RUSSE" (French for "Russian") no longer falsely
// matches "RUSSELL". The codes use the same vocabulary the metadata-profile
// editor writes into allowed_languages, so a profile's language set can be
// checked against a release directly.
//
// Two kinds of marker live here. The first is the *name* of a language, in
// English or in another language ("german", "deutsch"). The second is a word
// that only appears in releases OF that language, typically the local word for
// "audiobook", "radio play" or "unabridged" (#2273): scene audiobook releases
// are named in the target language and frequently never spell out the English
// name of it, so "Luisterboek ... (NL Audiobook)" and "... (Ungekürzt)" carried
// no recognisable tag at all and passed an eng-only filter untouched.
//
// Adding a marker here is a widening of what counts as *tagged*, which makes
// the filter drop more, so a marker earns its place only when it is unambiguous
// across the languages this map already knows. Deliberately absent:
//   - "audiolibro" is both Spanish and Italian, and a tag maps to one code, so
//     including it would drop Italian releases from an ita-allowed profile.
//   - "audiokniha" is Czech and Slovak; Slovak has no entry here to lose to.
//   - Finnish, Estonian and Hungarian markers were suggested on #2273 but the
//     forms given were not right, and guessing at a marker is how false drops
//     get shipped. They can be added by someone who reads the language.
//
// Umlauts are listed here in their ASCII-expanded form, which is what
// NormalizeRelease produces, and releaseLanguageTagKeywords restores the real
// umlaut for the regex: only a keyword with an ä/ö/ü is allowed to match the
// compact spelling (#3123), so "ungekürzt" is what matches "Ungekürzt",
// "Ungekuerzt" and "Ungekurzt".
//
// Every code produced here must also be selectable in the profile editor, or
// the filter can drop a language no operator is able to allow.
// TestMetadataEditorLanguageVocabulary enforces that.
var releaseLanguageTags = map[string]string{
	"english": "eng",
	"french":  "fre", "francais": "fre",
	"vf": "fre", "vostfr": "fre", "vff": "fre",
	"livre audio": "fre",
	"german":      "ger", "deutsch": "ger",
	"hoerbuch": "ger", "ungekuerzt": "ger", "gekuerzt": "ger",
	// The same two words with the umlaut stripped outright by an indexer,
	// "Thron aus Asche und Gold 01 - King of Scars (ungekrzt)" (#3268). They
	// are not words in any other language, and the umlaut-flex cannot reach
	// them because there is no letter left to flex.
	"ungekrzt": "ger", "gekrzt": "ger",
	"spanish": "spa", "espanol": "spa", "español": "spa",
	"dutch": "dut", "netherlands": "dut", "nederlands": "dut",
	"luisterboek": "dut", "hoorspel": "dut",
	"italian": "ita", "italiano": "ita",
	"portuguese": "por", "portugues": "por", "audiolivro": "por",
	"russian": "rus", "russe": "rus",
	"japanese": "jpn", "japonais": "jpn",
	"chinese": "chi", "mandarin": "chi",
	"korean": "kor",
	"arabic": "ara", "arabe": "ara",
	"swedish": "swe", "svenska": "swe", "svensk": "swe", "ljudbok": "swe",
	"norwegian": "nor", "norsk": "nor", "lydbok": "nor",
	"danish": "dan", "dansk": "dan", "lydbog": "dan",
	"polish": "pol", "polski": "pol",
	"czech":   "cze",
	"turkish": "tur",
	"hindi":   "hin",
}

// releaseLanguageTagKeywords gives the markers whose ASCII form in
// releaseLanguageTags began as a German umlaut, in the keyword alphabet that
// lets the compact spelling match. The map keys stay ASCII because
// benignTrailingToken looks tags up by release-alphabet token.
var releaseLanguageTagKeywords = map[string]string{
	"hoerbuch": "hörbuch", "ungekuerzt": "ungekürzt", "gekuerzt": "gekürzt",
}

// mojibakeRe matches a UTF-8 two byte letter that was decoded as Latin-1:
// "ü" arrives as "Ã¼".
var mojibakeRe = regexp.MustCompile(`Ã[\x{80}-\x{BF}]`)

// repairMojibake restores the letters mojibakeRe matches, so that
// "UngekÃ¼rzt" reads as the German marker it is (#4273). Only the language
// detectors read the repaired name; title matching and what is shown or
// grabbed keep the name as the indexer sent it.
func repairMojibake(s string) string {
	return mojibakeRe.ReplaceAllStringFunc(s, func(m string) string {
		r := []rune(m)
		return string(r[1] + 0x40)
	})
}

// releaseLanguageCodes returns the distinct language codes indicated by
// markers in the normalized release title. Empty means the release carries no
// recognisable language tag.
func releaseLanguageCodes(norm string) []string {
	var out []string
	seen := map[string]bool{}
	for tag, code := range releaseLanguageTags {
		if seen[code] {
			continue
		}
		kw := tag
		if k, ok := releaseLanguageTagKeywords[tag]; ok {
			kw = k
		}
		if WordBoundaryRegex(kw).MatchString(norm) {
			seen[code] = true
			out = append(out, code)
		}
	}
	return out
}

// sceneMarkerTokens are the words that mark the metadata suffix of a scene
// audiobook release name ("Author-Title-AUDIOBOOK-WEB-MP3-DE-2023-GRP").
// Everything after the last of them is release metadata, not title (#3271).
var sceneMarkerTokens = map[string]bool{
	"audiobook": true, "abook": true, "mp3": true, "m4b": true, "flac": true, "aac": true,
}

// sceneDiscRe matches the disc tokens scene audiobook groups put where a
// format marker would go: "4CD", "2MP3CD", "MP3CD". They never occur as title
// words, so they mark a scene suffix like a marker does (#3268).
var sceneDiscRe = regexp.MustCompile(`(?i)^(\d+cd|\d*mp3cd)$`)

// isSceneMarker reports whether tok starts or ends the marker part of a scene
// name: a format or audiobook word, or a disc token.
func isSceneMarker(tok string) bool {
	return sceneMarkerTokens[strings.ToLower(tok)] || sceneDiscRe.MatchString(tok)
}

// releaseLanguageCodeSet is every code releaseLanguageTags can produce. A
// scene code only counts when it normalizes into this set, so it stays inside
// the vocabulary the profile editor offers, and a token such as "web" or a
// group name that NormalizeLanguageCode passes through unchanged is ignored.
var releaseLanguageCodeSet = func() map[string]bool {
	set := make(map[string]bool, len(releaseLanguageTags))
	for _, code := range releaseLanguageTags {
		set[code] = true
	}
	return set
}()

var (
	// sceneTokenRe splits a raw release name into the same letter and digit
	// runs NormalizeRelease keeps as tokens.
	sceneTokenRe = regexp.MustCompile(`[\p{L}\p{N}]+`)
	// sceneTrailerRe matches what can follow the release group at the end of
	// a name: a usenet part counter ("(1/12)"), quotes and spaces, or a file
	// extension. They are stripped first so the last token is the group.
	sceneTrailerRe = regexp.MustCompile(`(?i)(\s*[(\[]\d+/\d+[)\]]|["'\s]+|\.(nzb|torrent|nfo|par2|rar|zip|epub|mobi|azw3?|pdf|mp3|m4b|m4a|flac))$`)
	sceneYearRe    = regexp.MustCompile(`^(19|20)\d\d$`)
)

// sceneLanguageCodes returns the language codes in the scene suffix of a raw
// release name: tokens after the last scene marker that are a language code
// ("DE", "POR", "NO"), read through models.NormalizeReleaseLanguageCode so
// the country codes groups use ("SE", "DK") count too. As bare words most of
// these are common ("de", "no", "it"), which is why #2274 left them out; they
// are only read after a scene marker, never in the title.
//
// It takes the raw name, not NormalizeRelease's, because the shape matters. A
// scene suffix is joined by separators ("-WEB-MP3-DE-2023-GRP"). One with
// spaces in it is usually prose ("(Audiobook) read by Ola De Vries", "MP3 -
// Hi Quality - 2010"), so there a token only counts when it is uppercase and
// sits right before a year or the group ("-DE-2005-GRP iNT").
func sceneLanguageCodes(title string) []string {
	for {
		trimmed := sceneTrailerRe.ReplaceAllString(title, "")
		if trimmed == title {
			break
		}
		title = trimmed
	}
	locs := sceneTokenRe.FindAllStringIndex(title, -1)
	toks := make([]string, len(locs))
	for i, loc := range locs {
		toks[i] = title[loc[0]:loc[1]]
	}
	out := sceneLeadingCodes(title, locs, toks)
	// The suffix starts after the last marker. A marker in first position is
	// a leading tag ("[MP3] Author - Title"), not a suffix, so it doesn't
	// count. The last token is the release group, and a group can be named
	// like a language code ("-2026-TR").
	start := -1
	for i, tok := range toks {
		if i > 0 && isSceneMarker(tok) {
			start = i + 1
		}
	}
	end := len(toks) - 1
	if start < 0 || start >= end {
		return out
	}
	spaced := strings.ContainsFunc(title[locs[start-1][1]:], unicode.IsSpace)
	for i := start; i < end; i++ {
		tok := toks[i]
		if spaced && !spacedSceneCode(toks, i, end) {
			continue
		}
		if code := models.NormalizeReleaseLanguageCode(strings.ToLower(tok)); releaseLanguageCodeSet[code] && !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	return out
}

// sceneLeadingCodes reads the other half of the scene shape (#3268): a code
// placed BEFORE the marker, "Nick Hornby-A Long Way Down-DE-AUDIOBOOK-4CD-FLAC-
// 2005-GRP" or "Title-3MP3CD-DE-2005-GRP" (the disc token is the marker there).
// The bare code is as common a word as it is after a marker, so every one of
// these has to hold, and a miss is cheaper than an English release dropped:
//
//   - the token is 2 or 3 ASCII capitals, and directly joined by one separator
//     on each side, to the token before it and to a marker or disc token after;
//   - nothing before the code is a title word in the same breath: the text
//     before it holds a lowercase letter, so an all-caps name, where capitals
//     say nothing ("STEPHEN_KING-IT-AUDIOBOOK-..."), is never read;
//   - from the code to a year there is no whitespace, the year is joined to
//     what follows, and a group follows the year, so the spaced prose of
//     human-written names never qualifies;
//   - "IT" and "NO" are never read here. They are English words and titles
//     ("Stephen_King-IT-AUDIOBOOK-..."), and capitals cannot tell them apart
//     from the codes. They still count AFTER a marker, where a title cannot be.
func sceneLeadingCodes(title string, locs [][]int, toks []string) []string {
	var out []string
	for i := 1; i+1 < len(toks); i++ {
		tok := toks[i]
		if len(tok) < 2 || len(tok) > 3 || strings.ToUpper(tok) != tok || strings.IndexFunc(tok, func(r rune) bool { return r < 'A' || r > 'Z' }) >= 0 {
			continue
		}
		if tok == "IT" || tok == "NO" || !isSceneMarker(toks[i+1]) || !sceneJoint(title[locs[i-1][1]:locs[i][0]]) || !sceneJoint(title[locs[i][1]:locs[i+1][0]]) {
			continue
		}
		if !strings.ContainsFunc(title[:locs[i][0]], unicode.IsLower) {
			continue
		}
		year := -1
		for j := i + 2; j+1 < len(toks); j++ {
			if sceneYearRe.MatchString(toks[j]) {
				year = j
				break
			}
		}
		if year < 0 || strings.ContainsFunc(title[locs[i][0]:locs[year][1]], unicode.IsSpace) || !sceneJoint(title[locs[year][1]:locs[year+1][0]]) {
			continue
		}
		if code := models.NormalizeReleaseLanguageCode(strings.ToLower(tok)); releaseLanguageCodeSet[code] && !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	return out
}

// spacedSceneCode decides whether the all-caps token at i counts as a language
// code inside a suffix that has spaces in it (end is the group, the last
// token). Two shapes qualify:
//
//   - right before a year: "-DE-2005-GRP iNT", "Audiobook - FR 2019". When
//     that year is the last token, so no group follows it, IT, NO and HI are
//     refused, being words ("Audiobook - IT 2017", "Hi 2010", "Dr. NO");
//   - right before the group, with a marker or a year directly before the
//     code: "Audiobook DE GRP", "ABOOK 2020 DK GRP". A group that is a bare
//     number ("MP3 PT 2") is a part counter, not a group, and IT, NO and HI
//     are refused here too ("3CD IT GRP").
//
// Anything else is prose ("read by Robert DE NIRO", "DE LUXE").
func spacedSceneCode(toks []string, i, end int) bool {
	tok := toks[i]
	if tok != strings.ToUpper(tok) {
		return false
	}
	if i+1 <= end && sceneYearRe.MatchString(toks[i+1]) {
		return i+1 != end || (tok != "IT" && tok != "NO" && tok != "HI")
	}
	if i+1 != end || i == 0 || strings.Trim(toks[end], "0123456789") == "" || tok == "IT" || tok == "NO" || tok == "HI" {
		return false
	}
	return isSceneMarker(toks[i-1]) || sceneYearRe.MatchString(toks[i-1])
}

// sceneJoint reports whether sep is exactly one scene separator, with no space
// either side of it.
func sceneJoint(sep string) bool {
	return sep == "-" || sep == "_" || sep == "."
}

// FilterByAllowedLanguages drops results whose release name is tagged with a
// language outside the metadata profile's allowed set, and untagged results
// whose indexer language attribute names one such language (see
// attrLanguageCode). Releases with neither always pass: most releases carry no
// language marker, and dropping them would empty nearly every search, so both
// checks are only ever a negative signal. An empty allowed list disables the
// filter.
//
// Profile codes are reduced through models.NormalizeLanguageCode, the same
// canonicaliser models.IsLanguageAllowed runs the book-level filter through,
// so both halves of one setting read it with one vocabulary: "en", "en-US",
// "deu" and "German" all mean "eng"/"ger" on both sides. This filter kept its
// own two-letter table until #2463, which knew neither region subtags nor
// ISO 639-2/T, so a profile written "pt-BR" accepted the book and then dropped
// every Portuguese release of it.
func FilterByAllowedLanguages(results []newznab.SearchResult, allowed []string) []newznab.SearchResult {
	kept, _ := SplitByAllowedLanguages(results, allowed)
	return kept
}

// SplitByAllowedLanguages is FilterByAllowedLanguages that also returns the
// results it removed, in their original order, so the interactive search can
// offer them for a deliberate grab (#2334). It is the one implementation.
func SplitByAllowedLanguages(results []newznab.SearchResult, allowed []string) (kept, dropped []newznab.SearchResult) {
	return SplitByAllowedLanguagesFor(results, allowed)
}

// SplitByAllowedLanguagesFor is SplitByAllowedLanguages for a search for one
// book: own is the wanted book's title and author. A release that carries one
// of them in full does not count its words as evidence of another language,
// so wanting "Los Alamos: las Cruces" keeps its own release (#4273).
func SplitByAllowedLanguagesFor(results []newznab.SearchResult, allowed []string, own ...string) (kept, dropped []newznab.SearchResult) {
	set, restricted := allowedLanguageSet(allowed)
	if !restricted {
		return results, nil
	}

	phrases := ownPhrases(own)
	filtered := make([]newznab.SearchResult, 0, len(results))
	for _, r := range results {
		codes := filterNameLanguageCodes(r.Title)
		ok := languageAttrOutside(r, codes, set) == ""
		// An untagged name written in another language (#4273). A tag, or a
		// tag word naming an allowed language, decides instead.
		if ok && len(codes) == 0 && functionWordLanguage(r.Title, set, phrases) != "" {
			ok = false
		}
		for _, code := range codes {
			if !set[code] {
				ok = false
				break
			}
		}
		if ok {
			filtered = append(filtered, r)
		} else {
			dropped = append(dropped, r)
		}
	}
	return filtered, dropped
}

// FilterByLanguage removes results whose titles contain known foreign-language
// markers when lang is "en". When lang is "any" (or empty), all results pass.
// This is the global search.preferredLanguage setting's filter; profile-aware
// callers use FilterByAllowedLanguages directly.
func FilterByLanguage(results []newznab.SearchResult, lang string) []newznab.SearchResult {
	kept, _ := SplitByLanguage(results, lang)
	return kept
}

// SplitByLanguage is FilterByLanguage that also returns what it removed.
func SplitByLanguage(results []newznab.SearchResult, lang string) (kept, dropped []newznab.SearchResult) {
	if lang != "en" {
		return results, nil
	}
	return SplitByAllowedLanguages(results, []string{"eng"})
}
