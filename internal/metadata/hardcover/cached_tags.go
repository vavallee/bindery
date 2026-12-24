package hardcover

import (
	"bytes"
	"encoding/json"
	"sort"
)

// maxCachedTagGenres matches the Typesense search document, whose genres
// field Hardcover documents as "Top 5 genres". Search and the GraphQL book
// queries then give a book the same list, so a refresh that goes through one
// path does not undo one that went through the other.
const maxCachedTagGenres = 5

// parseCachedTagGenres reads the genres out of books.cached_tags. ok is false
// when the value says nothing about the book's genres: absent, JSON null,
// undecodable, a Genre bucket that is null or of the wrong type, or a list in
// which no entry is readable. The caller then marks genres unknown, so a
// rebind or refresh keeps the genres the book has instead of emptying them on
// a parse failure (#3104). ok is true with no genres for an empty list, or for
// a keyed object without a Genre key that carries another known category
// (Mood, Tag, Group, Content Warning), which proves it is the whole column:
// that is a real "no genres". Any other object ({}, {"Fantasy": 12},
// {"tag": "X"}) is not ok: under the path selection the value is the bucket
// itself, so an object there means the bucket changed type.
//
// Two shapes decode. cached_tags(path: "Genre") returns the bucket itself, a
// list of tag objects ({"tag": "Science Fiction", "count": 420, ...}) or of
// plain strings. The whole column is an object keyed by category (Genre, Mood,
// Tag, Group, Content Warning); from that only Genre is read, falling back to
// a lowercase genre key when Genre is absent. Either may arrive JSON encoded
// inside a string.
//
// Genres come highest count first when every entry carries a count, in
// Hardcover's list order otherwise, deduplicated case insensitively (the first
// spelling wins) and capped at maxCachedTagGenres.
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
			return nil, isWholeCachedTagsColumn(buckets)
		}
		return parseCachedTagGenreBucket(bucket)
	default:
		return nil, false
	}
}

// otherCachedTagCategories are the non genre buckets of the whole cached_tags
// column. One of them being present is what tells the whole column without a
// Genre key apart from a bucket that changed type.
var otherCachedTagCategories = []string{"Mood", "Tag", "Group", "Content Warning"}

func isWholeCachedTagsColumn(buckets map[string]json.RawMessage) bool {
	for _, k := range otherCachedTagCategories {
		if _, ok := buckets[k]; ok {
			return true
		}
	}
	return false
}

// parseCachedTagGenreBucket reads one Genre bucket: a list of tag objects or
// strings, or a single string.
func parseCachedTagGenreBucket(raw json.RawMessage) ([]string, bool) {
	raw = bytes.TrimSpace(raw)
	var single string
	if isJSONString(raw) && json.Unmarshal(raw, &single) == nil {
		return searchStringList(single, nil), true
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return nil, false
	}
	type tag struct {
		name     string
		count    float64
		hasCount bool
	}
	tags := make([]tag, 0, len(items))
	for _, item := range items {
		var entry struct {
			Tag   *string         `json:"tag"`
			Count json.RawMessage `json:"count"`
		}
		if err := json.Unmarshal(item, &entry); err == nil && entry.Tag != nil {
			t := tag{name: *entry.Tag}
			// A count that is not a number leaves the list in Hardcover's order.
			// "count": null decodes without error and counts as 0, so that tag
			// sorts after every counted one, which is harmless.
			t.hasCount = json.Unmarshal(entry.Count, &t.count) == nil
			tags = append(tags, t)
			continue
		}
		var plain string
		if isJSONString(item) && json.Unmarshal(item, &plain) == nil {
			tags = append(tags, tag{name: plain})
		}
	}
	if len(items) > 0 && len(tags) == 0 {
		return nil, false
	}
	allCounted := len(tags) > 0
	for _, t := range tags {
		allCounted = allCounted && t.hasCount
	}
	if allCounted {
		sort.SliceStable(tags, func(i, j int) bool { return tags[i].count > tags[j].count })
	}
	names := make([]string, 0, len(tags))
	for _, t := range tags {
		names = append(names, t.name)
	}
	genres := searchStringList(names, nil)
	if len(genres) > maxCachedTagGenres {
		genres = genres[:maxCachedTagGenres]
	}
	return genres, true
}

// isJSONString reports whether raw is a JSON string token. json.Unmarshal
// accepts null into a string, which would count a null entry as readable.
func isJSONString(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '"'
}
