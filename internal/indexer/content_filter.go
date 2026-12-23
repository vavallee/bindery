package indexer

import (
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// usenetJunkRe matches raw per-article Usenet posting titles that some
// indexers surface alongside (or instead of) the aggregated release:
// individual RAR parts, PAR2 recovery blocks, SFV checksums, yEnc
// markers, and "[N/M]" post-index brackets. Grabbing one of these
// produces a partial/unusable download, so they're filtered upstream
// rather than ranked.
var usenetJunkRe = regexp.MustCompile(
	`(?i)` +
		`\.part\d+\.rar\b` + `|` + // File.part03.rar
		`\.vol\d+\+\d+\.par2\b` + `|` + // File.vol003+004.par2
		`\.sfv\b` + `|` + // File.sfv
		`\byEnc\b` + `|` + // trailing yEnc marker
		`\[\d+/\d+\]`, // [12/22] post-index bracket
)

// filterUsenetJunk drops results whose titles look like raw per-article
// postings rather than coherent releases.
func filterUsenetJunk(results []newznab.SearchResult, sc junkScope) []newznab.SearchResult {
	out := make([]newznab.SearchResult, 0, len(results))
	for _, r := range results {
		if usenetJunkReason(r.Title, sc) == "" {
			out = append(out, r)
		}
	}
	return out
}

// videoMarkerRe matches release-name tokens that only appear on movie/TV
// video content: resolutions, video codecs, rip/source tags, and television
// season-episode numbering. No legitimate ebook or audiobook release carries
// any of these, so a single match disqualifies the result outright (#1591:
// a movie sharing a few title words with the requested book was auto-grabbed
// and imported as its audiobook).
var videoMarkerRe = regexp.MustCompile(
	`(?i)\b(?:` +
		`(?:480|576|720|1080|2160)[pi]` + `|` + // video resolutions
		`[xh]\.?26[45]|hevc|xvid|divx` + `|` + // video codecs
		`web-?rip|web-?dl|hdtv|bd-?rip|br-?rip|dvd-?rip|blu-?ray|bluray|remux` + `|` + // video rip sources
		`s\d{1,2}e\d{1,3}` + // S01E02 television numbering
		`)\b`,
)

// videoHardRe is videoMarkerRe without its two ambiguous source tags (WEB-DL
// and WEBRip), plus the extra tokens only video releases carry: HDR and
// colour tags, more codecs, multi-audio and subtitle tags, season markers,
// surround track layouts, most streaming service tags and the mkv/avi
// container extensions. A hit here is never overruled by audiobook evidence,
// so a movie that happens to be named "Audiobook" stays dropped (#4206).
//
// Deliberately absent, because real audiobook rips carry them: AC3, DTS, DD2.0,
// the NF and AMZN service tags and the mp4 extension. Those are in
// videoSoftRe instead.
var videoHardRe = regexp.MustCompile(
	`(?i)(?:^|[^\pL\pN])(?:` +
		`(?:480|576|720|1080|2160)[pi]` + `|` +
		`[xh]\.?26[45]|hevc|avc|av1|vp9|xvid|divx` + `|` +
		`hdtv|bd-?rip|br-?rip|dvd-?rip|blu-?ray|bluray|remux` + `|` +
		`hdr(?:10\+?)?|uhd|dv|multi|subbed` + `|` +
		`s\d{1,2}e\d{1,3}|s\d{1,2}|season[ ._-]?\d{1,2}|\d{1,2}x\d{2}` + `|` + // episode and season markers
		`dd\+?[ ._-]?[57]\.[01]|ddp[ ._-]?\+?\d\.\d|aac[ ._-]?[57]\.1|eac3|dts-?hd|atmos|truehd` + `|` + // surround tracks
		`dsnp|hmax|atvp|pcok|pmtp` + // streaming service tags
		`)(?:[^\pL\pN]|$)` + `|` +
		`\.(?:mkv|avi)\s*$`,
)

// videoSoftRe holds tokens that sit on video releases but also on audiobook
// rips from web stores. They drop a WEB-DL release unless its name itself says
// audiobook: an audio category alone does not rescue one.
var videoSoftRe = regexp.MustCompile(
	`(?i)(?:^|[^\pL\pN])(?:ac3|dts|dd[ ._-]?[12]\.0|nf|amzn)(?:[^\pL\pN]|$)`,
)

// audiobookTitleRe matches release-name words that only an audiobook carries,
// including the local words for it that Nordic, German, Finnish, French and
// Spanish groups use, with and without the umlaut. Boundaries are letter and
// digit classes rather than \b, because RE2's \b is ASCII only and treats the
// underscore as a word character.
var audiobookTitleRe = regexp.MustCompile(
	`(?i)(?:^|[^\pL\pN])(?:` +
		`audio[ ._-]?books?|h(?:ö|oe|o)rb(?:uch|ücher|uecher|ucher)|h(?:ö|oe|o)rspiel|` +
		`lydbog|lydb(?:ø|oe|o)ger|lydbok|ljudbok|audiobog|luisterboek|aanikirja|` +
		`livre[ ._-]audio|audiolibro|unabridged|m4b` +
		`)(?:[^\pL\pN]|$)`,
)

// audiobookMP3Re and audiobookNarratedRe together describe an MP3 release that
// says it is narrated. Either alone is too weak: MP3 is also music.
var (
	audiobookMP3Re      = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])mp3(?:[^\pL\pN]|$)`)
	audiobookNarratedRe = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:narrated|read[ ._-]by)(?:[^\pL\pN]|$)`)
)

// hasAudiobookTitleEvidence reports whether the release name itself says it is
// an audiobook.
func hasAudiobookTitleEvidence(title string) bool {
	return audiobookTitleRe.MatchString(title) ||
		(audiobookMP3Re.MatchString(title) && audiobookNarratedRe.MatchString(title))
}

// hasAudioCategoryOnly reports whether every category the indexer filed the
// result under is an audio one (3000 to 3999, minus 3020 music video). A result
// filed under a video category as well as an audio one is not audio evidence,
// and neither is one with no category.
func hasAudioCategoryOnly(r newznab.SearchResult) bool {
	cats := r.Categories
	if len(cats) == 0 && r.Category != "" {
		cats = []string{r.Category}
	}
	if len(cats) == 0 {
		return false
	}
	for _, c := range cats {
		n, err := strconv.Atoi(strings.TrimSpace(c))
		if err != nil || n < 3000 || n >= 4000 || n == 3020 {
			return false
		}
	}
	return true
}

// Filtered reasons of the non-book stage. dropReasonCode reads them back, so
// they are constants.
const (
	reasonVideoMarkers = "release name carries video markers (resolution, codec or rip tag)"
	reasonWebRipTag    = "release name carries a WEB-DL or WEBRip tag and nothing marks it as an audiobook"
	// reasonNonBookCategoryPrefix starts the reason of a drop on the indexer's
	// own category; the category number follows.
	reasonNonBookCategoryPrefix = "indexer filed it under a non-book category ("
)

// videoMarkerDrop decides whether the video marker guard drops a result and
// why. WEB-DL and WEBRip alone do not decide: web-store audiobook rips carry
// them (#4206), so a release whose only video markers are those two is kept
// when the name says audiobook or the indexer filed it only under audio
// categories. A bare audio category is a deliberate tradeoff: it rescues a
// WEB-DL title with no video tag at all. Soft tokens (AC3, DTS, DD2.0, NF,
// AMZN) need the name itself to say audiobook. Any hard marker drops it.
func videoMarkerDrop(r newznab.SearchResult) (string, bool) {
	if !videoMarkerRe.MatchString(r.Title) {
		return "", false
	}
	if videoHardRe.MatchString(r.Title) {
		return reasonVideoMarkers, true
	}
	if hasAudiobookTitleEvidence(r.Title) {
		return "", false
	}
	if hasAudioCategoryOnly(r) && !videoSoftRe.MatchString(r.Title) {
		return "", false
	}
	return reasonWebRipTag, true
}

// isNonBookCategory reports whether a result's self-reported Newznab category
// sits under a top-level category that can never contain book content:
// 1000 Console, 2000 Movies, 4000 PC, 5000 TV, 6000 XXX. Books are 7000s,
// audio(books) 3000s, 0/8000s are misc/other — those are left alone, as is
// anything empty or unparseable: only positive evidence drops a result.
func isNonBookCategory(cat string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(cat))
	if err != nil {
		return false
	}
	return (n >= 1000 && n < 3000) || (n >= 4000 && n < 7000)
}

// filterNonBookContent drops results that are demonstrably not book content:
// releases whose names carry video-only markers, and results the indexer
// itself filed under a movie/TV/console/PC category. Book searches already
// request book/audiobook categories, but some indexers ignore category
// filters on q= searches and return anything matching the title words
// (#1591) — this is the response-side backstop.
func filterNonBookContent(results []newznab.SearchResult) []newznab.SearchResult {
	kept, _ := filterNonBookContentDetailed(results)
	return kept
}

// filterNonBookContentDetailed is filterNonBookContent that also reports each
// drop and why. It is the one implementation, so the scheduler's SearchBook and
// the interactive SearchBookWithDebug cannot disagree about what is not a book.
// The drops are for the Filter decisions panel only: a video release or a movie
// category result is not a book, so it is never offered for a grab (#2334).
func filterNonBookContentDetailed(results []newznab.SearchResult) ([]newznab.SearchResult, []DroppedRelease) {
	out := make([]newznab.SearchResult, 0, len(results))
	var dropped []DroppedRelease
	for _, r := range results {
		if reason, drop := videoMarkerDrop(r); drop {
			slog.Debug("dropping video release from book search", "title", r.Title, "indexer", r.IndexerName)
			dropped = append(dropped, DroppedRelease{Result: r, Stage: StageNonBook, Reason: reason})
			continue
		}
		if isNonBookCategory(r.Category) {
			slog.Debug("dropping non-book category result", "title", r.Title, "category", r.Category, "indexer", r.IndexerName)
			dropped = append(dropped, DroppedRelease{Result: r, Stage: StageNonBook, Reason: reasonNonBookCategoryPrefix + r.Category + ")"})
			continue
		}
		out = append(out, r)
	}
	return out, dropped
}
