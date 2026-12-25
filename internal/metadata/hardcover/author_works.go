package hardcover

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// GetAuthorWorksByName fetches canonical Hardcover books for an author in
// page-sized batches. It requires a configured API token because Hardcover's
// schema endpoints are token-backed in production; an unconfigured client
// returns no supplemental results.
// authorWorksProjection is the field set every author-works query returns.
//
// NB: do not select `language` directly here. It is an *edition* field; the
// `books` type has no `language`, so requesting it makes Hardcover reject the
// whole query ("field 'language' not found in type: 'books'",
// validation-failed). Derive it through the default-edition relations instead.
const authorWorksProjection = `
		id
		title
		subtitle
		slug
		description
		image { url }
		release_date
		release_year
		ratings_count
		rating
		users_count
		cached_tags(path: "Genre")
		compilation
		audio_seconds
		default_audio_edition_id
		default_ebook_edition_id
		default_ebook_edition { language { language } }
		default_audio_edition { language { language } }
		book_series(order_by: { position: asc }) {
			position
			series { id name }
		}
		contributions {
			contribution
			author { id name slug }
		}`

// authorWorksQuery builds a paged author-works query around an author
// predicate. The contributions predicate always pins the *role* as well:
// matching on the author alone returned every book the person touched in any
// capacity, so a narrator's or translator's credits were imported as their own
// works and re-broke manual corrections on every metadata refresh (#1733).
func authorWorksQuery(name, authorPredicate, authorVarDecl string) string {
	return `query ` + name + `(` + authorVarDecl + `, $limit: Int!, $offset: Int!) {
		books(
			where: {
				canonical_id: {_is_null: true},
				contributions: {author: {` + authorPredicate + `}, ` + authorContributionFilter + `}
			},
			limit: $limit,
			offset: $offset,
			order_by: {users_count: desc}
		) {` + authorWorksProjection + `
		}
	}`
}

// fetchAuthorWorks runs a paged author-works query with the supplied predicate
// variables.
func (c *Client) fetchAuthorWorks(ctx context.Context, gql string, vars map[string]any) ([]models.Book, error) {
	books := make([]models.Book, 0, authorWorksPageSize)
	for offset := 0; offset < authorWorksMaxBooks; offset += authorWorksPageSize {
		var resp struct {
			Data struct {
				Books []hcBook `json:"books"`
			} `json:"data"`
		}
		page := make(map[string]any, len(vars)+2)
		for k, v := range vars {
			page[k] = v
		}
		page["limit"] = authorWorksPageSize
		page["offset"] = offset
		if err := c.query(ctx, gql, page, &resp); err != nil {
			return nil, fmt.Errorf("hardcover get author works: %w", err)
		}
		for _, b := range resp.Data.Books {
			books = append(books, c.toBook(b))
		}
		if len(resp.Data.Books) < authorWorksPageSize {
			break
		}
	}
	return books, nil
}

// GetAuthorWorksByName selects works by author *name*.
//
// Two different people publishing under the same name are indistinguishable to
// this query, so it merges them (#1734: two authors both publishing as "J.A.
// Andrews", one of whom picked up ~44 books that were not theirs). It is
// correct only where no better identity exists yet, which is the initial
// resolve step, where a human or a confidence score is about to pick which
// Hardcover author was meant. Once an author row carries a Hardcover identity,
// callers should use GetAuthorWorksByIdentity instead.
func (c *Client) GetAuthorWorksByName(ctx context.Context, authorName string) ([]models.Book, error) {
	authorName = strings.TrimSpace(authorName)
	if authorName == "" {
		return nil, nil
	}
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}
	gql := authorWorksQuery("GetAuthorWorksByName", "name: {_eq: $author}", "$author: String!")
	return c.fetchAuthorWorks(ctx, gql, map[string]any{"author": authorName})
}

// GetAuthorWorksByIdentity selects works by the Hardcover author the row is
// actually linked to, rather than by name (#1734).
//
// foreignID is an "hc:"-prefixed identity or the bare slug. The slug lookup is
// preferred and a primary-key lookup is only tried when the slug matches
// nothing, because a purely numeric value is ambiguous: it may be a numeric
// slug, or the DB-id fallback toAuthor emits when the slug is empty. That is
// the same ordering GetAuthor uses, and for the same reason (#1256).
//
// A slug that resolves to no author returns no works rather than falling back
// to a name search. Silently widening to the query this exists to avoid would
// re-merge the identities at exactly the moment the caller asked not to.
func (c *Client) GetAuthorWorksByIdentity(ctx context.Context, foreignID string) ([]models.Book, error) {
	id := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(foreignID), idPrefix))
	if id == "" {
		return nil, nil
	}
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}

	slugGQL := authorWorksQuery("GetAuthorWorksBySlug", "slug: {_eq: $slug}", "$slug: String!")
	books, err := c.fetchAuthorWorks(ctx, slugGQL, map[string]any{"slug": id})
	if err != nil || len(books) > 0 {
		return books, err
	}

	// An author with a real slug and genuinely no works is indistinguishable
	// here from a numeric id that is not a slug, so try the id form when the
	// value could be one. Costs one extra query in the empty case.
	numericID, ok := hardcoverNumericID(id)
	if !ok {
		return books, nil
	}
	idGQL := authorWorksQuery("GetAuthorWorksByID", "id: {_eq: $authorId}", "$authorId: Int!")
	return c.fetchAuthorWorks(ctx, idGQL, map[string]any{"authorId": numericID})
}

// GetAuthorWorks satisfies the aggregator's worksProvider capability, so an
// author whose primary identity is already Hardcover gets a real author-works
// query instead of falling through to SearchBooks, which is another name-shaped
// lookup with the same same-name merging problem (#1734).
func (c *Client) GetAuthorWorks(ctx context.Context, authorForeignID string) ([]models.Book, error) {
	return c.GetAuthorWorksByIdentity(ctx, authorForeignID)
}

// GetAuthorWorkLanguageEvidence resolves language-filter evidence in one
// bounded GraphQL query for the whole author catalogue, two when some works
// are named by numeric id (see fetchWorkEditions). It asks only whether
// each Hardcover work has an edition in one of the profile's allowed
// languages and uses distinct_on(book_id), so the response contains at most
// one small row per work. The explicit limit equals the unique requested work
// count and never exceeds GetAuthorWorks' 500-work catalogue cap.
//
// A non-allowed default edition is enough to prove that some language evidence
// exists, but it is not enough to reject the work. Rejection becomes
// authoritative only after this complete query finds no allowed-language
// edition. A query failure returns no evidence so the caller can retain its
// existing scalar and fallback language behavior.
func (c *Client) GetAuthorWorkLanguageEvidence(ctx context.Context, books []models.Book, allowed []string) (map[string]metadata.AuthorWorkLanguageEvidence, error) {
	evidence := make(map[string]metadata.AuthorWorkLanguageEvidence)
	if len(allowed) == 0 {
		return evidence, nil
	}

	slugs := make([]string, 0, len(books))
	bookIDs := make([]int, 0)
	for _, book := range books {
		if !strings.HasPrefix(strings.TrimSpace(book.ForeignID), idPrefix) {
			continue
		}
		key := strings.TrimSpace(book.ForeignID)
		id := strings.TrimSpace(strings.TrimPrefix(key, idPrefix))
		if id == "" {
			continue
		}
		if _, exists := evidence[key]; exists {
			continue
		}
		evidence[key] = metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageIndeterminate}
		slugs = append(slugs, id)
		if numericID, ok := hardcoverNumericID(id); ok {
			bookIDs = append(bookIDs, numericID)
		}
	}
	if len(evidence) == 0 {
		return evidence, nil
	}
	if len(evidence) > authorWorksMaxBooks {
		return nil, fmt.Errorf("hardcover get author work language evidence: %d unique works exceeds limit %d", len(evidence), authorWorksMaxBooks)
	}
	if c.authorizationToken(ctx) == "" {
		return nil, metadata.ErrProviderNotConfigured
	}

	editions, err := c.fetchWorkEditions(ctx, "GetAuthorWorkLanguageEvidence",
		"$languageCodes: [String!]!",
		"{language: {_or: [{code2: {_in: $languageCodes}}, {code3: {_in: $languageCodes}}]}}",
		map[string]any{"languageCodes": models.LanguageCodeVariants(allowed)},
		slugs, bookIDs)
	if err != nil {
		return nil, fmt.Errorf("hardcover get author work language evidence: %w", err)
	}

	// Successful, explicitly bounded distinct queries prove absence of an allowed
	// edition. Preserve the default edition only as known non-allowed evidence;
	// it never gets to overrule a matching edition returned below.
	for _, book := range books {
		key := strings.TrimSpace(book.ForeignID)
		if _, ok := evidence[key]; !ok {
			continue
		}
		language := models.NormalizeLanguageCode(book.Language)
		switch {
		case language == "":
			evidence[key] = metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageIndeterminate}
		case models.IsLanguageAllowed(language, allowed, true):
			evidence[key] = metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageAllowed, Language: language}
		default:
			evidence[key] = metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageNotAllowed, Language: language}
		}
	}
	for _, edition := range editions {
		key := edition.Book.foreignID()
		if _, ok := evidence[key]; !ok {
			continue
		}
		language := hardcoverLanguageName(edition.Language)
		if language == "" {
			continue
		}
		evidence[key] = metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageAllowed, Language: language}
	}
	c.resolveBlankWorkLanguages(ctx, books, allowed, evidence)
	return evidence, nil
}

// hcWorkEdition is one row of fetchWorkEditions: a work and the language of
// the one edition kept for it.
type hcWorkEdition struct {
	Book     hcBookRef   `json:"book"`
	Language *hcLanguage `json:"language"`
}

// fetchWorkEditions returns, for the works named by slugs and by numeric book
// ids, the editions that pass editionFilter, at most one per work:
// distinct_on(book_id) keeps the first by edition id. filterVarDecls declares
// the variables editionFilter uses, and filterVars carries their values.
//
// The slugs and the book ids go out as separate queries and their rows are
// merged, never joined in one _or. Hardcover cannot serve an _or between the
// book.slug relationship and the book_id column from an index, so that query
// ran until Hardcover cancelled it with HTTP 408 after about 15 s, for every
// author, while either predicate alone answers in under a second (#3333).
// Book ids are filled only for numeric slugs, so this is normally the slug
// query alone. Each query declares only the variables it uses, because
// Hasura refuses any other with validation-failed.
//
// Each query is bounded by the number of works it names. Any failure returns
// an error and no rows: callers read a successful result as proof that a work
// it leaves out has no such edition, which holds only if every query
// succeeded.
func (c *Client) fetchWorkEditions(ctx context.Context, name, filterVarDecls, editionFilter string, filterVars map[string]any, slugs []string, bookIDs []int) ([]hcWorkEdition, error) {
	lookups := []struct {
		predicate, varDecl, varName string
		values                      any
		count                       int
	}{
		{"{book: {slug: {_in: $slugs}}}", "$slugs: [String!]!", "slugs", slugs, len(slugs)},
		{"{book_id: {_in: $bookIds}}", "$bookIds: [Int!]!", "bookIds", bookIDs, len(bookIDs)},
	}
	var editions []hcWorkEdition
	seen := make(map[int]bool)
	for _, lookup := range lookups {
		if lookup.count == 0 {
			continue
		}
		varDecls := lookup.varDecl
		if filterVarDecls != "" {
			varDecls += ", " + filterVarDecls
		}
		gql := `query ` + name + `(` + varDecls + `, $limit: Int!) {
		editions(
			where: {
				_and: [
					` + lookup.predicate + `,
					` + editionFilter + `
				]
			},
			distinct_on: [book_id],
			order_by: [{book_id: asc}, {id: asc}],
			limit: $limit
		) {
			book { id slug }
			language { code2 code3 language }
		}
	}`
		vars := make(map[string]any, len(filterVars)+2)
		for k, v := range filterVars {
			vars[k] = v
		}
		vars[lookup.varName] = lookup.values
		vars["limit"] = lookup.count
		var resp struct {
			Data struct {
				Editions []hcWorkEdition `json:"editions"`
			} `json:"data"`
		}
		if err := c.query(ctx, gql, vars, &resp); err != nil {
			return nil, err
		}
		for _, edition := range resp.Data.Editions {
			// Both queries keep one edition per work under the same order,
			// so a work they both name comes back as the same row twice.
			if seen[edition.Book.ID] {
				continue
			}
			seen[edition.Book.ID] = true
			editions = append(editions, edition)
		}
	}
	return editions, nil
}

// resolveBlankWorkLanguages settles the works the allowed-language query left
// indeterminate only because they carry no language of their own. Hardcover
// sets a work's language from its default ebook or audio edition, which is
// usually blank, so a translation such as "O Ponto Azul-Claro" arrived with no
// language, stayed indeterminate, and the unknown-language default let it in
// (#3091). The query above found none of its editions by an allowed language
// code, so an edition that records a language here is checked against the
// profile: a non-allowed language rejects the work, and an allowed one (a
// language Hardcover records by name only, which the code match misses) keeps
// it. A work with no language recorded on any edition stays indeterminate.
//
// The same bounded distinct_on lookup as above. It is best effort: a
// failure leaves the works indeterminate, which is what they were before it
// ran, rather than discarding the evidence already established.
func (c *Client) resolveBlankWorkLanguages(ctx context.Context, books []models.Book, allowed []string, evidence map[string]metadata.AuthorWorkLanguageEvidence) {
	var slugs []string
	bookIDs := make([]int, 0)
	asked := make(map[string]bool)
	for _, book := range books {
		key := strings.TrimSpace(book.ForeignID)
		current, ok := evidence[key]
		if !ok || asked[key] || current.State != metadata.AuthorWorkLanguageIndeterminate ||
			models.NormalizeLanguageCode(book.Language) != "" {
			continue
		}
		asked[key] = true
		id := strings.TrimSpace(strings.TrimPrefix(key, idPrefix))
		slugs = append(slugs, id)
		if numericID, ok := hardcoverNumericID(id); ok {
			bookIDs = append(bookIDs, numericID)
		}
	}
	if len(slugs) == 0 {
		return
	}

	editions, err := c.fetchWorkEditions(ctx, "GetAuthorWorkKnownLanguages",
		"", "{language: {id: {_is_null: false}}}", nil, slugs, bookIDs)
	if err != nil {
		slog.Debug("hardcover: known edition language lookup failed; blank-language works stay indeterminate", "works", len(slugs), "error", err)
		return
	}
	for _, edition := range editions {
		key := edition.Book.foreignID()
		if !asked[key] {
			continue
		}
		language := hardcoverLanguageName(edition.Language)
		if language == "" {
			continue
		}
		state := metadata.AuthorWorkLanguageNotAllowed
		if models.IsLanguageAllowed(language, allowed, true) {
			// The allowed query matches code2 and code3 only, while this
			// normalises the language name too, so an edition recorded as
			// "English" with no codes lands here. It is an allowed edition.
			state = metadata.AuthorWorkLanguageAllowed
		}
		evidence[key] = metadata.AuthorWorkLanguageEvidence{State: state, Language: language}
	}
}
