package hardcover

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func parseAuthorSearchResults(raw json.RawMessage) []hcAuthor {
	raw = normalizeRawSearchResults(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var envelope hcAuthorSearchEnvelope
	if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.Hits) > 0 {
		return authorSearchHitsToAuthors(envelope.Hits)
	}
	var hits []hcAuthorSearchHit
	if err := json.Unmarshal(raw, &hits); err == nil {
		return authorSearchHitsToAuthors(hits)
	}
	var docs []hcAuthorSearchDocument
	if err := json.Unmarshal(raw, &docs); err == nil {
		authors := make([]hcAuthor, 0, len(docs))
		for _, doc := range docs {
			if author, ok := authorSearchDocumentToAuthor(doc); ok {
				authors = append(authors, author)
			}
		}
		return authors
	}
	return nil
}

func parseBookSearchResults(raw json.RawMessage) []hcBook {
	raw = normalizeRawSearchResults(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var envelope hcBookSearchEnvelope
	if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.Hits) > 0 {
		return bookSearchHitsToBooks(envelope.Hits)
	}
	var hits []hcBookSearchHit
	if err := json.Unmarshal(raw, &hits); err == nil {
		return bookSearchHitsToBooks(hits)
	}
	var docs []hcBookSearchDocument
	if err := json.Unmarshal(raw, &docs); err == nil {
		books := make([]hcBook, 0, len(docs))
		for _, doc := range docs {
			if book, ok := bookSearchDocumentToBook(doc); ok {
				books = append(books, book)
			}
		}
		return books
	}
	return nil
}

func authorSearchHitsToAuthors(hits []hcAuthorSearchHit) []hcAuthor {
	authors := make([]hcAuthor, 0, len(hits))
	for _, hit := range hits {
		if author, ok := authorSearchDocumentToAuthor(hit.Document); ok {
			authors = append(authors, author)
		}
	}
	return authors
}

func bookSearchHitsToBooks(hits []hcBookSearchHit) []hcBook {
	books := make([]hcBook, 0, len(hits))
	for _, hit := range hits {
		if book, ok := bookSearchDocumentToBook(hit.Document); ok {
			books = append(books, book)
		}
	}
	return books
}

func authorSearchDocumentToAuthor(doc hcAuthorSearchDocument) (hcAuthor, bool) {
	name := strings.TrimSpace(doc.Name)
	id, _ := searchInt(doc.ID)
	slug := strings.TrimSpace(doc.Slug)
	if name == "" || (slug == "" && id <= 0) {
		return hcAuthor{}, false
	}
	bio := strings.TrimSpace(doc.Bio)
	if bio == "" {
		bio = strings.TrimSpace(doc.Description)
	}
	booksCount, _ := searchInt(doc.BooksCount)
	return hcAuthor{
		ID:         id,
		Name:       name,
		Slug:       slug,
		Bio:        bio,
		Image:      searchImage(doc.Image, doc.ImageURL, doc.CachedImage),
		BooksCount: booksCount,
	}, true
}

func bookSearchDocumentToBook(doc hcBookSearchDocument) (hcBook, bool) {
	title := strings.TrimSpace(doc.Title)
	id, _ := searchInt(doc.ID)
	slug := strings.TrimSpace(doc.Slug)
	if title == "" || (slug == "" && id <= 0) {
		return hcBook{}, false
	}
	book := hcBook{
		ID:            id,
		Title:         title,
		Slug:          slug,
		Description:   strings.TrimSpace(doc.Description),
		Image:         searchImage(doc.Image, doc.ImageURL, doc.CachedImage),
		ReleaseYear:   searchIntPtr(doc.ReleaseYear),
		RatingsCount:  searchIntValue(doc.RatingsCount),
		Rating:        searchFloatValue(doc.Rating),
		ISBNs:         searchISBNList(doc.ISBNs),
		Genres:        searchStringList(doc.Genres, nil),
		HasAudiobook:  searchBool(doc.HasAudiobook),
		HasEbook:      searchBool(doc.HasEbook),
		SeriesRefs:    searchSeriesRefs(doc.FeaturedSeries, doc.FeaturedSeriesID, doc.FeaturedSeriesPosition),
		Contributions: make([]hcContribution, 0, len(doc.Contributions)),
		AuthorNames:   doc.AuthorNames,
	}
	for _, contribution := range doc.Contributions {
		author, ok := authorSearchDocumentToAuthor(contribution.Author)
		if ok {
			// Carry the role through. Dropping it left every search-sourced
			// contribution with an empty role, which authorContribution reads as
			// "is an author", so the first credit won — and Hardcover lists the
			// narrator first on plenty of audiobook-bearing works. That is the
			// pre-#1733 behaviour surviving on the search path (#1892).
			book.Contributions = append(book.Contributions, hcContribution{
				Author:       author,
				Contribution: contribution.Contribution,
			})
		}
	}
	return book, true
}

func searchImage(values ...any) *hcImage {
	for _, value := range values {
		switch v := value.(type) {
		case nil:
			continue
		case string:
			if url := strings.TrimSpace(v); url != "" {
				return &hcImage{URL: url}
			}
		case map[string]any:
			if url, ok := v["url"].(string); ok && strings.TrimSpace(url) != "" {
				return &hcImage{URL: strings.TrimSpace(url)}
			}
			if url, ok := v["image_url"].(string); ok && strings.TrimSpace(url) != "" {
				return &hcImage{URL: strings.TrimSpace(url)}
			}
		}
	}
	return nil
}

func searchIntPtr(value any) *int {
	i, ok := searchInt(value)
	if !ok {
		return nil
	}
	return &i
}

func searchIntValue(value any) int {
	i, _ := searchInt(value)
	return i
}

func searchInt(value any) (int, bool) {
	switch v := value.(type) {
	case nil:
		return 0, false
	case int:
		return v, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		i, err := strconv.Atoi(strconv.FormatFloat(v, 'f', 0, 64))
		return i, err == nil
	case json.Number:
		i, err := strconv.Atoi(v.String())
		return i, err == nil
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(v))
		return i, err == nil
	default:
		i, err := strconv.Atoi(seriesIDString(v))
		return i, err == nil
	}
}

func searchFloatValue(value any) float64 {
	switch v := value.(type) {
	case nil:
		return 0
	case float64:
		return v
	case json.Number:
		f, _ := strconv.ParseFloat(v.String(), 64)
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f
	default:
		f, _ := strconv.ParseFloat(seriesIDString(v), 64)
		return f
	}
}

func searchISBNList(value any) []string {
	return searchStringList(value, isbnutil.Normalize)
}

func searchStringList(value any, normalize func(string) string) []string {
	var out []string
	seen := make(map[string]struct{})
	var add func(any)
	add = func(item any) {
		switch v := item.(type) {
		case nil:
			return
		case []any:
			for _, elem := range v {
				add(elem)
			}
		case []string:
			for _, elem := range v {
				add(elem)
			}
		case string:
			value := strings.TrimSpace(v)
			if strings.HasPrefix(value, "[") {
				var nested []any
				if err := json.Unmarshal([]byte(value), &nested); err == nil {
					add(nested)
					return
				}
			}
			if normalize != nil {
				value = normalize(value)
			}
			value = strings.TrimSpace(value)
			if value == "" {
				return
			}
			key := strings.ToLower(value)
			if _, ok := seen[key]; ok {
				return
			}
			seen[key] = struct{}{}
			out = append(out, value)
		case json.Number:
			add(v.String())
		case float64:
			add(strconv.FormatFloat(v, 'f', -1, 64))
		case float32:
			add(strconv.FormatFloat(float64(v), 'f', -1, 32))
		case int:
			add(strconv.Itoa(v))
		case int8:
			add(strconv.FormatInt(int64(v), 10))
		case int16:
			add(strconv.FormatInt(int64(v), 10))
		case int32:
			add(strconv.FormatInt(int64(v), 10))
		case int64:
			add(strconv.FormatInt(v, 10))
		case uint:
			add(strconv.FormatUint(uint64(v), 10))
		case uint8:
			add(strconv.FormatUint(uint64(v), 10))
		case uint16:
			add(strconv.FormatUint(uint64(v), 10))
		case uint32:
			add(strconv.FormatUint(uint64(v), 10))
		case uint64:
			add(strconv.FormatUint(v, 10))
		default:
			return
		}
	}
	add(value)
	return out
}

// parseCachedTagGenres extracts genre names from Hardcover's books.cached_tags
// JSONB map, reading only the "Genre" category (falling back to "genre" when
// "Genre" is absent) so non-genre categories like Mood, Tag, Group, and Content
// Warning never leak into book genres.
func parseCachedTagGenres(raw json.RawMessage) []string {
	raw = json.RawMessage(bytes.TrimSpace(normalizeRawSearchResults(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var buckets map[string]json.RawMessage
	if err := json.Unmarshal(raw, &buckets); err != nil {
		return nil
	}
	genreBucket, ok := buckets["Genre"]
	if !ok {
		genreBucket, ok = buckets["genre"]
		if !ok {
			return nil
		}
	}
	var items []json.RawMessage
	if err := json.Unmarshal(genreBucket, &items); err != nil {
		return nil
	}
	rawTags := make([]string, 0, len(items))
	for _, item := range items {
		var entry struct {
			Tag string `json:"tag"`
		}
		if err := json.Unmarshal(item, &entry); err == nil {
			if entry.Tag != "" {
				rawTags = append(rawTags, entry.Tag)
			}
			continue
		}
		var plain string
		if err := json.Unmarshal(item, &plain); err == nil && plain != "" {
			rawTags = append(rawTags, plain)
		}
	}
	return searchStringList(rawTags, nil)
}

func searchBool(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "t", "true", "y", "yes":
			return true
		default:
			return false
		}
	case json.Number:
		i, err := strconv.Atoi(v.String())
		return err == nil && i != 0
	case float64:
		return v != 0
	case int:
		return v != 0
	default:
		return searchBool(searchScalarString(v))
	}
}

// bookSeriesRefs builds SeriesRefs from the GraphQL book_series relation on a
// book. Mirrors searchSeriesRefs (Typesense) so list/shelf imports get the
// same series linking the search path provides. book_series is ordered by
// position asc, so the first valid entry is the primary series.
//
// An entry that is an edition wrapper for bookTitle is skipped, so the book's
// next real series becomes the primary one (#3317).
func bookSeriesRefs(bookTitle string, bs []hcBookSeries) []models.SeriesRef {
	var refs []models.SeriesRef
	for _, s := range bs {
		title := strings.TrimSpace(s.Series.Name)
		if title == "" || s.Series.ID <= 0 {
			continue
		}
		if metadata.IsEditionWrapperSeriesRef(models.SeriesRef{Title: title}, bookTitle) {
			continue
		}
		refs = append(refs, models.SeriesRef{
			ForeignID: seriesIDPrefix + strconv.Itoa(s.Series.ID),
			Title:     title,
			Position:  formatSeriesPosition(s.Position),
			Primary:   len(refs) == 0,
		})
	}
	return refs
}

func searchSeriesRefs(seriesValue, idValue, positionValue any) []models.SeriesRef {
	title, id := searchFeaturedSeries(seriesValue)
	if id == "" {
		id = searchNumericSeriesID(idValue)
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil
	}
	if id == "" {
		slog.Debug("dropping Hardcover search series ref without numeric id", "title", title, "id", idValue)
		return nil
	}
	return []models.SeriesRef{{
		ForeignID: seriesIDPrefix + id,
		Title:     title,
		Position:  formatSeriesPosition(positionValue),
		Primary:   true,
	}}
}

func searchFeaturedSeries(value any) (string, string) {
	switch v := value.(type) {
	case nil:
		return "", ""
	case string:
		return strings.TrimSpace(v), ""
	case map[string]any:
		title := firstNonEmpty(
			searchScalarString(v["name"]),
			searchScalarString(v["title"]),
			searchScalarString(v["series"]),
		)
		id := firstNonEmpty(
			searchNumericSeriesID(v["id"]),
			searchNumericSeriesID(v["series_id"]),
		)
		return title, id
	case []any:
		for _, item := range v {
			title, id := searchFeaturedSeries(item)
			if strings.TrimSpace(title) != "" {
				return title, id
			}
		}
	}
	return "", ""
}

func searchNumericSeriesID(value any) string {
	id, ok := searchInt(value)
	if !ok || id <= 0 {
		return ""
	}
	return strconv.Itoa(id)
}

func searchScalarString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return strings.TrimSpace(v.String())
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}
