package hardcover

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// --- Internal types for JSON mapping ---

type hcImage struct {
	URL string `json:"url"`
}

type hcLanguage struct {
	Code2    string `json:"code2"`
	Code3    string `json:"code3"`
	Language string `json:"language"`
}

type hcBookRef struct {
	ID   int    `json:"id"`
	Slug string `json:"slug"`
}

func (b hcBookRef) foreignID() string {
	id := strings.TrimSpace(b.Slug)
	if id == "" && b.ID > 0 {
		id = strconv.Itoa(b.ID)
	}
	if id == "" {
		return ""
	}
	return idPrefix + id
}

type hcPublisher struct {
	Name string `json:"name"`
}

type hcReadingFormat struct {
	Format string `json:"format"`
}

type hcAuthor struct {
	ID    int      `json:"id"`
	Name  string   `json:"name"`
	Slug  string   `json:"slug"`
	Bio   string   `json:"bio"`
	Image *hcImage `json:"image"`
	// BooksCount is only set from a search document; the GraphQL author
	// selections do not ask for it. 0 means unknown.
	BooksCount int `json:"books_count"`
}

type hcContribution struct {
	Author hcAuthor `json:"author"`
	// Contribution is the role the person played on the book — Hardcover's
	// `contributions.contribution` column, a free-text nullable String, not an
	// enum. Documented values include "Author", "Narrator", "Translator",
	// "Illustrator", "Editor", "Foreword" and "Cover Artist", but real rows are
	// unstructured (mixed case, compounds like "Author/Narrator") and the
	// primary author's row usually leaves it null. Queries that omit the field
	// decode it empty, which authorContribution treats as the author role — so
	// a missing selection degrades to the pre-#1733 behaviour rather than
	// stripping every author.
	Contribution string `json:"contribution"`
}

// authorContributionFilter is the Hardcover `contributions` predicate that
// keeps only author-role rows. It must accept a null/empty role: on Hardcover
// the primary author's contribution row almost never sets `contribution`, so a
// bare `{contribution: {_eq: "Author"}}` matches nearly nothing and would
// silently return an empty result set (#1733). Verified live: on "Blackflame"
// the narrator's row reads `contribution: "Narrator"` while Will Wight's own
// row is null.
//
// The explicit spellings are NOT decoration and NOT reachable by a pattern
// match. Hardcover's server rejects pattern operators outright —
//
//	{"error":"ilike and related operations are not permitted on this server."}  (HTTP 403)
//
// — so an `_ilike: "author%"` arm does not merely fail to match, it fails the
// whole request, which would take down every per-author "Refresh Metadata" and
// "Refresh All" run. `_in` is the widest operator the server actually allows
// here. A literal "Author" is rare but real (verified live), so the arm earns
// its place: without it those authors' catalogues come back empty.
const authorContributionFilter = `_or: [{contribution: {_is_null: true}}, {contribution: {_eq: ""}}, {contribution: {_in: ["Author", "author", "AUTHOR"]}}]`

// isAuthorContributionRole mirrors authorContributionFilter client-side. An
// empty role means "author" both because Hardcover leaves the primary author's
// row null and because a query that did not select the field decodes as empty.
func isAuthorContributionRole(role string) bool {
	role = strings.ToLower(strings.TrimSpace(role))
	return role == "" || strings.HasPrefix(role, "author")
}

// authorContribution returns the first author-role contribution. Hardcover
// returns contributions in credit order, so for a co-authored book that is the
// primary author — models.Book carries a single author, so the rest are
// dropped, same as before #1733.
func authorContribution(contributions []hcContribution) (hcAuthor, bool) {
	for _, contribution := range contributions {
		if isAuthorContributionRole(contribution.Contribution) {
			return contribution.Author, true
		}
	}
	return hcAuthor{}, false
}

type hcBook struct {
	ID                    int                `json:"id"`
	Title                 string             `json:"title"`
	Subtitle              string             `json:"subtitle"`
	Slug                  string             `json:"slug"`
	Description           string             `json:"description"`
	Image                 *hcImage           `json:"image"`
	ReleaseDate           string             `json:"release_date"`
	ReleaseYear           *int               `json:"release_year"`
	RatingsCount          int                `json:"ratings_count"`
	Rating                float64            `json:"rating"`
	UsersCount            int                `json:"users_count"`
	Genres                []string           `json:"genres"`
	CachedTags            json.RawMessage    `json:"cached_tags"`
	ISBNs                 []string           `json:"isbns"`
	HasAudiobook          bool               `json:"has_audiobook"`
	HasEbook              bool               `json:"has_ebook"`
	Compilation           bool               `json:"compilation"`
	AudioSeconds          *int               `json:"audio_seconds"`
	DefaultAudioEditionID *int               `json:"default_audio_edition_id"`
	DefaultEbookEditionID *int               `json:"default_ebook_edition_id"`
	Language              *hcLanguage        `json:"language"`
	Contributions         []hcContribution   `json:"contributions"`
	AuthorNames           []string           `json:"author_names"`
	BookSeries            []hcBookSeries     `json:"book_series"`
	SeriesRefs            []models.SeriesRef `json:"-"`
	// AudioEditions carries a small, server-filtered slice of audio editions
	// that have an ASIN. List/shelf queries request it inline so the ASIN is
	// available without a per-book GetEditions round-trip (#1694). Empty for
	// every other query.
	AudioEditions []hcASINEdition `json:"editions"`
	// DefaultEbookEdition / DefaultAudioEdition carry the language of the
	// book's default editions for the same queries — the only inline source
	// of language, since `books` has no language field of its own.
	DefaultEbookEdition *hcEditionLanguage `json:"default_ebook_edition"`
	DefaultAudioEdition *hcEditionLanguage `json:"default_audio_edition"`
	// fromSearch marks a book built from a Typesense search document, which
	// carries genres directly and never cached_tags.
	fromSearch bool
}

// hcASINEdition is the trimmed edition shape the list/shelf queries inline to
// carry an audiobook ASIN and a language fallback. Kept separate from
// hcEdition so the full edition projection stays exclusive to GetEditions.
// The queries order by edition id so the promoted ASIN is stable across
// syncs rather than dependent on server-side row order.
type hcASINEdition struct {
	ASIN     string      `json:"asin"`
	Language *hcLanguage `json:"language"`
}

// hcEditionLanguage carries just the language of a default-edition relation.
// The `books` GraphQL type has no direct `language` field (confirmed against
// the live API: selecting it fails validation), so list/shelf queries read it
// off default_ebook_edition / default_audio_edition instead.
type hcEditionLanguage struct {
	Language *hcLanguage `json:"language"`
}

// hcBookSeries captures the Hardcover GraphQL `book_series` relation on a
// book — the series it belongs to and its position. Used to hydrate
// SeriesRefs for list/shelf books (the `books` type has no `featured_series`
// field; that exists only on Typesense search documents).
type hcBookSeries struct {
	Position any `json:"position"`
	Series   struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"series"`
}

type hcEdition struct {
	ID                 int              `json:"id"`
	Title              string           `json:"title"`
	ISBN10             string           `json:"isbn_10"`
	ISBN13             string           `json:"isbn_13"`
	ASIN               string           `json:"asin"`
	Publisher          *hcPublisher     `json:"publisher"`
	ReleaseDate        string           `json:"release_date"`
	ReleaseYear        *int             `json:"release_year"`
	PhysicalFormat     string           `json:"physical_format"`
	EditionFormat      string           `json:"edition_format"`
	EditionInformation string           `json:"edition_information"`
	Pages              *int             `json:"pages"`
	Image              *hcImage         `json:"image"`
	Language           *hcLanguage      `json:"language"`
	ReadingFormat      *hcReadingFormat `json:"reading_format"`
	AudioSeconds       *int             `json:"audio_seconds"`
	Book               *struct {
		Title string `json:"title"`
		Slug  string `json:"slug"`
	} `json:"book"`
}

type hcAuthorSearchEnvelope struct {
	Hits []hcAuthorSearchHit `json:"hits"`
}

type hcAuthorSearchHit struct {
	Document hcAuthorSearchDocument `json:"document"`
}

type hcAuthorSearchDocument struct {
	ID          any    `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Bio         string `json:"bio"`
	Description string `json:"description"`
	Image       any    `json:"image"`
	ImageURL    string `json:"image_url"`
	CachedImage any    `json:"cached_image"`
	BooksCount  any    `json:"books_count"`
}

type hcBookSearchEnvelope struct {
	Hits []hcBookSearchHit `json:"hits"`
}

type hcBookSearchHit struct {
	Document hcBookSearchDocument `json:"document"`
}

type hcBookSearchDocument struct {
	ID                     any                    `json:"id"`
	Title                  string                 `json:"title"`
	Slug                   string                 `json:"slug"`
	Description            string                 `json:"description"`
	Image                  any                    `json:"image"`
	ImageURL               string                 `json:"image_url"`
	CachedImage            any                    `json:"cached_image"`
	ReleaseYear            any                    `json:"release_year"`
	RatingsCount           any                    `json:"ratings_count"`
	Rating                 any                    `json:"rating"`
	ISBNs                  any                    `json:"isbns"`
	Genres                 any                    `json:"genres"`
	HasAudiobook           any                    `json:"has_audiobook"`
	HasEbook               any                    `json:"has_ebook"`
	FeaturedSeries         any                    `json:"featured_series"`
	FeaturedSeriesID       any                    `json:"featured_series_id"`
	FeaturedSeriesPosition any                    `json:"featured_series_position"`
	Contributions          []hcSearchContribution `json:"contributions"`
	AuthorNames            []string               `json:"author_names"`
}

type hcSearchContribution struct {
	Author hcAuthorSearchDocument `json:"author"`
	// Contribution is the credit role, the same free-text field the GraphQL
	// book queries carry. #1733 filtered on it there but not here, because the
	// Typesense document shape is not published and guessing a field name that
	// decodes to empty would have silently kept the old behaviour while looking
	// like coverage.
	//
	// Confirmed against api.hardcover.app: the field is `contribution`, and on
	// the primary author it is either absent or explicit null — never the string
	// "Author" — which is exactly what isAuthorContributionRole already treats as
	// an author. Both shapes decode to "" here. The role IS spelled out for
	// non-authors ("Narrator"). A parallel top-level `contribution_types` array
	// does name the primary author explicitly, but it is a separate list that has
	// to be index-matched to this one, so the per-entry field is the safer source.
	Contribution string `json:"contribution"`
}
