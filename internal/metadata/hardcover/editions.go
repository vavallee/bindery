package hardcover

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func (c *Client) GetEditions(ctx context.Context, bookForeignID string) ([]models.Edition, error) {
	id := strings.TrimSpace(strings.TrimPrefix(bookForeignID, idPrefix))
	if id == "" {
		return nil, nil
	}
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}

	const slugGQL = `query GetEditions($slug: String!, $limit: Int!, $offset: Int!) {
		editions(
			where: {book: {slug: {_eq: $slug}}},
			limit: $limit,
			offset: $offset,
			order_by: {id: asc}
		) {
			id
			title
			isbn_10
			isbn_13
			asin
			publisher { name }
			release_date
			release_year
			physical_format
			edition_format
			edition_information
			pages
			image { url }
			language { language }
			reading_format { format }
			audio_seconds
			book { title }
		}
	}`
	// Prefer the slug lookup; only fall back to a book_id lookup when the slug
	// matches no editions, since a numeric value is ambiguous between a numeric
	// slug and the DB-id fallback (#1256). The old code queried book_id directly
	// for any numeric value, returning the editions of an unrelated book.
	editions, err := c.fetchEditionPages(ctx, slugGQL, map[string]any{"slug": id})
	if err != nil || len(editions) > 0 {
		return editions, err
	}
	if numericID, ok := hardcoverNumericID(id); ok {
		return c.fetchEditionPages(ctx, editionsByBookIDGQL, map[string]any{"bookID": numericID})
	}
	return editions, nil
}

const editionsByBookIDGQL = `query GetEditions($bookID: Int!, $limit: Int!, $offset: Int!) {
	editions(
		where: {book_id: {_eq: $bookID}},
		limit: $limit,
		offset: $offset,
		order_by: {id: asc}
	) {
		id
		title
		isbn_10
		isbn_13
		asin
		publisher { name }
		release_date
		release_year
		physical_format
		edition_format
		edition_information
		pages
		image { url }
		language { language }
		reading_format { format }
		audio_seconds
		book { title }
	}
}`

// fetchEditionPages pages one per book editions query at editionsPageSize rows,
// to editionsMaxCount rows. gql must take $limit and $offset.
func (c *Client) fetchEditionPages(ctx context.Context, gql string, vars map[string]any) ([]models.Edition, error) {
	editions := make([]models.Edition, 0, editionsPageSize)
	for offset := 0; offset < editionsMaxCount; offset += editionsPageSize {
		vars["limit"] = editionsPageSize
		vars["offset"] = offset
		var resp struct {
			Data struct {
				Editions []hcEdition `json:"editions"`
			} `json:"data"`
		}
		if err := c.query(ctx, gql, vars, &resp); err != nil {
			return nil, fmt.Errorf("hardcover get editions: %w", err)
		}
		for _, e := range resp.Data.Editions {
			editions = append(editions, hardcoverEditionToModel(e))
		}
		if len(resp.Data.Editions) < editionsPageSize {
			break
		}
	}
	return editions, nil
}

// editionsBatchChunk is how many works one batched edition query names. The
// editions of the chunk are paged at editionsPageSize rows, so a chunk of
// ordinary books is one request and a chunk with a very large one is a few.
const editionsBatchChunk = 10

// GetEditionsBatch fetches the editions of many works in far fewer requests
// than one GetEditions call each (#2795). ids are Hardcover foreign ids, with
// or without the hc: prefix; the result is keyed by the id as given. An id
// missing from the result failed and was not answered, so the caller may retry
// it; an id present with no editions was answered with none.
//
// The works go out in chunks of editionsBatchChunk slugs with one
// _in query each, ordered by (book_id, id) so paging is global and a work whose
// editions straddle a page boundary still comes back whole. A chunk that fails
// falls back to GetEditions per work, so one bad chunk loses nothing. A work
// the slug query finds no editions for gets the book_id lookup GetEditions
// would make, as its own query: slug and book_id are never joined in one _or,
// which Hardcover cannot serve from an index (#3333).
func (c *Client) GetEditionsBatch(ctx context.Context, ids []string) (map[string][]models.Edition, error) {
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}
	out := make(map[string][]models.Edition, len(ids))
	slugByID := make(map[string]string, len(ids))
	var slugs []string
	for _, raw := range ids {
		slug := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), idPrefix))
		if slug == "" {
			out[raw] = nil
			continue
		}
		if _, dup := slugByID[raw]; dup {
			continue
		}
		slugByID[raw] = slug
		slugs = append(slugs, slug)
	}
	// ids sharing a slug (with and without the prefix) are answered together.
	bySlug := make(map[string][]models.Edition, len(slugs))
	answered := make(map[string]bool, len(slugs))
	unique := slugs[:0:0]
	seen := make(map[string]bool, len(slugs))
	for _, s := range slugs {
		if !seen[s] {
			seen[s] = true
			unique = append(unique, s)
		}
	}
	for start := 0; start < len(unique); start += editionsBatchChunk {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		chunk := unique[start:min(start+editionsBatchChunk, len(unique))]
		rows, err := c.fetchEditionsChunk(ctx, chunk)
		if err != nil {
			// One bad chunk must not lose its works: ask for them one by one.
			slog.Debug("hardcover editions batch failed; fetching per work", "works", len(chunk), "error", err)
			for _, slug := range chunk {
				editions, err := c.GetEditions(ctx, slug)
				if err != nil {
					continue
				}
				bySlug[slug], answered[slug] = editions, true
			}
			continue
		}
		for _, slug := range chunk {
			editions := rows[slug]
			if len(editions) == 0 {
				// Same fallback as GetEditions: a numeric value may be a book
				// id rather than a slug (#1256).
				if numericID, ok := hardcoverNumericID(slug); ok {
					fallback, err := c.fetchEditionPages(ctx, editionsByBookIDGQL, map[string]any{"bookID": numericID})
					if err != nil {
						continue
					}
					editions = fallback
				}
			}
			bySlug[slug], answered[slug] = editions, true
		}
	}
	for raw, slug := range slugByID {
		if answered[slug] {
			out[raw] = bySlug[slug]
		}
	}
	return out, nil
}

// fetchEditionsChunk runs the batched slug query for one chunk and returns the
// editions per slug. Any failed page fails the chunk: a partial answer would
// look like a work with fewer editions.
func (c *Client) fetchEditionsChunk(ctx context.Context, slugs []string) (map[string][]models.Edition, error) {
	const gql = `query GetEditionsBatch($slugs: [String!]!, $limit: Int!, $offset: Int!) {
		editions(
			where: {book: {slug: {_in: $slugs}}},
			limit: $limit,
			offset: $offset,
			order_by: [{book_id: asc}, {id: asc}]
		) {
			id
			title
			isbn_10
			isbn_13
			asin
			publisher { name }
			release_date
			release_year
			physical_format
			edition_format
			edition_information
			pages
			image { url }
			language { language }
			reading_format { format }
			audio_seconds
			book { title slug }
		}
	}`
	out := make(map[string][]models.Edition, len(slugs))
	for offset := 0; offset < editionsMaxCount*len(slugs); offset += editionsPageSize {
		var resp struct {
			Data struct {
				Editions []hcEdition `json:"editions"`
			} `json:"data"`
		}
		vars := map[string]any{"slugs": slugs, "limit": editionsPageSize, "offset": offset}
		if err := c.query(ctx, gql, vars, &resp); err != nil {
			return nil, fmt.Errorf("hardcover get editions batch: %w", err)
		}
		for _, e := range resp.Data.Editions {
			if e.Book == nil || e.Book.Slug == "" {
				// Cannot be attributed to a work; fail the chunk so each work
				// is refetched on its own.
				return nil, errors.New("hardcover editions batch: row without a book slug")
			}
			if len(out[e.Book.Slug]) < editionsMaxCount {
				out[e.Book.Slug] = append(out[e.Book.Slug], hardcoverEditionToModel(e))
			}
		}
		if len(resp.Data.Editions) < editionsPageSize {
			break
		}
	}
	return out, nil
}

func hardcoverEditionToModel(e hcEdition) models.Edition {
	title := strings.TrimSpace(e.Title)
	if title == "" && e.Book != nil {
		title = strings.TrimSpace(e.Book.Title)
	}
	readingFormat := hardcoverReadingFormat(e)
	format := firstNonEmpty(e.PhysicalFormat, e.EditionFormat, readingFormat)
	isEbook := hardcoverEditionIsEbook(format, readingFormat)
	ed := models.Edition{
		ForeignID:   idPrefix + strconv.Itoa(e.ID),
		Title:       title,
		Publisher:   hardcoverPublisherName(e.Publisher),
		PublishDate: parseHardcoverEditionDate(e.ReleaseDate, e.ReleaseYear),
		Format:      format,
		NumPages:    positiveIntPtr(e.Pages),
		Language:    hardcoverLanguageName(e.Language),
		ImageURL:    hardcoverImageURL(e.Image),
		IsEbook:     isEbook,
		IsAudiobook: !isEbook && hardcoverEditionIsAudiobookFormat(e.PhysicalFormat, e.EditionFormat, readingFormat),
		EditionInfo: strings.TrimSpace(e.EditionInformation),
		Monitored:   true,
	}
	ed.ISBN10 = nonEmptyStringPtr(e.ISBN10)
	ed.ISBN13 = nonEmptyStringPtr(e.ISBN13)
	ed.ASIN = nonEmptyStringPtr(e.ASIN)
	if hasPositiveInt(e.AudioSeconds) {
		ed.DurationSeconds = *e.AudioSeconds
	}
	return ed
}

func parseHardcoverEditionDate(releaseDate string, releaseYear *int) *time.Time {
	releaseDate = strings.TrimSpace(releaseDate)
	if releaseDate != "" {
		for _, layout := range []string{"2006-01-02", time.RFC3339} {
			t, err := time.Parse(layout, releaseDate)
			if err == nil {
				return &t
			}
		}
	}
	if releaseYear != nil && *releaseYear > 0 {
		t := time.Date(*releaseYear, 1, 1, 0, 0, 0, 0, time.UTC)
		return &t
	}
	return nil
}

func hardcoverEditionIsEbook(values ...string) bool {
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(value))
		if normalized == "" {
			continue
		}
		if strings.Contains(normalized, "ebook") ||
			strings.Contains(normalized, "e-book") ||
			strings.Contains(normalized, "kindle") {
			return true
		}
	}
	return false
}

var (
	hardcoverCDMarkerRE       = regexp.MustCompile(`\bcds?\b`)
	hardcoverListenedMarkerRE = regexp.MustCompile(`\blistened\b`)
)

func hardcoverEditionIsAudiobook(values ...string) bool {
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(value))
		if normalized == "" {
			continue
		}
		for _, marker := range []string{"audio", "audible", "mp3", "cassette"} {
			if strings.Contains(normalized, marker) {
				return true
			}
		}
		if hardcoverCDMarkerRE.MatchString(normalized) || hardcoverListenedMarkerRE.MatchString(normalized) {
			return true
		}
	}
	return false
}

// hardcoverEditionIsAudiobookFormat reports whether the edition's formats say
// audio. An audio marker in physical_format or edition_format always counts.
// reading_format is how a reader logged the book ("Listened"), so on its own
// it counts only when neither format field names a print binding: a
// Hardcover or Paperback edition someone logged as Listened is still print,
// and its asin field can hold an ISBN-10 that must not become an audiobook
// ASIN.
func hardcoverEditionIsAudiobookFormat(physicalFormat, editionFormat, readingFormat string) bool {
	if hardcoverEditionIsAudiobook(physicalFormat, editionFormat) {
		return true
	}
	return hardcoverEditionIsAudiobook(readingFormat) && !hardcoverEditionIsPrint(physicalFormat, editionFormat)
}

// hardcoverPrintMarkerRE matches print bindings as whole words.
var hardcoverPrintMarkerRE = regexp.MustCompile(`\b(hardcover|hardback|hard cover|paperback|softcover|soft cover|mass market|library binding|board book|spiral|leather|leatherbound|hardbound|softback|trade paper|braille|print)\b`)

func hardcoverEditionIsPrint(values ...string) bool {
	for _, value := range values {
		if hardcoverPrintMarkerRE.MatchString(strings.ToLower(value)) {
			return true
		}
	}
	return false
}

func hardcoverReadingFormat(e hcEdition) string {
	if e.ReadingFormat == nil {
		return ""
	}
	return strings.TrimSpace(e.ReadingFormat.Format)
}

func hardcoverPublisherName(publisher *hcPublisher) string {
	if publisher == nil {
		return ""
	}
	return strings.TrimSpace(publisher.Name)
}
