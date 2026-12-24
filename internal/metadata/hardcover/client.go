// Package hardcover provides a read-only GraphQL client for hardcover.app,
// used as a metadata enricher for community ratings and series data.
package hardcover

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

const (
	graphqlURL = "https://api.hardcover.app/v1/graphql"
	idPrefix   = "hc:"

	authorWorksPageSize = 100
	authorWorksMaxBooks = 500
	editionsPageSize    = 100
	editionsMaxCount    = 1000

	hardcoverSuccessResponseBodyLimit = 8 << 20

	// hardcoverErrorResponseBodyLimit caps how much of a non-200 body we read.
	// Only parsed JSON fields ever reach the error message, so this needs to
	// cover Hardcover's error envelope and nothing more.
	hardcoverErrorResponseBodyLimit = 4 << 10

	// hardcoverErrorDetailLimit caps how much upstream text we quote back.
	hardcoverErrorDetailLimit = 200
)

// Client implements metadata.Provider for Hardcover.app using its GraphQL API.
// As of 2026 the endpoint rejects unauthenticated requests with
// {"error":"Unable to verify token"} for every query — including plain
// search — so a token must be set via WithToken, WithTokenSource, or
// NewAuthenticated for any call to succeed.
type Client struct {
	http        *http.Client
	token       string // API token; required for all queries (search included)
	tokenSource func(context.Context) string
	// throttle paces requests. It is shared, not per-client: Hardcover's
	// limit is per account, and this process may hold several clients
	// (aggregator, list syncer, import-list browse, the settings test
	// button) all spending the same budget. Every copy below carries the
	// pointer forward; TestThrottleSharedAcrossClientCopies guards that.
	throttle   *throttle
	dailyQuota *DailyQuota
	// tagsGate remembers a Hardcover rejection of cached_tags; shared
	// process wide like throttle, see cachedTagsGate.
	tagsGate *cachedTagsGate
}

// NormalizeAPIToken accepts either the raw token copied from Hardcover or an
// Authorization-style value such as "Bearer <token>" and returns the raw token.
func NormalizeAPIToken(value string) string {
	token := strings.TrimSpace(value)
	for {
		token = strings.Trim(strings.TrimSpace(token), `"'`+"`")
		lower := strings.ToLower(token)
		switch {
		case strings.HasPrefix(lower, "authorization:"):
			token = strings.TrimSpace(token[len("authorization:"):])
			continue
		case strings.HasPrefix(lower, "authorization="):
			token = strings.TrimSpace(token[len("authorization="):])
			continue
		}
		if strings.EqualFold(token, "Bearer") {
			return ""
		}
		fields := strings.Fields(token)
		if len(fields) < 2 || !strings.EqualFold(fields[0], "Bearer") {
			break
		}
		token = strings.TrimSpace(token[len(fields[0]):])
	}
	return token
}

// New creates a new Hardcover client.
func New() *Client {
	return &Client{
		http:     &http.Client{Timeout: 15 * time.Second, Transport: httpsec.MetadataTransport()},
		throttle: defaultThrottle,
		tagsGate: defaultCachedTagsGate,
	}
}

// WithToken returns a copy of the client configured to use the given API token.
// Required for authenticated queries such as GetUserWishlist.
func (c *Client) WithToken(token string) *Client {
	return &Client{http: c.http, token: token, throttle: c.pacer(), dailyQuota: c.dailyQuota, tagsGate: c.tagsGate}
}

// WithTokenSource returns a copy of the client that resolves an API token
// for each request. It is used for UI-managed credentials that can change
// while the process is running.
func (c *Client) WithTokenSource(source func(context.Context) string) *Client {
	return &Client{http: c.http, token: c.token, tokenSource: source, throttle: c.pacer(), dailyQuota: c.dailyQuota, tagsGate: c.tagsGate}
}

// WithTransport returns a copy of the client that sends its requests through
// rt. Tests outside this package use it to stand in for Hardcover.
func (c *Client) WithTransport(rt http.RoundTripper) *Client {
	clone := *c
	clone.http = &http.Client{Timeout: c.http.Timeout, Transport: rt}
	return &clone
}

// NewAuthenticated creates a new client that sends Authorization: Bearer <token>
// for authenticated queries (e.g. reading user lists).
func NewAuthenticated(token string) *Client {
	return &Client{
		// Honor BINDERY_OUTBOUND_PROXY like New(); without the proxy transport,
		// the Hardcover list syncer and import-list browse (the callers of
		// NewAuthenticated) dial hardcover.app directly while every other
		// Hardcover call is proxied (#proxy-bypass).
		http:     &http.Client{Timeout: 15 * time.Second, Transport: httpsec.MetadataTransport()},
		token:    token,
		throttle: defaultThrottle,
		tagsGate: defaultCachedTagsGate,
	}
}

func (c *Client) Name() string { return "hardcover" }

func (c *Client) SearchAuthors(ctx context.Context, query string) ([]models.Author, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}
	gql := `query SearchAuthors($query: String!, $queryType: String!, $perPage: Int!) {
		search(query: $query, query_type: $queryType, per_page: $perPage) {
			results
		}
	}`
	var resp struct {
		Data struct {
			Search struct {
				Results json.RawMessage `json:"results"`
			} `json:"search"`
		} `json:"data"`
	}
	if err := c.query(ctx, gql, map[string]any{
		"query":     query,
		"queryType": "Author",
		"perPage":   20,
	}, &resp); err != nil {
		return nil, fmt.Errorf("hardcover search authors: %w", err)
	}
	docs := parseAuthorSearchResults(resp.Data.Search.Results)
	authors := make([]models.Author, 0, len(docs))
	for _, a := range docs {
		authors = append(authors, c.toAuthor(a))
	}
	return authors, nil
}

func (c *Client) SearchBooks(ctx context.Context, query string) ([]models.Book, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}
	gql := `query SearchBooks($query: String!, $queryType: String!, $perPage: Int!) {
		search(query: $query, query_type: $queryType, per_page: $perPage) {
			results
		}
	}`
	var resp struct {
		Data struct {
			Search struct {
				Results json.RawMessage `json:"results"`
			} `json:"search"`
		} `json:"data"`
	}
	if err := c.query(ctx, gql, map[string]any{
		"query":     query,
		"queryType": "Book",
		"perPage":   20,
	}, &resp); err != nil {
		return nil, fmt.Errorf("hardcover search books: %w", err)
	}
	docs := parseBookSearchResults(resp.Data.Search.Results)
	books := make([]models.Book, 0, len(docs))
	for _, b := range docs {
		books = append(books, c.toBook(b))
	}
	return books, nil
}

func (c *Client) GetAuthor(ctx context.Context, foreignID string) (*models.Author, error) {
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}
	id := strings.TrimPrefix(foreignID, idPrefix)
	const slugGQL = `query GetAuthor($slug: String!) {
		authors(where: {slug: {_eq: $slug}}, limit: 1) {
			id
			name
			slug
			bio
			image { url }
		}
	}`
	const idGQL = `query GetAuthor($id: Int!) {
		authors(where: {id: {_eq: $id}}, limit: 1) {
			id
			name
			slug
			bio
			image { url }
		}
	}`
	fetch := func(gql string, vars map[string]any) (*models.Author, error) {
		var resp struct {
			Data struct {
				Authors []hcAuthor `json:"authors"`
			} `json:"data"`
		}
		if err := c.query(ctx, gql, vars, &resp); err != nil {
			return nil, fmt.Errorf("hardcover get author: %w", err)
		}
		if len(resp.Data.Authors) == 0 {
			return nil, nil
		}
		a := c.toAuthor(resp.Data.Authors[0])
		return &a, nil
	}

	// Prefer the slug lookup. A purely numeric value is ambiguous — it may be a
	// numeric slug or the DB-id fallback toAuthor emits when the slug is empty —
	// so only fall back to a primary-key lookup when the slug matches nothing
	// (#1256). The old code always took the id branch for numeric values,
	// returning the wrong author for any numeric slug.
	author, err := fetch(slugGQL, map[string]any{"slug": id})
	if err != nil || author != nil {
		return author, err
	}
	if numericID, ok := hardcoverNumericID(id); ok {
		return fetch(idGQL, map[string]any{"id": numericID})
	}
	return nil, nil
}

func (c *Client) GetBook(ctx context.Context, foreignID string) (*models.Book, error) {
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}
	id := strings.TrimPrefix(foreignID, idPrefix)
	const slugGQL = `query GetBook($slug: String!) {
		books(where: {slug: {_eq: $slug}}, limit: 1) {
			id
			title
			slug
			description
			image { url }
			release_date
			release_year
			ratings_count
			rating
			cached_tags(path: "Genre")
			default_audio_edition_id
			default_ebook_edition_id
			book_series(order_by: { position: asc }) {
				position
				series { id name }
			}
			contributions {
				contribution
				author { id name slug }
			}
		}
	}`
	const idGQL = `query GetBook($id: Int!) {
		books(where: {id: {_eq: $id}}, limit: 1) {
			id
			title
			slug
			description
			image { url }
			release_date
			release_year
			ratings_count
			rating
			cached_tags(path: "Genre")
			default_audio_edition_id
			default_ebook_edition_id
			book_series(order_by: { position: asc }) {
				position
				series { id name }
			}
			contributions {
				contribution
				author { id name slug }
			}
		}
	}`
	fetch := func(gql string, vars map[string]any) (*models.Book, error) {
		var resp struct {
			Data struct {
				Books []hcBook `json:"books"`
			} `json:"data"`
		}
		if err := c.query(ctx, gql, vars, &resp); err != nil {
			return nil, fmt.Errorf("hardcover get book: %w", err)
		}
		if len(resp.Data.Books) == 0 {
			return nil, nil
		}
		b := c.toBook(resp.Data.Books[0])
		// This query does not ask for the language, so an empty value here
		// says nothing about the book (#3104). Genres are known only when
		// cached_tags came back readable; toBook marks them otherwise.
		b.UnknownFields = append(b.UnknownFields, models.BookFieldLanguage)
		return &b, nil
	}

	// Prefer the slug lookup. A purely numeric value is ambiguous — it may be a
	// numeric slug (e.g. "1984", "2001") or the DB-id fallback toBook emits when
	// the slug is empty — so only fall back to a primary-key lookup when the slug
	// matches nothing (#1256). The old code always took the id branch for numeric
	// values, so GetBook("hc:1984") fetched whatever book had database id 1984.
	book, err := fetch(slugGQL, map[string]any{"slug": id})
	if err != nil || book != nil {
		return book, err
	}
	if numericID, ok := hardcoverNumericID(id); ok {
		return fetch(idGQL, map[string]any{"id": numericID})
	}
	return nil, nil
}

func (c *Client) GetBookByISBN(ctx context.Context, isbn string) (*models.Book, error) {
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}
	gql := `query GetBookByISBN($isbn: String!) {
		editions(where: {_or: [{isbn_10: {_eq: $isbn}}, {isbn_13: {_eq: $isbn}}]}, limit: 1) {
			language { language }
			book {
				id
				title
				slug
				description
				image { url }
				release_date
				release_year
				ratings_count
				rating
				cached_tags(path: "Genre")
				default_audio_edition_id
				default_ebook_edition_id
				book_series(order_by: { position: asc }) {
					position
					series { id name }
				}
				contributions {
					contribution
					author { id name slug }
				}
			}
		}
	}`
	var resp struct {
		Data struct {
			Editions []struct {
				Language *hcLanguage `json:"language"`
				Book     hcBook      `json:"book"`
			} `json:"editions"`
		} `json:"data"`
	}
	if err := c.query(ctx, gql, map[string]any{"isbn": isbn}, &resp); err != nil {
		return nil, fmt.Errorf("hardcover get book by isbn: %w", err)
	}
	if len(resp.Data.Editions) == 0 {
		return nil, nil
	}
	ed := resp.Data.Editions[0]
	b := c.toBook(ed.Book)
	if language := hardcoverLanguageName(ed.Language); language != "" {
		b.Language = language
	}
	return &b, nil
}
