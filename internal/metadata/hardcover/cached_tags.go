package hardcover

import (
	"bytes"
	"encoding/json"
)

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
// Genres stay in Hardcover's raw array order without re-sorting by count or
// applying an extra cap (Hardcover caps cached_tags["Genre"] at 10 itself),
// deduplicated case insensitively with the first spelling winning. That
// matches Typesense's doc.genres list, which mirrors Hardcover's raw Genre
// array verbatim (#4692).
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
		genres := searchStringList(single, nil)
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
	genres := searchStringList(names, nil)
	return genres, len(genres) > 0
}

// isJSONString reports whether raw is a JSON string token. json.Unmarshal
// accepts null into a string, which would count a null entry as readable.
func isJSONString(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '"'
}
