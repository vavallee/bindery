package hardcover

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func TestParseCachedTagGenres(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		want   []string
		wantOK bool
	}{
		{
			name:   "canonical multi-category map keeps only Genre",
			raw:    testCachedTagsJSON,
			want:   []string{"Science Fiction", "Classics"},
			wantOK: true,
		},
		{
			name:   "path selection shape: a bare array of tag objects",
			raw:    `[{"tag":"Fantasy","count":9},{"tag":"Adventure","count":4}]`,
			want:   []string{"Fantasy", "Adventure"},
			wantOK: true,
		},
		{
			name:   "path selection shape: a bare array of strings",
			raw:    `["Horror","Gothic"]`,
			want:   []string{"Horror", "Gothic"},
			wantOK: true,
		},
		{
			name: "live fixture: The Martian keeps all 8 genres in raw non-monotonic count order",
			raw:  liveMartianCachedTagsJSON,
			want: []string{
				"Science Fiction",
				"Adventure",
				"Space",
				"Hard Science Fiction",
				"Action & Adventure",
				"Thriller",
				"Suspense",
				"Audiobook",
			},
			wantOK: true,
		},
		{
			name: "live fixture: All Systems Red keeps non-monotonic count order",
			raw:  liveAllSystemsRedCachedTagsJSON,
			want: []string{
				"Science Fiction",
				"Space",
				"Fantasy",
				"Adventure",
				"Science Fiction & Fantasy",
				"Sci-fi",
				"Mystery",
				"Hard Science Fiction",
			},
			wantOK: true,
		},
		{
			name: "live fixture: The Hobbit keeps all 10 genres without capping at 5",
			raw:  liveHobbitCachedTagsJSON,
			want: []string{
				"Fantasy",
				"Classics",
				"Adventure",
				"Young Adult",
				"Literary Fiction",
				"Epic",
				"Science Fiction",
				"High Fantasy",
				"General",
				"Action & Adventure",
			},
			wantOK: true,
		},
		{
			name:   "array order kept when a tag has no count",
			raw:    `[{"tag":"Space Opera","count":5},{"tag":"Science Fiction"},{"tag":"Classics","count":50}]`,
			want:   []string{"Space Opera", "Science Fiction", "Classics"},
			wantOK: true,
		},
		{
			name:   "raw order kept regardless of counts and deduplicated case-insensitively",
			raw:    `[{"tag":"One","count":1},{"tag":"one","count":99},{"tag":"Two","count":2},{"tag":"Three","count":3},{"tag":"Four","count":4},{"tag":"Five","count":5},{"tag":"Six","count":6}]`,
			want:   []string{"One", "Two", "Three", "Four", "Five", "Six"},
			wantOK: true,
		},
		{
			name:   "lowercase genre fallback when Genre absent",
			raw:    `{"genre":[{"tag":"Fantasy"},{"tag":"Adventure"}],"Mood":[{"tag":"dark"}]}`,
			want:   []string{"Fantasy", "Adventure"},
			wantOK: true,
		},
		{
			name:   "stringified JSON object",
			raw:    `"{\"Genre\":[{\"tag\":\"Mystery\"},{\"tag\":\"Thriller\"}],\"Mood\":[{\"tag\":\"tense\"}]}"`,
			want:   []string{"Mystery", "Thriller"},
			wantOK: true,
		},
		{
			name:   "trims blanks and deduplicates case-insensitively preserving first casing",
			raw:    `{"Genre":[{"tag":"  "},{"tag":"Fantasy"},{"tag":"fantasy"},{"tag":"  Epic Fantasy  "},{"tag":"EPIC FANTASY"}]}`,
			want:   []string{"Fantasy", "Epic Fantasy"},
			wantOK: true,
		},
		{
			name:   "plain string entries supported alongside objects",
			raw:    `{"Genre":["Fantasy",{"tag":"Classics"},"fantasy",{"tag":"Horror"}]}`,
			want:   []string{"Fantasy", "Classics", "Horror"},
			wantOK: true,
		},
		{
			name:   "skips malformed items inside Genre bucket",
			raw:    `{"Genre":[null,123,true,{},{"count":5},{"tag":42},{"tag":"Fantasy"},["nested"]]}`,
			want:   []string{"Fantasy"},
			wantOK: true,
		},
		{
			name:   "a single string bucket is one genre",
			raw:    `{"Genre":"Fantasy"}`,
			want:   []string{"Fantasy"},
			wantOK: true,
		},
		// Everything below has no readable genres and marks genres unknown (#3104, #4692).
		{name: "live fixture: empty path array from Dune Saga Collection", raw: `[]`},
		{name: "live fixture: whole column with empty Genre from Dune Saga Collection", raw: liveDuneSagaCollectionWholeTagsJSON},
		{name: "live fixture: null path from Operation Haystack", raw: `null`},
		{name: "live fixture: empty whole column from Operation Haystack", raw: `{}`},
		{name: "Genre takes precedence over lowercase genre even when empty", raw: `{"Genre":[],"genre":[{"tag":"Fallback"}]}`},
		{name: "only non-genre categories", raw: `{"Mood":[{"tag":"dark"}],"Tag":[{"tag":"magic"}],"Group":[{"tag":"award"}]}`},
		{name: "whitespace-only tag array", raw: `[{"tag":"  "},{"tag":"\t"}]`},
		{name: "blank single string bucket", raw: `{"Genre":"   "}`},
		{name: "absent field", raw: ``},
		{name: "non-object JSON number", raw: `123`},
		{name: "malformed JSON", raw: `{"Genre": [`},
		{name: "plain non-JSON string", raw: `"not-json"`},
		{name: "null Genre bucket", raw: `{"Genre":null}`},
		{name: "numeric Genre bucket", raw: `{"Genre":7}`},
		{name: "object Genre bucket", raw: `{"Genre":{"tag":"Fantasy"}}`},
		{name: "array of nothing readable", raw: `[1,2]`},
		{name: "object of tag counts", raw: `{"Fantasy":12,"Horror":3}`},
		{name: "single tag object", raw: `{"tag":"X","count":3}`},
		{name: "Genre bucket of nothing readable", raw: `{"Genre":[{"count":3},null]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseCachedTagGenres(json.RawMessage(tc.raw))
			if ok != tc.wantOK {
				t.Fatalf("parseCachedTagGenres(%s) ok = %v, want %v", tc.raw, ok, tc.wantOK)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("parseCachedTagGenres(%s) = %#v, want %#v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestToBook_CachedTagsGenresFallback(t *testing.T) {
	c := &Client{}

	t.Run("explicit search Genres take precedence over CachedTags", func(t *testing.T) {
		got := c.toBook(hcBook{
			ID:         1,
			Title:      "Search Hit",
			Slug:       "search-hit",
			Genres:     []string{"Search Genre"},
			CachedTags: json.RawMessage(testCachedTagsJSON),
		})
		if !slices.Equal(got.Genres, []string{"Search Genre"}) {
			t.Fatalf("Genres = %v, want [Search Genre]", got.Genres)
		}
	})

	t.Run("CachedTags populate Genres when Genres is empty", func(t *testing.T) {
		got := c.toBook(hcBook{
			ID:         2,
			Title:      "Dune",
			Slug:       "dune",
			CachedTags: json.RawMessage(testCachedTagsJSON),
		})
		want := []string{"Science Fiction", "Classics"}
		if !slices.Equal(got.Genres, want) {
			t.Fatalf("Genres = %v, want %v", got.Genres, want)
		}
	})

	t.Run("empty Genres and empty CachedTags keep non-nil empty slice and mark genres unknown", func(t *testing.T) {
		got := c.toBook(hcBook{
			ID:         3,
			Title:      "Untagged",
			Slug:       "untagged",
			CachedTags: json.RawMessage(`[]`),
		})
		if got.Genres == nil || len(got.Genres) != 0 {
			t.Fatalf("Genres = %#v, want non-nil empty []string{}", got.Genres)
		}
		if !slices.Contains(got.UnknownFields, models.BookFieldGenres) {
			t.Fatalf("UnknownFields = %v, want %q present for empty cached_tags", got.UnknownFields, models.BookFieldGenres)
		}
	})
}

// Live Hardcover responses captured from https://api.hardcover.app/v1/graphql
// on public catalog books (#4692). Typesense doc.genres mirrors the raw
// cached_tags(path: "Genre") array verbatim, including non-monotonic counts
// (The Martian, All Systems Red) and all 10 entries (The Hobbit).
const liveMartianCachedTagsJSON = `[{"tag":"Science Fiction","count":32,"tagSlug":"science-fiction","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Adventure","count":11,"tagSlug":"adventure","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Space","count":9,"tagSlug":"space","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Hard Science Fiction","count":7,"tagSlug":"hard-science-fiction-c7a768a4-925e-4396-a0f3-dc1918f4cfc9","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Action & Adventure","count":6,"tagSlug":"action-adventure-885c1c28-c861-4e79-906d-e3ce299758ca","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Thriller","count":7,"tagSlug":"thriller","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Suspense","count":3,"tagSlug":"suspense","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Audiobook","count":4,"tagSlug":"audiobook-28d9b978-31e9-43d5-a61a-499c03237945","category":"Genre","categorySlug":"genre","spoilerRatio":0.0}]`

const liveMartianSearchDocJSON = `{"id":"292354","title":"The Martian","slug":"the-martian","release_year":2011,"rating":4.447173375962796,"ratings_count":6881,"genres":["Science Fiction","Adventure","Space","Hard Science Fiction","Action & Adventure","Thriller","Suspense","Audiobook"],"author_names":["Andy Weir"]}`

const liveAllSystemsRedCachedTagsJSON = `[{"tag":"Science Fiction","count":42,"tagSlug":"science-fiction","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Space","count":9,"tagSlug":"space","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Fantasy","count":9,"tagSlug":"fantasy","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Adventure","count":7,"tagSlug":"adventure","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Science Fiction & Fantasy","count":11,"tagSlug":"science-fiction-fantasy-4c14c349-8d52-4893-aaf0-34f7e33bf275","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Sci-fi","count":5,"tagSlug":"sci-fi","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Mystery","count":5,"tagSlug":"mystery","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Hard Science Fiction","count":4,"tagSlug":"hard-science-fiction-c7a768a4-925e-4396-a0f3-dc1918f4cfc9","category":"Genre","categorySlug":"genre","spoilerRatio":0.0}]`

const liveAllSystemsRedSearchDocJSON = `{"id":"427971","title":"All Systems Red","slug":"all-systems-red","release_year":2017,"rating":4.069247877072382,"ratings_count":4946,"genres":["Science Fiction","Space","Fantasy","Adventure","Science Fiction & Fantasy","Sci-fi","Mystery","Hard Science Fiction"],"author_names":["Martha Wells"]}`

const liveHobbitCachedTagsJSON = `[{"tag":"Fantasy","count":60,"tagSlug":"fantasy","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Classics","count":27,"tagSlug":"classics","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Adventure","count":13,"tagSlug":"adventure","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Young Adult","count":9,"tagSlug":"young-adult","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Literary Fiction","count":5,"tagSlug":"literary-fiction","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Epic","count":5,"tagSlug":"epic-cb4665c5-e348-4bed-8498-0954580449b2","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Science Fiction","count":5,"tagSlug":"science-fiction","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"High Fantasy","count":4,"tagSlug":"high-fantasy-dfcd50f5-2789-45fc-9ee3-3e4354620e62","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"General","count":4,"tagSlug":"general","category":"Genre","categorySlug":"genre","spoilerRatio":0.0},{"tag":"Action & Adventure","count":4,"tagSlug":"action-adventure-885c1c28-c861-4e79-906d-e3ce299758ca","category":"Genre","categorySlug":"genre","spoilerRatio":0.0}]`

const liveHobbitSearchDocJSON = `{"id":"2459845","title":"The Hobbit, or There and Back Again","slug":"the-hobbit","release_year":1937,"rating":4.316088516746412,"ratings_count":8360,"genres":["Fantasy","Classics","Adventure","Young Adult","Literary Fiction","Epic","Science Fiction","High Fantasy","General","Action & Adventure"],"author_names":["J.R.R. Tolkien"]}`

const liveDuneSagaCollectionWholeTagsJSON = `{"Tag":[{"tag":"have phone","count":1,"tagSlug":"have-phone","category":"Tag","categorySlug":"tag","spoilerRatio":0.0},{"tag":"have pc","count":1,"tagSlug":"have-pc","category":"Tag","categorySlug":"tag","spoilerRatio":0.0},{"tag":"Literature & general reading","count":1,"tagSlug":"literature-and-general-reading","category":"Tag","categorySlug":"tag","spoilerRatio":0.0}],"Mood":[],"Genre":[],"Group":[],"Content Warning":[]}`

func TestSearchBooksAndGetBook_GenresMatchLiveFixtures(t *testing.T) {
	tests := []struct {
		name         string
		query        string
		foreignID    string
		searchDoc    string
		getBookEntry string
	}{
		{
			name:         "The Martian (8 genres, non-monotonic counts)",
			query:        "The Martian",
			foreignID:    "hc:the-martian",
			searchDoc:    liveMartianSearchDocJSON,
			getBookEntry: `{"id":292354,"title":"The Martian","slug":"the-martian","release_date":"2011-09-27","release_year":2011,"ratings_count":6881,"rating":4.447173375962796,"cached_tags":` + liveMartianCachedTagsJSON + `,"contributions":[{"contribution":"Author","author":{"id":123645,"name":"Andy Weir","slug":"andy-weir"}}]}`,
		},
		{
			name:         "All Systems Red (8 genres, non-monotonic counts)",
			query:        "All Systems Red",
			foreignID:    "hc:all-systems-red",
			searchDoc:    liveAllSystemsRedSearchDocJSON,
			getBookEntry: `{"id":427971,"title":"All Systems Red","slug":"all-systems-red","release_date":"2017-01-01","release_year":2017,"ratings_count":4946,"rating":4.069247877072382,"cached_tags":` + liveAllSystemsRedCachedTagsJSON + `,"contributions":[{"contribution":"Author","author":{"id":168073,"name":"Martha Wells","slug":"martha-wells"}}]}`,
		},
		{
			name:         "The Hobbit (10 genres, uncapped parity with Typesense)",
			query:        "The Hobbit",
			foreignID:    "hc:the-hobbit",
			searchDoc:    liveHobbitSearchDocJSON,
			getBookEntry: `{"id":2459845,"title":"The Hobbit, or There and Back Again","slug":"the-hobbit","release_date":"1937-09-21","release_year":1937,"ratings_count":8360,"rating":4.316088516746412,"cached_tags":` + liveHobbitCachedTagsJSON + `,"contributions":[{"contribution":"Author","author":{"id":132049,"name":"J.R.R. Tolkien","slug":"jrr-tolkien"}}]}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			searchClient := newMockClient(func(*http.Request) (*http.Response, error) {
				resp := `{"data":{"search":{"results":{"hits":[{"document":` + tc.searchDoc + `}]}}}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(resp)),
					Header:     make(http.Header),
				}, nil
			}).WithToken("hc-token")

			searchBooks, err := searchClient.SearchBooks(context.Background(), tc.query)
			if err != nil {
				t.Fatalf("SearchBooks: %v", err)
			}
			if len(searchBooks) != 1 {
				t.Fatalf("len(searchBooks) = %d, want 1", len(searchBooks))
			}

			getClient := newMockClient(func(*http.Request) (*http.Response, error) {
				resp := `{"data":{"books":[` + tc.getBookEntry + `]}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(resp)),
					Header:     make(http.Header),
				}, nil
			}).WithToken("hc-token")

			gotBook, err := getClient.GetBook(context.Background(), tc.foreignID)
			if err != nil {
				t.Fatalf("GetBook: %v", err)
			}
			if gotBook == nil {
				t.Fatal("GetBook returned nil")
			}
			if !slices.Equal(gotBook.Genres, searchBooks[0].Genres) {
				t.Fatalf("GetBook Genres = %v, want exact match with SearchBooks Genres = %v", gotBook.Genres, searchBooks[0].Genres)
			}
			if slices.Contains(gotBook.UnknownFields, models.BookFieldGenres) {
				t.Fatalf("UnknownFields = %v, must not contain %q when genres are populated", gotBook.UnknownFields, models.BookFieldGenres)
			}
		})
	}
}

const testCachedTagsJSON = `{
	"Genre": [
		{"tag": "Science Fiction", "tagSlug": "science-fiction", "category": "Genre", "categorySlug": "genre", "count": 420},
		{"tag": "  Classics ", "tagSlug": "classics", "category": "Genre", "categorySlug": "genre", "count": 210},
		{"tag": "science fiction", "tagSlug": "science-fiction-dup", "category": "Genre", "categorySlug": "genre", "count": 10}
	],
	"Mood": [
		{"tag": "adventurous", "tagSlug": "adventurous", "category": "Mood", "categorySlug": "mood", "count": 90}
	],
	"Tag": [
		{"tag": "desert planet", "tagSlug": "desert-planet", "category": "Tag", "categorySlug": "tag", "count": 50}
	],
	"Group": [
		{"tag": "hugo winner", "tagSlug": "hugo-winner", "category": "Group", "categorySlug": "group", "count": 30}
	],
	"Content Warning": [
		{"tag": "Violence", "tagSlug": "violence", "category": "Content Warning", "categorySlug": "content-warning", "count": 12}
	]
}`

const cachedTagsBookJSON = `{
	"id": 101,
	"title": "Dune",
	"slug": "dune",
	"description": "Desert epic",
	"release_date": "1965-08-01",
	"release_year": 1965,
	"rating": 4.5,
	"ratings_count": 1000,
	"cached_tags": ` + testCachedTagsJSON + `,
	"contributions": [
		{"contribution": null, "author": {"id": 1, "name": "Frank Herbert", "slug": "frank-herbert"}}
	]
}`

const untaggedBookJSON = `{
	"id": 102,
	"title": "Untagged Book",
	"slug": "untagged-book",
	"description": "No tags yet",
	"release_year": 2024,
	"cached_tags": [],
	"contributions": [
		{"contribution": null, "author": {"id": 1, "name": "Frank Herbert", "slug": "frank-herbert"}}
	]
}`

func requireSelectsCachedTags(t *testing.T, query string) {
	t.Helper()
	if !strings.Contains(query, cachedTagsGenreSelection) || strings.Count(query, "cached_tags") != 1 {
		t.Fatalf("query does not select exactly %s: %s", cachedTagsGenreSelection, query)
	}
	if slices.Contains(strings.Fields(query), "genres") {
		t.Fatalf("query must not select non-existent books.genres field: %s", query)
	}
}

func TestBookQueriesSelectCachedTags(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client) error
	}{
		{"author works", func(c *Client) error {
			_, err := c.GetAuthorWorksByName(context.Background(), "Frank Herbert")
			return err
		}},
		{"book by slug", func(c *Client) error {
			_, err := c.GetBook(context.Background(), "hc:dune")
			return err
		}},
		{"book by numeric id fallback", func(c *Client) error {
			_, err := c.GetBook(context.Background(), "hc:12345")
			return err
		}},
		{"book by isbn", func(c *Client) error {
			_, err := c.GetBookByISBN(context.Background(), "9780441172719")
			return err
		}},
		{"wishlist", func(c *Client) error {
			_, err := c.GetUserWishlist(context.Background(), 10)
			return err
		}},
		{"list books", func(c *Client) error {
			_, err := c.GetListBooks(context.Background(), 42)
			return err
		}},
		{"shelf books", func(c *Client) error {
			_, err := c.GetListBooks(context.Background(), -1)
			return err
		}},
		{"series catalog", func(c *Client) error {
			_, err := c.GetSeriesCatalog(context.Background(), "hc-series:123")
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotQueries []string
			c := newMockClient(func(r *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				var req gqlRequest
				if err := json.Unmarshal(body, &req); err != nil {
					t.Errorf("request body is not valid JSON: %v", err)
				}
				gotQueries = append(gotQueries, req.Query)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"data":{}}`)),
					Header:     make(http.Header),
				}, nil
			}).WithToken("hc-token")
			if err := tc.call(c); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if len(gotQueries) == 0 {
				t.Fatalf("%s: expected at least one GraphQL query", tc.name)
			}
			if tc.name == "book by numeric id fallback" && len(gotQueries) < 2 {
				t.Fatalf("expected both slug and numeric ID fallback queries, got %d", len(gotQueries))
			}
			for i, q := range gotQueries {
				requireSelectsCachedTags(t, q)
				_ = i
			}
		})
	}
}

func TestHardcoverQueries_PopulateGenresFromCachedTags(t *testing.T) {
	want := []string{"Science Fiction", "Classics"}

	t.Run("GetBook by slug", func(t *testing.T) {
		var gotQuery string
		c := newQueryCapturingClient(t, `{"data":{"books":[`+cachedTagsBookJSON+`]}}`, &gotQuery)
		book, err := c.GetBook(context.Background(), "hc:dune")
		if err != nil {
			t.Fatalf("GetBook: %v", err)
		}
		if book == nil {
			t.Fatal("GetBook returned nil")
		}
		requireSelectsCachedTags(t, gotQuery)
		if !slices.Equal(book.Genres, want) {
			t.Fatalf("GetBook Genres = %v, want %v", book.Genres, want)
		}
	})

	t.Run("GetBook by numeric ID fallback", func(t *testing.T) {
		calls := 0
		c := newMockClient(func(r *http.Request) (*http.Response, error) {
			calls++
			body, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			var req gqlRequest
			if err := json.Unmarshal(body, &req); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			requireSelectsCachedTags(t, req.Query)
			resp := `{"data":{"books":[]}}`
			if calls == 2 {
				resp = `{"data":{"books":[` + cachedTagsBookJSON + `]}}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(resp)),
				Header:     make(http.Header),
			}, nil
		}).WithToken("hc-token")
		book, err := c.GetBook(context.Background(), "hc:101")
		if err != nil {
			t.Fatalf("GetBook numeric fallback: %v", err)
		}
		if book == nil {
			t.Fatal("GetBook numeric fallback returned nil")
		}
		if calls != 2 {
			t.Fatalf("expected 2 calls (slug then id), got %d", calls)
		}
		if !slices.Equal(book.Genres, want) {
			t.Fatalf("GetBook numeric fallback Genres = %v, want %v", book.Genres, want)
		}
	})

	t.Run("GetBookByISBN", func(t *testing.T) {
		var gotQuery string
		c := newQueryCapturingClient(t, `{"data":{"editions":[{"book":`+cachedTagsBookJSON+`}]}}`, &gotQuery)
		book, err := c.GetBookByISBN(context.Background(), "9780441172719")
		if err != nil {
			t.Fatalf("GetBookByISBN: %v", err)
		}
		if book == nil {
			t.Fatal("GetBookByISBN returned nil")
		}
		requireSelectsCachedTags(t, gotQuery)
		if !slices.Equal(book.Genres, want) {
			t.Fatalf("GetBookByISBN Genres = %v, want %v", book.Genres, want)
		}
	})

	t.Run("GetListBooks", func(t *testing.T) {
		var gotQuery string
		c := newQueryCapturingClient(t, `{"data":{"list_books":[{"book":`+cachedTagsBookJSON+`},{"book":`+untaggedBookJSON+`}]}}`, &gotQuery)
		books, err := c.GetListBooks(context.Background(), 42)
		if err != nil {
			t.Fatalf("GetListBooks: %v", err)
		}
		requireSelectsCachedTags(t, gotQuery)
		if len(books) != 2 {
			t.Fatalf("len(books) = %d, want 2", len(books))
		}
		if !slices.Equal(books[0].Genres, want) {
			t.Fatalf("books[0].Genres = %v, want %v", books[0].Genres, want)
		}
		if books[1].Genres == nil || len(books[1].Genres) != 0 {
			t.Fatalf("books[1].Genres = %#v, want empty non-nil slice", books[1].Genres)
		}
	})

	t.Run("GetListBooks built-in shelf", func(t *testing.T) {
		var gotQuery string
		c := newQueryCapturingClient(t, `{"data":{"me":[{"user_books":[{"book":`+cachedTagsBookJSON+`}]}]}}`, &gotQuery)
		books, err := c.GetListBooks(context.Background(), -1)
		if err != nil {
			t.Fatalf("GetListBooks(-1): %v", err)
		}
		requireSelectsCachedTags(t, gotQuery)
		if len(books) != 1 || !slices.Equal(books[0].Genres, want) {
			t.Fatalf("shelf Genres = %+v, want %v", books, want)
		}
	})

	t.Run("GetUserWishlist", func(t *testing.T) {
		var gotQuery string
		c := newQueryCapturingClient(t, `{"data":{"me":[{"user_books":[{"book":`+cachedTagsBookJSON+`},{"book":`+untaggedBookJSON+`}]}]}}`, &gotQuery)
		cands, err := c.GetUserWishlist(context.Background(), 10)
		if err != nil {
			t.Fatalf("GetUserWishlist: %v", err)
		}
		requireSelectsCachedTags(t, gotQuery)
		if len(cands) != 2 {
			t.Fatalf("len(cands) = %d, want 2", len(cands))
		}
		if !slices.Equal(cands[0].Genres, want) {
			t.Fatalf("cands[0].Genres = %v, want %v", cands[0].Genres, want)
		}
		if cands[1].Genres == nil || len(cands[1].Genres) != 0 {
			t.Fatalf("cands[1].Genres = %#v, want empty non-nil slice", cands[1].Genres)
		}
	})

	t.Run("GetSeriesCatalog", func(t *testing.T) {
		var gotQuery string
		resp := `{"data":{"series_by_pk":{"id":123,"name":"Dune","slug":"dune","book_series":[{"position":1,"book":` + cachedTagsBookJSON + `}]}}}`
		c := newQueryCapturingClient(t, resp, &gotQuery)
		cat, err := c.GetSeriesCatalog(context.Background(), "hc-series:123")
		if err != nil {
			t.Fatalf("GetSeriesCatalog: %v", err)
		}
		requireSelectsCachedTags(t, gotQuery)
		if cat == nil || len(cat.Books) != 1 {
			t.Fatalf("unexpected series catalog: %+v", cat)
		}
		if !slices.Equal(cat.Books[0].Book.Genres, want) {
			t.Fatalf("series book Genres = %v, want %v", cat.Books[0].Book.Genres, want)
		}
	})
}

func TestGetBook_EmptyCachedTagsMarksGenresAndLanguageUnknown(t *testing.T) {
	tests := []struct {
		name string
		slug string
		body string
	}{
		{
			name: "live fixture: empty path array from Dune Saga Collection",
			slug: "hc:frank-herberts-dune-saga-collection-books-1-6",
			body: `{"data":{"books":[{"id":2730090,"title":"Frank Herbert's Dune Saga Collection: Books 1 - 6","slug":"frank-herberts-dune-saga-collection-books-1-6","cached_tags":[],"contributions":[{"contribution":"Author","author":{"id":171873,"name":"Frank Herbert","slug":"frank-herbert"}}]}]}}`,
		},
		{
			name: "live fixture: null path from Operation Haystack",
			slug: "hc:operation-haystack",
			body: `{"data":{"books":[{"id":468733,"title":"Operation Haystack","slug":"operation-haystack","release_date":"1959-03-11","release_year":1959,"cached_tags":null,"contributions":[{"contribution":"Author","author":{"id":171873,"name":"Frank Herbert","slug":"frank-herbert"}}]}]}}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newMockClient(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(tc.body)),
					Header:     make(http.Header),
				}, nil
			}).WithToken("hc-token")

			upstream, err := c.GetBook(context.Background(), tc.slug)
			if err != nil {
				t.Fatalf("GetBook: %v", err)
			}
			if upstream == nil {
				t.Fatal("GetBook returned nil")
			}
			if !slices.Contains(upstream.UnknownFields, models.BookFieldLanguage) {
				t.Fatalf("UnknownFields = %v, want %q present", upstream.UnknownFields, models.BookFieldLanguage)
			}
			if !slices.Contains(upstream.UnknownFields, models.BookFieldGenres) {
				t.Fatalf("UnknownFields = %v, want %q present when Hardcover has no genres (#4692)", upstream.UnknownFields, models.BookFieldGenres)
			}

			unlocked := models.Book{
				Genres:   []string{"Stale Genre"},
				Language: "eng",
			}
			cleared := unlocked.ClearProviderFieldsMissingFrom(upstream, nil)
			if slices.Contains(cleared, models.BookFieldGenres) || !slices.Equal(unlocked.Genres, []string{"Stale Genre"}) {
				t.Fatalf("unlocked genres must survive empty Hardcover genres: cleared=%v genres=%v", cleared, unlocked.Genres)
			}
			if unlocked.Language != "eng" {
				t.Fatalf("language should stay preserved because it is unknown: got %q", unlocked.Language)
			}

			locked := models.Book{
				Genres:   []string{"User Genre"},
				Language: "eng",
			}
			lockedCleared := locked.ClearProviderFieldsMissingFrom(upstream, []string{models.BookFieldGenres})
			if slices.Contains(lockedCleared, models.BookFieldGenres) || !slices.Equal(locked.Genres, []string{"User Genre"}) {
				t.Fatalf("locked genres must survive empty cached_tags: cleared=%v genres=%v", lockedCleared, locked.Genres)
			}
		})
	}
}
