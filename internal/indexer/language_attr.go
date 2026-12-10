package indexer

import (
	"slices"
	"strings"
	"unicode"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// The indexer's language attribute (#4273).
//
// Newznab and Torznab feeds may carry <attr name="language">. In the wild the
// value is an English name ("English", "French"), sometimes an ISO code
// ("eng", "GER"), a list in one value ("English, Japanese") or the attribute
// repeated once per language (Prowlarr and Jackett), which the parser joins
// with ", ". It describes the upload loosely, so it is only trusted to say no
// when it names exactly one language Bindery knows, that language is not
// English (which feeds stamp by default), and nothing in the release name
// reads as a language the profile allows.

// attrLanguageCode is the single language an attribute value names, or "" for
// an empty, unknown, undetermined or multi language value. The vocabulary is
// the one the release name detectors use (releaseLanguageCodeSet), so a value
// such as "na" or "multi" never reads as a language.
func attrLanguageCode(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	// "ger-eng" is two languages, not German with a region; "de-DE" is one.
	if i := strings.IndexAny(value, "-_"); i >= 0 {
		rest := models.NormalizeLanguageCode(value[i+1:])
		if releaseLanguageCodeSet[rest] && rest != models.NormalizeLanguageCode(value[:i]) {
			return ""
		}
	}
	if code := models.NormalizeLanguageCode(value); releaseLanguageCodeSet[code] {
		return code
	}
	return ""
}

// filterNameLanguageCodes is every language the release name is tagged with,
// as the filter reads it.
func filterNameLanguageCodes(title string) []string {
	title = repairMojibake(title)
	return append(append(releaseLanguageCodes(NormalizeRelease(title)), sceneLanguageCodes(title)...), gluedLanguageCodes(title)...)
}

// nameMentionsAllowed reports whether any word of the release name reads as a
// language in set ("[GER / EPUB]", "(DE)", "eBook-ENG"). It is far looser than
// the detectors that drop releases, on purpose: it only ever keeps one.
func nameMentionsAllowed(title string, set map[string]bool) bool {
	return slices.ContainsFunc(strings.FieldsFunc(title, func(r rune) bool { return !unicode.IsLetter(r) }),
		func(w string) bool { return set[models.NormalizeReleaseLanguageCode(strings.ToLower(w))] })
}

// languageAttrOutside is the language the indexer reports for r when that
// alone puts r outside set, else "". The release name wins: a detected tag, or
// any word for an allowed language, means the attribute is not consulted. An
// English attribute never drops: taken as a stamped default, it would empty
// the search for a profile without English.
func languageAttrOutside(r newznab.SearchResult, nameCodes []string, set map[string]bool) string {
	if len(nameCodes) > 0 || nameMentionsAllowed(r.Title, set) {
		return ""
	}
	if code := attrLanguageCode(r.Language); code != "" && code != "eng" && !set[code] {
		return code
	}
	return ""
}

// LanguageAttrDropReason is the reason to show for a release
// SplitByAllowedLanguages removed on the indexer's language attribute, and ""
// when the release name is what removed it. Only meaningful for a release the
// filter dropped.
func LanguageAttrDropReason(r newznab.SearchResult) string {
	code := attrLanguageCode(r.Language)
	if code == "" || len(filterNameLanguageCodes(r.Title)) > 0 {
		return ""
	}
	return "indexer reports the language as " + models.LanguageName(code) + ", which is outside the profile"
}
