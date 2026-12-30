package hardcover

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// The limits these tests pin, written out so a change to the constants has to
// be made here on purpose as well.
const (
	wantMaxGenres     = 25
	wantMaxGenreBytes = 100
)

// numberedGenres returns "Genre 0" to "Genre n-1".
func numberedGenres(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("Genre %d", i)
	}
	return out
}

func tagObjectsJSON(t *testing.T, names []string) string {
	t.Helper()
	type tag struct {
		Tag   string `json:"tag"`
		Count int    `json:"count"`
	}
	tags := make([]tag, len(names))
	for i, name := range names {
		tags[i] = tag{Tag: name, Count: len(names) - i}
	}
	raw, err := json.Marshal(tags)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func stringsJSON(t *testing.T, names []string) string {
	t.Helper()
	raw, err := json.Marshal(names)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// quotedJSON encodes s as a JSON string, the way Hardcover sometimes wraps a
// JSON value inside a string.
func quotedJSON(t *testing.T, s string) string {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A Genre bucket far beyond anything Hardcover lists is cut to the first 25,
// in Hardcover's order, in every shape the bucket can arrive in.
func TestParseCachedTagGenresBoundsTheCount(t *testing.T) {
	const flood = 300_000
	names := numberedGenres(flood)
	want := names[:wantMaxGenres]
	shapes := map[string]string{
		"tag objects":                tagObjectsJSON(t, names),
		"plain strings":              stringsJSON(t, names),
		"whole column":               `{"Mood":[{"tag":"dark","count":1}],"Genre":` + tagObjectsJSON(t, names) + `}`,
		"bucket encoded in a string": quotedJSON(t, stringsJSON(t, names)),
	}
	for name, raw := range shapes {
		t.Run(name, func(t *testing.T) {
			got, ok := parseCachedTagGenres(json.RawMessage(raw))
			if !ok {
				t.Fatal("ok = false, want true")
			}
			if len(got) != wantMaxGenres {
				t.Fatalf("%d genres kept from %d, want %d", len(got), flood, wantMaxGenres)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("kept %v, want the first %d in order", got, wantMaxGenres)
			}
		})
	}
}

// One oversized genre is skipped, not truncated, and does not use up a slot.
func TestParseCachedTagGenresSkipsOversizedGenres(t *testing.T) {
	huge := strings.Repeat("g", 7<<20)
	atLimit := strings.Repeat("a", wantMaxGenreBytes)
	overLimit := strings.Repeat("b", wantMaxGenreBytes+1)
	// 34 runes but 102 bytes: the limit is counted in bytes.
	multibyte := strings.Repeat("\u3042", 34)

	t.Run("7 MB tag between real ones", func(t *testing.T) {
		raw := tagObjectsJSON(t, []string{"Fantasy", huge, "Adventure"})
		got, ok := parseCachedTagGenres(json.RawMessage(raw))
		if want := []string{"Fantasy", "Adventure"}; !ok || !slices.Equal(got, want) {
			t.Fatalf("got %d genres, ok %v; want %v", len(got), ok, want)
		}
	})
	t.Run("the byte limit is inclusive", func(t *testing.T) {
		raw := stringsJSON(t, []string{overLimit, atLimit, multibyte, "Epic"})
		got, ok := parseCachedTagGenres(json.RawMessage(raw))
		if want := []string{atLimit, "Epic"}; !ok || !slices.Equal(got, want) {
			t.Fatalf("got %q, ok %v; want %q", got, ok, want)
		}
	})
	t.Run("skipped genres do not count towards the limit", func(t *testing.T) {
		names := []string{overLimit, "  ", ""}
		names = append(names, numberedGenres(40)...)
		got, ok := parseCachedTagGenres(json.RawMessage(stringsJSON(t, names)))
		if want := numberedGenres(wantMaxGenres); !ok || !slices.Equal(got, want) {
			t.Fatalf("got %q, ok %v; want %q", got, ok, want)
		}
	})
	t.Run("a bucket of nothing but oversized genres is unknown", func(t *testing.T) {
		raw := tagObjectsJSON(t, []string{huge})
		got, ok := parseCachedTagGenres(json.RawMessage(raw))
		if ok || len(got) != 0 {
			t.Fatalf("got %d genres, ok %v; want none and ok false", len(got), ok)
		}
		b := (&Client{}).toBook(hcBook{ID: 1, Title: "Flooded", Slug: "flooded", CachedTags: json.RawMessage(raw)})
		if len(b.Genres) != 0 || !slices.Contains(b.UnknownFields, models.BookFieldGenres) {
			t.Fatalf("Genres = %d entries, UnknownFields = %v; want no genres and genres unknown", len(b.Genres), b.UnknownFields)
		}
	})
}

// The bound never bites for what Hardcover really sends: 10 genres pass
// through unchanged, and so does anything up to the limit.
func TestGenreBoundLeavesRealResponsesAlone(t *testing.T) {
	hobbit := []string{
		"Fantasy", "Classics", "Adventure", "Young Adult", "Literary Fiction",
		"Epic", "Science Fiction", "High Fantasy", "General", "Action & Adventure",
	}
	got, ok := parseCachedTagGenres(json.RawMessage(liveHobbitCachedTagsJSON))
	if !ok || !slices.Equal(got, hobbit) {
		t.Fatalf("GraphQL: got %v, ok %v; want %v", got, ok, hobbit)
	}
	var doc hcBookSearchDocument
	if err := json.Unmarshal([]byte(liveHobbitSearchDocJSON), &doc); err != nil {
		t.Fatal(err)
	}
	hb, ok := bookSearchDocumentToBook(doc)
	if !ok || !slices.Equal(hb.Genres, hobbit) {
		t.Fatalf("search: got %v, ok %v; want %v", hb.Genres, ok, hobbit)
	}
	if b := (&Client{}).toBook(hb); !slices.Equal(b.Genres, hobbit) {
		t.Fatalf("search toBook: got %v, want %v", b.Genres, hobbit)
	}

	exactly := numberedGenres(wantMaxGenres)
	got, ok = parseCachedTagGenres(json.RawMessage(stringsJSON(t, exactly)))
	if !ok || !slices.Equal(got, exactly) {
		t.Fatalf("%d genres: got %v, ok %v; want all kept", wantMaxGenres, got, ok)
	}
}

// #4708: an empty or missing Genre list still counts as unknown, not as "this
// book has no genres".
func TestGenreBoundKeepsEmptyAndMissingGenreListsUnknown(t *testing.T) {
	for _, raw := range []string{
		``, `null`, `[]`, `{"Genre":[]}`, `{"Mood":[{"tag":"dark","count":1}]}`,
		`[{"tag":"   "}]`, `["", "  "]`, liveDuneSagaCollectionWholeTagsJSON,
	} {
		if got, ok := parseCachedTagGenres(json.RawMessage(raw)); ok || len(got) != 0 {
			t.Errorf("parseCachedTagGenres(%s) = %v, %v; want none and ok false", raw, got, ok)
		}
		b := (&Client{}).toBook(hcBook{ID: 1, Title: "Untagged", Slug: "untagged", CachedTags: json.RawMessage(raw)})
		if len(b.Genres) != 0 || !slices.Contains(b.UnknownFields, models.BookFieldGenres) {
			t.Errorf("toBook(%s): Genres = %v, UnknownFields = %v; want genres unknown", raw, b.Genres, b.UnknownFields)
		}
	}
}

// The search path never had a cap. It gets the same bound as the GraphQL one.
func TestSearchDocumentGenresAreBounded(t *testing.T) {
	const flood = 300_000
	huge := strings.Repeat("g", 7<<20)
	names := append([]string{huge, " "}, numberedGenres(flood)...)
	want := numberedGenres(wantMaxGenres)

	asAny := make([]any, len(names))
	for i, name := range names {
		asAny[i] = name
	}
	shapes := map[string]any{
		"decoded list":             asAny,
		"list encoded in a string": stringsJSON(t, names),
	}
	for name, genres := range shapes {
		t.Run(name, func(t *testing.T) {
			hb, ok := bookSearchDocumentToBook(hcBookSearchDocument{ID: 5, Title: "Dune", Slug: "dune", Genres: genres})
			if !ok {
				t.Fatal("search document rejected")
			}
			if !slices.Equal(hb.Genres, want) {
				t.Fatalf("%d genres kept, want the first %d usable ones in order", len(hb.Genres), wantMaxGenres)
			}
			b := (&Client{}).toBook(hb)
			if !slices.Equal(b.Genres, want) {
				t.Fatalf("toBook kept %d genres, want %d", len(b.Genres), wantMaxGenres)
			}
			if slices.Contains(b.UnknownFields, models.BookFieldGenres) {
				t.Fatalf("UnknownFields = %v, search books must not mark genres unknown", b.UnknownFields)
			}
		})
	}
}

// A genres list decoded straight onto the book (not through either parser) is
// bounded where the book is converted.
func TestToBookBoundsGenresSetDirectly(t *testing.T) {
	names := append([]string{strings.Repeat("g", wantMaxGenreBytes+1)}, numberedGenres(1000)...)
	b := (&Client{}).toBook(hcBook{ID: 7, Title: "Direct", Slug: "direct", Genres: names})
	if want := numberedGenres(wantMaxGenres); !slices.Equal(b.Genres, want) {
		t.Fatalf("%d genres kept, want the first %d usable ones in order", len(b.Genres), wantMaxGenres)
	}
}
