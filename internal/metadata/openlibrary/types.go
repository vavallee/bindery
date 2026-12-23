package openlibrary

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/vavallee/bindery/internal/textutil"
)

// OpenLibrary API response types

// subjectList is a work's subjects with OpenLibrary's machine tags
// ("seriesRed Rising Trilogy", "nyt:hardcover-fiction=2015-01-25",
// "place:Mars") dropped as they are decoded, so they never become a book's
// genres or count toward the ten genre cap. See textutil.IsJunkSubject.
type subjectList []string

func (s *subjectList) UnmarshalJSON(data []byte) error {
	var raw []string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = textutil.DropJunkSubjects(raw)
	return nil
}

// flexStringSlice unmarshals a JSON array whose elements may be plain strings
// or objects (e.g. {"key": "...", "title": "..."}). Strings are kept as-is;
// objects are decoded by extracting the "title" field when present. This
// handles schema variance in the OpenLibrary works API.
//
// A work's series has a third shape, OpenLibrary's structured series record:
// {"series": {"key": "/series/OL327402L"}, "position": "21"}. It names no
// series, only a key, so it is kept as "/series/OL327402L #21" and the client
// resolves the key to the series name (Client.resolveSeriesKeys). Before, it
// was skipped like any object without a title, so every work moved to the
// structured form lost its series.
type flexStringSlice []string

// seriesKeyRe is the only shape of series key passed on: it ends up in a URL.
var seriesKeyRe = regexp.MustCompile(`^/series/OL\d+L$`)

// seriesPositionRe is a position parseSeriesRef can read after "#".
var seriesPositionRe = regexp.MustCompile(`^\d+(?:\.\d+)?$`)

// seriesKeyEntry renders a structured series record as "<key> #<position>",
// or "" when it has no usable key. A position that isn't a plain number is
// left off rather than read as part of the series name.
func seriesKeyEntry(obj map[string]json.RawMessage) string {
	var ref struct {
		Key string `json:"key"`
	}
	if raw, ok := obj["series"]; !ok || json.Unmarshal(raw, &ref) != nil || !seriesKeyRe.MatchString(ref.Key) {
		return ""
	}
	var pos string
	if raw, ok := obj["position"]; ok {
		var n json.Number
		if json.Unmarshal(raw, &pos) != nil && json.Unmarshal(raw, &n) == nil {
			pos = n.String()
		}
	}
	if pos = strings.TrimSpace(pos); seriesPositionRe.MatchString(pos) {
		return ref.Key + " #" + pos
	}
	return ref.Key
}

func (f *flexStringSlice) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, elem := range raw {
		var s string
		if err := json.Unmarshal(elem, &s); err == nil {
			*f = append(*f, s)
			continue
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(elem, &obj); err == nil {
			if titleRaw, ok := obj["title"]; ok {
				var title string
				if err := json.Unmarshal(titleRaw, &title); err == nil && title != "" {
					*f = append(*f, title)
				}
				continue
			}
			if entry := seriesKeyEntry(obj); entry != "" {
				*f = append(*f, entry)
			}
		}
	}
	return nil
}

type searchResponse struct {
	NumFound int         `json:"numFound"`
	Docs     []searchDoc `json:"docs"`
}

type searchDoc struct {
	Key              string      `json:"key"` // e.g. "/works/OL123W"
	Title            string      `json:"title"`
	AuthorName       []string    `json:"author_name"`
	AuthorKey        []string    `json:"author_key"` // e.g. ["OL123A"]
	FirstPublishYear int         `json:"first_publish_year"`
	CoverI           *int        `json:"cover_i"` // cover ID
	ISBN             []string    `json:"isbn"`
	Language         []string    `json:"language"`
	NumberOfPages    *int        `json:"number_of_pages_median"`
	Publisher        []string    `json:"publisher"`
	Subject          subjectList `json:"subject"`
	RatingsAvg       float64     `json:"ratings_average"`
	RatingsCount     int         `json:"ratings_count"`
}

type authorSearchResponse struct {
	NumFound int               `json:"numFound"`
	Docs     []authorSearchDoc `json:"docs"`
}

type authorSearchDoc struct {
	Key          string   `json:"key"` // e.g. "OL123A"
	Name         string   `json:"name"`
	TopWork      string   `json:"top_work"`
	WorkCount    int      `json:"work_count"`
	BirthDate    string   `json:"birth_date"`
	TopSubjects  []string `json:"top_subjects"`
	RatingsAvg   float64  `json:"ratings_average"`
	RatingsCount int      `json:"ratings_count"`
}

type authorWorksResponse struct {
	Size    int               `json:"size"`
	Entries []authorWorkEntry `json:"entries"`
}

type authorWorkEntry struct {
	Key         string          `json:"key"` // "/works/OL123W"
	Title       string          `json:"title"`
	Subtitle    string          `json:"subtitle"`
	Description interface{}     `json:"description"`
	Covers      []int           `json:"covers"`
	Subjects    subjectList     `json:"subjects"`
	Series      flexStringSlice `json:"series"`
	// Authors carries the work's credited author references
	// ({"author": {"key": "/authors/OL123A"}}), used to tell co-authored
	// works apart from rows mis-parented under another author (#1405).
	Authors []struct {
		Author struct {
			Key string `json:"key"`
		} `json:"author"`
	} `json:"authors"`
}

type workResponse struct {
	Key         string          `json:"key"` // "/works/OL123W"
	Title       string          `json:"title"`
	Description interface{}     `json:"description"` // can be string or {type, value}
	Covers      []int           `json:"covers"`
	Subjects    subjectList     `json:"subjects"`
	Authors     []workAuthor    `json:"authors"`
	Series      flexStringSlice `json:"series"`
	// CoverEdition points at the edition OpenLibrary's own work page
	// features, "/books/OL123M" (#1779).
	CoverEdition *struct {
		Key string `json:"key"`
	} `json:"cover_edition"`
}

type workAuthor struct {
	Author struct {
		Key string `json:"key"` // "/authors/OL123A"
	} `json:"author"`
}

type authorResponse struct {
	Key            string      `json:"key"`
	Name           string      `json:"name"`
	PersonalName   string      `json:"personal_name"`
	Bio            interface{} `json:"bio"` // can be string or {type, value}
	BirthDate      string      `json:"birth_date"`
	Photos         []int       `json:"photos"`
	AlternateNames []string    `json:"alternate_names"`
}

type editionsResponse struct {
	// Size is the work's total edition count, which OpenLibrary reports
	// alongside the (limit-truncated) Entries page. Pagination uses it as the
	// authoritative terminator; older or partial responses omit it, in which
	// case a short page is the signal instead.
	Size    int            `json:"size"`
	Entries []editionEntry `json:"entries"`
}

type editionEntry struct {
	Key            string   `json:"key"` // "/books/OL123M"
	Title          string   `json:"title"`
	Subtitle       string   `json:"subtitle"`
	ISBN13         []string `json:"isbn_13"`
	ISBN10         []string `json:"isbn_10"`
	Publishers     []string `json:"publishers"`
	PublishDate    string   `json:"publish_date"`
	PhysicalFormat string   `json:"physical_format"`
	NumberOfPages  int      `json:"number_of_pages"`
	Languages      []struct {
		Key string `json:"key"` // "/languages/eng"
	} `json:"languages"`
	Covers      []int       `json:"covers"`
	Description interface{} `json:"description"`
}

type isbnResponse struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	ISBN13      []string `json:"isbn_13"`
	ISBN10      []string `json:"isbn_10"`
	Publishers  []string `json:"publishers"`
	PublishDate string   `json:"publish_date"`
	Works       []struct {
		Key string `json:"key"` // "/works/OL123W"
	} `json:"works"`
	Authors []struct {
		Key string `json:"key"` // "/authors/OL123A"
	} `json:"authors"`
	Covers []int `json:"covers"`
}

// subjectBooksResponse is the OpenLibrary /subjects/{subject}.json response.
type subjectBooksResponse struct {
	Name      string        `json:"name"`
	WorkCount int           `json:"work_count"`
	Works     []subjectWork `json:"works"`
}

// subjectWork is a single work entry inside subjectBooksResponse.
// Note: the subjects API uses "cover_id" (not "cover_i" like the search API).
type subjectWork struct {
	Key     string `json:"key"` // "/works/OL123W"
	Title   string `json:"title"`
	Authors []struct {
		Key  string `json:"key"` // "/authors/OL123A"
		Name string `json:"name"`
	} `json:"authors"`
	CoverID          *int        `json:"cover_id"`
	FirstPublishYear int         `json:"first_publish_year"`
	Subject          subjectList `json:"subject"`
	EditionCount     int         `json:"edition_count"`
}
