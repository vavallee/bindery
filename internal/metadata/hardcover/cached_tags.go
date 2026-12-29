package hardcover

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Hardcover lists at most 10 genres per book and a genre is a short label, so
// these bounds never bite for a real response. They exist because nothing on
// the wire enforces either: a buggy or hostile response could otherwise hand
// over hundreds of thousands of genres (or one of several megabytes) that
// would be stored, returned by the API, written to the OPF sidecar and joined
// into a single Calibre argument.
const (
	// maxGenres is how many genres are kept per book, in Hardcover's order.
	maxGenres = 25
	// maxGenreBytes is the longest single genre kept, counted in bytes (not
	// runes): what it protects is storage and argument size, both measured
	// in bytes. A longer genre is skipped, not truncated, since a cut label
	// would be a genre Hardcover never listed.
	maxGenreBytes = 100
)

// genreList reads a genre list in any shape searchStringList accepts (trimmed,
// blanks dropped, deduplicated case insensitively) and applies boundGenres.
// Every genre list read from Hardcover, GraphQL or search, goes through it.
func genreList(value any) []string {
	return boundGenres(searchStringList(value, nil))
}

// boundGenres keeps the first maxGenres usable genres in their given order. A
// genre that is blank or longer than maxGenreBytes is skipped and does not
// count towards the limit. The input is returned as is when nothing is
// dropped, which is always the case for real Hardcover data.
func boundGenres(genres []string) []string {
	within := len(genres) <= maxGenres
	for i := 0; within && i < len(genres); i++ {
		within = genreUsable(genres[i])
	}
	if within {
		return genres
	}
	kept := make([]string, 0, maxGenres)
	for _, genre := range genres {
		if !genreUsable(genre) {
			continue
		}
		kept = append(kept, genre)
		if len(kept) == maxGenres {
			break
		}
	}
	return kept
}

func genreUsable(genre string) bool {
	return len(genre) <= maxGenreBytes && strings.TrimSpace(genre) != ""
}

// parseCachedTagGenres reads the genres out of books.cached_tags. ok is true
// only when at least one readable, non-blank genre was extracted; ok is false
// when the value carries no genres or cannot be read (absent, JSON null, an
// empty Genre array [] or empty Genre bucket, a whole-column object without a
// Genre key, whitespace-only tags, undecodable JSON, or a wrongly typed
// bucket). The caller then marks genres unknown, so a rebind or refresh keeps
// the genres the book has instead of emptying them (#3104, #4692).
//
// Two shapes decode. cached_tags(path: "Genre") returns the bucket itself, a
// list of tag objects ({"tag": "Science Fiction", "count": 420, ...}) or of
// plain strings. The whole column is an object keyed by category (Genre, Mood,
// Tag, Group, Content Warning); from that only Genre is read, falling back to
// a lowercase genre key only when Genre is absent. Either may arrive JSON
// encoded inside a string.
//
// Genres stay in Hardcover's raw array order without re-sorting by count,
// deduplicated case insensitively with the first spelling winning. That
// matches Typesense's doc.genres list, which mirrors Hardcover's raw Genre
// array verbatim (#4692). Hardcover caps cached_tags["Genre"] at 10 itself;
// boundGenres is only a sanity limit well above that. A bucket whose every
// genre is skipped by that limit counts as unreadable, like a blank one.
func parseCachedTagGenres(raw json.RawMessage) ([]string, bool) {
	raw = json.RawMessage(bytes.TrimSpace(normalizeRawSearchResults(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	switch raw[0] {
	case '[':
		return parseCachedTagGenreBucket(raw)
	case '{':
		var buckets map[string]json.RawMessage
		if err := json.Unmarshal(raw, &buckets); err != nil {
			return nil, false
		}
		bucket, found := buckets["Genre"]
		if !found {
			bucket, found = buckets["genre"]
		}
		if !found {
			// A whole column with other categories but no Genre key
			// ({"Mood": [...]}) is unknown, not "no genres", on purpose: it
			// used to clear genres on re-bind, and like an empty Genre list
			// it now never does (#4692).
			return nil, false
		}
		return parseCachedTagGenreBucket(bucket)
	default:
		return nil, false
	}
}

// parseCachedTagGenreBucket reads one Genre bucket: a list of tag objects or
// strings, or a single string. Returns (nil, false) when no non-blank genre
// can be extracted.
func parseCachedTagGenreBucket(raw json.RawMessage) ([]string, bool) {
	raw = bytes.TrimSpace(raw)
	var single string
	if isJSONString(raw) && json.Unmarshal(raw, &single) == nil {
		genres := genreList(single)
		return genres, len(genres) > 0
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return nil, false
	}
	names := make([]string, 0, len(items))
	for _, item := range items {
		var entry struct {
			Tag *string `json:"tag"`
		}
		if err := json.Unmarshal(item, &entry); err == nil && entry.Tag != nil {
			names = append(names, *entry.Tag)
			continue
		}
		var plain string
		if isJSONString(item) && json.Unmarshal(item, &plain) == nil {
			names = append(names, plain)
		}
	}
	genres := genreList(names)
	return genres, len(genres) > 0
}

// isJSONString reports whether raw is a JSON string token. json.Unmarshal
// accepts null into a string, which would count a null entry as readable.
func isJSONString(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '"'
}
