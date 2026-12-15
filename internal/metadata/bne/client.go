// Package bne provides a read-only client for the catalogue of the Biblioteca
// Nacional de España (BNE), through its public SRU 1.2 service. No API key is
// required.
//
// Role: opt in primary. Legal deposit puts nearly every book published in
// Spain in the BNE catalogue, under its Spanish edition title (#4479). It is
// wired only when selected as the primary provider, so an install that did not
// choose it never calls BNE.
//
// Records are requested as MARC21 (recordSchema=marcxml). BNE's names carry no
// authority identifier, so a person is the name heading itself (identity.go)
// and an author's catalogue is a name search.
//
// Licence: BNE's catalogue metadata is CC0 1.0, and BNE asks for the source
// to be credited with the date ("Origen de los datos: Biblioteca Nacional de
// España"). See docs/third-party-data.md. Bindery fetches no cover image from
// BNE.
package bne

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/metadata/providererr"
	"github.com/vavallee/bindery/internal/metadata/providerhttp"
	"github.com/vavallee/bindery/internal/models"
)

const (
	sruBase      = "https://catalogo.bne.es/view/sru/34BNE_INST"
	providerName = "bne"
	idPrefix     = "bne:"
	authorPrefix = "bne:author:"

	// pageSize is the most records the server returns for one request.
	pageSize = 50
	// maxWorksPages bounds an author's catalogue walk at 1000 records, the
	// newest ones.
	maxWorksPages = 20
	// requestTimeout bounds one request, pacing wait included.
	requestTimeout = 20 * time.Second
)

// defaultGate holds every BNE request in the process while BNE is refusing,
// shared like defaultPacer.
var defaultGate = providerhttp.NewGate()

// Client implements metadata.Provider for the BNE catalogue.
type Client struct {
	http *http.Client
	gate *providerhttp.Gate
	// base is the SRU endpoint; empty means sruBase. Tests point it at a
	// fake server.
	base string
}

// New creates a BNE client. Every client shares one request pacer and one
// refusal gate, so the limits in pacer.go hold for the whole process.
func New() *Client {
	return &Client{
		http: &http.Client{
			Timeout:   requestTimeout,
			Transport: &pacedTransport{base: httpsec.DefaultProxyTransport(), pacer: defaultPacer},
		},
		gate: defaultGate,
	}
}

// Name returns "bne".
func (c *Client) Name() string { return providerName }

func (c *Client) ready() error {
	if c == nil || c.http == nil {
		return metadata.ErrProviderNotConfigured
	}
	return nil
}

// SearchAuthors finds the people credited as authors on the books whose names
// match query, most books first. There is no authority search: one request
// reads the newest matching books.
func (c *Client) SearchAuthors(ctx context.Context, query string) ([]models.Author, error) {
	if err := c.ready(); err != nil {
		return nil, err
	}
	term := cqlTerm(query)
	if term == "" {
		return nil, nil
	}
	page, err := c.searchRetrieve(ctx, "alma.creator all "+term+bookFilter+newestFirst, 1, pageSize)
	if err != nil {
		return nil, fmt.Errorf("bne search authors: %w", err)
	}
	want := words(strings.Trim(term, `"`))
	count := map[string]int{}
	found := map[string]person{}
	var order []string
	for _, ed := range linkPeople(parseRecords(page)) {
		for _, p := range ed.authors {
			have := words(p.name)
			if slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(have, w) }) {
				continue
			}
			id := p.foreignID()
			if id == "" {
				continue
			}
			if _, ok := found[id]; !ok {
				found[id] = p
				order = append(order, id)
			}
			count[id]++
		}
	}
	slices.SortStableFunc(order, func(a, b string) int { return count[b] - count[a] })
	authors := make([]models.Author, 0, len(order))
	for _, id := range order {
		authors = append(authors, *found[id].toAuthor())
	}
	return authors, nil
}

// SearchBooks searches every field of the book records and folds the matching
// editions into works. A query that is nothing but an ISBN is answered by
// GetBookByISBN. One request, so it fits the search deadline.
func (c *Client) SearchBooks(ctx context.Context, query string) ([]models.Book, error) {
	if err := c.ready(); err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	bare := query
	if len(bare) > 5 && strings.EqualFold(bare[:5], "isbn:") {
		bare = strings.TrimSpace(bare[5:])
	}
	if isbn13, isbn10 := isbnutil.Extract(bare); bare != "" && isbnutil.Normalize(bare) == firstNonEmpty(isbn13, isbn10) {
		b, err := c.GetBookByISBN(ctx, bare)
		if err != nil || b == nil {
			return nil, err
		}
		return []models.Book{*b}, nil
	}
	term := cqlTerm(query)
	if term == "" {
		return nil, nil
	}
	page, err := c.searchRetrieve(ctx, "alma.all_for_ui all "+term+bookFilter+newestFirst, 1, pageSize)
	if err != nil {
		return nil, fmt.Errorf("bne search books: %w", err)
	}
	books := groupWorks(linkPeople(parseRecords(page)))
	rankBooks(books, query)
	return books, nil
}

// GetAuthor turns "bne:author:..." back into the name heading it encodes. It
// sends no request: BNE has nothing more to say about a name.
func (c *Client) GetAuthor(_ context.Context, foreignID string) (*models.Author, error) {
	if err := c.ready(); err != nil {
		return nil, err
	}
	p, err := personFromForeignID(foreignID)
	if err != nil {
		return nil, err
	}
	return p.toAuthor(), nil
}

// GetAuthorWorks returns the author's catalogue, folded into works.
func (c *Client) GetAuthorWorks(ctx context.Context, authorForeignID string) ([]models.Book, error) {
	books, _, err := c.GetAuthorWorksSnapshot(ctx, authorForeignID)
	return books, err
}

// GetAuthorWorksSnapshot is GetAuthorWorks plus whether the catalogue is
// complete, and it never is: it is a search for the name, capped at
// maxWorksPages, and a name is not proof. So catalogue reconciliation must not
// read a missing work as removed.
//
// Only records crediting that name as an author are kept: the creator index
// also finds the books a person translated, illustrated or is written about
// in. A failed page is an error, never a short catalogue.
func (c *Client) GetAuthorWorksSnapshot(ctx context.Context, authorForeignID string) ([]models.Book, bool, error) {
	if err := c.ready(); err != nil {
		return nil, false, err
	}
	who, err := personFromForeignID(authorForeignID)
	if err != nil {
		return nil, false, err
	}
	term := cqlTerm(who.name)
	if term == "" {
		return nil, false, nil
	}
	var eds []edition
	start := 1
	for range maxWorksPages {
		page, err := c.searchRetrieve(ctx, "alma.creator="+term+bookFilter+newestFirst, start, pageSize)
		if err != nil {
			return nil, false, fmt.Errorf("bne get author works %s: %w", authorForeignID, err)
		}
		eds = append(eds, parseRecords(page)...)
		next := page.next()
		if next <= start {
			break
		}
		start = next
	}
	return groupWorks(editionsBy(eds, who)), false, nil
}

// editionsBy keeps the editions crediting who as an author and files each
// under who's own heading, so the books carry the ID that was asked for. A
// namesake with another birth year is left out, and an ID without dates does
// not choose between two dated namesakes.
func editionsBy(eds []edition, who person) []edition {
	key, year := who.nameKey(), who.birthYear()
	years := map[string]bool{}
	for _, ed := range eds {
		for _, p := range ed.authors {
			if p.nameKey() == key && p.birthYear() != "" {
				years[p.birthYear()] = true
			}
		}
	}
	var out []edition
	seen := map[string]bool{}
	for _, ed := range eds {
		i := slices.IndexFunc(ed.authors, func(p person) bool {
			if p.nameKey() != key {
				return false
			}
			y := p.birthYear()
			if year == "" {
				return y == "" || len(years) == 1
			}
			return y == "" || y == year
		})
		if i < 0 || seen[ed.id] {
			continue
		}
		seen[ed.id] = true
		authors := []person{who}
		authors = append(authors, ed.authors[:i]...)
		ed.authors = append(authors, ed.authors[i+1:]...)
		out = append(out, ed)
	}
	return out
}

// GetBook fetches the record "bne:<record number>" and returns the work it
// belongs to: the record plus the other editions of the same author and title,
// found with one more search. When that search fails the record alone is
// returned.
func (c *Client) GetBook(ctx context.Context, foreignID string) (*models.Book, error) {
	if err := c.ready(); err != nil {
		return nil, err
	}
	id, err := recordIDFromForeignID(foreignID)
	if err != nil {
		return nil, err
	}
	page, err := c.searchRetrieve(ctx, "alma.mms_id="+id, 1, 2)
	if err != nil {
		return nil, fmt.Errorf("bne get book %s: %w", foreignID, err)
	}
	eds := parseRecords(page)
	if len(eds) == 0 {
		return nil, nil
	}
	b := c.workOf(ctx, eds[0])
	if b == nil {
		b = &groupWorks(eds[:1])[0]
	}
	// Callers look the book up by the ID they asked for.
	b.ForeignID = foreignID
	return b, nil
}

// workOf finds the other editions of ed's work. Best effort; nil when it
// cannot.
func (c *Client) workOf(ctx context.Context, ed edition) *models.Book {
	title := cqlTerm(ed.title)
	if title == "" || len(ed.authors) == 0 {
		return nil
	}
	name := cqlTerm(ed.authors[0].name)
	if name == "" {
		return nil
	}
	page, err := c.searchRetrieve(ctx, "alma.title="+title+" and alma.creator="+name+bookFilter+newestFirst, 1, pageSize)
	if err != nil {
		return nil
	}
	all := append([]edition{ed}, slices.DeleteFunc(parseRecords(page), func(e edition) bool { return e.id == ed.id })...)
	books := groupWorks(linkPeople(all))
	want := idPrefix + ed.id
	for i := range books {
		if slices.ContainsFunc(books[i].Editions, func(e models.Edition) bool { return e.ForeignID == want }) {
			return &books[i]
		}
	}
	return nil
}

// GetEditions returns the editions of the work bookForeignID belongs to, as
// GetBook assembles it.
func (c *Client) GetEditions(ctx context.Context, bookForeignID string) ([]models.Edition, error) {
	b, err := c.GetBook(ctx, bookForeignID)
	if err != nil || b == nil {
		return nil, err
	}
	return b.Editions, nil
}

// GetBookByISBN looks a book up by ISBN-10 or ISBN-13; BNE's index matches
// either form.
func (c *Client) GetBookByISBN(ctx context.Context, isbn string) (*models.Book, error) {
	if err := c.ready(); err != nil {
		return nil, err
	}
	isbn13, isbn10 := isbnutil.Extract(isbn)
	want := firstNonEmpty(isbn13, isbn10)
	if want == "" {
		return nil, nil
	}
	page, err := c.searchRetrieve(ctx, `alma.isbn="`+want+`"`+bookFilter, 1, 5)
	if err != nil {
		return nil, fmt.Errorf("bne get book by ISBN: %w", err)
	}
	books := groupWorks(linkPeople(parseRecords(page)))
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// searchRetrieve runs one SRU searchRetrieve request. A response with zero
// records is an empty result; an SRU diagnostic is an error.
func (c *Client) searchRetrieve(ctx context.Context, cql string, start, maxRecords int) (*sruResponse, error) {
	params := url.Values{
		"version":        {"1.2"},
		"operation":      {"searchRetrieve"},
		"query":          {cql},
		"recordSchema":   {"marcxml"},
		"maximumRecords": {strconv.Itoa(maxRecords)},
		"startRecord":    {strconv.Itoa(start)},
	}
	base := c.base
	if base == "" {
		base = sruBase
	}
	resp, err := providerhttp.Do(ctx, c.http, c.gate, providerhttp.Request{
		Provider: providerName,
		URL:      base + "?" + params.Encode(),
		Header:   http.Header{"Accept": {"application/xml, text/xml"}},
	})
	if err != nil {
		return nil, classify(err)
	}
	defer resp.Body.Close()
	var out sruResponse
	if err := decodeXML(io.LimitReader(resp.Body, maxResponseBytes), &out); err != nil {
		return nil, fmt.Errorf("decode SRU response: %w", err)
	}
	if len(out.Diagnostics) > 0 {
		d := out.Diagnostics[0]
		return nil, fmt.Errorf("bne SRU diagnostic %s: %s %s", d.URI, d.Message, d.Details)
	}
	if len(out.Records) > maxRecords {
		out.Records = out.Records[:maxRecords]
	}
	return &out, nil
}

// classify marks what outlived the shared loop's retries for the aggregator
// and scheduled discovery.
func classify(err error) error {
	var statusErr *providerhttp.StatusError
	var heldErr *providerhttp.HeldError
	switch {
	case errors.Is(err, errPaced):
		return fmt.Errorf("%w: %w", providererr.ErrRateLimited, err)
	case errors.As(err, &statusErr), errors.As(err, &heldErr), errors.Is(err, context.Canceled):
		return err
	default:
		return fmt.Errorf("%w: %w", providererr.ErrUnavailable, err)
	}
}

func parseRecords(page *sruResponse) []edition {
	var out []edition
	for _, r := range page.Records {
		if ed, ok := parseRecord(r.Data.Record); ok {
			out = append(out, ed)
		}
	}
	return out
}

func recordIDFromForeignID(foreignID string) (string, error) {
	id, ok := strings.CutPrefix(strings.TrimSpace(foreignID), idPrefix)
	if !ok || !mmsIDRe.MatchString(id) {
		return "", errors.New("bne: not a book id: " + strconv.Quote(foreignID))
	}
	return id, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
