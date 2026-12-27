package notifier

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vavallee/bindery/internal/models"
)

func TestApplyBookMetadata_PopulatesFieldsAndSanitizes(t *testing.T) {
	// Non-UTC timestamp verifies UTC date conversion ("1965-08-01" in UTC-5 is
	// "1965-08-02" in UTC).
	loc := time.FixedZone("UTC-5", -5*3600)
	rel := time.Date(1965, 8, 1, 22, 30, 0, 0, loc)
	book := &models.Book{
		ID:          42,
		AuthorID:    7,
		Title:       "Dune @everyone [Book 1]",
		Description: "<p>Set on <b>Arrakis</b> &amp; featuring <a href=\"https://evil.example\">@here</a> [spoiler].</p>",
		ImageURL:    "https://covers.openlibrary.org/b/id/12345-L.jpg",
		ReleaseDate: &rel,
		Narrator:    "Scott Brick, Simon Vance",
	}
	author := &models.Author{
		ID:   9,
		Name: "Frank <@U123> Herbert",
	}

	payload := map[string]interface{}{"title": "Dune.1965.M4B", "size": int64(512000)}
	ApplyBookMetadata(payload, book, author, BookMetadataOptions{
		MediaType:        models.MediaTypeAudiobook,
		IncludeAuthor:    true,
		EditionNarrators: []string{"Scott Brick", "Orlagh Cassidy"},
		IncludeBookTitle: true,
	})

	if payload["bookId"] != int64(42) {
		t.Errorf("bookId = %#v, want int64(42)", payload["bookId"])
	}
	if payload["authorId"] != int64(9) {
		t.Errorf("authorId = %#v, want int64(9)", payload["authorId"])
	}
	if got, _ := payload["author"].(string); got != SafeText(author.Name, bookMetaMaxAuthorRunes) || strings.ContainsAny(got, "<>@") {
		t.Errorf("author = %q, want SafeText sanitized", got)
	}
	if got, _ := payload["bookTitle"].(string); got != SafeText(book.Title, bookMetaMaxTitleRunes) || strings.ContainsAny(got, "@[]") {
		t.Errorf("bookTitle = %q, want SafeText sanitized", got)
	}
	if payload["mediaType"] != models.MediaTypeAudiobook {
		t.Errorf("mediaType = %#v, want %q", payload["mediaType"], models.MediaTypeAudiobook)
	}
	if payload["releaseDate"] != "1965-08-02" {
		t.Errorf("releaseDate = %#v, want %q", payload["releaseDate"], "1965-08-02")
	}
	gotDesc, _ := payload["description"].(string)
	if strings.Contains(gotDesc, "<p>") || strings.Contains(gotDesc, "\uFF1Cp\uFF1E") {
		t.Errorf("description leaked HTML tag: %q", gotDesc)
	}
	if strings.ContainsAny(gotDesc, "@[]<>") || strings.Contains(gotDesc, "://") {
		t.Errorf("description leaked unsanitized chat markup: %q", gotDesc)
	}
	if !strings.Contains(gotDesc, "Set on Arrakis & featuring") {
		t.Errorf("description = %q, want stripped plain text with unescaped ampersand", gotDesc)
	}
	if payload["imageUrl"] != "https://covers.openlibrary.org/b/id/12345-L.jpg" {
		t.Errorf("imageUrl = %#v, want upstream cover URL", payload["imageUrl"])
	}
	if payload["narrator"] != "Scott Brick, Orlagh Cassidy" {
		t.Errorf("narrator = %#v, want edition narrators via EffectiveNarrators", payload["narrator"])
	}
}

func TestApplyBookMetadata_EdgeCasesAndOmissions(t *testing.T) {
	// Nil payload is a no-op.
	ApplyBookMetadata(nil, &models.Book{ID: 1}, &models.Author{ID: 2, Name: "A"}, BookMetadataOptions{MediaType: models.MediaTypeEbook})

	t.Run("nil book with author and concrete mediaType when IncludeAuthor enabled", func(t *testing.T) {
		p := map[string]interface{}{"title": "Dune.epub"}
		ApplyBookMetadata(p, nil, &models.Author{ID: 8, Name: "Frank Herbert"}, BookMetadataOptions{
			MediaType:        models.MediaTypeEbook,
			IncludeAuthor:    true,
			IncludeBookTitle: true,
		})
		if p["author"] != "Frank Herbert" {
			t.Errorf("author = %#v, want Frank Herbert", p["author"])
		}
		if p["authorId"] != int64(8) {
			t.Errorf("authorId = %#v, want 8", p["authorId"])
		}
		if p["mediaType"] != models.MediaTypeEbook {
			t.Errorf("mediaType = %#v, want ebook", p["mediaType"])
		}
		for _, absent := range []string{"bookId", "bookTitle", "releaseDate", "description", "imageUrl", "narrator"} {
			if _, ok := p[absent]; ok {
				t.Errorf("unexpected key %q = %#v for nil book", absent, p[absent])
			}
		}
	})

	t.Run("IncludeAuthor false omits author and preserves pre-existing raw or empty author", func(t *testing.T) {
		book := &models.Book{
			ID:       5,
			AuthorID: 11,
			Title:    "Dune @everyone",
			Author:   &models.Author{ID: 12, Name: "Frank <@U123> Herbert"},
		}
		// Manual grab shape: no pre-existing author key must stay absent while authorId is added.
		manual := map[string]interface{}{"title": "Dune.epub"}
		ApplyBookMetadata(manual, book, book.Author, BookMetadataOptions{
			MediaType:        models.MediaTypeEbook,
			IncludeBookTitle: true,
		})
		if _, ok := manual["author"]; ok {
			t.Errorf("IncludeAuthor=false added unexpected author = %#v", manual["author"])
		}
		if manual["authorId"] != int64(12) {
			t.Errorf("authorId = %#v, want 12", manual["authorId"])
		}

		// Auto-grab shape with raw markup: existing raw author stays untouched, new fields stay sanitized.
		rawAuthor := "Frank <@U123> Herbert"
		autoRaw := map[string]interface{}{"title": "Dune.epub", "author": rawAuthor}
		ApplyBookMetadata(autoRaw, book, book.Author, BookMetadataOptions{
			MediaType:        models.MediaTypeEbook,
			IncludeBookTitle: true,
		})
		if autoRaw["author"] != rawAuthor {
			t.Errorf("author = %#v, want untouched raw %q", autoRaw["author"], rawAuthor)
		}
		if got, _ := autoRaw["bookTitle"].(string); got != SafeText(book.Title, bookMetaMaxTitleRunes) {
			t.Errorf("bookTitle = %q, want SafeText sanitized", got)
		}

		// Auto-grab shape with empty string author: key stays present as "".
		autoEmpty := map[string]interface{}{"title": "Dune.epub", "author": ""}
		ApplyBookMetadata(autoEmpty, book, nil, BookMetadataOptions{
			MediaType:        models.MediaTypeEbook,
			IncludeBookTitle: true,
		})
		if v, ok := autoEmpty["author"]; !ok || v != "" {
			t.Errorf("author = (%#v, %v), want (\"\", true)", v, ok)
		}
	})

	t.Run("ebook omits narrator even on dual-format book", func(t *testing.T) {
		zeroTime := time.Time{}
		p := map[string]interface{}{"title": "Dune"}
		ApplyBookMetadata(p, &models.Book{
			ID:          10,
			AuthorID:    3,
			Title:       "Dune",
			MediaType:   models.MediaTypeBoth,
			Narrator:    "Scott Brick",
			ImageURL:    "bindery-cover:deadbeef.jpg",
			ReleaseDate: &zeroTime,
			Description: "   <p>  </p>   ",
		}, nil, BookMetadataOptions{
			MediaType:        models.MediaTypeEbook,
			IncludeAuthor:    true,
			EditionNarrators: []string{"Orlagh Cassidy"},
			IncludeBookTitle: false,
		})
		if p["bookId"] != int64(10) || p["authorId"] != int64(3) || p["mediaType"] != models.MediaTypeEbook {
			t.Fatalf("unexpected base metadata: %+v", p)
		}
		for _, absent := range []string{"author", "bookTitle", "releaseDate", "description", "imageUrl", "narrator"} {
			if _, ok := p[absent]; ok {
				t.Errorf("unexpected key %q = %#v", absent, p[absent])
			}
		}
	})

	t.Run("author precedence uses book.Author when author arg is nil", func(t *testing.T) {
		p := map[string]interface{}{}
		ApplyBookMetadata(p, &models.Book{
			ID:       5,
			AuthorID: 11,
			Author:   &models.Author{ID: 12, Name: "Ursula K. Le Guin"},
			Narrator: "Rob Inglis",
		}, nil, BookMetadataOptions{
			MediaType:     models.MediaTypeAudiobook,
			IncludeAuthor: true,
		})
		if p["authorId"] != int64(12) {
			t.Errorf("authorId = %#v, want 12 from book.Author", p["authorId"])
		}
		if p["author"] != "Ursula K. Le Guin" {
			t.Errorf("author = %#v, want Ursula K. Le Guin", p["author"])
		}
		if p["narrator"] != "Rob Inglis" {
			t.Errorf("narrator = %#v, want Rob Inglis fallback from book.Narrator", p["narrator"])
		}
	})

	t.Run("unknown or both mediaType omitted and zero IDs omitted", func(t *testing.T) {
		p := map[string]interface{}{}
		ApplyBookMetadata(p, &models.Book{
			ID:       0,
			AuthorID: 0,
			Narrator: "Scott Brick",
		}, &models.Author{ID: 0, Name: "   "}, BookMetadataOptions{
			MediaType:     models.MediaTypeBoth,
			IncludeAuthor: true,
		})
		if len(p) != 0 {
			t.Errorf("expected empty payload, got %+v", p)
		}
	})

	t.Run("description capped at 1000 runes", func(t *testing.T) {
		exact := strings.Repeat("a", bookMetaMaxDescriptionRunes)
		over := strings.Repeat("b", bookMetaMaxDescriptionRunes+250)

		p1 := map[string]interface{}{}
		ApplyBookMetadata(p1, &models.Book{ID: 1, Description: exact}, nil, BookMetadataOptions{})
		if got, _ := p1["description"].(string); utf8.RuneCountInString(got) != bookMetaMaxDescriptionRunes {
			t.Errorf("exact cap len = %d, want %d", utf8.RuneCountInString(got), bookMetaMaxDescriptionRunes)
		}

		p2 := map[string]interface{}{}
		ApplyBookMetadata(p2, &models.Book{ID: 2, Description: over}, nil, BookMetadataOptions{})
		if got, _ := p2["description"].(string); utf8.RuneCountInString(got) != bookMetaMaxDescriptionRunes {
			t.Errorf("over cap len = %d, want %d", utf8.RuneCountInString(got), bookMetaMaxDescriptionRunes)
		}
	})
}

func TestPublicImageURL(t *testing.T) {
	maxURL := "https://covers.example.com/" + strings.Repeat("x", bookMetaMaxImageURLBytes-len("https://covers.example.com/"))
	tooLongURL := maxURL + "y"

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"openlibrary", "https://covers.openlibrary.org/b/id/8675309-L.jpg", "https://covers.openlibrary.org/b/id/8675309-L.jpg"},
		{"hardcover with query", "  https://assets.hardcover.app/cover.jpg?w=400&fmt=webp  ", "https://assets.hardcover.app/cover.jpg?w=400&fmt=webp"},
		{"public ipv4", "https://93.184.216.34/cover.jpg", "https://93.184.216.34/cover.jpg"},
		{"public ipv6", "https://[2606:2800:220:1:248:1893:25c8:1946]/cover.jpg", "https://[2606:2800:220:1:248:1893:25c8:1946]/cover.jpg"},
		{"max length 2048", maxURL, maxURL},
		{"empty", "", ""},
		{"whitespace only", "   \t  ", ""},
		{"over max length", tooLongURL, ""},
		{"embedded space", "https://covers.example.com/my cover.jpg", ""},
		{"embedded newline", "https://covers.example.com/a\nb.jpg", ""},
		{"control char", "https://covers.example.com/a\x00b.jpg", ""},
		{"bidi format rune", "https://covers.example.com/a\u202eb.jpg", ""},
		{"replacement rune", "https://covers.example.com/a\uFFFDb.jpg", ""},
		{"malformed url", "https://[::1", ""},
		{"http scheme rejected", "http://covers.openlibrary.org/b/id/1-L.jpg", ""},
		{"bindery-cover ref", "bindery-cover:deadbeef.jpg", ""},
		{"relative api proxy", "/api/v1/images?url=https%3A%2F%2Fcovers.openlibrary.org%2Fb%2Fid%2F1-L.jpg", ""},
		{"file scheme", "file:///etc/passwd", ""},
		{"javascript scheme", "javascript:alert(1)", ""},
		{"userinfo credentials", "https://user:pass@covers.example.com/a.jpg", ""},
		{"empty host", "https:///cover.jpg", ""},
		{"dot host", "https://./cover.jpg", ""},
		{"ipv6 zone id", "https://[fe80::1%25eth0]/cover.jpg", ""},
		{"localhost", "https://localhost/cover.jpg", ""},
		{"localhost trailing dot", "https://localhost./cover.jpg", ""},
		{"sub localhost", "https://img.localhost/cover.jpg", ""},
		{"dot local", "https://bindery.local/cover.jpg", ""},
		{"dot internal", "https://bindery.internal/cover.jpg", ""},
		{"dot lan", "https://nas.lan/cover.jpg", ""},
		{"dot home arpa", "https://server.home.arpa/cover.jpg", ""},
		{"single label docker host", "https://bindery/cover.jpg", ""},
		{"leading dot host", "https://.example.com/cover.jpg", ""},
		{"double dot host", "https://a..example.com/cover.jpg", ""},
		{"shortened ipv4", "https://127.1/cover.jpg", ""},
		{"octal ipv4", "https://0177.0.0.1/cover.jpg", ""},
		{"decimal ipv4", "https://2130706433/cover.jpg", ""},
		{"loopback ipv4", "https://127.0.0.1/cover.jpg", ""},
		{"loopback ipv6", "https://[::1]/cover.jpg", ""},
		{"unspecified ipv4", "https://0.0.0.0/cover.jpg", ""},
		{"rfc1918 10", "https://10.0.0.5/cover.jpg", ""},
		{"rfc1918 172", "https://172.16.0.5/cover.jpg", ""},
		{"rfc1918 192", "https://192.168.1.5/cover.jpg", ""},
		{"cloud metadata", "https://169.254.169.254/latest/meta-data/", ""},
		{"ipv6 ula", "https://[fd00::1]/cover.jpg", ""},
		{"ipv4 mapped loopback", "https://[::ffff:127.0.0.1]/cover.jpg", ""},
		{"cgnat", "https://100.64.0.1/cover.jpg", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PublicImageURL(tc.in); got != tc.want {
				t.Errorf("PublicImageURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestApplyBookMetadata_ExistingPayloadKeysUnchanged guards backwards
// compatibility per #4683: every pre-existing key and normalized value on
// bookImported, upgrade, auto-grabbed, and free-text manual grabbed payloads
// stays identical when additive book metadata is attached.
func TestApplyBookMetadata_ExistingPayloadKeysUnchanged(t *testing.T) {
	rel := time.Date(1965, 8, 1, 0, 0, 0, 0, time.UTC)
	book := &models.Book{
		ID:          77,
		AuthorID:    19,
		Title:       "Dune",
		Description: "<p>A desert planet called Arrakis.</p>",
		ImageURL:    "https://covers.openlibrary.org/b/id/8675309-L.jpg",
		ReleaseDate: &rel,
		Narrator:    "Scott Brick",
	}
	author := &models.Author{ID: 19, Name: "Frank Herbert"}
	contentCheck := map[string]interface{}{"kind": "ebook", "bookTitle": "Dune"}

	cases := []struct {
		name  string
		event string
		base  map[string]interface{}
		book  *models.Book
		auth  *models.Author
		opts  BookMetadataOptions
	}{
		{
			name:  "bookImported ebook",
			event: EventBookImported,
			base: map[string]interface{}{
				"title":        "Dune",
				"format":       models.MediaTypeEbook,
				"contentCheck": contentCheck,
			},
			book: book,
			auth: author,
			opts: BookMetadataOptions{MediaType: models.MediaTypeEbook, IncludeAuthor: true},
		},
		{
			name:  "bookImported audiobook",
			event: EventBookImported,
			base: map[string]interface{}{
				"title":        "Dune",
				"format":       models.MediaTypeAudiobook,
				"path":         "/audiobooks/Frank Herbert/Dune",
				"skippedFiles": []string{"cover.jpg"},
			},
			book: book,
			auth: author,
			opts: BookMetadataOptions{MediaType: models.MediaTypeAudiobook, IncludeAuthor: true},
		},
		{
			name:  "upgrade ebook",
			event: EventUpgrade,
			base: map[string]interface{}{
				"title":         "Dune",
				"format":        "epub",
				"replacedFiles": 1,
				"contentCheck":  contentCheck,
			},
			book: book,
			auth: author,
			opts: BookMetadataOptions{MediaType: models.MediaTypeEbook, IncludeAuthor: true},
		},
		{
			name:  "auto grabbed preserves raw author",
			event: EventGrabbed,
			base: map[string]interface{}{
				"title":  "Frank Herbert - Dune [EPUB]",
				"size":   int64(2048000),
				"author": "Frank <@U123> Herbert",
			},
			book: book,
			auth: author,
			opts: BookMetadataOptions{
				MediaType:        models.MediaTypeEbook,
				IncludeBookTitle: true,
			},
		},
		{
			name:  "auto grabbed preserves empty author",
			event: EventGrabbed,
			base: map[string]interface{}{
				"title":  "Frank Herbert - Dune [EPUB]",
				"size":   int64(2048000),
				"author": "",
			},
			book: book,
			auth: author,
			opts: BookMetadataOptions{
				MediaType:        models.MediaTypeEbook,
				IncludeBookTitle: true,
			},
		},
		{
			name:  "book-linked manual grabbed keeps item-only message",
			event: EventGrabbed,
			base: map[string]interface{}{
				"title": "Frank Herbert - Dune [EPUB]",
				"size":  int64(2048000),
			},
			book: book,
			auth: author,
			opts: BookMetadataOptions{
				MediaType:        models.MediaTypeEbook,
				IncludeBookTitle: true,
			},
		},
		{
			name:  "free-text manual grabbed",
			event: EventGrabbed,
			base: map[string]interface{}{
				"title": "Some Unmatched Release",
				"size":  int64(1024000),
			},
			book: nil,
			auth: nil,
			opts: BookMetadataOptions{IncludeBookTitle: true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := normalizeEventPayload(tc.event, tc.base)

			enrichedIn := make(map[string]interface{}, len(tc.base))
			for k, v := range tc.base {
				enrichedIn[k] = v
			}
			ApplyBookMetadata(enrichedIn, tc.book, tc.auth, tc.opts)
			after := normalizeEventPayload(tc.event, enrichedIn)

			for k, want := range before {
				got, ok := after[k]
				if !ok {
					t.Errorf("existing key %q was removed (want %#v)", k, want)
					continue
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("existing key %q changed: got %#v, want %#v", k, got, want)
				}
			}
		})
	}
}

func TestSend_BookMetadataWireCompatibility(t *testing.T) {
	rel := time.Date(1965, 8, 1, 0, 0, 0, 0, time.UTC)
	book := &models.Book{
		ID:          42,
		AuthorID:    9,
		Title:       "Dune",
		Description: "<p>Desert planet.</p>",
		ImageURL:    "https://covers.openlibrary.org/b/id/8675309-L.jpg",
		ReleaseDate: &rel,
		Narrator:    "Scott Brick",
	}
	author := &models.Author{ID: 9, Name: "Frank Herbert"}

	t.Run("apprise strips format while keeping mediaFormat mediaType and metadata", func(t *testing.T) {
		var gotBody []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		in := map[string]interface{}{"title": "Dune", "format": models.MediaTypeAudiobook}
		ApplyBookMetadata(in, book, author, BookMetadataOptions{
			MediaType:     models.MediaTypeAudiobook,
			IncludeAuthor: true,
		})

		n := testNotifier(&http.Client{})
		if err := n.send(context.Background(), &models.Notification{URL: srv.URL + "/notify/bindery"}, normalizeEventPayload(EventBookImported, in)); err != nil {
			t.Fatalf("send: %v", err)
		}
		var got map[string]interface{}
		if err := json.Unmarshal(gotBody, &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if _, hasFormat := got["format"]; hasFormat {
			t.Errorf("apprise payload retained reserved format key: %+v", got)
		}
		if got["mediaFormat"] != models.MediaTypeAudiobook || got["mediaType"] != models.MediaTypeAudiobook {
			t.Errorf("mediaFormat=%v mediaType=%v, want audiobook", got["mediaFormat"], got["mediaType"])
		}
		if got["body"] != "Dune (audiobook)" || got["author"] != "Frank Herbert" || got["imageUrl"] != book.ImageURL || got["narrator"] != "Scott Brick" {
			t.Errorf("unexpected apprise body: %+v", got)
		}
	})

	t.Run("ntfy posts topic to root with metadata intact", func(t *testing.T) {
		var gotPath string
		var gotBody []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		in := map[string]interface{}{"title": "Frank Herbert - Dune [EPUB]", "size": int64(4096), "author": "Frank Herbert"}
		ApplyBookMetadata(in, book, author, BookMetadataOptions{
			MediaType:        models.MediaTypeEbook,
			IncludeBookTitle: true,
		})

		n := testNotifier(&http.Client{})
		notif := &models.Notification{URL: srv.URL + "/books", Topic: "books"}
		if err := n.send(context.Background(), notif, normalizeEventPayload(EventGrabbed, in)); err != nil {
			t.Fatalf("send: %v", err)
		}
		if gotPath != "/" {
			t.Errorf("path = %q, want /", gotPath)
		}
		var got map[string]interface{}
		if err := json.Unmarshal(gotBody, &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got["topic"] != "books" || got["bookTitle"] != "Dune" || got["message"] != "Frank Herbert - Dune [EPUB] · Frank Herbert" {
			t.Errorf("unexpected ntfy body: %+v", got)
		}
	})

	t.Run("outbox round-trip preserves exact int64 IDs and metadata", func(t *testing.T) {
		f := newOutboxFixture(t)
		got := make(chan string, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got <- string(b)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		target := &models.Notification{Name: "hook", URL: srv.URL, OnImport: true, Enabled: true}
		if err := f.repo.Create(context.Background(), target); err != nil {
			t.Fatal(err)
		}

		bigBook := *book
		bigBook.ID = 9007199254740993
		bigAuthor := &models.Author{ID: 9007199254740995, Name: "Frank Herbert"}
		in := map[string]interface{}{"title": "Dune", "format": models.MediaTypeEbook}
		ApplyBookMetadata(in, &bigBook, bigAuthor, BookMetadataOptions{
			MediaType:     models.MediaTypeEbook,
			IncludeAuthor: true,
		})

		f.n.Send(context.Background(), EventBookImported, in)
		f.n.inflight.Wait()

		body := <-got
		for _, wantSubstr := range []string{
			`"bookId":9007199254740993`,
			`"authorId":9007199254740995`,
			`"author":"Frank Herbert"`,
			`"releaseDate":"1965-08-01"`,
			`"description":"Desert planet."`,
			`"imageUrl":"https://covers.openlibrary.org/b/id/8675309-L.jpg"`,
			`"mediaType":"ebook"`,
		} {
			if !strings.Contains(body, wantSubstr) {
				t.Errorf("outbox body missing %s: %s", wantSubstr, body)
			}
		}
	})
}

func TestIsAllASCIIDigits(t *testing.T) {
	if isAllASCIIDigits("") {
		t.Error("empty string should be false")
	}
	if !isAllASCIIDigits("12345") {
		t.Error("digits should be true")
	}
	if isAllASCIIDigits("12a45") {
		t.Error("alphanumeric should be false")
	}
}
