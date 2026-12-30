package hardcover

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// --- Converters ---

func (c *Client) toAuthor(a hcAuthor) models.Author {
	slug := a.Slug
	if slug == "" {
		slug = fmt.Sprintf("%d", a.ID)
	}
	name := authorName(a.Name)
	au := models.Author{
		ForeignID:        idPrefix + slug,
		Name:             name,
		SortName:         sortName(name),
		Description:      a.Bio,
		MetadataProvider: "hardcover",
	}
	if a.Image != nil {
		au.ImageURL = a.Image.URL
	}
	if a.BooksCount > 0 {
		au.Statistics = &models.AuthorStats{BookCount: a.BooksCount}
	}
	return au
}

func (c *Client) toBook(b hcBook) models.Book {
	slug := b.Slug
	if slug == "" {
		slug = fmt.Sprintf("%d", b.ID)
	}
	allSeriesRefs := bookSeriesRefs(b.Title, b.BookSeries)
	seriesRefs := b.SeriesRefs
	if len(seriesRefs) == 0 && len(allSeriesRefs) > 0 {
		seriesRefs = []models.SeriesRef{allSeriesRefs[0]}
	}
	// Hardcover files some editions (omnibus, boxed set, coloring book, single
	// issues) as a series of one. Dropping the ref here keeps every consumer
	// (author sync, list sync, add book, reconcile) from turning it into a
	// series row (#3317).
	if kept := metadata.DropEditionWrapperSeriesRefs(b.Title, seriesRefs); len(kept) != len(seriesRefs) {
		slog.Debug("hardcover: dropped edition wrapper series ref", "book", b.Title, "refs", len(seriesRefs), "kept", len(kept))
		seriesRefs = kept
	}
	bk := models.Book{
		ForeignID:        idPrefix + slug,
		Title:            b.Title,
		SortTitle:        b.Title,
		Description:      b.Description,
		AverageRating:    b.Rating,
		RatingsCount:     b.RatingsCount,
		MetadataProvider: "hardcover",
		Monitored:        true,
		Status:           models.BookStatusWanted,
		Genres:           []string{},
		ProviderISBNs:    b.ISBNs,
		SeriesRefs:       seriesRefs,
		AllSeriesRefs:    allSeriesRefs,
		Language:         hardcoverLanguageName(b.Language),
		IsCompilation:    b.Compilation,
	}
	// The search path is already bounded where it is parsed; bounding again
	// here covers a genres list decoded straight off a GraphQL response.
	switch genres := boundGenres(b.Genres); {
	case len(genres) > 0:
		// Typesense search: mirrors Hardcover's raw cached_tags Genre array.
		bk.Genres = genres
	case b.fromSearch:
		// A search document without genres. Search never selects
		// cached_tags, and Typesense's empty list is its answer.
	default:
		// The GraphQL book queries: the Genre bucket of cached_tags. When it
		// is absent (the field was dropped after Hardcover rejected it, see
		// cachedTagsGate), empty, or unreadable, the record cannot speak for
		// genres (#3104, #4692), so a rebind must not empty them.
		if genres, ok := parseCachedTagGenres(b.CachedTags); ok {
			bk.Genres = genres
		} else {
			bk.UnknownFields = append(bk.UnknownFields, models.BookFieldGenres)
		}
	}
	// An inlined audio edition is itself proof the work has an audiobook, and
	// covers the case where Hardcover reports no default_audio_edition_id but
	// audio editions exist — the promotion the removed per-book edition
	// fan-out used to perform (#1694).
	hasAudiobook := b.HasAudiobook || hasPositiveInt(b.DefaultAudioEditionID) || len(b.AudioEditions) > 0
	hasEbook := b.HasEbook || hasPositiveInt(b.DefaultEbookEditionID)
	switch {
	case hasAudiobook && hasEbook:
		bk.MediaType = models.MediaTypeBoth
	case hasAudiobook:
		bk.MediaType = models.MediaTypeAudiobook
	case hasEbook:
		bk.MediaType = models.MediaTypeEbook
	}
	// Carry an audiobook ASIN straight off the list/shelf response when the
	// query inlined one. Only list and shelf queries populate AudioEditions;
	// every other caller leaves it empty and this is a no-op (#1694).
	for _, e := range b.AudioEditions {
		if asin := strings.ToUpper(strings.TrimSpace(e.ASIN)); asin != "" {
			bk.ASIN = asin
			break
		}
	}
	// Fill the preferred/display Language from inline edition relations when
	// the book itself carried none (`books` has no language field). Preference:
	// default ebook edition → default audio edition → any inline audio edition.
	// Author catalogue filtering does not treat this scalar as authoritative:
	// GetAuthorWorkLanguageEvidence separately asks whether any allowed-language
	// edition exists. Keeping the fallback here preserves list/shelf language
	// behavior and the original strict-profile fix without letting a translated
	// default edition classify the abstract work.
	if bk.Language == "" {
		candidates := []*hcLanguage{}
		if b.DefaultEbookEdition != nil {
			candidates = append(candidates, b.DefaultEbookEdition.Language)
		}
		if b.DefaultAudioEdition != nil {
			candidates = append(candidates, b.DefaultAudioEdition.Language)
		}
		for _, e := range b.AudioEditions {
			candidates = append(candidates, e.Language)
		}
		for _, c := range candidates {
			if lang := hardcoverLanguageName(c); lang != "" {
				bk.Language = lang
				break
			}
		}
	}
	if b.Image != nil {
		bk.ImageURL = b.Image.URL
	}
	// Prefer Hardcover's exact release_date; the year-only 1 January value is
	// the fallback when the date is absent or unparsable (#3621).
	bk.ReleaseDate = parseHardcoverEditionDate(b.ReleaseDate, b.ReleaseYear)
	if b.AudioSeconds != nil && *b.AudioSeconds > 0 {
		bk.DurationSeconds = *b.AudioSeconds
	}
	// Pick the author-role contribution rather than whichever row Hardcover
	// happened to return first: taking index 0 unconditionally filed books
	// under their narrator or translator (#1733 — Will Wight's Cradle books
	// landing under their audiobook narrator).
	if author, ok := authorContribution(b.Contributions); ok {
		a := c.toAuthor(author)
		bk.Author = &a
	} else if len(b.Contributions) > 0 {
		// Contributions exist but none is an author — e.g. an anthology
		// credited only to its editor. Fall back to the first credit rather
		// than leaving Author nil: a book with no author is dropped by the
		// import paths, which is worse than an imperfect credit.
		a := c.toAuthor(b.Contributions[0].Author)
		bk.Author = &a
	} else if len(b.AuthorNames) > 0 {
		for _, raw := range b.AuthorNames {
			name := authorName(raw)
			if name == "" {
				continue
			}
			bk.Author = &models.Author{
				Name:             name,
				SortName:         sortName(name),
				MetadataProvider: "hardcover",
			}
			break
		}
	}
	return bk
}

func hasPositiveInt(value *int) bool {
	return value != nil && *value > 0
}

func hardcoverLanguageName(language *hcLanguage) string {
	if language == nil {
		return ""
	}
	for _, value := range []string{language.Code3, language.Code2, language.Language} {
		code := strings.ToLower(strings.TrimSpace(value))
		if code == "" {
			continue
		}
		if mapped, ok := hardcoverLanguageAliases[code]; ok {
			return mapped
		}
		return models.NormalizeLanguageCode(code)
	}
	return ""
}

var hardcoverLanguageAliases = map[string]string{
	"english":    "eng",
	"en":         "eng",
	"german":     "ger",
	"de":         "ger",
	"deu":        "ger",
	"french":     "fre",
	"fr":         "fre",
	"fra":        "fre",
	"spanish":    "spa",
	"es":         "spa",
	"italian":    "ita",
	"it":         "ita",
	"dutch":      "dut",
	"nl":         "dut",
	"nld":        "dut",
	"portuguese": "por",
	"pt":         "por",
	"japanese":   "jpn",
	"ja":         "jpn",
	"russian":    "rus",
	"ru":         "rus",
	"chinese":    "chi",
	"zh":         "chi",
	"danish":     "dan",
	"da":         "dan",
	"swedish":    "swe",
	"sv":         "swe",
	"norwegian":  "nor",
	"no":         "nor",
	"polish":     "pol",
	"pl":         "pol",
	"finnish":    "fin",
	"fi":         "fin",
	"hindi":      "hin",
	"hi":         "hin",
	"turkish":    "tur",
	"tr":         "tur",
	"arabic":     "ara",
	"ar":         "ara",
	"korean":     "kor",
	"ko":         "kor",
	"czech":      "cze",
	"cs":         "cze",
	"greek":      "gre",
	"el":         "gre",
	"hungarian":  "hun",
	"hu":         "hun",
	"romanian":   "rum",
	"ro":         "rum",
	"catalan":    "cat",
	"ca":         "cat",
	"latin":      "lat",
	"la":         "lat",
}

func hardcoverImageURL(image *hcImage) string {
	if image == nil {
		return ""
	}
	return strings.TrimSpace(image.URL)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func nonEmptyStringPtr(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func positiveIntPtr(value *int) *int {
	if value == nil || *value <= 0 {
		return nil
	}
	n := *value
	return &n
}

// authorName trims a Hardcover author name and collapses its runs of
// whitespace to one space. The stored name names the author's library folder
// and files, so "Josh  Silver" would otherwise reach the paths (#4454).
func authorName(name string) string {
	return strings.Join(strings.Fields(name), " ")
}

func sortName(name string) string {
	return textutil.SortName(name)
}

func hardcoverNumericID(value string) (int, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	id, err := strconv.Atoi(value)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}
