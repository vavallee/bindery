package metadata

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// dedupeAuthorsByNameReference is dedupeAuthorsByName as it was on main before
// #4730, kept to prove the rewrite changes nothing when no authority file
// record is involved.
func dedupeAuthorsByNameReference(authors []models.Author, primaryProvider string) []models.Author {
	best := make(map[string]int)
	maxCount := make(map[string]int)
	for i := range authors {
		key := canonicalAuthorKey(authors[i].Name)
		if key == "" {
			continue
		}
		if n := authorBookCount(authors[i]); n > maxCount[key] {
			maxCount[key] = n
		}
		if j, ok := best[key]; !ok || betterAuthorRecord(authors[i], authors[j], primaryProvider) {
			best[key] = i
		}
	}
	out := make([]models.Author, 0, len(authors))
	for i := range authors {
		key := canonicalAuthorKey(authors[i].Name)
		if key == "" || best[key] == i {
			kept := authors[i]
			if n := maxCount[key]; n > 0 && authorBookCount(kept) == 0 {
				// A fresh struct, so the provider's own record is not written
				// through a shared pointer.
				stats := models.AuthorStats{}
				if kept.Statistics != nil {
					stats = *kept.Statistics
				}
				stats.BookCount = n
				kept.Statistics = &stats
			}
			out = append(out, kept)
		}
	}
	return out
}

func TestDedupeAuthorsByName_MatchesReferenceWithoutAuthorityRecords(t *testing.T) {
	rng := rand.New(rand.NewSource(4730))
	names := []string{"Arthur C. Brooks", "Brooks, Arthur C.", "Arthur C Brooks", "Jo Nesbo", "Jo Nesbø", "Stephen King", "King, Stephen", ""}
	providers := []string{"openlibrary", "ol", "hardcover", "googlebooks", "dnb", ""}
	primaries := []string{"", "openlibrary", "hardcover", "dnb"}
	for seed := 0; seed < 4000; seed++ {
		n := 1 + rng.Intn(8)
		in := make([]models.Author, n)
		for i := range in {
			a := models.Author{
				Name:             names[rng.Intn(len(names))],
				MetadataProvider: providers[rng.Intn(len(providers))],
				RatingsCount:     rng.Intn(3),
			}
			if rng.Intn(4) > 0 {
				a.ForeignID = fmt.Sprintf("id%d", rng.Intn(6))
			}
			if rng.Intn(2) == 0 {
				a.Disambiguation = []string{"", "Dune", "It"}[rng.Intn(3)]
			}
			if rng.Intn(3) > 0 {
				a.Statistics = &models.AuthorStats{BookCount: rng.Intn(3)}
			}
			in[i] = a
		}
		primary := primaries[rng.Intn(len(primaries))]
		want := dedupeAuthorsByNameReference(in, primary)
		got := dedupeAuthorsByName(in, primary)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d, primary %q: got %+v, want %+v (input %+v)", seed, primary, got, want, in)
		}
	}
}

// Tied records of one provider keep the first as the representative, so the
// foreign id Add Author binds is the provider's best ranked hit.
func TestDedupeAuthorsByName_TiedDuplicatesKeepTheFirstRecord(t *testing.T) {
	for _, provider := range []string{"openlibrary", "hardcover"} {
		in := []models.Author{
			{Name: "Stephen King", ForeignID: "z-first", MetadataProvider: provider},
			{Name: "Stephen King", ForeignID: "a-second", MetadataProvider: provider, Disambiguation: "It"},
		}
		got := dedupeAuthorsByName(in, "")
		if len(got) != 1 || got[0].ForeignID != "z-first" {
			t.Errorf("%s: got %+v, want the first record z-first", provider, got)
		}
	}
}
