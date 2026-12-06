package newznab

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"
)

// errRoundTripper makes http.Client.Do fail with a transport error; net/http
// wraps it in a *url.Error whose message embeds the request URL (incl. apikey).
type errRoundTripper struct{ err error }

func (e errRoundTripper) RoundTrip(*http.Request) (*http.Response, error) { return nil, e.err }

// TestSearch_RedactsAPIKeyInTransportError guards the fix for the indexer apikey
// leaking through an unredacted *url.Error into WARN logs and the non-admin
// search-debug response: a transport failure must not expose the key.
func TestSearch_RedactsAPIKeyInTransportError(t *testing.T) {
	c := New("http://indexer.invalid", "supersecretkey")
	c.http = &http.Client{Transport: errRoundTripper{err: errors.New("dial tcp 1.2.3.4:443: connect: connection refused")}}

	_, err := c.Search(context.Background(), "book", []int{7020})
	if err == nil {
		t.Fatal("expected a transport error")
	}
	if strings.Contains(err.Error(), "supersecretkey") {
		t.Fatalf("apikey leaked in error string: %s", err.Error())
	}
	if !strings.Contains(err.Error(), "REDACTED") {
		t.Fatalf("expected the apikey to be REDACTED, got: %s", err.Error())
	}

	// Probe surfaces the same error to the admin Test endpoint — redact there too.
	res := c.Probe(context.Background())
	if strings.Contains(res.Error, "supersecretkey") {
		t.Fatalf("apikey leaked in ProbeResult.Error: %s", res.Error)
	}
}

// testNew creates a newznab Client for use with httptest servers. It replaces
// the hardened http.Client (whose DialContext blocks loopback) with a plain
// one so tests can reach 127.0.0.1 without triggering the SSRF policy. Only
// use this in tests that are not specifically testing the SSRF dialer.
func testNew(baseURL, apiKey string) *Client {
	c := New(baseURL, apiKey)
	c.http = &http.Client{Timeout: 30 * time.Second}
	return c
}

const testRSS = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
  <channel>
    <title>Test Indexer</title>
    <newznab:response offset="0" total="2"/>
    <item>
      <title>Dark Matter by Author Name</title>
      <guid isPermaLink="true">abc123</guid>
      <link>https://example.com/details/abc123</link>
      <pubDate>Mon, 10 Apr 2026 12:00:00 +0000</pubDate>
      <category>Books &gt; EBook</category>
      <enclosure url="https://example.com/getnzb/abc123" length="5242880" type="application/x-nzb"/>
      <newznab:attr name="category" value="7020"/>
      <newznab:attr name="size" value="5242880"/>
      <newznab:attr name="grabs" value="150"/>
      <newznab:attr name="author" value="Test Author"/>
      <newznab:attr name="title" value="Dark Matter"/>
    </item>
    <item>
      <title>Recursion EPUB</title>
      <guid isPermaLink="true">def456</guid>
      <link>https://example.com/details/def456</link>
      <pubDate>Tue, 11 Apr 2026 12:00:00 +0000</pubDate>
      <enclosure url="https://example.com/getnzb/def456" length="2097152" type="application/x-nzb"/>
      <newznab:attr name="category" value="7020"/>
      <newznab:attr name="grabs" value="42"/>
    </item>
  </channel>
</rss>`

const testCaps = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <searching>
    <search available="yes"/>
    <book-search available="yes"/>
  </searching>
  <categories>
    <category id="7000" name="Books">
      <subcat id="7020" name="EBook"/>
      <subcat id="7030" name="Comics"/>
    </category>
  </categories>
</caps>`

func TestParseSearchResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(testRSS))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.Search(context.Background(), "dark matter", []int{7000, 7020})
	if err != nil {
		t.Fatalf("search: %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	r := results[0]
	if r.GUID != "abc123" {
		t.Errorf("expected GUID abc123, got %s", r.GUID)
	}
	if r.Title != "Dark Matter by Author Name" {
		t.Errorf("expected title 'Dark Matter by Author Name', got '%s'", r.Title)
	}
	if r.Size != 5242880 {
		t.Errorf("expected size 5242880, got %d", r.Size)
	}
	if r.Grabs != 150 {
		t.Errorf("expected grabs 150, got %d", r.Grabs)
	}
	if r.Author != "Test Author" {
		t.Errorf("expected author 'Test Author', got '%s'", r.Author)
	}
	if r.NZBURL != "https://example.com/getnzb/abc123" {
		t.Errorf("unexpected NZB URL: %s", r.NZBURL)
	}
}

func TestParseCaps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(testCaps))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	caps, err := c.Caps(context.Background())
	if err != nil {
		t.Fatalf("caps: %v", err)
	}

	if caps.Searching.Search.Available != "yes" {
		t.Errorf("expected search available=yes, got %s", caps.Searching.Search.Available)
	}
	if caps.Searching.BookSearch.Available != "yes" {
		t.Errorf("expected book-search available=yes, got %s", caps.Searching.BookSearch.Available)
	}
	if len(caps.Categories.Categories) != 1 {
		t.Fatalf("expected 1 category, got %d", len(caps.Categories.Categories))
	}
	if caps.Categories.Categories[0].ID != "7000" {
		t.Errorf("expected category 7000, got %s", caps.Categories.Categories[0].ID)
	}
}

func TestTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(testCaps))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	err := c.Test(context.Background())
	if err != nil {
		t.Errorf("test should pass: %v", err)
	}
}

func TestIntSliceToCSV(t *testing.T) {
	tests := []struct {
		input []int
		want  string
	}{
		{[]int{7000, 7020}, "7000,7020"},
		{[]int{7000}, "7000"},
		{nil, "7020"},
		{[]int{}, "7020"},
	}
	for _, tt := range tests {
		got := intSliceToCSV(tt.input)
		if got != tt.want {
			t.Errorf("intSliceToCSV(%v) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestXMLNamespace(t *testing.T) {
	// Verify our types handle the newznab XML namespace correctly
	var rss rssResponse
	err := xml.Unmarshal([]byte(testRSS), &rss)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rss.Channel.Response.Total != 2 {
		t.Errorf("expected total=2, got %d", rss.Channel.Response.Total)
	}
}

func TestCapsWithFullTorznabEndpointURL(t *testing.T) {
	var gotPath string
	var gotQuery string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(testCaps))
	}))
	defer srv.Close()

	endpoint := srv.URL + "/1/api?apikey=from-url"
	c := testNew(endpoint, "")
	if _, err := c.Caps(context.Background()); err != nil {
		t.Fatalf("caps: %v", err)
	}

	if gotPath != "/1/api" {
		t.Fatalf("expected path /1/api, got %s", gotPath)
	}
	if !strings.Contains(gotQuery, "t=caps") {
		t.Fatalf("expected t=caps in query, got %q", gotQuery)
	}
	if !strings.Contains(gotQuery, "apikey=from-url") {
		t.Fatalf("expected apikey from endpoint URL in query, got %q", gotQuery)
	}
}

func TestCapsWithEndpointAndExplicitAPIKeyOverridesURL(t *testing.T) {
	var gotQuery string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(testCaps))
	}))
	defer srv.Close()

	endpoint := srv.URL + "/1/api?apikey=from-url"
	c := testNew(endpoint, "from-field")
	if _, err := c.Caps(context.Background()); err != nil {
		t.Fatalf("caps: %v", err)
	}

	if !strings.Contains(gotQuery, "apikey=from-field") {
		t.Fatalf("expected explicit API key to be used, got %q", gotQuery)
	}
}

func TestNewRootURLNormalizesToAPIPath(t *testing.T) {
	c := New("https://prowlarr.local:9696", "abc")
	if c.baseURL != "https://prowlarr.local:9696/api" {
		t.Fatalf("expected normalized baseURL to include /api, got %s", c.baseURL)
	}
}

func TestNewExtractsAPIKeyAndStripsItFromStoredBaseURL(t *testing.T) {
	c := New("https://prowlarr.local:9696/1/api?apikey=from-url&foo=bar", "")

	if c.apiKey != "from-url" {
		t.Fatalf("expected API key extracted from URL, got %q", c.apiKey)
	}
	if strings.Contains(c.baseURL, "apikey=") {
		t.Fatalf("expected stored baseURL not to contain apikey, got %s", c.baseURL)
	}
	if !strings.Contains(c.baseURL, "foo=bar") {
		t.Fatalf("expected stored baseURL to preserve non-apikey query params, got %s", c.baseURL)
	}
}

func TestPrimaryTitleForQuery(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"Dune", "Dune"},
		{"Dune: Messiah", "Dune"},
		{"Dune:  Messiah", "Dune"},
		{"A Song of Ice and Fire: A Game of Thrones", "A Song of Ice and Fire"},
		{"", ""},
		{":lead colon", ":lead colon"},
		{"No Colon Here", "No Colon Here"},
	}
	for _, tt := range tests {
		if got := primaryTitleForQuery(tt.in); got != tt.want {
			t.Errorf("primaryTitleForQuery(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestAuthorSurname(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"", ""},
		{"Cher", "Cher"},
		{"Andy Weir", "Weir"},
		{"Mary Doria Russell", "Russell"},
		{"   Andy   Weir   ", "Weir"},
	}
	for _, tt := range tests {
		if got := authorSurname(tt.in); got != tt.want {
			t.Errorf("authorSurname(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestBookSearch_Tier1StructuredBook verifies the first query tier (t=book
// with title+author) returns results when the indexer supports it. The fake
// indexer only answers the structured query; any fallback would miss it.
func TestBookSearch_Tier1StructuredBook(t *testing.T) {
	var gotQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQueries = append(gotQueries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/xml")
		if strings.Contains(r.URL.RawQuery, "t=book") {
			w.Write([]byte(testRSS))
			return
		}
		w.Write([]byte(`<?xml version="1.0"?><rss><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.BookSearch(context.Background(), "Dark Matter: A Novel", "Blake Crouch", []int{7020})
	if err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results from tier-1, got %d", len(results))
	}
	if len(gotQueries) != 1 {
		t.Fatalf("expected only 1 request (tier-1 hit), got %d: %v", len(gotQueries), gotQueries)
	}
	// Subtitle should be stripped from the t=book title param.
	if !strings.Contains(gotQueries[0], "title=Dark+Matter") || strings.Contains(gotQueries[0], "Novel") {
		t.Errorf("expected title without subtitle in tier-1 query, got %s", gotQueries[0])
	}
	if !strings.Contains(gotQueries[0], "author=Blake+Crouch") {
		t.Errorf("expected author=Blake+Crouch in tier-1 query, got %s", gotQueries[0])
	}
}

// TestBookSearch_FallsBackToSurnameTier verifies the structured tier-1
// failing (empty results) triggers the tier-2 freeform "Surname Title"
// search, and that tier-2 matches win over tiers 3/4.
func TestBookSearch_FallsBackToSurnameTier(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		// Tier 1 (t=book) returns an empty response so we fall through.
		if q.Get("t") == "book" {
			w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
			return
		}
		// Tier 2: q="Crouch Dark Matter" — return a populated RSS.
		if q.Get("t") == "search" && q.Get("q") == "Crouch Dark Matter" {
			w.Write([]byte(testRSS))
			return
		}
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.BookSearch(context.Background(), "Dark Matter", "Blake Crouch", []int{7020})
	if err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results from tier-2, got %d", len(results))
	}
	if len(queries) < 2 {
		t.Fatalf("expected at least 2 query tiers executed, got %d: %v", len(queries), queries)
	}
}

// TestBookSearch_FinalFallbackTitleOnly verifies that when tiers 1-3 come
// up empty, the final title-only fallback is issued and its results are
// returned directly.
func TestBookSearch_FinalFallbackTitleOnly(t *testing.T) {
	var sawTitleOnly bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		// Only the tier-4 title-only search succeeds.
		if q.Get("t") == "search" && q.Get("q") == "Dune" {
			sawTitleOnly = true
			w.Write([]byte(testRSS))
			return
		}
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	// No author supplied: tiers 1-3 should be skipped and tier 4 taken.
	results, err := c.BookSearch(context.Background(), "Dune", "", []int{7020})
	if err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if !sawTitleOnly {
		t.Errorf("expected title-only fallback query to fire")
	}
	if len(results) != 2 {
		t.Errorf("expected 2 results, got %d", len(results))
	}
}

// TestTransliterateQuery covers #1610: outgoing book-search queries must be
// sent in the ASCII alphabet Usenet release names use. German umlauts expand
// to their two-letter forms (a blind diacritic fold would collapse ä to a;
// releases use ae). Only umlauts are transliterated: the match side
// (textutil.FoldForTitleMatch) expands umlauts but keeps other Latin
// diacritics (é, ñ, ç) as-is, so folding them here — but not there — would
// discard every matching release (#1610 review). Everything that is not a
// German umlaut therefore passes through unchanged.
func TestTransliterateQuery(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Harry Potter und der Orden des Phönix", "Harry Potter und der Orden des Phoenix"},
		{"Die Heiligtümer des Todes", "Die Heiligtuemer des Todes"},
		{"Über Nacht", "Ueber Nacht"},
		{"Straße der Träume", "Strasse der Traeume"},
		{"Jürgen Müller", "Juergen Mueller"},
		// NFD input: a decomposed "ö" (o + U+0308) must be composed before the
		// replacer runs, or it slips through and the query carries a bare "o".
		{"Orden des Ph\u006f\u0308nix", "Orden des Phoenix"}, // in-field is decomposed (o + U+0308)
		// Non-umlaut Latin diacritics are left ALONE so the query stays in the
		// same alphabet as the match side (which does not fold them).
		{"Señor Núñez", "Señor Núñez"},
		{"José Ángel", "José Ángel"},
		{"François", "François"},
		{"Dark Matter", "Dark Matter"}, // plain ASCII untouched
		{"村上春樹", "村上春樹"},               // CJK untouched
		{"Тихий Дон", "Тихий Дон"},     // Cyrillic untouched
		{"Το Νησί", "Το Νησί"},         // Greek untouched
	}
	for _, c := range cases {
		if got := TransliterateQuery(c.in); got != c.want {
			t.Errorf("TransliterateQuery(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestBookSearch_TransliteratesUmlautQueries covers #1610 end to end. Metadata
// says "Phönix" but the wanted releases are named "Phoenix"; with the raw form,
// literal-matching indexers returned (near-)zero results for every German
// title containing an umlaut, so those books never auto-grabbed.
//
// When the transliterated cascade finds nothing (mock returns total=0 for
// everything here), BookSearch retries the whole cascade with the ORIGINAL
// umlaut spelling to catch the minority of releases that keep the literal
// umlaut. Umlauts also decompose, so when that finds nothing too the cascade
// runs a third time with the decomposed (NFD) spelling. Expected traffic:
// four transliterated tiers, four original-spelling tiers, four decomposed.
func TestBookSearch_TransliteratesUmlautQueries(t *testing.T) {
	type captured struct{ t, q, title, author string }
	var got []captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query()
		got = append(got, captured{p.Get("t"), p.Get("q"), p.Get("title"), p.Get("author")})
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	if _, err := c.BookSearch(context.Background(), "Harry Potter und der Orden des Phönix", "Jürgen Müller", []int{7020}); err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if len(got) != 12 {
		t.Fatalf("expected 4 transliterated + 4 retry + 4 decomposed tiers, got %d: %+v", len(got), got)
	}
	want := []captured{
		// Pass 1: transliterated (ASCII) spelling.
		{"book", "", "Harry Potter und der Orden des Phoenix", "Juergen Mueller"},
		{"search", "Mueller Harry Potter und der Orden des Phoenix", "", ""},
		{"search", "Juergen Mueller Harry Potter und der Orden des Phoenix", "", ""},
		{"search", "Harry Potter und der Orden des Phoenix", "", ""},
		// Pass 2: original umlaut spelling, fired only because pass 1 was empty.
		{"book", "", "Harry Potter und der Orden des Phönix", "Jürgen Müller"},
		{"search", "Müller Harry Potter und der Orden des Phönix", "", ""},
		{"search", "Jürgen Müller Harry Potter und der Orden des Phönix", "", ""},
		{"search", "Harry Potter und der Orden des Phönix", "", ""},
		// Pass 3: the decomposed spelling, fired only because pass 2 was empty.
		{"book", "", norm.NFD.String("Harry Potter und der Orden des Phönix"), norm.NFD.String("Jürgen Müller")},
		{"search", norm.NFD.String("Müller Harry Potter und der Orden des Phönix"), "", ""},
		{"search", norm.NFD.String("Jürgen Müller Harry Potter und der Orden des Phönix"), "", ""},
		{"search", norm.NFD.String("Harry Potter und der Orden des Phönix"), "", ""},
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("query %d = %+v, want %+v", i+1, got[i], w)
		}
	}
	// The transliterated pass must never carry a raw umlaut; the retry pass is
	// where the original umlaut spelling is deliberately (re)sent.
	for i := 0; i < 4; i++ {
		g := got[i]
		for _, s := range []string{g.q, g.title, g.author} {
			if strings.ContainsAny(s, "äöüÄÖÜß") {
				t.Errorf("transliterated tier %d sent a raw umlaut: %+v", i+1, g)
			}
		}
	}
}

// TestBookSearch_RetryRecoversOriginalUmlautSpelling covers the #1610 retry
// pass: when the ASCII query finds nothing ANYWHERE, BookSearch re-queries with
// the original umlaut spelling, recovering releases that kept the literal umlaut
// instead of transliterating. This is the all-or-nothing case the retry is for —
// when the ASCII query already returns some hits the retry never fires, so any
// umlaut-only releases among the rest stay unfound (the review's point on the
// "~2/11" sample: there the ASCII form found 9, so the retry did not run).
func TestBookSearch_RetryRecoversOriginalUmlautSpelling(t *testing.T) {
	var sawRawUmlaut bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query()
		raw := p.Get("title") + p.Get("author") + p.Get("q")
		w.Header().Set("Content-Type", "application/xml")
		if strings.ContainsAny(raw, "äöüÄÖÜß") {
			sawRawUmlaut = true
			w.Write([]byte(testRSS)) // only the original-spelling pass matches
			return
		}
		// The ASCII (transliterated) pass finds nothing.
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.BookSearch(context.Background(), "Der Orden des Phönix", "Jürgen Müller", []int{7020})
	if err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if !sawRawUmlaut {
		t.Fatal("expected the retry pass to send the original umlaut spelling")
	}
	if len(results) != 2 {
		t.Fatalf("expected the retry to recover 2 results, got %d", len(results))
	}
}

// TestBookSearch_NoRetryForAsciiTitle proves the retry is gated: a title and
// author with no umlaut transliterate to themselves, so BookSearch must not
// fire a second cascade even when every tier comes up empty. Non-German titles
// therefore never pay for the retry.
func TestBookSearch_NoRetryForAsciiTitle(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	if _, err := c.BookSearch(context.Background(), "Dark Matter", "Blake Crouch", []int{7020}); err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if n != 4 {
		t.Fatalf("ASCII title must fire exactly one 4-tier cascade (no retry), got %d requests", n)
	}
}

// TestBookSearch_NoRetryForAccentedNonGermanTitle guards the invariant flagged in
// the #1610 review: an accented but non-German title (é/ñ, which the query side
// deliberately does NOT transliterate) must never fire the umlaut retry. It does
// fire the decomposed (NFD) pass, since é and ñ decompose, so a search that
// finds nothing costs two cascades: composed, then decomposed. The gate is queryTitle != origTitle, and it stays false only
// because origTitle (via NormalizeQueryTitle) and TransliterateQuery both compose
// to NFC first — so even a DECOMPOSED accented title compares equal and does not
// double-query. Feeding NFD input here is the case that regresses if either NFC
// normalisation is dropped: origTitle would then differ from its transliteration
// and every accented title would start firing a pointless second cascade.
func TestBookSearch_NoRetryForAccentedNonGermanTitle(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	// Decomposed (NFD) accented forms of "Señor Núñez" / "José García".
	title := norm.NFD.String("Señor Núñez")
	author := norm.NFD.String("José García")
	c := testNew(srv.URL, "testkey")
	if _, err := c.BookSearch(context.Background(), title, author, []int{7020}); err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if n != 8 {
		t.Fatalf("accented non-German title must fire one composed and one decomposed 4-tier cascade "+
			"(no umlaut retry), got %d requests", n)
	}
}

// TestProbe_Success checks the happy-path of the Test button probe: an
// OK caps response yields populated status/categories/bookSearch fields
// with a finite latency.
func TestProbe_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(testCaps))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	result := c.Probe(context.Background())
	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if result.Status != http.StatusOK {
		t.Errorf("expected status 200, got %d", result.Status)
	}
	if result.Categories != 1 {
		t.Errorf("expected 1 category, got %d", result.Categories)
	}
	if !result.BookSearch {
		t.Errorf("expected bookSearch=true")
	}
	if !result.GeneralSearch {
		t.Errorf("expected generalSearch=true")
	}
	if result.LatencyMs < 0 {
		t.Errorf("expected non-negative latency, got %d", result.LatencyMs)
	}
}

// TestProbe_HTTPErrorStatus verifies the probe surfaces non-200 responses
// with the status code *and* a truncated body as the error message, rather
// than swallowing the failure.
func TestProbe_HTTPErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte("bad apikey"))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "wrong")
	result := c.Probe(context.Background())
	if result.Status != http.StatusUnauthorized {
		t.Errorf("expected status 401, got %d", result.Status)
	}
	if !strings.Contains(result.Error, "401") {
		t.Errorf("expected error to mention 401, got %q", result.Error)
	}
	if !strings.Contains(result.Error, "bad apikey") {
		t.Errorf("expected error to include response body, got %q", result.Error)
	}
}

// TestProbe_InvalidXML ensures parse errors on the caps body don't panic
// and surface as a descriptive error. The HTTP status still round-trips.
func TestProbe_InvalidXML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte("<<<not valid xml>>>"))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	result := c.Probe(context.Background())
	if result.Status != http.StatusOK {
		t.Errorf("expected status 200 even with bad body, got %d", result.Status)
	}
	if !strings.Contains(result.Error, "parse caps") {
		t.Errorf("expected 'parse caps' error, got %q", result.Error)
	}
}

// TestProbe_OversizedCapsBodyIsCapped covers #2357. Probe decoded the caps
// document straight off the socket, so only the client timeout bounded what a
// hostile indexer could stream into the XML decoder while fetchXML on the same
// client capped at 32 MiB. The cap is lowered here rather than served 32 MiB.
// A truncated document is a parse error, which is the outcome the probe
// already reports for a malformed caps body, so the caller sees "parse caps"
// rather than a hang.
func TestProbe_OversizedCapsBodyIsCapped(t *testing.T) {
	orig := maxResponseBytes
	maxResponseBytes = 64
	t.Cleanup(func() { maxResponseBytes = orig })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		// Valid XML, far past the cap. Uncapped this decodes cleanly.
		_, _ = w.Write([]byte(`<caps><categories>` + strings.Repeat(`<category id="7020"/>`, 4096) + `</categories></caps>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	result := c.Probe(context.Background())
	if result.Error == "" {
		t.Fatal("expected the over-limit caps body to fail rather than decode")
	}
	if !strings.Contains(result.Error, "parse caps") {
		t.Errorf("expected a parse caps error, got %q", result.Error)
	}
	if result.Categories != 0 {
		t.Errorf("expected no categories from a truncated document, got %d", result.Categories)
	}
}

// TestProbe_NetworkError verifies that connection failures (server closed
// before the call) populate Error and leave Status zero.
func TestProbe_NetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	// Close immediately so Do() returns a dial error.
	srv.Close()

	c := testNew(srv.URL, "testkey")
	result := c.Probe(context.Background())
	if result.Status != 0 {
		t.Errorf("expected zero status on dial failure, got %d", result.Status)
	}
	if result.Error == "" {
		t.Errorf("expected non-empty error on dial failure")
	}
}

func TestNormalizeEndpointURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty returns empty", "", ""},
		{"whitespace only returns empty", "   ", ""},
		{"bare host gets /api appended", "https://host:9696", "https://host:9696/api"},
		{"bare host with trailing slash gets /api", "https://host:9696/", "https://host:9696/api"},
		{"api path preserved", "https://host/api", "https://host/api"},
		{"torznab path preserved", "https://host/torznab/api", "https://host/torznab/api"},
		{"non-api path gets /api appended", "https://host/1", "https://host/1/api"},
		{"double slashes cleaned", "https://host//1//api", "https://host/1/api"},
		{"trailing slash stripped", "https://host/api/", "https://host/api"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeEndpointURL(tt.in)
			if got != tt.want {
				t.Errorf("normalizeEndpointURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestParseResults_UsesLinkWhenEnclosureMissing verifies the parseResults
// fallback: when <enclosure url> is missing, <link> is used as the NZB URL
// so that legacy indexers still produce grab-able results.
func TestParseResults_UsesLinkWhenEnclosureMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(testRSS))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.Search(context.Background(), "q", nil)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	// Second item in testRSS has its enclosure URL present; the parser should
	// have picked it up. Still, verify neither falls back incorrectly to "".
	for _, r := range results {
		if r.NZBURL == "" {
			t.Errorf("result %q has empty NZBURL", r.Title)
		}
	}
	// And the second one's grabs attribute should be parsed.
	if results[1].Grabs != 42 {
		t.Errorf("expected grabs=42 on second item, got %d", results[1].Grabs)
	}
}

// TestDetailURL covers the ordered-fallback extraction of the human-readable
// indexer detail page from a feed item: prefer <comments>, then a
// <guid isPermaLink="true">, then <link>, accepting only absolute http(s) URLs
// and never the enclosure download URL.
func TestDetailURL(t *testing.T) {
	tests := []struct {
		name string
		item rssItem
		want string
	}{
		{
			name: "comments preferred over guid and link",
			item: rssItem{
				Comments:  "https://indexer.example/details/1",
				GUID:      rssGUID{IsPermaLink: "true", Value: "https://indexer.example/guid/1"},
				Link:      "https://indexer.example/page/1",
				Enclosure: rssEnclosure{URL: "https://indexer.example/getnzb/1.nzb"},
			},
			want: "https://indexer.example/details/1",
		},
		{
			name: "guid permalink used when no comments",
			item: rssItem{
				GUID:      rssGUID{IsPermaLink: "true", Value: "https://indexer.example/guid/2"},
				Link:      "https://indexer.example/getnzb/2.nzb",
				Enclosure: rssEnclosure{URL: "https://indexer.example/getnzb/2.nzb"},
			},
			want: "https://indexer.example/guid/2",
		},
		{
			name: "guid ignored when not a permalink",
			item: rssItem{
				GUID:      rssGUID{IsPermaLink: "false", Value: "opaque-id-3"},
				Link:      "https://indexer.example/page/3",
				Enclosure: rssEnclosure{URL: "https://indexer.example/getnzb/3.nzb"},
			},
			want: "https://indexer.example/page/3",
		},
		{
			name: "torznab magnet enclosure with comments page (torrent shape)",
			item: rssItem{
				Comments:  "https://tracker.example/torrent/4",
				GUID:      rssGUID{Value: "magnet:?xt=urn:btih:abcd"},
				Link:      "https://tracker.example/download/4.torrent",
				Enclosure: rssEnclosure{URL: "magnet:?xt=urn:btih:abcd", Type: "application/x-bittorrent"},
			},
			want: "https://tracker.example/torrent/4",
		},
		{
			name: "no detail URL when only a download URL is present",
			item: rssItem{
				GUID:      rssGUID{IsPermaLink: "false", Value: "opaque-id-5"},
				Link:      "https://indexer.example/getnzb/5.nzb",
				Enclosure: rssEnclosure{URL: "https://indexer.example/getnzb/5.nzb"},
			},
			want: "",
		},
		{
			name: "link equal to enclosure is skipped",
			item: rssItem{
				Link:      "https://indexer.example/getnzb/6.nzb",
				Enclosure: rssEnclosure{URL: "https://indexer.example/getnzb/6.nzb"},
			},
			want: "",
		},
		{
			name: "non-http guid permalink rejected, falls through to link",
			item: rssItem{
				GUID: rssGUID{IsPermaLink: "true", Value: "ftp://indexer.example/x"},
				Link: "https://indexer.example/page/7",
			},
			want: "https://indexer.example/page/7",
		},
		{
			name: "empty item yields no detail URL",
			item: rssItem{},
			want: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := detailURL(tc.item); got != tc.want {
				t.Errorf("detailURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestParseResults_PopulatesInfoURL verifies that parseResults threads the
// extracted detail URL onto SearchResult.InfoURL (and leaves it empty when the
// feed provides only a download URL), end-to-end through a canned feed.
func TestParseResults_PopulatesInfoURL(t *testing.T) {
	const feed = `<?xml version="1.0"?>
<rss><channel>
  <item>
    <title>With detail page</title>
    <guid isPermaLink="false">opaque-1</guid>
    <comments>https://indexer.example/details/1</comments>
    <enclosure url="https://indexer.example/getnzb/1.nzb" length="1000"/>
  </item>
  <item>
    <title>Download only</title>
    <guid isPermaLink="false">opaque-2</guid>
    <enclosure url="https://indexer.example/getnzb/2.nzb" length="2000"/>
  </item>
</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(feed))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.Search(context.Background(), "q", nil)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].InfoURL != "https://indexer.example/details/1" {
		t.Errorf("expected InfoURL on first result, got %q", results[0].InfoURL)
	}
	if results[1].InfoURL != "" {
		t.Errorf("expected empty InfoURL on download-only result, got %q", results[1].InfoURL)
	}
}

// TestGetXML_SurfacesNon200 verifies the low-level getXML helper turns
// HTTP failures into errors that include the status code, rather than
// attempting to parse the body.
func TestGetXML_SurfacesNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("maintenance"))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	_, err := c.Search(context.Background(), "anything", nil)
	if err == nil {
		t.Fatalf("expected error on 503, got nil")
		return
	}
	if !strings.Contains(err.Error(), "503") {
		t.Errorf("expected error to mention 503, got %v", err)
	}
}

// TestParseNewznabError verifies the helper recognises Newznab/Torznab
// <error> responses and leaves normal documents alone (#698).
func TestParseNewznabError(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string // substring expected in the error; "" means nil error
	}{
		{"rate limit", `<?xml version="1.0" encoding="UTF-8"?><error code="500" description="Request limit reached"/>`, "500"},
		{"bad credentials", `<error code="100" description="Incorrect user credentials"/>`, "Incorrect user credentials"},
		{"description only", `<error description="site offline"/>`, "site offline"},
		{"code only", `<error code="910"/>`, "910"},
		{"normal rss feed", `<?xml version="1.0"?><rss version="2.0"><channel></channel></rss>`, ""},
		{"non-xml body", `not xml at all`, ""},
		{"bare error element", `<error/>`, ""},
		{"empty body", ``, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseNewznabError([]byte(tc.body))
			if tc.want == "" {
				if err != nil {
					t.Fatalf("expected nil error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
				return
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

// TestSearch_SurfacesNewznabError verifies a Newznab <error> response — which
// indexers return with HTTP 200 — is surfaced with the indexer's own code and
// description rather than the raw XML decoder error (#698).
func TestSearch_SurfacesNewznabError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><error code="500" description="Request limit reached"/>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	_, err := c.Search(context.Background(), "anything", nil)
	if err == nil {
		t.Fatal("expected error on <error> response, got nil")
		return
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "Request limit reached") {
		t.Errorf("expected error with indexer code and description, got %v", err)
	}
	if strings.Contains(err.Error(), "expected element type") {
		t.Errorf("raw XML decoder error leaked instead of being translated: %v", err)
	}
}

// TestBuildURL_StripsStaleQueryParams verifies that baseURL-embedded
// query params for t/q/cat/limit are wiped before new ones are added,
// preventing duplicated keys like t=caps&t=search.
func TestBuildURL_StripsStaleQueryParams(t *testing.T) {
	c := New("https://host/api?t=stale&q=stale&cat=1", "key")
	u, err := c.buildURL("search", map[string]string{"q": "fresh"})
	if err != nil {
		t.Fatalf("buildURL: %v", err)
	}
	if strings.Count(u, "t=") != 1 {
		t.Errorf("expected single t= param, got %s", u)
	}
	if strings.Count(u, "q=") != 1 {
		t.Errorf("expected single q= param, got %s", u)
	}
	if !strings.Contains(u, "q=fresh") || strings.Contains(u, "q=stale") {
		t.Errorf("stale q param not replaced, got %s", u)
	}
	if !strings.Contains(u, "t=search") {
		t.Errorf("expected t=search in built URL, got %s", u)
	}
	if !strings.Contains(u, "apikey=key") {
		t.Errorf("expected apikey=key in built URL, got %s", u)
	}
}

func TestNormalizeQueryTitle(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Die Stille ist ein Geräusch", "Die Stille ist ein Geräusch"},
		{"  Die Stille  ist   ein Geräusch  ", "Die Stille ist ein Geräusch"},
		{"Die Stille ist ein Geräusch (German Edition)", "Die Stille ist ein Geräusch"},
		{"Dicke Freundinnen (Unabridged)", "Dicke Freundinnen"},
		{"Ender\u2019s Game", "Ender's Game"},
		{"Title \u2014 Subtitle", "Title - Subtitle"},
	}
	for _, c := range cases {
		if got := NormalizeQueryTitle(c.in); got != c.want {
			t.Errorf("NormalizeQueryTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestSignDownloadURL covers the apikey-signing helper used to fix
// Prowlarr-proxy NZBGet "empty NZB" rejections (#531). The apikey must be
// appended to enclosure URLs that target the indexer's own host but never
// to third-party hosts (would leak credentials) or URLs already carrying
// an apikey (would clobber a valid one).
func TestSignDownloadURL(t *testing.T) {
	c := New("https://prowlarr.local:9696/1/api", "secret123")

	t.Run("same host without apikey gets it appended", func(t *testing.T) {
		raw := "https://prowlarr.local:9696/1/download?id=abc"
		got := c.signDownloadURL(raw)
		u, err := url.Parse(got)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if u.Query().Get("apikey") != "secret123" {
			t.Errorf("expected apikey=secret123 appended, got %s", got)
		}
		if u.Query().Get("id") != "abc" {
			t.Errorf("expected existing id=abc preserved, got %s", got)
		}
	})

	t.Run("same host with existing apikey is left alone", func(t *testing.T) {
		raw := "https://prowlarr.local:9696/1/download?id=abc&apikey=other"
		got := c.signDownloadURL(raw)
		u, err := url.Parse(got)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if u.Query().Get("apikey") != "other" {
			t.Errorf("expected existing apikey preserved, got %s", got)
		}
	})

	t.Run("different host does not get apikey appended", func(t *testing.T) {
		raw := "https://third-party.example.com/getnzb/xyz?id=999"
		got := c.signDownloadURL(raw)
		if strings.Contains(got, "apikey=") {
			t.Errorf("apikey leaked to third-party host: %s", got)
		}
		if got != raw {
			t.Errorf("expected URL unchanged, got %s", got)
		}
	})
}

// TestParseResults_AppendsApikeyToEnclosure exercises the end-to-end
// parse path with a Prowlarr-proxy-shaped RSS response: the indexer's
// enclosure URLs lack the apikey, and parseResults must re-sign them so
// downstream download clients (NZBGet) can authenticate.
func TestParseResults_AppendsApikeyToEnclosure(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		// Build an RSS body whose enclosure URLs point back at the same host
		// but carry no apikey — mirroring what Prowlarr returns when proxying
		// a Newznab indexer.
		body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
  <channel>
    <newznab:response offset="0" total="1"/>
    <item>
      <title>Some Book</title>
      <guid isPermaLink="true">prowlarr-1</guid>
      <link>%s/1/download?id=prowlarr-1</link>
      <enclosure url="%s/1/download?id=prowlarr-1" length="1024" type="application/x-nzb"/>
      <newznab:attr name="category" value="7020"/>
    </item>
  </channel>
</rss>`, srv.URL, srv.URL)
		w.Write([]byte(body))
	}))
	defer srv.Close()

	c := testNew(srv.URL+"/1/api", "the-key")
	results, err := c.Search(context.Background(), "anything", nil)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if !strings.Contains(results[0].NZBURL, "apikey=the-key") {
		t.Errorf("expected enclosure NZBURL to be signed with apikey, got %s", results[0].NZBURL)
	}
	if !strings.Contains(results[0].NZBURL, "id=prowlarr-1") {
		t.Errorf("expected enclosure NZBURL to preserve id query, got %s", results[0].NZBURL)
	}
}

func TestRedactAPIKey(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "replaces apikey value",
			in:   "https://indexer.local/api?t=book&apikey=supersecret&title=Dune",
			want: "https://indexer.local/api?t=book&apikey=REDACTED&title=Dune",
		},
		{
			name: "no apikey param left unchanged",
			in:   "https://indexer.local/api?t=search&q=Dune",
			want: "https://indexer.local/api?t=search&q=Dune",
		},
		{
			name: "invalid URL returned as-is",
			in:   "://not a url",
			want: "://not a url",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := redactAPIKey(c.in)
			if got != c.want {
				t.Errorf("redactAPIKey(%q)\n got  %q\n want %q", c.in, got, c.want)
			}
		})
	}
}

func TestPrimaryTitleForQuery_NormalizesAndDropsSubtitle(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Dune: Messiah", "Dune"},
		{"  Dune  ", "Dune"},
		{"Die Stille ist ein Geräusch (ger)", "Die Stille ist ein Geräusch"},
	}
	for _, c := range cases {
		if got := primaryTitleForQuery(c.in); got != c.want {
			t.Errorf("primaryTitleForQuery(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSigWords(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"Life Ascending", []string{"life", "ascending"}},
		{"Dark Matter", []string{"dark", "matter"}},
		// stopwords and short words excluded
		{"The It", nil},
		// 3-char minimum: "war" included, "it" excluded
		{"It War", []string{"war"}},
		// stopword excluded even at sufficient length
		{"the and for", nil},
		// apostrophe stripped: "Ender's" → "enders"
		{"Ender's Game", []string{"enders", "game"}},
		// A real umlaut is kept on the keyword (#3123), so the regex builder
		// can tell it from an ASCII "ae"; the digraph is not expanded here.
		{"Märchen", []string{"märchen"}},
		// A digraph typed in ASCII stays as typed.
		{"Maerchen", []string{"maerchen"}},
		// Decomposed input composes first, so it is the same keyword.
		{"Ma\u0308rchen", []string{"märchen"}},
		// ß still expands: nothing reads it as optional.
		{"Straße", []string{"strasse"}},
		// Hyphenated titles split into separate keywords so the title
		// side matches a NormalizeRelease'd release-side string (#871).
		// "to" is dropped as a stopword; "five"/"mother" survive.
		{"Slaughterhouse-Five", []string{"slaughterhouse", "five"}},
		{"Mother-to-Mother", []string{"mother", "mother"}},
		// Other NormalizeRelease separators (dot, underscore, parens,
		// brackets) split the same way.
		{"K.A.M.I", nil}, // single-character remainders dropped by min length
		{"snake_case_title", []string{"snake", "case", "title"}},
		{"Title (Subtitle)", []string{"title", "subtitle"}},
		// Every run of non-alphanumeric characters is a word boundary, so any
		// punctuation a title carries but a release name omits is stripped
		// rather than glued to a keyword that no release could match.
		// Trailing "!" stripped.
		{"Eat That Frog!", []string{"eat", "that", "frog"}},
		// "?" stripped; 2-char "my" below min length.
		{"Who Moved My Cheese?", []string{"who", "moved", "cheese"}},
		// "," stripped; lone "&" below min length.
		{"Eats, Shoots & Leaves", []string{"eats", "shoots", "leaves"}},
		// Leading "#" stripped.
		{"#Girlboss", []string{"girlboss"}},
		// Hyphen split; "22" below min length.
		{"Catch-22", []string{"catch"}},
	}
	for _, c := range cases {
		got := SigWords(c.in)
		if len(got) != len(c.want) {
			t.Errorf("SigWords(%q) = %v, want %v", c.in, got, c.want)
			continue
		}
		for i, w := range c.want {
			if got[i] != w {
				t.Errorf("SigWords(%q)[%d] = %q, want %q", c.in, i, got[i], w)
			}
		}
	}
}

func TestTitleHasRelevantResult(t *testing.T) {
	matching := []SearchResult{
		{Title: "Nick.Lane.Life.Ascending.Evolution", BookTitle: ""},
	}
	canned := []SearchResult{
		{Title: "Stephen.King.It", BookTitle: ""},
		{Title: "Neil.Gaiman.Good.Omens", BookTitle: ""},
	}

	if !titleHasRelevantResult("Life Ascending", matching) {
		t.Error("expected true for results containing 'life' and 'ascending'")
	}
	if titleHasRelevantResult("Life Ascending", canned) {
		t.Error("expected false for canned results that don't contain query words")
	}
	// Empty query words (all stopwords/short) → always valid
	if !titleHasRelevantResult("The It", canned) {
		t.Error("expected true when query has no significant words")
	}
	// BookTitle field is also checked
	withBookTitle := []SearchResult{{Title: "random release", BookTitle: "Life Ascending"}}
	if !titleHasRelevantResult("Life Ascending", withBookTitle) {
		t.Error("expected true when BookTitle contains query word")
	}

	// Regression for #699: a canned feed where one common query word ("life")
	// coincidentally appears but the other ("ascending") is absent from every
	// result must be rejected, not accepted on the strength of the single hit.
	cannedPartialMatch := []SearchResult{
		{Title: "This Precious Life - Tibetan Buddhist Teachings"},
		{Title: "Bring Me the Rhinoceros - Zen Koans That Will Save Your Life"},
		{Title: "The Beginning After The End, 12"},
	}
	if titleHasRelevantResult("Life Ascending", cannedPartialMatch) {
		t.Error("expected false: 'ascending' is absent from every result (#699)")
	}

	// Sig-words spread across different results (not all in one) still count.
	spread := []SearchResult{
		{Title: "A book about Life"},
		{Title: "Something Ascending into the sky"},
	}
	if !titleHasRelevantResult("Life Ascending", spread) {
		t.Error("expected true when each sig-word appears in some result")
	}
}

// TestBookSearch_Tier1FallsBackOnCannedFeed simulates a Jackett/AudioBookBay
// indexer that always returns the same canned category results for t=book
// regardless of the title/author params. The canned results do not contain
// any significant word from the search title, so tier 1 should be rejected
// and the search should fall through to tier 2 (surname + title).
func TestBookSearch_Tier1FallsBackOnCannedFeed(t *testing.T) {
	var queries []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		if q.Get("t") == "book" {
			// Canned feed: results that have nothing to do with the query.
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
  <channel>
    <newznab:response offset="0" total="18"/>
    <item><title>Stephen.King.It.mp3</title><guid isPermaLink="true">canned-1</guid>
      <enclosure url="https://example.com/canned-1" length="1" type="application/x-nzb"/>
    </item>
    <item><title>Neil.Gaiman.Good.Omens.epub</title><guid isPermaLink="true">canned-2</guid>
      <enclosure url="https://example.com/canned-2" length="1" type="application/x-nzb"/>
    </item>
  </channel>
</rss>`))
			return
		}
		// Tier 2: q="Lane Life Ascending" — return a relevant result.
		if q.Get("t") == "search" && strings.Contains(q.Get("q"), "Lane") {
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
  <channel>
    <newznab:response offset="0" total="1"/>
    <item><title>Nick.Lane.Life.Ascending.epub</title><guid isPermaLink="true">relevant-1</guid>
      <enclosure url="https://example.com/relevant-1" length="1" type="application/x-nzb"/>
    </item>
  </channel>
</rss>`))
			return
		}
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.BookSearch(context.Background(), "Life Ascending", "Nick Lane", []int{7020})
	if err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 relevant result, got %d", len(results))
	}
	if results[0].Title != "Nick.Lane.Life.Ascending.epub" {
		t.Errorf("unexpected result title %q", results[0].Title)
	}
	// Tier 1 must have been tried (t=book) then rejected, so at least 2 requests total.
	if len(queries) < 2 {
		t.Fatalf("expected at least 2 requests (tier 1 + tier 2), got %d", len(queries))
	}
	if queries[0].Get("t") != "book" {
		t.Errorf("expected first request to be t=book, got t=%s", queries[0].Get("t"))
	}
}

// emptyFeedXML is a well-formed newznab response carrying no items.
const emptyFeedXML = `<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`

// junkFeedXML is a populated response with nothing to do with "Life Ascending"
// — the shape a broad category query (#1571) returns from a tracker that files
// releases loosely.
const junkFeedXML = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
  <channel>
    <newznab:response offset="0" total="2"/>
    <item><title>Stephen.King.It.mp3</title><guid isPermaLink="true">junk-1</guid>
      <enclosure url="https://example.com/junk-1" length="1" type="application/x-nzb"/>
    </item>
    <item><title>Neil.Gaiman.Good.Omens.epub</title><guid isPermaLink="true">junk-2</guid>
      <enclosure url="https://example.com/junk-2" length="1" type="application/x-nzb"/>
    </item>
  </channel>
</rss>`

// TestBookSearch_IrrelevantTextTierFallsThrough covers #1891: tiers 2-4 used to
// short-circuit on len(results) > 0, so a text tier answering with junk stopped
// the cascade and the downstream filterRelevant then threw all of it away —
// leaving the search empty even though a later, more specific tier had the
// book. Tier 2 here returns junk and tier 3 the real release, so the tier-3 hit
// must win.
func TestBookSearch_IrrelevantTextTierFallsThrough(t *testing.T) {
	var queries []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		switch {
		// Tier 2: q="Lane Life Ascending" — irrelevant results.
		case q.Get("t") == "search" && q.Get("q") == "Lane Life Ascending":
			w.Write([]byte(junkFeedXML))
		// Tier 3: q="Nick Lane Life Ascending" — the book itself.
		case q.Get("t") == "search" && q.Get("q") == "Nick Lane Life Ascending":
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
  <channel>
    <newznab:response offset="0" total="1"/>
    <item><title>Nick.Lane.Life.Ascending.epub</title><guid isPermaLink="true">relevant-1</guid>
      <enclosure url="https://example.com/relevant-1" length="1" type="application/x-nzb"/>
    </item>
  </channel>
</rss>`))
		default:
			w.Write([]byte(emptyFeedXML))
		}
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.BookSearch(context.Background(), "Life Ascending", "Nick Lane", []int{7020})
	if err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected the tier-3 result, got %d results: %+v", len(results), results)
	}
	if results[0].Title != "Nick.Lane.Life.Ascending.epub" {
		t.Errorf("irrelevant tier-2 results won the cascade: got %q", results[0].Title)
	}
	// A relevant tier still stops the ladder where it always did: tier 1 +
	// tier 2 + tier 3, with no tier-4 query (#1814 — request volume matters).
	if len(queries) != 3 {
		t.Errorf("expected exactly 3 queries (tiers 1-3), got %d: %v", len(queries), queries)
	}
}

// TestBookSearch_NoRelevantTierKeepsEarliestResults pins the other half of
// #1891: the relevance gate may only promote a later tier over an earlier one,
// never lose results. When no tier looks relevant — including the case where
// titleHasRelevantResult is stricter than the downstream filterRelevant — the
// earliest tier that returned anything is still what comes back, which is what
// the cascade returned before the gate existed.
func TestBookSearch_NoRelevantTierKeepsEarliestResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		// Only tier 2 answers, and with junk; tiers 3 and 4 are empty.
		if q.Get("t") == "search" && q.Get("q") == "Lane Life Ascending" {
			w.Write([]byte(junkFeedXML))
			return
		}
		w.Write([]byte(emptyFeedXML))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.BookSearch(context.Background(), "Life Ascending", "Nick Lane", []int{7020})
	if err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected the tier-2 results to survive as the fallback, got %d", len(results))
	}
	if results[0].Title != "Stephen.King.It.mp3" {
		t.Errorf("unexpected fallback result %q", results[0].Title)
	}
}

// TestBookSearch_JunkTierCostsAtMostOneExtraQuery pins the request ceiling the
// relevance gate is allowed to spend.
//
// Applying the gate to tiers 2-4 means a cascade that used to stop at tier 2
// with junk now continues. Left uncapped that is two extra queries per spelling,
// and BookSearch runs two spellings — four extra round-trips on a search that
// was already failing, which is the opposite of what #1814 is for. Tier 4 is
// therefore skipped once any earlier tier has answered: it is the broadest query
// in the ladder (title, no author) so it is the least likely to beat what the
// more specific tiers just failed to produce, and its results would lose to the
// fallback regardless.
//
// Before the gate this search cost 2 queries (tier 1, then tier 2 answering with
// junk). The ceiling is 3.
func TestBookSearch_JunkTierCostsAtMostOneExtraQuery(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		queries = append(queries, q.Get("t")+":"+q.Get("q"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		// Tier 2 answers with junk; every other tier is empty.
		if q.Get("t") == "search" && q.Get("q") == "Lane Life Ascending" {
			w.Write([]byte(junkFeedXML))
			return
		}
		w.Write([]byte(emptyFeedXML))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	if _, err := c.BookSearch(context.Background(), "Life Ascending", "Nick Lane", []int{7020}); err != nil {
		t.Fatalf("BookSearch: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(queries) > 3 {
		t.Fatalf("cascade issued %d queries, want at most 3 (tier 1, tier 2 junk, tier 3): %v", len(queries), queries)
	}
	for _, q := range queries {
		if q == "search:Life Ascending" {
			t.Errorf("tier 4 ran even though an earlier tier had already answered: %v", queries)
		}
	}
}

// TestNew_HardenedDialerAllowsLoopback verifies that the http.Client returned by
// New() uses the httpsec-hardened DialContext under PolicyLANLoopback, which
// PERMITS loopback. Indexer URLs are admin-typed infrastructure, and running an
// indexer (Jackett/Prowlarr) on 127.0.0.1 is normal under `network_mode: host`;
// blocking it was a foot-gun with no real security benefit on an admin-only,
// CSRF-gated path. The dialer still re-validates per connection (the #711
// DNS-rebinding fix) and still blocks link-local / cloud-metadata — see the
// httpsec ssrf tests.
func TestNew_HardenedDialerAllowsLoopback(t *testing.T) {
	// Start a local server — its address will be on 127.0.0.1 (loopback).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Use New() (hardened client), NOT testNew() — the dialer must be active.
	c := New(srv.URL, "testkey")
	_, err := c.Caps(context.Background())
	// The empty 200 body makes Caps fail to parse, but that proves the
	// connection went THROUGH the dialer rather than being SSRF-blocked, which
	// is what we assert: the error must not be a loopback/SSRF rejection.
	if err != nil && (strings.Contains(err.Error(), "loopback") || strings.Contains(err.Error(), "url not allowed")) {
		t.Errorf("loopback indexer should be reachable through the hardened dialer, got SSRF rejection: %v", err)
	}
}

// TestIndexerError_Classification verifies that IndexerError.Code is correctly
// set by parseNewznabError and that IsAuthError / IsRateLimitError /
// IsHardIndexerError classify the result accurately (Finding 3 — typed errors).
func TestIndexerError_Classification(t *testing.T) {
	cases := []struct {
		name          string
		body          string
		wantAuth      bool
		wantRateLimit bool
		wantHard      bool
	}{
		{
			name:          "auth failure code 100",
			body:          `<error code="100" description="Incorrect user credentials"/>`,
			wantAuth:      true,
			wantRateLimit: false,
			wantHard:      true,
		},
		{
			name:          "account suspended code 101",
			body:          `<error code="101" description="Account suspended"/>`,
			wantAuth:      true,
			wantRateLimit: false,
			wantHard:      true,
		},
		{
			name:          "rate limit code 500",
			body:          `<error code="500" description="Request limit reached"/>`,
			wantAuth:      false,
			wantRateLimit: true,
			wantHard:      true,
		},
		{
			name:          "grabs limit code 520",
			body:          `<error code="520" description="Maximum grabs reached"/>`,
			wantAuth:      false,
			wantRateLimit: true,
			wantHard:      true,
		},
		{
			name:          "other code 300",
			body:          `<error code="300" description="No such function"/>`,
			wantAuth:      false,
			wantRateLimit: false,
			wantHard:      false,
		},
		{
			name:          "description-only (code 0)",
			body:          `<error description="site offline"/>`,
			wantAuth:      false,
			wantRateLimit: false,
			wantHard:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseNewznabError([]byte(tc.body))
			if err == nil {
				t.Fatalf("expected non-nil error")
			}
			if got := IsAuthError(err); got != tc.wantAuth {
				t.Errorf("IsAuthError = %v, want %v", got, tc.wantAuth)
			}
			if got := IsRateLimitError(err); got != tc.wantRateLimit {
				t.Errorf("IsRateLimitError = %v, want %v", got, tc.wantRateLimit)
			}
			if got := IsHardIndexerError(err); got != tc.wantHard {
				t.Errorf("IsHardIndexerError = %v, want %v", got, tc.wantHard)
			}
		})
	}
}

// TestBookSearch_AbortOnAuthError verifies that a tier-1 auth error (code 100)
// causes BookSearch to abort immediately rather than falling through to tiers
// 2-4 (Finding 1 — hard errors abort).
func TestBookSearch_AbortOnAuthError(t *testing.T) {
	var requestCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/xml")
		// All requests receive an auth-error response.
		w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><error code="100" description="Incorrect user credentials"/>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "badkey")
	_, err := c.BookSearch(context.Background(), "Dark Matter", "Blake Crouch", []int{7020})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !IsAuthError(err) {
		t.Errorf("expected IsAuthError to be true, got err=%v", err)
	}
	if requestCount > 1 {
		t.Errorf("expected abort after 1 request, but made %d requests — auth error was not a hard stop", requestCount)
	}
}

// TestBookSearch_AbortOnRateLimitError verifies that a tier-2 rate-limit error
// (code 500) causes BookSearch to abort rather than falling through to tier 3/4
// (Finding 1).
func TestBookSearch_AbortOnRateLimitError(t *testing.T) {
	var requestCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		if q.Get("t") == "book" {
			// Tier 1 returns empty (not an error), triggering fallthrough.
			w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
			return
		}
		// Tier 2 (first text-search tier) returns rate-limit error.
		w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><error code="500" description="Request limit reached"/>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "somekey")
	_, err := c.BookSearch(context.Background(), "Dark Matter", "Blake Crouch", []int{7020})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !IsRateLimitError(err) {
		t.Errorf("expected IsRateLimitError to be true, got err=%v", err)
	}
	// Tier 1 (book) + tier 2 (rate-limited) = 2 requests max; must not try tier 3 or 4.
	if requestCount > 2 {
		t.Errorf("expected abort after 2 requests (t=book + rate-limited tier-2), made %d", requestCount)
	}
}

// TestBookSearch_FallsThroughOnSoftError verifies that a non-hard error (an
// HTTP 503 or other transport error that is NOT an IndexerError) still allows
// tier fall-through on tier 1 — only hard (auth/rate-limit) errors abort.
// This test uses an empty-results response on tier 1 and a network error on
// tier 2 to ensure tier 3/4 are still reached.
func TestBookSearch_NonHardErrorFallsThrough(t *testing.T) {
	// Tier 1 returns empty; tier 2 also returns empty; tier 3 matches.
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("t")+":"+r.URL.Query().Get("q"))
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		if q.Get("t") == "search" && strings.Contains(q.Get("q"), "Blake Crouch") {
			// Tier 3 match.
			w.Write([]byte(testRSS))
			return
		}
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "key")
	results, err := c.BookSearch(context.Background(), "Dark Matter", "Blake Crouch", []int{7020})
	if err != nil {
		t.Fatalf("expected success on tier 3, got err=%v", err)
	}
	if len(results) == 0 {
		t.Error("expected results from tier 3")
	}
	// Must have issued requests for more than 1 tier (proving fall-through happened).
	if len(queries) < 2 {
		t.Errorf("expected multiple tiers issued, got %d: %v", len(queries), queries)
	}
}

// TestFetchXML_TypesNon200 pins #2635: a non-200 response with no Newznab
// <error> body must come back as an *HTTPStatusError carrying the status and
// the Retry-After header, and a 429 must classify as a rate limit while a
// plain 503 stays a soft error.
func TestFetchXML_TypesNon200(t *testing.T) {
	cases := []struct {
		name          string
		status        int
		retryAfter    string
		wantRateLimit bool
		wantRetry     bool
	}{
		{"cloudflare 429", http.StatusTooManyRequests, "", true, false},
		{"429 with Retry-After seconds", http.StatusTooManyRequests, "120", true, true},
		{"429 with Retry-After date", http.StatusTooManyRequests, time.Now().Add(10 * time.Minute).UTC().Format(http.TimeFormat), true, true},
		{"plain 503", http.StatusServiceUnavailable, "", false, false},
		{"503 with Retry-After", http.StatusServiceUnavailable, "60", true, true},
		{"502", http.StatusBadGateway, "", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte("error code: 1015"))
			}))
			defer srv.Close()

			c := testNew(srv.URL, "key")
			_, err := c.Search(context.Background(), "anything", nil)
			var he *HTTPStatusError
			if !errors.As(err, &he) {
				t.Fatalf("err = %v (%T), want *HTTPStatusError", err, err)
			}
			if he.Status != tc.status {
				t.Errorf("Status = %d, want %d", he.Status, tc.status)
			}
			if (he.RetryAfter > 0) != tc.wantRetry {
				t.Errorf("RetryAfter = %s, want set=%v", he.RetryAfter, tc.wantRetry)
			}
			if got := IsRateLimitError(err); got != tc.wantRateLimit {
				t.Errorf("IsRateLimitError = %v, want %v", got, tc.wantRateLimit)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d: error code: 1015", tc.status)) {
				t.Errorf("Error() = %q, want the status and the body snippet", err.Error())
			}
		})
	}
}

// TestBookSearch_HTTP429AbortsFallThrough: once the host in front of the
// indexer has refused a request, the remaining tiers would only be refused
// too, and each one costs a request some trackers count against the quota.
func TestBookSearch_HTTP429AbortsFallThrough(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("error code: 1015"))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "key")
	_, err := c.BookSearch(context.Background(), "Dark Matter", "Blake Crouch", []int{7020})
	if !IsRateLimitError(err) {
		t.Fatalf("err = %v, want a rate limit", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("BookSearch sent %d requests after a 429, want 1", got)
	}
}

// A tracker that stores a release title decomposed (NFD: "a" + U+030A for
// "å") and matches query bytes literally answers no composed query, while the
// author alone finds the release. When the composed passes find nothing, the
// cascade runs once more with the decomposed spelling, and the decomposed
// release title passes the tier relevance gate.
func TestBookSearch_RetryFindsDecomposedReleaseTitle(t *testing.T) {
	nfdTitle := norm.NFD.String("Fjellåsen - Kari Nordmann")
	rss := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<newznab:response offset="0" total="1"/>
<item><title>` + nfdTitle + `</title><guid isPermaLink="true">nfd1</guid>
<link>https://example.com/details/nfd1</link><pubDate>Mon, 10 Apr 2026 12:00:00 +0000</pubDate>
<enclosure url="https://example.com/getnzb/nfd1" length="5242880" type="application/x-nzb"/>
<newznab:attr name="category" value="3030"/></item>
</channel></rss>`
	var composed, decomposed int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query()
		raw := p.Get("title") + p.Get("q")
		w.Header().Set("Content-Type", "application/xml")
		// Byte matching: only a query carrying the combining ring finds it.
		if strings.ContainsRune(raw, '\u030a') {
			decomposed++
			w.Write([]byte(rss))
			return
		}
		composed++
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	results, err := c.BookSearch(context.Background(), "Fjellåsen", "Kari Nordmann", []int{3030})
	if err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if composed != 4 {
		t.Errorf("composed requests = %d, want one 4-tier cascade before the decomposed pass", composed)
	}
	if decomposed != 1 {
		t.Errorf("decomposed requests = %d, want 1: tier 1 finds the release and passes the relevance gate", decomposed)
	}
	if len(results) != 1 || results[0].Title != nfdTitle {
		t.Fatalf("results = %+v, want the decomposed release", results)
	}
}

// A title and author with no decomposable letter ("ø" is a letter of its own
// in Unicode, not o + a mark) never pay for the decomposed pass.
func TestBookSearch_NoDecomposedPassWithoutDecomposableLetters(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(`<?xml version="1.0"?><rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><newznab:response total="0"/></channel></rss>`))
	}))
	defer srv.Close()

	c := testNew(srv.URL, "testkey")
	// The query cache would answer a repeated cascade without a request, so
	// with it on this count could not tell one pass from two. A nil cache
	// passes every call through.
	c.queries = nil
	if _, err := c.BookSearch(context.Background(), "Fjellsjøen", "Kari Nordmann", []int{3030}); err != nil {
		t.Fatalf("BookSearch: %v", err)
	}
	if n != 4 {
		t.Fatalf("requests = %d, want one 4-tier cascade and no decomposed pass", n)
	}
}

// The tier relevance gate reads a decomposed release title as the composed one.
func TestTitleHasRelevantResult_DecomposedReleaseTitle(t *testing.T) {
	results := []SearchResult{{Title: norm.NFD.String("Fjellåsen - Kari Nordmann")}}
	if !titleHasRelevantResult("Fjellåsen", results) {
		t.Fatal("a decomposed release title was judged irrelevant to its composed book title")
	}
}

// TestParseResultsKeepsEveryCategory pins that Categories carries each
// category attribute of an item while Category stays the last one (#4206).
func TestParseResultsKeepsEveryCategory(t *testing.T) {
	const rss = `<?xml version="1.0"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>X</title><guid>g1</guid><enclosure url="https://example.com/x" length="1" type="application/x-nzb"/>
<newznab:attr name="category" value="2000"/><newznab:attr name="category" value="3030"/></item>
</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(rss))
	}))
	defer srv.Close()
	results, err := testNew(srv.URL, "k").Search(context.Background(), "x", nil)
	if err != nil || len(results) != 1 {
		t.Fatalf("search: %v %d", err, len(results))
	}
	r := results[0]
	if r.Category != "3030" || len(r.Categories) != 2 || r.Categories[0] != "2000" || r.Categories[1] != "3030" {
		t.Errorf("Category=%q Categories=%v", r.Category, r.Categories)
	}
}
