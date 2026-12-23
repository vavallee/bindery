package indexer

// searchQueryCategories expands an indexer's configured categories for the
// ad-hoc multi-indexer search (GET /indexer/search).
//
// A free-text search has no media type to narrow by, so unlike
// filterCategoriesForMedia it keeps every category the indexer was configured
// with. What it must not do — and did, until this — is send those leaf IDs
// alone. An indexer whose Torznab mapping advertises only the broad parent
// answers a leaf-only request with an empty feed rather than an error: Nyaa
// maps 7000 (Literature) but not 7020, so a configured [7020] returned nothing
// while the book search, which sends [7000 7020] for an indexer that opted in
// to parents, returned its catalogue. The symptom was an ad-hoc search that
// found nothing on precisely the indexers the book page searched fine, with no
// error anywhere to explain it.
//
// A parent is added only for a thousand the indexer carries (7000 for 7xxx,
// 3000 for 3xxx), and only under two further conditions:
//
//   - the indexer opted in (Indexer.IncludeParentCategories), since the bare
//     parents are noisy on trackers that do map their leaves;
//   - no configured ID is above 9999. Any such ID leaves the whole list
//     unchanged, even if it also holds standard 7xxx or 3xxx IDs.
//
// The second condition is stricter than in filterCategoriesForMedia. The book
// search passes a list with custom IDs through untouched only when it has no
// standard child in the requested media's thousand. When it has one, the book
// search drops the custom IDs and can still add the parent.
//
// Every configured category is kept and the parents are prepended, so the
// request is a superset of what was sent before and no result can be lost.
func searchQueryCategories(cats []int, includeParentCategories bool) []int {
	if len(cats) == 0 || !includeParentCategories {
		return cats
	}
	hasBooks, hasAudio := false, false
	for _, c := range cats {
		if c > 9999 {
			return cats
		}
		switch c / 1000 {
		case 7:
			hasBooks = true
		case 3:
			hasAudio = true
		}
	}
	out := make([]int, 0, len(cats)+2)
	if hasBooks {
		out = append(out, 7000)
	}
	if hasAudio {
		out = append(out, 3000)
	}
	seen := make(map[int]bool, len(cats)+2)
	for _, c := range out {
		seen[c] = true
	}
	for _, c := range cats {
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}
