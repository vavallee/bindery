// Package metadata aggregates book and author data from multiple public
// sources (OpenLibrary, Google Books, Hardcover) behind a unified interface.
package metadata

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/metadata/audnex"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// aggregatorCore is one immutable configuration of the aggregator: the
// primary provider, the enrichers in order, and the shared caches and
// audiobook clients. Every lookup runs start to finish on a single core.
//
// Nothing writes a core's fields after it has been published through
// Aggregator.cur. A reconfiguration builds a new core and swaps the pointer,
// so a lookup that began on the old primary finishes on the old primary, and
// a nested call (ResolveCanonicalAuthor calling GetAuthor, GetBookByISBN
// asking the primary for a canonical record) stays on the core it started on,
// because it is a method call on that same core and a core has no way to
// reach the Aggregator that published it. The caches and the in-flight
// request table are pointers shared by every core of one Aggregator; their
// keys carry the provider set (see bindCacheProviders), so a core never
// reads an entry that a different provider set wrote.
type aggregatorCore struct {
	primary   Provider
	enrichers []Provider
	// authorEnrichers fill an author's empty photo and bio after GetAuthor
	// (#3287). Empty unless one is switched on.
	authorEnrichers []AuthorEnricher
	audnex          AudnexBookClient
	audible         audibleCatalogue
	// audibleOff and audnexOff are the operator's switches for the two
	// audiobook sources that are not enrichers (#1890, #2015). While set, the
	// source is not contacted and nothing cached from it is served.
	audibleOff bool
	audnexOff  bool
	cache      *ttlCache
	requests   *requestCache
}

// AudnexBookClient is the narrow audnex capability the aggregator needs for
// ASIN-based audiobook metadata lookup.
type AudnexBookClient interface {
	GetBook(ctx context.Context, asin string) (*audnex.Book, error)
}

// SearchAuthors queries the primary provider and every enricher in parallel,
// then merges: same-person records (by canonical name, treating "Last, First"
// and "First Last" as equal) collapse to the single most-complete record, and
// the result is ranked by how well each name matches the query. This both
// surfaces authors the primary lacks and de-fragments OpenLibrary's habit of
// returning several partial records for one author. Providers that error or
// time out are skipped; an error is returned only when every provider fails.
func (a *aggregatorCore) SearchAuthors(ctx context.Context, query string) ([]models.Author, error) {
	authors, _, err := a.SearchAuthorsWithOutcome(ctx, query)
	return authors, err
}

// SearchAuthorsWithOutcome is SearchAuthors plus which providers dropped out
// of the fan-out. Callers that PERSIST a provider link from a search result
// (the Audiobookshelf import, the Calibre relink, the add flow's canonical
// match, the CSV and Readarr importers) must use this one and consult
// SearchOutcome.SafeToBind before writing a foreign ID, because the link they
// write decides which provider that author syncs from forever (#2271, #2332).
func (a *aggregatorCore) SearchAuthorsWithOutcome(ctx context.Context, query string) ([]models.Author, SearchOutcome, error) {
	primary := a.PrimaryProviderName()
	providers := a.providers()
	if len(providers) == 0 {
		return nil, SearchOutcome{Primary: primary}, nil
	}
	results, report := searchFanOutWithFailures(ctx, a.primary, providers, func(c context.Context, p Provider) ([]models.Author, error) {
		return a.searchProviderAuthors(c, p, query)
	})
	outcome := report.outcome(primary)
	if len(report.answered) == 0 && report.firstErr != nil {
		return nil, outcome, report.firstErr
	}

	var all []models.Author
	for i := range providers {
		// Stamp records that arrived without a provider identity with the
		// provider that returned them, so the primary-preference below (and
		// the add flow) can trust MetadataProvider.
		pname := normalizedProviderName(providerName(providers[i]))
		for j := range results[i] {
			if results[i][j].MetadataProvider == "" {
				results[i][j].MetadataProvider = pname
			}
		}
		all = append(all, results[i]...)
	}
	merged := dedupeAuthorsByName(all, normalizedProviderName(providerName(a.primary)))
	rerankAuthorsByRelevance(merged, query)
	merged = demoteCompositeAuthors(merged, query)
	return merged, outcome, nil
}

// ResolveCanonicalAuthor finds the richest OpenLibrary record for an author name
// — the canonical (inversion-aware) name match with the largest catalogue — and
// returns its full profile (bio/image from GetAuthor; ratings/disambiguation
// from the search record). It queries OpenLibrary directly, NOT the merged/
// deduped author search, so the OL record can't be collapsed away by another
// provider. Returns nil when no confident OL record (BookCount > 0) exists. Used
// to resolve the author of a name-only result (e.g. Google Books) when adding it.
func (a *aggregatorCore) ResolveCanonicalAuthor(ctx context.Context, name string) (*models.Author, error) {
	author, _, err := a.ResolveCanonicalAuthorLookup(ctx, name)
	return author, err
}

// CanonicalAuthorLookup says what a canonical author lookup actually learned,
// which a nil author alone cannot: nil is also what an OpenLibrary that is not
// configured returns.
type CanonicalAuthorLookup struct {
	// Consulted is true only when OpenLibrary was configured and its author
	// search answered without error.
	Consulted bool
	// SameNameRecords counts the OpenLibrary records whose name matches the
	// query by canonical key, whatever their work count. A record with no
	// works is not trusted as the author, but it is still a sign OpenLibrary
	// knows the name, so a caller deciding "nobody knows this person" must
	// treat any of them as a reason not to.
	SameNameRecords int
}

// ResolveCanonicalAuthorLookup is ResolveCanonicalAuthor plus what the lookup
// established. A caller that wants to act on "OpenLibrary has no such author"
// needs Consulted, because the same nil answer comes back when OpenLibrary is
// not in the provider set (disabled, or never configured).
func (a *aggregatorCore) ResolveCanonicalAuthorLookup(ctx context.Context, name string) (*models.Author, CanonicalAuthorLookup, error) {
	var lookup CanonicalAuthorLookup
	var ol Provider
	for _, p := range a.providers() {
		if p != nil && normalizedProviderName(p.Name()) == "openlibrary" {
			ol = p
			break
		}
	}
	if ol == nil {
		return nil, lookup, nil
	}
	results, err := a.searchProviderAuthors(ctx, ol, name)
	if err != nil {
		return nil, lookup, err
	}
	lookup.Consulted = true
	want := canonicalAuthorKey(name)
	var best *models.Author
	for i := range results {
		r := &results[i]
		if canonicalAuthorKey(r.Name) != want {
			continue
		}
		lookup.SameNameRecords++
		if authorBookCount(*r) <= 0 {
			continue
		}
		if best == nil || authorBookCount(*r) > authorBookCount(*best) {
			best = r
		}
	}
	if best == nil {
		return nil, lookup, nil
	}

	full, err := a.GetAuthor(ctx, best.ForeignID)
	if err != nil {
		return nil, lookup, err
	}
	// Start from the search record (ratings, work count, disambiguation), then
	// overlay GetAuthor's richer profile (bio, image). Copy into a fresh value so
	// we never mutate GetAuthor's cached object.
	out := *best
	if full != nil {
		out.ForeignID = full.ForeignID
		out.Name = full.Name
		if full.Description != "" {
			out.Description = full.Description
		}
		if full.ImageURL != "" {
			out.ImageURL = full.ImageURL
		}
		if full.SortName != "" {
			out.SortName = full.SortName
		}
		if full.Disambiguation != "" {
			out.Disambiguation = full.Disambiguation
		}
		if full.RatingsCount > 0 {
			out.RatingsCount = full.RatingsCount
		}
		if full.AverageRating > 0 {
			out.AverageRating = full.AverageRating
		}
	}
	return &out, lookup, nil
}

// fanOutReport is what searchFanOutWithFailures learned about each provider
// it was given, in provider order.
type fanOutReport struct {
	// failed errored or timed out; reasons maps each to a FailureReason.
	failed  []string
	reasons map[string]string
	// answered returned without error, match or not.
	answered []string
	// skipped returned ErrProviderNotConfigured: never asked (#4212).
	skipped []string
	// firstErr is the first error that was not ErrProviderNotConfigured.
	firstErr error
}

// outcome turns the report into the SearchOutcome callers see.
func (r fanOutReport) outcome(primary string) SearchOutcome {
	o := newSearchOutcome(primary, r.failed, r.answered, r.firstErr)
	o.Skipped = r.skipped
	o.FailureReasons = r.reasons
	return o
}

// searchFanOutWithFailures runs fn against the primary and every enricher in
// parallel (each under searchDeadline), returning each provider's results in
// provider order (primary first) and a report of which providers answered,
// which dropped out and why, and which were skipped for missing credentials.
// Its former sibling searchFanOut discarded who dropped out, which is the
// root of #2271: a caller could not tell "the primary provider has no such record" from "the
// primary provider would not answer", and one of those is a fact about the
// world while the other is a fact about the last eight seconds. Binding an
// author permanently on the strength of the second is the bug.
func searchFanOutWithFailures[T any](ctx context.Context, primary Provider, providers []Provider, fn func(context.Context, Provider) ([]T, error)) (results [][]T, report fanOutReport) {
	results = make([][]T, len(providers))
	errs := make([]error, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		if p == nil {
			continue
		}
		wg.Add(1)
		go func(i int, p Provider) {
			defer wg.Done()
			// providers() lists the primary first, when there is one.
			pctx, cancel := context.WithTimeout(ctx, searchDeadline(i == 0 && primary != nil))
			defer cancel()
			r, err := fn(pctx, p)
			results[i] = r
			errs[i] = err
		}(i, p)
	}
	wg.Wait()
	for i, p := range providers {
		if p == nil {
			continue
		}
		name := normalizedProviderName(providerName(p))
		if errs[i] != nil {
			// A provider with no credentials configured has not FAILED; it
			// was never in the running. Counting it as a failure would make
			// every install without a Hardcover token look permanently
			// degraded. It is reported as skipped so a caller can say "not
			// searched" rather than show a bare empty result (#4212).
			if errors.Is(errs[i], ErrProviderNotConfigured) {
				report.skipped = append(report.skipped, name)
			} else {
				slog.Warn("metadata search: provider failed", "provider", p.Name(), "error", errs[i])
				report.failed = append(report.failed, name)
				if report.reasons == nil {
					report.reasons = map[string]string{}
				}
				report.reasons[name] = FailureReason(errs[i])
				if report.firstErr == nil {
					report.firstErr = errs[i]
				}
			}
			results[i] = nil
			continue
		}
		report.answered = append(report.answered, name)
	}
	return results, report
}

// canonicalAuthorKey normalizes an author name to a comparison key, treating
// "Last, First" the same as "First Last" so a person's inverted and natural
// forms collapse together.
//
// It folds through textutil.NormalizeAuthorName — the author-identity alphabet
// — rather than a local normalizer. The local one kept only letters and digits,
// and a combining mark is neither, so a decomposed "José Saramago" was cut at
// the accent into "jos e saramago" while the composed spelling became
// "josé saramago". Two keys for one person, and every provider disagrees with
// macOS about which form to send (#1647). internal/normdrift now holds this
// function to the same Unicode-form invariance as the rest.
func canonicalAuthorKey(name string) string {
	key := textutil.NormalizeAuthorName(uninvertAuthorName(name))
	if folded, ok := foldDuplicatedAuthorKey(key); ok {
		return folded
	}
	return key
}

// CanonicalAuthorKey is the exported form of canonicalAuthorKey, so callers
// (e.g. the API layer matching a search result's author name against the
// library) identify authors the same way ResolveCanonicalAuthor does.
func CanonicalAuthorKey(name string) string {
	return canonicalAuthorKey(name)
}

// uninvertAuthorName converts "Last, First" to "First Last"; other forms are
// returned unchanged (whitespace-trimmed).
func uninvertAuthorName(name string) string {
	n := strings.TrimSpace(name)
	if i := strings.Index(n, ","); i > 0 {
		last := strings.TrimSpace(n[:i])
		first := strings.TrimSpace(n[i+1:])
		if last != "" && first != "" {
			return first + " " + last
		}
	}
	return n
}

// authorBookCount returns the author's known work count, or 0 when unknown
// (providers other than OpenLibrary leave Statistics nil).
func authorBookCount(a models.Author) int {
	if a.Statistics == nil {
		return 0
	}
	return a.Statistics.BookCount
}

// dedupeAuthorsByName collapses records that refer to the same person (canonical
// name) to the single most-complete one — primary-provider identity first, then
// most works, then most ratings (each compared only when both report it, since
// only some providers populate them), then the earliest (provider-first)
// occurrence. primaryProvider is the normalized name of the configured primary
// metadata provider; pass "" to disable the preference. Records with an empty
// name pass through untouched. Output order follows the kept records' positions.
//
// A kept record that reports no work count takes the largest one its collapsed
// duplicates reported. Identity and count are separate questions: the primary
// provider's record must win the first, but Hardcover, DNB and Google Books
// rarely answer the second, and dropping OpenLibrary's count with its record
// left the add dialog with nothing to show beside the author.
func dedupeAuthorsByName(authors []models.Author, primaryProvider string) []models.Author {
	// groupOf[i] is the group authors[i] collapses into, -1 for a record with an
	// empty name. Groups are numbered by the lowest index they contain, so the
	// numbering never depends on anything but the input.
	groupOf := make([]int, len(authors))
	byKey := make(map[string][]int)
	for i := range authors {
		groupOf[i] = -1
		if key := canonicalAuthorKey(authors[i].Name); key != "" {
			byKey[key] = append(byKey[key], i)
		}
	}
	for _, idx := range byKey {
		assignAuthorGroups(authors, idx, groupOf)
	}

	members := make(map[int][]int)
	for i, g := range groupOf {
		if g >= 0 {
			members[g] = append(members[g], i)
		}
	}
	out := make([]models.Author, 0, len(authors))
	for i := range authors {
		g := groupOf[i]
		if g < 0 {
			out = append(out, authors[i])
			continue
		}
		sort.Ints(members[g])
		best, maxCount := members[g][0], 0
		for _, j := range members[g] {
			if n := authorBookCount(authors[j]); n > maxCount {
				maxCount = n
			}
			if betterGroupRecord(authors[j], authors[best], primaryProvider) {
				best = j
			}
		}
		if best != i {
			continue
		}
		kept := authors[i]
		if maxCount > 0 && authorBookCount(kept) == 0 {
			// A fresh struct, so the provider's own record is not written
			// through a shared pointer.
			stats := models.AuthorStats{}
			if kept.Statistics != nil {
				stats = *kept.Statistics
			}
			stats.BookCount = maxCount
			kept.Statistics = &stats
		}
		out = append(out, kept)
	}
	return out
}

// authorityFileProviders are the providers whose author ids name one authority
// record per person and whose records carry life dates or an occupation in
// Disambiguation. Two records of the same name from one of them are two people
// (Pierre Bourdieu the sociologist and a physician of the same name, #4730).
// OpenLibrary and Hardcover are deliberately absent: they hold duplicate
// records for one person, so the same name there usually means one author and
// collapsing is the right answer.
var authorityFileProviders = map[string]struct{}{"bnf": {}, "bne": {}}

// assignAuthorGroups sets groupOf for the records in idx, which all share one
// canonical name. The result does not depend on the order of idx.
//
//  1. Authority file records are split into people first. A person is one
//     authority record: one provider and one foreign id. Two ids are two
//     people even when their Disambiguation is the same ("ecrivain" twice),
//     since a distinct authority record is a distinct person; the
//     Disambiguation is only what the add dialog shows. A record whose id has
//     no Disambiguation anywhere cannot be told apart by what it says, so it
//     folds into that provider's described person with the lowest foreign
//     id; with no described person a provider's records stay together, as
//     before.
//  2. Every other record (OpenLibrary, Hardcover, Google Books and so on) is
//     placed by how many people step 1 found. With one it joins that person,
//     as before; with none the records collapse among themselves, as before.
//     With two or more there is nothing to say which person the record is, so
//     the non authority records collapse into one row of their own, which
//     lends no work count to either person.
func assignAuthorGroups(authors []models.Author, idx []int, groupOf []int) {
	type person struct {
		provider string
		min      int // lowest index, names the group
		members  []int
	}
	isAuthority := func(a models.Author) bool {
		_, ok := authorityFileProviders[normalizedProviderName(a.MetadataProvider)]
		return ok && a.ForeignID != ""
	}
	personKey := func(a models.Author) string {
		return normalizedProviderName(a.MetadataProvider) + "|" + a.ForeignID
	}
	// An id is described when any of its records carries a Disambiguation.
	described := map[string]bool{}
	for _, i := range idx {
		if a := authors[i]; isAuthority(a) && strings.TrimSpace(a.Disambiguation) != "" {
			described[personKey(a)] = true
		}
	}
	people := map[string]*person{}
	add := func(p *person, i int) {
		p.members = append(p.members, i)
		if i < p.min {
			p.min = i
		}
	}
	var undescribed []int
	for _, i := range idx {
		a := authors[i]
		if !isAuthority(a) {
			continue
		}
		k := personKey(a)
		if !described[k] {
			undescribed = append(undescribed, i)
			continue
		}
		if people[k] == nil {
			people[k] = &person{provider: normalizedProviderName(a.MetadataProvider), min: i}
		}
		add(people[k], i)
	}
	// Undescribed records join the described person of their provider whose
	// foreign id is lowest (a string comparison, which only has to be the same
	// on every run); with none they form one person of their own.
	for _, i := range undescribed {
		prov := normalizedProviderName(authors[i].MetadataProvider)
		var target *person
		for _, p := range people {
			if p.provider == prov && (target == nil || lowestForeignID(authors, p.members) < lowestForeignID(authors, target.members)) {
				target = p
			}
		}
		if target == nil {
			k := prov + "|"
			if people[k] == nil {
				people[k] = &person{provider: prov, min: i}
			}
			target = people[k]
		}
		add(target, i)
	}
	for _, p := range people {
		for _, i := range p.members {
			groupOf[i] = p.min
		}
	}

	var others []int
	for _, i := range idx {
		if !isAuthority(authors[i]) {
			others = append(others, i)
		}
	}
	if len(others) == 0 {
		return
	}
	target := others[0] // lowest index: a group of their own
	if len(people) == 1 {
		for _, p := range people {
			target = p.min
		}
	}
	for _, i := range others {
		groupOf[i] = target
	}
}

// betterGroupRecord is betterAuthorRecord plus one tie break that does not look
// at input order, for two records of the same authority file provider only:
// the one with a Disambiguation shows, then the lowest foreign id (a string
// comparison, stable across runs, not meaningful), then the name. Every other
// tie keeps the record that came first, as dedupeAuthorsByName always did, so
// the representative of a group of OpenLibrary or Hardcover duplicates is still
// the provider's best ranked hit.
func betterGroupRecord(a, b models.Author, primaryProvider string) bool {
	if betterAuthorRecord(a, b, primaryProvider) {
		return true
	}
	if betterAuthorRecord(b, a, primaryProvider) {
		return false
	}
	pa := normalizedProviderName(a.MetadataProvider)
	_, authority := authorityFileProviders[pa]
	if !authority || pa != normalizedProviderName(b.MetadataProvider) || a.ForeignID == "" || b.ForeignID == "" {
		return false
	}
	ad, bd := strings.TrimSpace(a.Disambiguation) != "", strings.TrimSpace(b.Disambiguation) != ""
	if ad != bd {
		return ad
	}
	if a.ForeignID != b.ForeignID {
		return a.ForeignID < b.ForeignID
	}
	return a.Name < b.Name
}

// lowestForeignID is the smallest foreign id among the records at idx.
func lowestForeignID(authors []models.Author, idx []int) string {
	low := authors[idx[0]].ForeignID
	for _, i := range idx[1:] {
		if authors[i].ForeignID < low {
			low = authors[i].ForeignID
		}
	}
	return low
}

// betterAuthorRecord reports whether record a is a more complete representative
// of an author than b. The primary provider's record wins outright (after the
// noise-name check): the author's provider identity decides where the catalogue
// is imported from, so a user who promoted DNB to primary must get the dnb:
// record even though OpenLibrary's same-name record reports richer counts
// (issue #1574 — DNB-primary setups silently imported English OL catalogues).
// Beyond that, a provider that reports a count (>0) is preferred over one that
// doesn't (0 = unknown), so OpenLibrary's work/ratings-bearing records win over
// enrichers that omit them; ties keep the earlier (provider-first) one.
func betterAuthorRecord(a, b models.Author, primaryProvider string) bool {
	if c := preferNonDuplicatedAuthorName(a.Name, b.Name); c != 0 {
		return c > 0
	}
	if c := preferPrimaryProvider(a, b, primaryProvider); c != 0 {
		return c > 0
	}
	if c := preferLinkableAuthor(a, b); c != 0 {
		return c > 0
	}
	if c := preferKnownGreater(authorBookCount(a), authorBookCount(b)); c != 0 {
		return c > 0
	}
	if c := preferKnownGreater(a.RatingsCount, b.RatingsCount); c != 0 {
		return c > 0
	}
	return false
}

// preferLinkableAuthor prefers a record that carries a provider id over a name
// only one. Google Books author results have no id, and only a record with an
// id can be bound, so letting a name only record win the same name tie turned
// a DNB or Hardcover match into a miss that no retry could fix (#2332).
func preferLinkableAuthor(a, b models.Author) int {
	ah, bh := a.ForeignID != "", b.ForeignID != ""
	if ah == bh {
		return 0
	}
	if ah {
		return 1
	}
	return -1
}

// preferPrimaryProvider prefers the record carrying the configured primary
// provider's identity. Returns 0 when the preference is disabled (primary
// unknown) or both records agree on being primary / non-primary.
func preferPrimaryProvider(a, b models.Author, primaryProvider string) int {
	if primaryProvider == "" {
		return 0
	}
	ap := normalizedProviderName(a.MetadataProvider) == primaryProvider
	bp := normalizedProviderName(b.MetadataProvider) == primaryProvider
	if ap == bp {
		return 0
	}
	if ap {
		return 1
	}
	return -1
}

// preferNonDuplicatedAuthorName prefers a clean author label over provider noise
// that repeats the same token sequence, e.g. OpenLibrary's occasional
// "Black, Chuck, Black, Chuck" duplicate for "Chuck Black".
func preferNonDuplicatedAuthorName(a, b string) int {
	ad, bd := duplicatedAuthorName(a), duplicatedAuthorName(b)
	if ad == bd {
		return 0
	}
	if ad {
		return -1
	}
	return 1
}

func duplicatedAuthorName(name string) bool {
	_, ok := foldDuplicatedAuthorKey(textutil.NormalizeAuthorName(name))
	return ok
}

func foldDuplicatedAuthorKey(key string) (string, bool) {
	tokens := strings.Fields(key)
	if len(tokens) < 4 || len(tokens)%2 != 0 {
		return "", false
	}
	half := len(tokens) / 2
	for i := 0; i < half; i++ {
		if tokens[i] != tokens[i+half] {
			return "", false
		}
	}
	return strings.Join(tokens[:half], " "), true
}

// preferKnownGreater compares two counts where 0 means "unknown": a known value
// beats unknown, and two known values compare by magnitude. Returns +1 if a is
// preferable, -1 if b is, 0 if indistinguishable.
func preferKnownGreater(a, b int) int {
	if (a > 0) != (b > 0) {
		if a > 0 {
			return 1
		}
		return -1
	}
	if a > 0 && b > 0 && a != b {
		if a > b {
			return 1
		}
		return -1
	}
	return 0
}

// authorRelevance scores how well an author name matches the query, accounting
// for "Last, First" forms by also scoring the un-inverted name.
func authorRelevance(name, query string) float64 {
	r := searchRelevance(name, query)
	if inv := uninvertAuthorName(name); inv != strings.TrimSpace(name) {
		if ri := searchRelevance(inv, query); ri > r {
			r = ri
		}
	}
	return r
}

// rerankAuthorsByRelevance reorders authors so the best name matches rank first,
// tiebreaking by work count then ratings (both compared only when present), then
// original order.
func rerankAuthorsByRelevance(authors []models.Author, query string) {
	if len(authors) < 2 || !queryHasLetters(query) {
		return
	}
	scores := make([]float64, len(authors))
	for i := range authors {
		scores[i] = authorRelevance(authors[i].Name, query)
	}
	order := make([]int, len(authors))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool {
		ix, iy := order[x], order[y]
		if scores[ix] != scores[iy] {
			return scores[ix] > scores[iy]
		}
		if c := preferKnownGreater(authorBookCount(authors[ix]), authorBookCount(authors[iy])); c != 0 {
			return c > 0
		}
		if c := preferKnownGreater(authors[ix].RatingsCount, authors[iy].RatingsCount); c != 0 {
			return c > 0
		}
		return ix < iy
	})
	reordered := make([]models.Author, len(authors))
	for i, j := range order {
		reordered[i] = authors[j]
	}
	copy(authors, reordered)
}

// SearchBooks queries the primary provider and every configured enricher in
// parallel, then merges the results: primary hits rank first, followed by
// enricher hits the primary didn't already return. This surfaces books the
// primary (OpenLibrary) lacks — e.g. recent titles present in Google Books or
// Hardcover. Providers that error or time out are skipped rather than failing
// the search; an error is returned only when every provider fails. Duplicates
// are collapsed across providers by ISBN, then by normalized title+author.
func (a *aggregatorCore) SearchBooks(ctx context.Context, query string) ([]models.Book, error) {
	books, _, err := a.SearchBooksWithOutcome(ctx, query)
	return books, err
}

// SearchBooksWithOutcome is SearchBooks plus which providers dropped out of
// the fan-out. A caller that persists the author identity carried on a result
// must consult SearchOutcome.SafeToBind(book.Author.ForeignID) first, for the
// reason SearchAuthorsWithOutcome gives: with the primary timed out, a
// fallback's record comes back looking exactly like a genuine primary miss
// (#2332).
func (a *aggregatorCore) SearchBooksWithOutcome(ctx context.Context, query string) ([]models.Book, SearchOutcome, error) {
	primary := a.PrimaryProviderName()
	providers := a.providers() // primary first, then enrichers
	if len(providers) == 0 {
		return []models.Book{}, SearchOutcome{Primary: primary}, nil
	}
	results, report := searchFanOutWithFailures(ctx, a.primary, providers, func(c context.Context, p Provider) ([]models.Book, error) {
		return a.searchProviderBooks(c, p, query)
	})
	outcome := report.outcome(primary)
	// Only surface an error when no provider succeeded; otherwise return what we
	// found, even if some providers failed.
	if len(report.answered) == 0 && report.firstErr != nil {
		return nil, outcome, report.firstErr
	}

	// Non-nil so an empty result JSON-encodes as `[]`, not `null` — a nil slice
	// reaches the frontend as `null` and crashes callers that `.map()` over it.
	merged := []models.Book{}
	seenISBN := map[string]bool{}
	seenTA := map[string]bool{}
	for i := range providers {
		for _, b := range results[i] {
			if searchBookSeen(b, seenISBN, seenTA) {
				continue
			}
			merged = append(merged, b)
		}
	}

	rerankByRelevance(merged, query)
	return merged, outcome, nil
}

// rerankByRelevance reorders merged search results so the best title matches
// rank first regardless of which provider supplied them — without this, results
// stay grouped by provider and a strong match from an enricher sits below a
// weaker provider's whole block. Skipped for ISBN/numeric queries (no title to
// match). Ties fall back to popularity only when BOTH sides report it (OL and
// Hardcover populate RatingsCount inconsistently, so 0 means unknown, not
// unpopular), then to the original provider-first order for stability.
func rerankByRelevance(books []models.Book, query string) {
	if len(books) < 2 || !queryHasLetters(query) {
		return
	}
	scores := make([]float64, len(books))
	for i := range books {
		scores[i] = bookSearchRelevance(books[i], query)
	}
	order := make([]int, len(books))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool {
		ix, iy := order[x], order[y]
		if scores[ix] != scores[iy] {
			return scores[ix] > scores[iy]
		}
		rx, ry := books[ix].RatingsCount, books[iy].RatingsCount
		if rx > 0 && ry > 0 && rx != ry {
			return rx > ry
		}
		return ix < iy
	})
	reordered := make([]models.Book, len(books))
	for i, j := range order {
		reordered[i] = books[j]
	}
	copy(books, reordered)
}

// searchStopwords are low-information English words ignored when comparing the
// query's tokens to a title (the exact/prefix/substring tiers still see them).
var searchStopwords = map[string]bool{
	"the": true, "of": true, "a": true, "an": true, "and": true, "to": true, "in": true, "for": true,
}

// bookSearchRelevance scores a book against the query, accounting for the author.
// Query tokens satisfied by the book's author are removed from what the TITLE
// must match — so for a "title author" query the real book (whose author usually
// isn't in its title) outranks summary/companion books that stuff the author name
// into their title. Taking the max with the plain title score means author
// awareness can only help, never hurt.
func bookSearchRelevance(b models.Book, query string) float64 {
	q := textutil.FoldForSearch(query)
	if q == "" {
		return 0
	}
	if b.Author == nil || b.Author.Name == "" {
		return searchRelevance(b.Title, q)
	}
	authorTokens := make(map[string]bool)
	for _, tok := range strings.Fields(textutil.FoldForSearch(b.Author.Name)) {
		authorTokens[tok] = true
	}
	titleToks := make([]string, 0, len(strings.Fields(q)))
	authorMatched := false
	for _, tok := range strings.Fields(q) {
		if authorTokens[tok] {
			authorMatched = true
			continue
		}
		titleToks = append(titleToks, tok)
	}
	if !authorMatched || len(titleToks) == 0 {
		return searchRelevance(b.Title, q)
	}
	reduced := strings.Join(titleToks, " ")
	score := max(searchRelevance(b.Title, reduced), searchRelevance(b.Title, q))
	// Small positive signal that the author matched the query, so a book BY the
	// queried author edges out a comparable-title match by a different author
	// (e.g. a real edition vs. a "summary of" companion). Too small to override a
	// clearly stronger title match.
	return score + authorQueryMatchBonus
}

const authorQueryMatchBonus = 0.05

// searchRelevance scores how well a book title matches the query (0..1, higher
// is better). Both sides pass through textutil.FoldForSearch, the same alphabet
// the library search box uses, so a provider title spelled "Phönix" is reachable
// from a query typed "phonix" and the two searches behave alike. The score
// is continuous within each tier — a tighter (shorter) title outranks a looser
// one at the same tier — so title length, not provider order, separates matches.
func searchRelevance(title, query string) float64 {
	t := textutil.FoldForSearch(title)
	q := textutil.FoldForSearch(query)
	if t == "" || q == "" {
		return 0
	}
	if t == q {
		return 1.0
	}
	// Word-boundary prefix/substring via space padding.
	pt := " " + t + " "
	pq := " " + q + " "
	switch {
	case strings.HasPrefix(pt, pq):
		return 0.90 + 0.05*lenRatio(q, t)
	case strings.Contains(pt, pq):
		return 0.70 + 0.10*lenRatio(q, t)
	}
	qToks := nonStopwordTokens(q)
	if len(qToks) == 0 {
		qToks = strings.Fields(q)
	}
	if len(qToks) == 0 {
		return 0
	}
	tset := make(map[string]bool)
	for _, tok := range strings.Fields(t) {
		tset[tok] = true
	}
	matched := 0
	for _, tok := range qToks {
		if tset[tok] {
			matched++
		}
	}
	cov := float64(matched) / float64(len(qToks))
	if matched == len(qToks) {
		return 0.45 + 0.15*cov*lenRatio(q, t)
	}
	return 0.30 * cov
}

// lenRatio returns len(short)/len(long) clamped to [0,1]; longer (looser) titles
// get a smaller ratio, so a tighter match scores higher within its tier.
func lenRatio(short, long string) float64 {
	if len(long) == 0 {
		return 0
	}
	r := float64(len(short)) / float64(len(long))
	if r > 1 {
		return 1
	}
	return r
}

// nonStopwordTokens splits s into space-separated tokens minus stopwords.
func nonStopwordTokens(s string) []string {
	var out []string
	for _, tok := range strings.Fields(s) {
		if !searchStopwords[tok] {
			out = append(out, tok)
		}
	}
	return out
}

// queryHasLetters reports whether the query contains any letter; a purely
// numeric query (ISBN) has no title to rank against.
func queryHasLetters(q string) bool {
	for _, r := range q {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// searchBookSeen reports whether book b duplicates one already emitted — by any
// of its (normalized) ISBNs, or by its normalized title+author — and registers
// b's keys so later providers' copies are dropped. Because providers are walked
// primary-first, the primary's copy of a duplicated book is the one kept.
func searchBookSeen(b models.Book, seenISBN, seenTA map[string]bool) bool {
	var isbns []string
	dup := false
	for _, raw := range b.ProviderISBNs {
		n := isbnutil.Normalize(raw)
		if n == "" {
			continue
		}
		isbns = append(isbns, n)
		if seenISBN[n] {
			dup = true
		}
	}
	ta := titleAuthorKey(b)
	if ta != "" && seenTA[ta] {
		dup = true
	}
	if dup {
		return true
	}
	for _, n := range isbns {
		seenISBN[n] = true
	}
	if ta != "" {
		seenTA[ta] = true
	}
	return false
}

// titleAuthorKey builds a normalized "title|author" dedup key, or "" when the
// title is empty (in which case the caller falls back to ISBN-only dedup).
//
// The title half uses FoldForTitleMatch, not FoldForSearch. This is an
// identity: a collision here DROPS a provider's result from the list the user
// picks from, so the recall alphabet is the wrong tool. FoldForSearch is lossy
// by design (NFKC, & to "and", apostrophes and the katakana middle dot
// deleted) and its own doc comment says never to compare identities with it.
func titleAuthorKey(b models.Book) string {
	title := textutil.FoldForTitleMatch(b.Title)
	if title == "" {
		return ""
	}
	author := ""
	if b.Author != nil {
		author = textutil.NormalizeAuthorName(b.Author.Name)
	}
	// Include the format so the same work in different formats (an ebook edition
	// from one provider, an audiobook from another) is NOT collapsed — the user
	// must be able to see and pick the format.
	return title + "|" + author + "|" + searchFormatKey(b.MediaType)
}

// searchFormatKey folds a media type into a dedup bucket. An unspecified type is
// treated as ebook (the common case for print/ebook-only providers like Google
// Books), so two ebook editions still collapse while an audiobook stays distinct.
func searchFormatKey(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case models.MediaTypeAudiobook:
		return "audiobook"
	case models.MediaTypeBoth:
		return "both"
	default:
		return "ebook"
	}
}

// GetAuthor returns an author profile from the provider that owns foreignID,
// cached for 24 hours. A WithCacheBypass context skips the cached copy and
// replaces it with the provider's answer (#2601).
func (a *aggregatorCore) GetAuthor(ctx context.Context, foreignID string) (*models.Author, error) {
	// A synthetic Google Books author has no upstream record. (nil, nil) is the
	// "nobody owns this ID" answer callers already handle: the refresh skips it
	// and Add Book builds the author from the name it was given.
	if IsSyntheticAuthorID(foreignID) {
		return nil, nil
	}
	provider := a.providerForForeignID(foreignID)
	if provider == nil {
		return nil, nil
	}
	provider, scope := resolveCacheProvider(ctx, provider)
	key := "author:" + scope + ":" + foreignID
	// Read, not consumed: the provider call below is the only lookup this
	// makes, and leaving the flag on ctx lets tests and logs see it there.
	if CacheBypassed(ctx) {
		author, err := provider.GetAuthor(ctx, foreignID)
		if err != nil {
			return nil, err
		}
		a.cache.set(key, cloneAuthor(author))
		return author, nil
	}
	author, err := cachedRequest(ctx, a, a.cache, "author", key, func(ctx context.Context) (*models.Author, error) {
		return provider.GetAuthor(ctx, foreignID)
	}, cloneAuthor)
	if err != nil {
		return nil, err
	}
	return author, nil
}

func (a *aggregatorCore) GetBook(ctx context.Context, foreignID string) (*models.Book, error) {
	ctx, _ = a.bindCacheProviders(ctx)
	provider := a.providerForForeignID(foreignID)
	if provider == nil {
		return nil, nil
	}
	provider, scope := resolveCacheProvider(ctx, provider)
	// Cache the provider response before enrichment, so a live enricher's
	// configuration is checked on every call, including primary cache hits.
	book, err := cachedRequest(ctx, a, a.cache, "book", "book:"+scope+":"+foreignID, func(ctx context.Context) (*models.Book, error) {
		return provider.GetBook(ctx, foreignID)
	}, cloneBook)
	if err != nil || book == nil {
		return book, err
	}
	if len(book.Description) < 50 || book.ImageURL == "" {
		a.enrichBook(ctx, book)
	}
	return book, nil
}

func (a *aggregatorCore) GetEditions(ctx context.Context, bookForeignID string) ([]models.Edition, error) {
	provider := a.providerForForeignID(bookForeignID)
	if provider == nil {
		return nil, nil
	}
	return a.providerEditions(ctx, provider, bookForeignID)
}

// GetEditionsFromProvider fetches editions from a named provider, bypassing
// prefix-based routing. This is used when callers know the provider from UI
// state but the stored foreign ID is an unprefixed provider-native value.
func (a *aggregatorCore) GetEditionsFromProvider(ctx context.Context, providerName, bookForeignID string) ([]models.Edition, error) {
	providerName = strings.TrimSpace(strings.ToLower(providerName))
	bookForeignID = strings.TrimSpace(bookForeignID)
	if providerName == "" || bookForeignID == "" {
		return nil, nil
	}

	for _, provider := range a.providers() {
		if provider == nil || normalizedProviderName(provider.Name()) != normalizedProviderName(providerName) {
			continue
		}
		return a.providerEditions(ctx, provider, bookForeignID)
	}
	return nil, ErrProviderNotConfigured
}

// GetEditionsBatchFromProvider fetches the editions of many works from a named
// provider in as few requests as the provider allows, sharing the per work
// editions cache with GetEditionsFromProvider: cached works cost nothing and
// fetched ones are cached for the next call. The result is keyed by the id as
// given and holds only the works that were answered. A work missing from it
// (or every work, when the provider cannot batch or the batch failed) is for
// the caller to fetch per work with GetEditionsFromProvider.
func (a *aggregatorCore) GetEditionsBatchFromProvider(ctx context.Context, providerName string, ids []string) map[string][]models.Edition {
	out := make(map[string][]models.Edition, len(ids))
	providerName = strings.TrimSpace(strings.ToLower(providerName))
	if providerName == "" || len(ids) == 0 {
		return out
	}
	var provider Provider
	for _, p := range a.providers() {
		if p != nil && normalizedProviderName(p.Name()) == normalizedProviderName(providerName) {
			provider = p
			break
		}
	}
	if provider == nil {
		return out
	}
	provider, scope := resolveCacheProvider(ctx, provider)
	batcher, ok := provider.(EditionsBatchProvider)
	if !ok {
		return out
	}
	hardcover := normalizedProviderName(provider.Name()) == "hardcover"
	cacheKey := func(id string) string {
		if hardcover {
			id = strings.TrimSpace(strings.TrimPrefix(id, "hc:"))
		}
		return "editions:" + scope + ":" + id
	}
	cache := a.cache
	if cache == nil {
		cache = a.requests.shortCache()
	}
	var missing []string
	a.requests.mu.Lock()
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if value, ok := cache.get(cacheKey(id)); ok {
			out[id] = cloneEditions(value.([]models.Edition))
			continue
		}
		missing = append(missing, id)
	}
	a.requests.mu.Unlock()
	if len(missing) == 0 {
		return out
	}
	fetched, err := batcher.GetEditionsBatch(ctx, missing)
	if err != nil {
		slog.Debug("editions batch failed; callers fetch per work", "provider", providerName, "error", err)
	}
	a.requests.mu.Lock()
	defer a.requests.mu.Unlock()
	for id, editions := range fetched {
		cache.set(cacheKey(id), cloneEditions(editions))
		out[id] = cloneEditions(editions)
	}
	return out
}

// GetBookByISBN is GetBookByISBNWithOutcome for callers that only display or
// match the record. A caller that shows the record for the user to add, or
// writes its ids, needs the outcome instead.
func (a *aggregatorCore) GetBookByISBN(ctx context.Context, isbn string) (*models.Book, error) {
	book, _, err := a.GetBookByISBNWithOutcome(ctx, isbn)
	return book, err
}

// GetBookByISBNWithOutcome looks the ISBN up across the providers, preferring
// the primary's record, and reports which providers failed on the way. A
// provider that errors is stepped past, so with the primary timing out a
// fallback's record comes back looking like the answer. The Add Book dialog
// must not offer that record: adding it makes the fallback the book's and the
// author's permanent provider (#2612). Check SafeToBind(book.ForeignID).
//
// Such a record is also not cached, so the next lookup asks the primary again
// instead of serving the fallback's answer for the life of the cache entry. A
// cache hit therefore never carries a primary failure.
//
// The cache key carries the bound provider scope, so an answer built under one
// configuration (a Hardcover token, a primary switch) is not served after it
// changes, and every caller gets its own copy of the cached book (#2869).
func (a *aggregatorCore) GetBookByISBNWithOutcome(ctx context.Context, isbn string) (*models.Book, SearchOutcome, error) {
	isbn = isbnutil.Normalize(isbn)
	ctx, scope := a.bindCacheProviders(ctx)
	key := "isbn:" + scope + ":" + isbn
	primaryName := a.PrimaryProviderName()
	if cached, ok := a.cachedBook(key); ok {
		return cached, SearchOutcome{Primary: primaryName}, nil
	}

	var (
		errs             []error
		failed, answered []string
	)
	skippedUnconfigured := false
	providers := a.providers()
	var primaryFallback *models.Book
	var firstFallback *models.Book
	finish := func(book *models.Book) (*models.Book, SearchOutcome, error) {
		var firstErr error
		if len(errs) > 0 {
			firstErr = errs[0]
		}
		outcome := newSearchOutcome(primaryName, failed, answered, firstErr)
		if !outcome.SafeToBind(book.ForeignID) {
			slog.Warn("isbn lookup: primary metadata provider failed, not caching the fallback's record",
				"isbn", isbn, "primary", outcome.Primary, "failed", outcome.FailureSummary(), "fallback", book.ForeignID)
			return a.cacheISBNBook(ctx, key, book, false), outcome, nil
		}
		return a.cacheISBNBook(ctx, key, book, true), outcome, nil
	}
	for idx, provider := range providers {
		if provider == nil {
			continue
		}
		bound, _ := resolveCacheProvider(ctx, provider)
		book, err := bound.GetBookByISBN(ctx, isbn)
		if err != nil {
			// A held primary stops the lookup; a held enricher is just a failed
			// provider, so the primary's answer and later fallbacks still count.
			if idx == 0 && IsProviderHold(err) {
				return nil, newSearchOutcome(primaryName, []string{normalizedProviderName(providerName(provider))}, answered, err), err
			}
			if errors.Is(err, ErrProviderNotConfigured) {
				skippedUnconfigured = true
				slog.Debug("isbn provider not configured", "provider", provider.Name())
				continue
			}
			errs = append(errs, fmt.Errorf("%s: %w", provider.Name(), err))
			failed = append(failed, normalizedProviderName(providerName(provider)))
			slog.Debug("isbn lookup provider failed", "provider", provider.Name(), "error", err)
			continue
		}
		answered = append(answered, normalizedProviderName(providerName(provider)))
		if book == nil {
			continue
		}
		if canonical, status := a.lookupCanonicalPrimaryBook(ctx, isbn, *book); status != canonicalPrimaryBookNoMatch {
			if status == canonicalPrimaryBookMatched {
				return finish(canonical)
			}
			if idx > 0 || len(providers) == 1 {
				return finish(book)
			}
		}
		if firstFallback == nil {
			firstFallback = book
		}
		if idx == 0 && len(providers) > 1 {
			primaryFallback = book
			continue
		}
		if primaryFallback != nil {
			continue
		}
		return finish(book)
	}

	if primaryFallback != nil {
		return finish(primaryFallback)
	}
	if firstFallback != nil {
		return finish(firstFallback)
	}

	outcome := newSearchOutcome(primaryName, failed, answered, nil)
	if len(errs) > 0 {
		outcome.FirstErr = errs[0]
		return nil, outcome, errors.Join(errs...)
	}
	var noBook *models.Book
	if !skippedUnconfigured {
		a.cache.set(key, noBook)
	}
	return nil, outcome, nil
}

// cacheISBNBook fills in a thin ISBN record and, when store is true, caches a
// copy of it under key. A record filled in while a provider or enricher was
// failing is incomplete, so it goes in the five minute cache rather than the
// 24 hour one and the failing lookup is retried once per window (#2869).
func (a *aggregatorCore) cacheISBNBook(ctx context.Context, key string, book *models.Book, store bool) *models.Book {
	complete := true
	if book != nil && len(book.Description) < 50 {
		// Try fetching the full record from the provider before falling back to
		// enrichers. ISBN search results are often lightweight (title + ForeignID
		// only); GetBook returns the canonical description, cover, etc.
		if book.ForeignID != "" {
			if provider := a.providerForForeignID(book.ForeignID); provider != nil {
				provider, _ = resolveCacheProvider(ctx, provider)
				full, err := provider.GetBook(ctx, book.ForeignID)
				if err != nil && !errors.Is(err, ErrProviderNotConfigured) {
					complete = false
				}
				if err == nil && full != nil {
					if len(full.Description) > len(book.Description) {
						book.Description = full.Description
					}
					if book.ImageURL == "" && full.ImageURL != "" {
						book.ImageURL = full.ImageURL
					}
					if preferStrongerRating(book.AverageRating, book.RatingsCount, full.AverageRating, full.RatingsCount) {
						book.AverageRating = full.AverageRating
						book.RatingsCount = full.RatingsCount
					}
					if book.MetadataProvider == "" && full.MetadataProvider != "" {
						book.MetadataProvider = full.MetadataProvider
					}
					if book.Language == "" && full.Language != "" {
						book.Language = full.Language
					}
				}
			}
		}
		if len(book.Description) < 50 && !a.enrichBook(ctx, book) {
			complete = false
		}
	}
	if store {
		a.storeBook(ctx, key, book, complete)
	}
	return book
}

// cachedBook returns a copy of the book cached under key, from the 24 hour
// cache or the five minute one. A cached nil (a lookup that found nothing) is
// a hit too.
func (a *aggregatorCore) cachedBook(key string) (*models.Book, bool) {
	if cached, ok := a.cache.get(key); ok {
		return cloneBook(cached.(*models.Book)), true
	}
	if cached, ok := a.requests.shortCache().get(key); ok {
		return cloneBook(cached.(*models.Book)), true
	}
	return nil, false
}

// storeBook caches a copy of book under key, so the caller keeps sole use of
// the pointer it returns. An incomplete book is kept for five minutes only. A
// cancelled request stores nothing, since what it built may be partial.
func (a *aggregatorCore) storeBook(ctx context.Context, key string, book *models.Book, complete bool) {
	if ctx.Err() != nil {
		return
	}
	if complete {
		a.cache.set(key, cloneBook(book))
		return
	}
	a.requests.shortCache().set(key, cloneBook(book))
}

// GetBookFromProvider fetches a single book by foreign ID from the named
// provider ("openlibrary" or "hardcover"). It bypasses the TTL cache so the
// rebind flow always gets a fresh record. Returns ErrProviderNotConfigured
// when no matching provider is found.
func (a *aggregatorCore) GetBookFromProvider(ctx context.Context, providerName, foreignID string) (*models.Book, error) {
	providerName = strings.TrimSpace(strings.ToLower(providerName))
	if a.primary.Name() == providerName {
		return a.primary.GetBook(ctx, foreignID)
	}
	for _, enricher := range a.enrichers {
		if enricher.Name() == providerName {
			return enricher.GetBook(ctx, foreignID)
		}
	}
	return nil, ErrProviderNotConfigured
}

// ResolveBookByISBNWithOutcome walks every provider (primary first, then
// enrichers) and returns the first hit whose author carries a usable
// foreignAuthorId. Used at add time when the user picked a search result from
// a provider that doesn't expose author IDs (notably DNB), and by the
// Goodreads importer.
//
// Returns a nil book when no provider has the ISBN; the caller should treat
// that as "couldn't resolve". A provider error on one source is logged at
// debug level and treated as a miss, so a single flaky provider doesn't block
// resolution. That is also why the outcome exists: the walk steps past a
// provider that errors, so a timed out primary hands the lookup to the next
// provider and its hit is indistinguishable from one the primary genuinely
// lacked. A caller that persists the returned author's identity must consult
// SearchOutcome.SafeToBind(book.Author.ForeignID) first (#2271, #2332). The
// plain ResolveBookByISBN that dropped the outcome is gone because its last
// caller, AddBook, bound through it unguarded (#2612).
//
// Only providers consulted up to the hit are reported, as failed or answered:
// the walk stops there, so a later provider did neither.
func (a *aggregatorCore) ResolveBookByISBNWithOutcome(ctx context.Context, isbn string) (*models.Book, SearchOutcome, error) {
	var (
		failed, answered []string
		firstErr         error
	)
	for _, p := range a.providers() {
		if p == nil {
			continue
		}
		book, err := p.GetBookByISBN(ctx, isbn)
		if err != nil {
			slog.Debug("resolve isbn: provider failed", "provider", p.Name(), "isbn", isbn, "error", err)
			// As in the search fan out, a provider with no credentials was
			// never in the running, so it has not failed.
			if !errors.Is(err, ErrProviderNotConfigured) {
				failed = append(failed, normalizedProviderName(providerName(p)))
				if firstErr == nil {
					firstErr = err
				}
			}
			continue
		}
		answered = append(answered, normalizedProviderName(providerName(p)))
		if book == nil || book.Author == nil || book.Author.ForeignID == "" {
			continue
		}
		return book, newSearchOutcome(a.PrimaryProviderName(), failed, answered, firstErr), nil
	}
	return nil, newSearchOutcome(a.PrimaryProviderName(), failed, answered, firstErr), nil
}
