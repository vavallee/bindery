package hardcover

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// tagsClock is a settable clock for the cached_tags skip window.
type tagsClock struct {
	mu  sync.Mutex
	now time.Time
}

func (f *tagsClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *tagsClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// testGate returns a gate on a fake clock that counts its warnings instead of
// logging them.
func testGate() (*cachedTagsGate, *tagsClock, *atomic.Int32) {
	clock := &tagsClock{now: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
	warns := &atomic.Int32{}
	g := newCachedTagsGate(clock.Now)
	g.warn = func(string, ...any) { warns.Add(1) }
	return g, clock, warns
}

func requestQuery(t *testing.T, r *http.Request) string {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var req gqlRequest
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return req.Query
}

func okBody(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

// cachedTagsRejection is what Hasura answers when a field or an argument the
// query names does not exist on the type.
const (
	cachedTagsFieldRejection = `{"errors":[{"message":"field 'cached_tags' not found in type: 'books'","extensions":{"path":"$.selectionSet.books.selectionSet.cached_tags","code":"validation-failed"}}]}`
	cachedTagsPathRejection  = `{"errors":[{"message":"'cached_tags' has no argument named 'path'","extensions":{"path":"$.selectionSet.books.selectionSet.cached_tags.args.path","code":"validation-failed"}}]}`
	// Names the field only in the error path, not in the message.
	cachedTagsPathOnlyRejection = `{"errors":[{"message":"unexpected argument","extensions":{"path":"$.selectionSet.books.selectionSet.cached_tags","code":"validation-failed"}}]}`
	plainBookResponse           = `{"data":{"books":[{"id":7,"title":"Dune","slug":"dune","contributions":[]}]}}`
)

func TestCachedTagsGenreSelectionIsThePathForm(t *testing.T) {
	if cachedTagsGenreSelection != `cached_tags(path: "Genre")` {
		t.Fatalf("cachedTagsGenreSelection = %q", cachedTagsGenreSelection)
	}
}

// A Hardcover schema change on cached_tags must cost genres, not the lookup:
// the query is retried once without the field, and the field is left out for
// 24 hours so later calls do not repeat the failure.
func TestCachedTagsRejectionRetriesWithoutFieldAndSkipsForADay(t *testing.T) {
	for name, rejection := range map[string]string{
		"field removed":            cachedTagsFieldRejection,
		"path argument rejected":   cachedTagsPathRejection,
		"named only in error path": cachedTagsPathOnlyRejection,
	} {
		t.Run(name, func(t *testing.T) {
			gate, clock, warns := testGate()
			var queries []string
			base := newMockClient(func(r *http.Request) (*http.Response, error) {
				q := requestQuery(t, r)
				queries = append(queries, q)
				if strings.Contains(q, "cached_tags") {
					return okBody(rejection), nil
				}
				return okBody(plainBookResponse), nil
			})
			base.tagsGate = gate
			c := base.WithToken("hc-token")

			book, err := c.GetBook(context.Background(), "hc:dune")
			if err != nil {
				t.Fatalf("GetBook after a cached_tags rejection: %v", err)
			}
			if book == nil || book.Title != "Dune" {
				t.Fatalf("book = %+v, want Dune", book)
			}
			if !slices.Contains(book.UnknownFields, models.BookFieldGenres) {
				t.Fatalf("UnknownFields = %v, want genres unknown when cached_tags was dropped", book.UnknownFields)
			}
			if len(queries) != 2 || !strings.Contains(queries[0], cachedTagsGenreSelection) || strings.Contains(queries[1], "cached_tags") {
				t.Fatalf("want one query with cached_tags then one without, got %d: %q", len(queries), queries)
			}
			if got := warns.Load(); got != 1 {
				t.Fatalf("warnings = %d, want 1", got)
			}

			// Inside the window: straight to the query without the field.
			queries = nil
			clock.Advance(23 * time.Hour)
			if _, err := c.GetBook(context.Background(), "hc:dune"); err != nil {
				t.Fatalf("second GetBook: %v", err)
			}
			if len(queries) != 1 || strings.Contains(queries[0], "cached_tags") {
				t.Fatalf("within 24 h want one query without cached_tags, got %q", queries)
			}
			if got := warns.Load(); got != 1 {
				t.Fatalf("warnings = %d, want still 1 inside the window", got)
			}

			// After 24 hours the field is tried again, and a second failure
			// opens a new window with one more warning.
			queries = nil
			clock.Advance(time.Hour + time.Second)
			if _, err := c.GetBook(context.Background(), "hc:dune"); err != nil {
				t.Fatalf("third GetBook: %v", err)
			}
			if len(queries) != 2 || !strings.Contains(queries[0], cachedTagsGenreSelection) {
				t.Fatalf("after 24 h want cached_tags tried again, got %q", queries)
			}
			if got := warns.Load(); got != 2 {
				t.Fatalf("warnings = %d, want 2 after a new window", got)
			}
		})
	}
}

// Once Hardcover accepts the field again after the window, it is used.
func TestCachedTagsFieldReturnsAfterWindow(t *testing.T) {
	gate, clock, _ := testGate()
	reject := true
	base := newMockClient(func(r *http.Request) (*http.Response, error) {
		q := requestQuery(t, r)
		if strings.Contains(q, "cached_tags") {
			if reject {
				return okBody(cachedTagsFieldRejection), nil
			}
			return okBody(`{"data":{"books":[{"id":7,"title":"Dune","slug":"dune","cached_tags":[{"tag":"Science Fiction","count":3}]}]}}`), nil
		}
		return okBody(plainBookResponse), nil
	})
	base.tagsGate = gate
	c := base.WithToken("hc-token")
	if _, err := c.GetBook(context.Background(), "hc:dune"); err != nil {
		t.Fatal(err)
	}
	reject = false
	clock.Advance(24*time.Hour + time.Second)
	book, err := c.GetBook(context.Background(), "hc:dune")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(book.Genres, []string{"Science Fiction"}) || slices.Contains(book.UnknownFields, models.BookFieldGenres) {
		t.Fatalf("genres = %v unknown = %v, want Science Fiction known", book.Genres, book.UnknownFields)
	}
}

// Any other GraphQL error is not about cached_tags and fails the call as
// before, without a retry and without starting a skip window.
func TestUnrelatedGraphQLErrorIsNotRetriedWithoutCachedTags(t *testing.T) {
	gate, _, warns := testGate()
	calls := 0
	base := newMockClient(func(r *http.Request) (*http.Response, error) {
		calls++
		_ = requestQuery(t, r)
		return okBody(`{"errors":[{"message":"field 'release_year' not found in type: 'books'","extensions":{"path":"$.selectionSet.books.selectionSet.release_year","code":"validation-failed"}}]}`), nil
	})
	base.tagsGate = gate
	c := base.WithToken("hc-token")
	if _, err := c.GetBookByISBN(context.Background(), "9780441172719"); err == nil {
		t.Fatal("want the GraphQL error returned")
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (no retry)", calls)
	}
	if gate.skipping() || warns.Load() != 0 {
		t.Fatalf("an unrelated error must not open the skip window")
	}
}

// A query that never selects cached_tags is sent unchanged during the window.
func TestCachedTagsSkipLeavesOtherQueriesAlone(t *testing.T) {
	gate, _, _ := testGate()
	gate.trip(nil)
	var got string
	base := newMockClient(func(r *http.Request) (*http.Response, error) {
		got = requestQuery(t, r)
		return okBody(`{"data":{"search":{"results":{"hits":[]}}}}`), nil
	})
	base.tagsGate = gate
	if _, err := base.WithToken("hc-token").SearchBooks(context.Background(), "dune"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "search(query: $query") {
		t.Fatalf("search query altered: %s", got)
	}
}

// Every query that selects cached_tags loses it entirely in the skip window,
// so no path keeps failing on the broken field.
func TestCachedTagsSkipStripsEveryBookQuery(t *testing.T) {
	calls := map[string]func(*Client) error{
		"author works": func(c *Client) error {
			_, err := c.GetAuthorWorksByName(context.Background(), "Frank Herbert")
			return err
		},
		"book by slug and id": func(c *Client) error { _, err := c.GetBook(context.Background(), "hc:12345"); return err },
		"book by isbn":        func(c *Client) error { _, err := c.GetBookByISBN(context.Background(), "9780441172719"); return err },
		"wishlist":            func(c *Client) error { _, err := c.GetUserWishlist(context.Background(), 10); return err },
		"list books":          func(c *Client) error { _, err := c.GetListBooks(context.Background(), 42); return err },
		"shelf books":         func(c *Client) error { _, err := c.GetListBooks(context.Background(), -1); return err },
		"series catalog":      func(c *Client) error { _, err := c.GetSeriesCatalog(context.Background(), "hc-series:123"); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			gate, _, _ := testGate()
			gate.trip(nil)
			var queries []string
			base := newMockClient(func(r *http.Request) (*http.Response, error) {
				queries = append(queries, requestQuery(t, r))
				return okBody(`{"data":{}}`), nil
			})
			base.tagsGate = gate
			if err := call(base.WithToken("hc-token")); err != nil {
				t.Fatal(err)
			}
			if len(queries) == 0 {
				t.Fatal("no query sent")
			}
			if name == "book by slug and id" && len(queries) != 2 {
				t.Fatalf("want the slug query and the numeric id fallback, got %d queries", len(queries))
			}
			for _, q := range queries {
				// The whole selection goes, argument included: a leftover
				// (path: "Genre") is invalid GraphQL.
				for _, leftover := range []string{"cached_tags", "path:", `"Genre"`} {
					if strings.Contains(q, leftover) {
						t.Fatalf("query still carries %q in the skip window: %s", leftover, q)
					}
				}
			}
		})
	}
}

// Many requests failing at once still warn once per window, and the gate is
// safe to share between goroutines (CI runs this package with -race).
func TestCachedTagsGateWarnsOncePerWindowUnderConcurrency(t *testing.T) {
	gate, _, warns := testGate()
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(2)
		go func() { defer wg.Done(); gate.trip(nil) }()
		go func() { defer wg.Done(); _ = gate.skipping() }()
	}
	wg.Wait()
	if got := warns.Load(); got != 1 {
		t.Fatalf("warnings = %d, want 1", got)
	}
	if !gate.skipping() {
		t.Fatal("gate should be skipping after a trip")
	}
}

// The constructors share one process wide gate, and client copies keep it, so
// a break seen by one client spares every other one the failed request.
func TestCachedTagsGateSharedAcrossClients(t *testing.T) {
	a, b := New(), NewAuthenticated("x")
	if a.tagsGate == nil || a.tagsGate != b.tagsGate || a.tagsGate != defaultCachedTagsGate {
		t.Fatal("constructors must attach the shared cached_tags gate")
	}
	for name, c := range map[string]*Client{
		"WithToken":       a.WithToken("t"),
		"WithTokenSource": a.WithTokenSource(func(context.Context) string { return "t" }),
		"WithTransport":   a.WithTransport(http.DefaultTransport),
	} {
		if c.tagsGate != a.tagsGate {
			t.Fatalf("%s dropped the cached_tags gate", name)
		}
	}
}

// Unreadable cached_tags means "unknown", never "no genres", on every path
// that converts a Hardcover book, so a rebind or refresh cannot empty genres
// on a parse failure (#3104).
func TestConvertersMarkGenresUnknownWhenCachedTagsUnreadable(t *testing.T) {
	book := func(tags string) string {
		field := ""
		if tags != "" {
			field = `,"cached_tags":` + tags
		}
		return `{"id":101,"title":"Dune","slug":"dune","contributions":[{"contribution":null,"author":{"id":1,"name":"Frank Herbert","slug":"frank-herbert"}}]` + field + `}`
	}
	paths := map[string]struct {
		wrap string
		get  func(*Client) ([]models.Book, error)
	}{
		"GetBook": {`{"data":{"books":[%s]}}`, func(c *Client) ([]models.Book, error) {
			b, err := c.GetBook(context.Background(), "hc:dune")
			if b == nil {
				return nil, err
			}
			return []models.Book{*b}, err
		}},
		"GetBookByISBN": {`{"data":{"editions":[{"book":%s}]}}`, func(c *Client) ([]models.Book, error) {
			b, err := c.GetBookByISBN(context.Background(), "9780441172719")
			if b == nil {
				return nil, err
			}
			return []models.Book{*b}, err
		}},
		"author works": {`{"data":{"books":[%s]}}`, func(c *Client) ([]models.Book, error) {
			return c.GetAuthorWorksByName(context.Background(), "Frank Herbert")
		}},
		"list": {`{"data":{"list_books":[{"book":%s}]}}`, func(c *Client) ([]models.Book, error) {
			return c.GetListBooks(context.Background(), 42)
		}},
		"shelf": {`{"data":{"me":[{"user_books":[{"book":%s}]}]}}`, func(c *Client) ([]models.Book, error) {
			return c.GetListBooks(context.Background(), -1)
		}},
		"series": {`{"data":{"series_by_pk":{"id":123,"name":"Dune","slug":"dune","book_series":[{"position":1,"book":%s}]}}}`, func(c *Client) ([]models.Book, error) {
			cat, err := c.GetSeriesCatalog(context.Background(), "hc-series:123")
			if cat == nil {
				return nil, err
			}
			out := make([]models.Book, 0, len(cat.Books))
			for _, e := range cat.Books {
				out = append(out, e.Book)
			}
			return out, err
		}},
	}
	cases := []struct {
		name        string
		tags        string
		wantUnknown bool
		wantGenres  []string
	}{
		{"absent", "", true, nil},
		{"null", `null`, true, nil},
		{"not json", `"not json"`, true, nil},
		{"array of numbers", `[1,2]`, true, nil},
		{"null bucket", `{"Genre":null}`, true, nil},
		{"empty object", `{}`, true, nil},
		{"object of counts", `{"Fantasy":12}`, true, nil},
		{"single tag object", `{"tag":"X","count":3}`, true, nil},
		{"whole column without Genre", `{"Mood":[{"tag":"dark"}]}`, true, nil},
		{"whole column empty Genre", `{"Genre":[],"Mood":[{"tag":"dark"}]}`, true, nil},
		{"empty path shape", `[]`, true, nil},
		{"path shape", `[{"tag":"Science Fiction","count":9},{"tag":"Classics","count":2}]`, false, []string{"Science Fiction", "Classics"}},
		{"keyed shape", `{"Genre":[{"tag":"Classics"}],"Mood":[{"tag":"dark"}]}`, false, []string{"Classics"}},
	}
	for pathName, p := range paths {
		for _, tc := range cases {
			t.Run(pathName+"/"+tc.name, func(t *testing.T) {
				resp := strings.Replace(p.wrap, "%s", book(tc.tags), 1)
				c := newMockClient(func(r *http.Request) (*http.Response, error) {
					_ = requestQuery(t, r)
					return okBody(resp), nil
				}).WithToken("hc-token")
				books, err := p.get(c)
				if err != nil || len(books) != 1 {
					t.Fatalf("books = %+v err = %v", books, err)
				}
				b := books[0]
				if got := slices.Contains(b.UnknownFields, models.BookFieldGenres); got != tc.wantUnknown {
					t.Fatalf("genres unknown = %v, want %v (UnknownFields %v)", got, tc.wantUnknown, b.UnknownFields)
				}
				if b.Genres == nil {
					t.Fatal("Genres must stay a non nil slice")
				}
				if len(tc.wantGenres) == 0 && len(b.Genres) != 0 || len(tc.wantGenres) > 0 && !slices.Equal(b.Genres, tc.wantGenres) {
					t.Fatalf("Genres = %v, want %v", b.Genres, tc.wantGenres)
				}
			})
		}
	}
}

// Search results carry Typesense genres and never select cached_tags, so an
// empty Typesense list does not turn into "unknown" there.
func TestSearchBookWithoutGenresIsNotMarkedUnknown(t *testing.T) {
	hb, ok := bookSearchDocumentToBook(hcBookSearchDocument{ID: 5, Title: "Dune", Slug: "dune"})
	if !ok {
		t.Fatal("search document rejected")
	}
	b := (&Client{}).toBook(hb)
	if slices.Contains(b.UnknownFields, models.BookFieldGenres) {
		t.Fatalf("UnknownFields = %v, search books must not mark genres unknown", b.UnknownFields)
	}
}
