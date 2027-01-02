package openlibrary

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// editionSearchFields is the field list asked of /search/editions.json.
const editionSearchFields = "key,title,language,isbn,cover_i,publish_year"

// editionSearchMaxLimit bounds one SearchEditions request. The endpoint
// returned 1000 documents for limit=1000 when it was evaluated (2026-12-22);
// Bindery asks for far fewer because the caller wants one language of one work.
const editionSearchMaxLimit = 200

var (
	workIDPattern   = regexp.MustCompile(`^OL[0-9]+W$`)
	languagePattern = regexp.MustCompile(`^[a-z]{3}$`)
)

// editionSearchResponse is the body of /search/editions.json. The endpoint is
// undocumented (added to OpenLibrary on 2026-10-08), so every field Bindery
// reads is declared here and a body of any other shape is an error.
type editionSearchResponse struct {
	NumFound int                `json:"numFound"`
	Docs     []editionSearchDoc `json:"docs"`
}

type editionSearchDoc struct {
	Key         string   `json:"key"`          // "/books/OL123M" or a bare id
	Title       string   `json:"title"`        // may be absent
	Language    []string `json:"language"`     // ISO 639-2/B codes; key absent when unknown
	ISBN        []string `json:"isbn"`         // isbn13 and isbn10 mixed in one flat list
	CoverI      *int     `json:"cover_i"`      // integer, or absent
	PublishYear []int    `json:"publish_year"` // years, not dates
}

// SearchEditions asks OpenLibrary's /search/editions.json for the editions of
// one work in one language, with query `work_key:<workID> language:<language>`.
//
// workID is the bare work id ("OL45804W"); the endpoint returns nothing for
// "/works/OL45804W" or a quoted id. language is an ISO 639-2/B code as in
// editions.json ("dut", "ger", "fre"). Both are validated before they reach
// the query string. limit is clamped to 1..editionSearchMaxLimit.
//
// A bilingual edition (language ["dut","eng"]) matches a query for either
// code, and is returned with Language set to the requested code. The edition
// does contain that language, and the wanted language is what the caller asked
// about. Editions with no language entry cannot match a language query at all.
//
// The result is de-duplicated by edition key: the endpoint was seen returning
// one key twice for OL798419W. Any non-200 status, undecodable body or a
// document without a key is an error, so a caller can fall back to
// GetEditions. The request goes through getJSON and so shares the client's
// transport, rate gate and User-Agent.
func (c *Client) SearchEditions(ctx context.Context, workID, language string, limit int) ([]models.Edition, error) {
	if !workIDPattern.MatchString(workID) {
		return nil, fmt.Errorf("search editions: invalid work id %q", workID)
	}
	if !languagePattern.MatchString(language) {
		return nil, fmt.Errorf("search editions: invalid language code %q", language)
	}
	limit = min(max(limit, 1), editionSearchMaxLimit)

	q := url.Values{}
	q.Set("q", "work_key:"+workID+" language:"+language)
	q.Set("fields", editionSearchFields)
	q.Set("limit", fmt.Sprint(limit))

	var resp editionSearchResponse
	if err := c.getJSON(ctx, baseURL+"/search/editions.json?"+q.Encode(), &resp); err != nil {
		return nil, fmt.Errorf("search editions for %s (%s): %w", workID, language, err)
	}

	seen := make(map[string]bool, len(resp.Docs))
	editions := make([]models.Edition, 0, len(resp.Docs))
	for _, d := range resp.Docs {
		id := strings.TrimPrefix(d.Key, "/books/")
		if id == "" {
			return nil, fmt.Errorf("search editions for %s (%s): document without a key", workID, language)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		editions = append(editions, editionFromSearchDoc(d, id, language))
	}
	return editions, nil
}

// editionFromSearchDoc maps one search document onto an Edition. Language is
// the wanted code when the document lists it, else the document's first code.
func editionFromSearchDoc(d editionSearchDoc, id, wanted string) models.Edition {
	ed := models.Edition{ForeignID: id, Title: d.Title, Monitored: true}
	switch {
	case slices.Contains(d.Language, wanted):
		ed.Language = wanted
	case len(d.Language) > 0:
		ed.Language = d.Language[0]
	}
	for _, n := range d.ISBN {
		n := strings.TrimSpace(n)
		switch {
		case len(n) == 13 && ed.ISBN13 == nil:
			ed.ISBN13 = &n
		case len(n) == 10 && ed.ISBN10 == nil:
			ed.ISBN10 = &n
		}
	}
	if d.CoverI != nil && *d.CoverI > 0 {
		ed.ImageURL = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, *d.CoverI)
	}
	return ed
}

// GetEditionsForLanguage is GetEditions plus a fallback for works too large
// for it. GetEditions stops at editionsMaxFetch, so on a work with more
// editions than that an edition in the wanted language can sit past the cap
// and never be seen (Pride and Prejudice, OL66554W, 4051 editions, has a Dutch
// edition outside the first 1000). When the cap was hit and language is set,
// the editions SearchEditions finds for that language and GetEditions did not
// return are appended.
//
// Below the cap, or with an empty language, the result is exactly what
// GetEditions returns and no extra request is made. If SearchEditions fails
// for any reason the GetEditions result is returned unchanged and the failure
// is logged, so a change in the undocumented endpoint degrades to today's
// behaviour. Only an error from GetEditions itself is returned.
func (c *Client) GetEditionsForLanguage(ctx context.Context, workID, language string) ([]models.Edition, error) {
	editions, err := c.GetEditions(ctx, workID)
	if err != nil || language == "" || len(editions) < editionsMaxFetch {
		return editions, err
	}
	found, serr := c.SearchEditions(ctx, workID, language, editionSearchMaxLimit)
	if serr != nil {
		slog.Warn("openlibrary: edition search fallback failed; keeping the capped edition list",
			"work", workID, "language", language, "error", serr)
		return editions, nil
	}
	have := make(map[string]bool, len(editions))
	for _, e := range editions {
		have[e.ForeignID] = true
	}
	for _, e := range found {
		if !have[e.ForeignID] {
			editions = append(editions, e)
		}
	}
	return editions, nil
}
