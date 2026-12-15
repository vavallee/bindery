package bne

import (
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// spanishLanguage is the code the representative edition is preferred in.
// This provider exists for Spanish libraries, so a work is named after its
// Spanish edition when it has one.
const spanishLanguage = "spa"

// linkPeople rewrites the author headings of one result set so that each
// person carries one heading (see identities). The input is not modified.
func linkPeople(eds []edition) []edition {
	var all []person
	for _, ed := range eds {
		all = append(all, ed.authors...)
	}
	ids := newIdentities(all)
	out := slices.Clone(eds)
	for i := range out {
		out[i].authors = slices.Clone(out[i].authors)
		for j, p := range out[i].authors {
			out[i].authors[j] = ids.resolve(p)
		}
	}
	return out
}

// groupWorks folds edition records into one book per work, in first
// appearance order. Two editions of one author belong to one work when they
// share a title, or when one's title is the other's original title, which is
// what puts a translation with its original.
func groupWorks(eds []edition) []models.Book {
	parent := map[string]string{}
	var find func(string) string
	find = func(k string) string {
		p, ok := parent[k]
		if !ok || p == k {
			parent[k] = k
			return k
		}
		parent[k] = find(p)
		return parent[k]
	}
	nodes := make([]string, len(eds))
	for i, ed := range eds {
		who := ""
		if len(ed.authors) > 0 {
			who = ed.authors[0].nameKey()
		}
		nodes[i] = who + "|" + titleKey(ed.title)
		root := find(nodes[i])
		if ed.originalTitle != "" {
			if other := find(who + "|" + titleKey(ed.originalTitle)); other != root {
				parent[other] = root
			}
		}
	}

	var order []string
	groups := map[string][]edition{}
	for i, ed := range eds {
		root := find(nodes[i])
		if _, ok := groups[root]; !ok {
			order = append(order, root)
		}
		groups[root] = append(groups[root], ed)
	}
	books := make([]models.Book, 0, len(order))
	for _, root := range order {
		books = append(books, buildWork(groups[root]))
	}
	return books
}

// buildWork turns one work's editions into a book. The representative edition
// supplies the foreign ID: the Spanish edition entered on file first, so the
// ID stays put when BNE catalogues a new printing. The title is the one most
// editions in its language carry.
func buildWork(group []edition) models.Book {
	rep := slices.MinFunc(group, compareRepresentative)
	b := models.Book{
		ForeignID:        idPrefix + rep.id,
		Title:            commonTitle(group, rep),
		Language:         rep.language,
		MetadataProvider: providerName,
		Monitored:        true,
		Status:           models.BookStatusWanted,
		Genres:           []string{},
		Description:      rep.description,
		Narrator:         strings.Join(rep.narrators, ", "),
	}
	b.SortTitle = b.Title
	b.OriginalTitle = commonOriginalTitle(group)
	if len(rep.authors) > 0 {
		b.Author = rep.authors[0].toAuthor()
	}
	for _, ed := range group {
		if b.Description == "" {
			b.Description = ed.description
		}
		if ed.date != nil && ed.language == rep.language && (b.ReleaseDate == nil || ed.date.Before(*b.ReleaseDate)) {
			b.ReleaseDate = ed.date
		}
		for _, p := range ed.authors {
			if id := p.foreignID(); id != "" && !slices.Contains(b.CreditedAuthorForeignIDs, id) {
				b.CreditedAuthorForeignIDs = append(b.CreditedAuthorForeignIDs, id)
			}
		}
		for _, g := range ed.genres {
			if len(b.Genres) < maxGenres && !slices.Contains(b.Genres, g) {
				b.Genres = append(b.Genres, g)
			}
		}
		b.Editions = append(b.Editions, toEdition(ed))
		b.ProviderISBNs = append(b.ProviderISBNs, ed.isbn13...)
		b.ProviderISBNs = append(b.ProviderISBNs, ed.isbn10...)
	}
	return b
}

// compareRepresentative orders Spanish editions first, then by the date
// entered on file, then by record number.
func compareRepresentative(a, b edition) int {
	if sa, sb := a.language == spanishLanguage, b.language == spanishLanguage; sa != sb {
		if sa {
			return -1
		}
		return 1
	}
	if a.entered != b.entered {
		switch {
		case a.entered == "":
			return 1
		case b.entered == "":
			return -1
		}
		return strings.Compare(a.entered, b.entered)
	}
	return strings.Compare(a.id, b.id)
}

func commonTitle(group []edition, rep edition) string {
	counts := map[string]int{}
	for _, ed := range group {
		if ed.language == rep.language {
			counts[ed.title]++
		}
	}
	return mostCommon(counts, rep.title)
}

func commonOriginalTitle(group []edition) string {
	counts := map[string]int{}
	for _, ed := range group {
		if ed.originalTitle != "" {
			counts[ed.originalTitle]++
		}
	}
	return mostCommon(counts, "")
}

func mostCommon(counts map[string]int, fallback string) string {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	best := fallback
	for _, k := range keys {
		if counts[k] > counts[best] {
			best = k
		}
	}
	return best
}

func toEdition(ed edition) models.Edition {
	title := ed.title
	if ed.subtitle != "" {
		title += ": " + ed.subtitle
	}
	e := models.Edition{
		ForeignID:   idPrefix + ed.id,
		Title:       title,
		Publisher:   ed.publisher,
		PublishDate: ed.date,
		Language:    ed.language,
		IsEbook:     ed.ebook,
		EditionInfo: ed.statement,
		Narrators:   ed.narrators,
	}
	if len(ed.isbn13) > 0 {
		v := ed.isbn13[0]
		e.ISBN13 = &v
	}
	if len(ed.isbn10) > 0 {
		v := ed.isbn10[0]
		e.ISBN10 = &v
	}
	if ed.pages > 0 {
		pages := ed.pages
		e.NumPages = &pages
	}
	if ed.ebook {
		e.Format = models.MediaTypeEbook
	}
	return e
}

// titleKey is the grouping key for a title: case, accents and spacing folded,
// and a typographic apostrophe the same as a straight one.
func titleKey(title string) string {
	title = strings.ReplaceAll(title, "’", "'")
	return strings.ReplaceAll(textutil.FoldForSearch(indexer.CanonicalDedupKey(title)), " ", "")
}

// rankBooks orders search results by how well title and author answer the
// query, since BNE's own order carries no relevance. Works with a credited
// author come first, because one without cannot be added; then more of the
// query's words found in title and author, then a title wholly in the query,
// then more editions.
func rankBooks(books []models.Book, query string) {
	want := words(query)
	score := func(b models.Book) (bool, int) {
		have := words(b.Title + " " + b.OriginalTitle)
		title := words(b.Title)
		whole := len(title) > 0
		for _, w := range title {
			whole = whole && slices.Contains(want, w)
		}
		if b.Author != nil {
			have = append(have, words(b.Author.Name)...)
		}
		n := 0
		for _, w := range want {
			if slices.Contains(have, w) {
				n++
			}
		}
		return whole, n
	}
	slices.SortStableFunc(books, func(a, b models.Book) int {
		wa, na := score(a)
		wb, nb := score(b)
		switch {
		case (a.Author == nil) != (b.Author == nil):
			if a.Author != nil {
				return -1
			}
			return 1
		case na != nb:
			return nb - na
		case wa != wb:
			if wa {
				return -1
			}
			return 1
		}
		return len(b.Editions) - len(a.Editions)
	})
}

// words splits s into case and accent folded words.
func words(s string) []string {
	return strings.FieldsFunc(textutil.FoldForSearch(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}
