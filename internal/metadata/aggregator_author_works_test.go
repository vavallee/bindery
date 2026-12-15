package metadata

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

type mockAuthorWorkLanguageEvidenceProvider struct {
	mockProvider
	evidence map[string]AuthorWorkLanguageEvidence
	err      error
	calls    int
	books    []models.Book
	allowed  []string
}

func (m *mockAuthorWorkLanguageEvidenceProvider) GetAuthorWorkLanguageEvidence(_ context.Context, books []models.Book, allowed []string) (map[string]AuthorWorkLanguageEvidence, error) {
	m.calls++
	m.books = slices.Clone(books)
	m.allowed = slices.Clone(allowed)
	return m.evidence, m.err
}

func TestAggregator_GetAuthorWorkLanguageEvidence(t *testing.T) {
	books := []models.Book{
		{ForeignID: "hc:allowed"},
		{ForeignID: "hc:foreign"},
		{ForeignID: "hc:unknown"},
	}
	want := map[string]AuthorWorkLanguageEvidence{
		"hc:allowed": {State: AuthorWorkLanguageAllowed, Language: "eng"},
		"hc:foreign": {State: AuthorWorkLanguageNotAllowed, Language: "spa"},
		"hc:unknown": {State: AuthorWorkLanguageIndeterminate},
	}
	provider := &mockAuthorWorkLanguageEvidenceProvider{
		mockProvider: mockProvider{name: "hardcover"},
		evidence:     want,
	}
	agg := newTestAggregator(provider)

	got, err := agg.GetAuthorWorkLanguageEvidence(context.Background(), books, []string{"eng"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("evidence = %#v, want %#v", got, want)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
	if len(provider.books) != len(books) || provider.books[1].ForeignID != books[1].ForeignID {
		t.Fatalf("provider books = %+v, want %+v", provider.books, books)
	}
	if !slices.Equal(provider.allowed, []string{"eng"}) {
		t.Fatalf("provider allowed languages = %v, want [eng]", provider.allowed)
	}
}

func TestAggregator_GetAuthorWorkLanguageEvidence_UnsupportedOrUnrestricted(t *testing.T) {
	t.Run("unsupported provider", func(t *testing.T) {
		agg := newTestAggregator(&mockProvider{name: "openlibrary"})
		got, err := agg.GetAuthorWorkLanguageEvidence(context.Background(), []models.Book{{ForeignID: "OL1W"}}, []string{"eng"})
		if err != nil || got != nil {
			t.Fatalf("evidence = %#v, err = %v; want nil, nil", got, err)
		}
	})

	t.Run("unrestricted profile", func(t *testing.T) {
		provider := &mockAuthorWorkLanguageEvidenceProvider{mockProvider: mockProvider{name: "hardcover"}}
		agg := newTestAggregator(provider)
		got, err := agg.GetAuthorWorkLanguageEvidence(context.Background(), []models.Book{{ForeignID: "hc:work"}}, nil)
		if err != nil || got != nil {
			t.Fatalf("evidence = %#v, err = %v; want nil, nil", got, err)
		}
		if provider.calls != 0 {
			t.Fatalf("provider calls = %d, want 0 for an unrestricted profile", provider.calls)
		}
	})
}

func TestAggregator_GetAuthorWorkLanguageEvidence_DiscardsEvidenceOnError(t *testing.T) {
	lookupErr := errors.New("language evidence unavailable")
	want := map[string]AuthorWorkLanguageEvidence{
		"hc:translated-default": {State: AuthorWorkLanguageIndeterminate},
	}
	provider := &mockAuthorWorkLanguageEvidenceProvider{
		mockProvider: mockProvider{name: "hardcover"},
		evidence:     want,
		err:          lookupErr,
	}
	agg := newTestAggregator(provider)

	got, err := agg.GetAuthorWorkLanguageEvidence(context.Background(), []models.Book{{ForeignID: "hc:translated-default", Language: "por"}}, []string{"eng"})
	if !errors.Is(err, lookupErr) {
		t.Fatalf("error = %v, want %v", err, lookupErr)
	}
	if got != nil {
		t.Fatalf("evidence after error = %#v, want nil so scalar fallbacks remain authoritative", got)
	}
}

func TestAggregator_GetAuthorWorks_WorksProvider(t *testing.T) {
	books := []models.Book{{Title: "Dune"}, {Title: "Dune Messiah"}}
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: books},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary: primary,
		cache:   newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorks(context.Background(), "OL123A")
	if err != nil {
		t.Fatalf("GetAuthorWorks: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("expected 2 works, got %d", len(got))
	}
	if got[0].Title != "Dune" {
		t.Errorf("first title: want 'Dune', got %q", got[0].Title)
	}
}

// TestAggregator_GetAuthorWorks_CallerCannotPoisonCache verifies that a caller
// mutating the returned slice cannot corrupt the shared cache: both the cache
// set and the cache hit must clone, matching rawPrimaryAuthorWorks.
func TestAggregator_GetAuthorWorks_CallerCannotPoisonCache(t *testing.T) {
	books := []models.Book{{Title: "Dune"}, {Title: "Dune Messiah"}}
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: books},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary: primary,
		cache:   newTTLCache(time.Minute),
	}

	first, err := agg.GetAuthorWorks(context.Background(), "OL777A")
	if err != nil {
		t.Fatalf("GetAuthorWorks: %v", err)
	}
	// Poison the returned slice — must not bleed into the cached copy.
	first[0].Title = "POISONED"

	primary.authorWorks = nil // force the next call to come from cache
	second, err := agg.GetAuthorWorks(context.Background(), "OL777A")
	if err != nil {
		t.Fatalf("GetAuthorWorks (cache): %v", err)
	}
	if second[0].Title != "Dune" {
		t.Errorf("cache poisoned by caller mutation: got %q, want %q", second[0].Title, "Dune")
	}
}

func TestAggregator_GetAuthorWorks_Fallback(t *testing.T) {
	// Primary does not implement worksProvider → falls back to SearchBooks.
	books := []models.Book{{Title: "Foundation"}, {Title: "Foundation and Empire"}}
	primary := &mockProvider{name: "gb", searchBooks: books}
	agg := &aggregatorCore{requests: &requestCache{},
		primary: primary,
		cache:   newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorks(context.Background(), "OL999A")
	if err != nil {
		t.Fatalf("GetAuthorWorks (fallback): %v", err)
	}
	if len(got) != 2 {
		t.Errorf("expected 2 works from fallback, got %d", len(got))
	}
}

func TestAggregator_GetAuthorWorks_Cached(t *testing.T) {
	books := []models.Book{{Title: "Ender's Game"}}
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: books},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary: primary,
		cache:   newTTLCache(time.Minute),
	}

	_, _ = agg.GetAuthorWorks(context.Background(), "OL555A")
	primary.authorWorks = nil // clear; next call must hit cache

	got, err := agg.GetAuthorWorks(context.Background(), "OL555A")
	if err != nil {
		t.Fatalf("GetAuthorWorks (cache): %v", err)
	}
	if len(got) != 1 || got[0].Title != "Ender's Game" {
		t.Errorf("cached works mismatch: %+v", got)
	}
}

func TestAggregator_GetAuthorWorksForAuthor_MergesSupplementalByTitle(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Dune", MetadataProvider: "openlibrary"},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider: mockProvider{name: "hardcover"},
		authorWorksByName: []models.Book{
			{
				ForeignID:        "hc:dune",
				Title:            "Dune",
				Description:      "A desert planet.",
				ImageURL:         "https://img/dune.jpg",
				AverageRating:    4.5,
				RatingsCount:     1000,
				MetadataProvider: "hardcover",
			},
			{ForeignID: "hc:children-of-dune", Title: "Children of Dune", MetadataProvider: "hardcover"},
		},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if hardcover.gotAuthorName != "Frank Herbert" {
		t.Fatalf("supplemental author name = %q", hardcover.gotAuthorName)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 merged works, got %d: %+v", len(got), got)
	}
	if got[0].ForeignID != "OL1W" || got[0].MetadataProvider != "openlibrary" {
		t.Fatalf("primary identity should win duplicate title: %+v", got[0])
	}
	if got[0].HardcoverForeignID != "hc:dune" {
		t.Fatalf("matched hardcover identity = %q, want hc:dune", got[0].HardcoverForeignID)
	}
	if got[0].ImageURL != "https://img/dune.jpg" || got[0].AverageRating != 4.5 || got[0].Description == "" {
		t.Fatalf("supplemental metadata was not merged: %+v", got[0])
	}
	if got[1].ForeignID != "hc:children-of-dune" {
		t.Fatalf("supplemental-only book missing: %+v", got[1])
	}
	if got[1].HardcoverForeignID != "" {
		t.Fatalf("unmatched supplemental book should not carry matched hardcover identity: %+v", got[1])
	}
}

// TestMergeAuthorWorks_MatchedWorkKeepsHardcoverSeriesRefs covers #2207: a
// Hardcover work that matches an OpenLibrary work by title goes through
// mergeAuthorWorkMetadata rather than being appended, and used to lose its
// series membership there. Every well-known novel takes that path, so the only
// works that gained a series were the ones OpenLibrary does not list.
func TestMergeAuthorWorks_MatchedWorkKeepsHardcoverSeriesRefs(t *testing.T) {
	primary := []models.Book{
		{ForeignID: "OL1W", Title: "Leviathan Wakes", MetadataProvider: "openlibrary"},
	}
	supplemental := []models.Book{
		{
			ForeignID:        "hc:leviathan-wakes",
			Title:            "Leviathan Wakes",
			MetadataProvider: "hardcover",
			RatingsCount:     2968,
			AverageRating:    4.3,
			SeriesRefs: []models.SeriesRef{
				{ForeignID: "hc-series:1026", Title: "The Expanse", Position: "1", Primary: true},
			},
		},
		{
			ForeignID:        "hc:the-expanse-origins",
			Title:            "The Expanse Origins",
			MetadataProvider: "hardcover",
			SeriesRefs: []models.SeriesRef{
				{ForeignID: "hc-series:2210", Title: "The Expanse Origins", Position: "1", Primary: true},
			},
		},
	}

	got := mergeAuthorWorks(primary, supplemental)
	if len(got) != 2 {
		t.Fatalf("expected 2 merged works, got %d: %+v", len(got), got)
	}
	if got[0].ForeignID != "OL1W" {
		t.Fatalf("primary identity should win the duplicate title: %+v", got[0])
	}
	want := []models.SeriesRef{
		{ForeignID: "hc-series:1026", Title: "The Expanse", Position: "1", Primary: true},
	}
	if !slices.Equal(got[0].SeriesRefs, want) {
		t.Fatalf("matched work series refs = %+v, want %+v", got[0].SeriesRefs, want)
	}
	// The append path was never broken; make sure it still works.
	if len(got[1].SeriesRefs) != 1 || got[1].SeriesRefs[0].ForeignID != "hc-series:2210" {
		t.Fatalf("supplemental-only work lost its series refs: %+v", got[1])
	}
}

// TestMergeAuthorWorkMetadata_SeriesRefsPreferHardcover pins the collision
// rule chosen in #2207: Hardcover replaces a populated list, every other
// source fills an empty one and never clobbers, and a supplement with no
// series data never blanks what is already there.
func TestMergeAuthorWorkMetadata_SeriesRefsPreferHardcover(t *testing.T) {
	olRefs := []models.SeriesRef{{ForeignID: "the-expanse", Title: "The Expanse", Position: "1", Primary: true}}
	hcRefs := []models.SeriesRef{{ForeignID: "hc-series:1026", Title: "The Expanse", Position: "1", Primary: true}}

	// Hardcover replaces an OpenLibrary-parsed list rather than appending to
	// it: the two ids are different namespaces, so keeping both would upsert
	// the same real series twice and join the book to both rows.
	dst := models.Book{SeriesRefs: slices.Clone(olRefs)}
	mergeAuthorWorkMetadata(&dst, models.Book{MetadataProvider: "hardcover", SeriesRefs: hcRefs})
	if !slices.Equal(dst.SeriesRefs, hcRefs) {
		t.Errorf("hardcover series refs should replace: want %+v, got %+v", hcRefs, dst.SeriesRefs)
	}

	// A non-Hardcover supplement does not overwrite a populated list.
	dst2 := models.Book{SeriesRefs: slices.Clone(olRefs)}
	mergeAuthorWorkMetadata(&dst2, models.Book{MetadataProvider: "googlebooks", SeriesRefs: hcRefs})
	if !slices.Equal(dst2.SeriesRefs, olRefs) {
		t.Errorf("non-hardcover must not overwrite: want %+v, got %+v", olRefs, dst2.SeriesRefs)
	}

	// A non-Hardcover supplement still fills an empty list.
	dst3 := models.Book{}
	mergeAuthorWorkMetadata(&dst3, models.Book{MetadataProvider: "googlebooks", SeriesRefs: olRefs})
	if !slices.Equal(dst3.SeriesRefs, olRefs) {
		t.Errorf("fill-empty should apply: want %+v, got %+v", olRefs, dst3.SeriesRefs)
	}

	// A Hardcover supplement that knows no series leaves the existing list
	// alone instead of blanking it.
	dst4 := models.Book{SeriesRefs: slices.Clone(olRefs)}
	mergeAuthorWorkMetadata(&dst4, models.Book{MetadataProvider: "hardcover"})
	if !slices.Equal(dst4.SeriesRefs, olRefs) {
		t.Errorf("empty hardcover refs must not blank: want %+v, got %+v", olRefs, dst4.SeriesRefs)
	}
}

func TestMergeAuthorWorkMetadata_AllSeriesRefsPreferHardcover(t *testing.T) {
	primary := []models.SeriesRef{{ForeignID: "jericho-quinn", Position: "8.5"}}
	hardcover := []models.SeriesRef{
		{ForeignID: "hc-series:jericho-quinn", Position: "8.5"},
		{ForeignID: "hc-series:jericho-quinn-novellas", Position: "2"},
	}
	for _, tc := range []struct {
		name, provider         string
		stored, incoming, want []models.SeriesRef
	}{
		{"Hardcover replaces existing positions", "hardcover", primary, hardcover, hardcover},
		{"empty Hardcover keeps existing positions", "hardcover", primary, nil, primary},
		{"other provider fills missing positions", "openlibrary", nil, primary, primary},
		{"other provider keeps existing positions", "openlibrary", hardcover, primary, hardcover},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst := models.Book{AllSeriesRefs: slices.Clone(tc.stored)}
			mergeAuthorWorkMetadata(&dst, models.Book{MetadataProvider: tc.provider, AllSeriesRefs: tc.incoming})
			if !slices.Equal(dst.AllSeriesRefs, tc.want) {
				t.Errorf("merged positions = %+v, want %+v", dst.AllSeriesRefs, tc.want)
			}
		})
	}
}

func TestMergeAuthorWorkMetadata_GenrePreferHardcover(t *testing.T) {
	// Hardcover supplement replaces OL subjects with its taxonomy.
	dst := models.Book{Genres: []string{"Fiction", "American literature"}}
	src := models.Book{MetadataProvider: "hardcover", Genres: []string{"Fantasy"}}
	mergeAuthorWorkMetadata(&dst, src)
	if want := []string{"Fantasy"}; !slices.Equal(dst.Genres, want) {
		t.Errorf("hardcover genres should replace: want %v, got %v", want, dst.Genres)
	}

	// Non-Hardcover supplement does not overwrite a non-empty genre list.
	dst2 := models.Book{Genres: []string{"Fiction"}}
	src2 := models.Book{MetadataProvider: "googlebooks", Genres: []string{"Fiction / Science Fiction / General"}}
	mergeAuthorWorkMetadata(&dst2, src2)
	if want := []string{"Fiction"}; !slices.Equal(dst2.Genres, want) {
		t.Errorf("non-hardcover must not overwrite: want %v, got %v", want, dst2.Genres)
	}

	// Non-Hardcover still fills an empty genre list (existing behaviour).
	dst3 := models.Book{}
	src3 := models.Book{MetadataProvider: "googlebooks", Genres: []string{"Biography"}}
	mergeAuthorWorkMetadata(&dst3, src3)
	if want := []string{"Biography"}; !slices.Equal(dst3.Genres, want) {
		t.Errorf("fill-empty should still apply: want %v, got %v", want, dst3.Genres)
	}
}

// TestAggregator_GetAuthorWorksForAuthor_PrunesCompilations verifies that works
// an enricher (Hardcover) flags as compilations are removed: the matching
// primary (OpenLibrary) "bundle" work is dropped, the compilation entry itself
// is never added, and genuine books are untouched.
func TestAggregator_GetAuthorWorksForAuthor_PrunesCompilations(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Dune", MetadataProvider: "openlibrary"},
			{ForeignID: "OL2W", Title: "The Ultimate Dune Omnibus", MetadataProvider: "openlibrary"},
			{ForeignID: "OL3W", Title: "Children of Dune", MetadataProvider: "openlibrary"},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider: mockProvider{name: "hardcover"},
		authorWorksByName: []models.Book{
			{ForeignID: "hc:dune", Title: "Dune", ImageURL: "https://img/dune.jpg", MetadataProvider: "hardcover"},
			{ForeignID: "hc:ultimate-dune", Title: "The Ultimate Dune Omnibus", MetadataProvider: "hardcover", IsCompilation: true},
			{ForeignID: "hc:dune-messiah", Title: "Dune Messiah", MetadataProvider: "hardcover"},
		},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	titles := map[string]bool{}
	for _, b := range got {
		titles[b.Title] = true
	}
	if titles["The Ultimate Dune Omnibus"] {
		t.Errorf("compilation should have been pruned, got: %v", got)
	}
	for _, want := range []string{"Dune", "Children of Dune", "Dune Messiah"} {
		if !titles[want] {
			t.Errorf("expected %q to remain, got: %v", want, titles)
		}
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 works after pruning the omnibus, got %d: %+v", len(got), got)
	}
}

func TestAggregator_GetAuthorWorksForAuthor_PrunesTechnicalSameNameCollision(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Kingdom's Dawn", MetadataProvider: "openlibrary", Genres: []string{"Juvenile Fiction", "Christian life, fiction"}},
			{ForeignID: "OL2W", Title: "Kingdom's Hope", MetadataProvider: "openlibrary", Genres: []string{"Fiction, fantasy, general"}},
			{ForeignID: "OL3W", Title: "Rise of the Fallen", MetadataProvider: "openlibrary", Genres: []string{"Adventure and adventurers, fiction", "Christian life, fiction"}},
			{ForeignID: "OL4W", Title: "Software Defined Networks", MetadataProvider: "openlibrary", Genres: []string{
				"Computer networks",
				"Software-defined networking (Computer network technology)",
				"Professional, career & trade -> computer science -> networking",
				"Telecommunications",
			}},
		}},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary: primary,
		cache:   newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL1480449A", Name: "Chuck Black"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	titles := map[string]bool{}
	for _, b := range got {
		titles[b.Title] = true
	}
	if titles["Software Defined Networks"] {
		t.Fatalf("technical same-name collision should be pruned, got %+v", got)
	}
	for _, want := range []string{"Kingdom's Dawn", "Kingdom's Hope", "Rise of the Fallen"} {
		if !titles[want] {
			t.Fatalf("expected %q to remain, got %+v", want, got)
		}
	}
}

// TestAggregator_GetAuthorWorksForAuthor_PrunesSelfReferentialSubjectWorks
// verifies pruneAuthorWorkSelfReference against real OpenLibrary titles and
// subjects pulled from J.R.R. Tolkien's actual author-works catalogue during
// PR validation: companion guides, art books, and a biography that
// OpenLibrary's author-works endpoint credits Tolkien as "author" on despite
// being written about him, not by him — because OpenLibrary's author-role
// data has no way to distinguish the two (verified empirically: a companion
// guide's authors array is structurally identical to a real novel's). Real
// single- and co-authored Tolkien works with no such subject signal must
// still pass through unfiltered.
func TestAggregator_GetAuthorWorksForAuthor_PrunesSelfReferentialSubjectWorks(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL26329568W", Title: "J. R. R. Tolkien Companion and Guide : Volume 2", MetadataProvider: "openlibrary",
				Genres: []string{"Tolkien, j, r. r. (john ronald ruel), 1892-1973", "Authors, english", "Authors, biography"}},
			{ForeignID: "OL21034216W", Title: "Art of the Hobbit", MetadataProvider: "openlibrary",
				Genres: []string{"Tolkien, j, r. r. (john ronald ruel), 1892-1973", "Illustrations"}},
			{ForeignID: "OL39015AW", Title: "J. R. R. Tolkien", MetadataProvider: "openlibrary",
				Genres: []string{"Tolkien, j, r. r. (john ronald ruel), 1892-1973", "Authors, english", "Authors, biography"}},
			{ForeignID: "OL26320AW1", Title: "The Silmarillion", MetadataProvider: "openlibrary",
				Genres: []string{"Fiction, fantasy, general", "Middle Earth (Imaginary place)"}},
			{ForeignID: "OL26320AW2", Title: "The Hobbit", MetadataProvider: "openlibrary",
				Genres: []string{"Fiction, fantasy, general"}},
		}},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary: primary,
		cache:   newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{
		ForeignID: "OL26320A", Name: "J.R.R. Tolkien", SortName: "Tolkien, J.R.R.",
	})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	titles := map[string]bool{}
	for _, b := range got {
		titles[b.Title] = true
	}
	for _, junk := range []string{
		"J. R. R. Tolkien Companion and Guide : Volume 2",
		"Art of the Hobbit",
		"J. R. R. Tolkien",
	} {
		if titles[junk] {
			t.Errorf("self-referential subject work %q should have been pruned, got %+v", junk, got)
		}
	}
	for _, want := range []string{"The Silmarillion", "The Hobbit"} {
		if !titles[want] {
			t.Errorf("expected %q to remain, got %+v", want, got)
		}
	}
}

// TestAggregator_GetAuthorWorksForAuthor_SelfReferenceCheckDisabledWithoutSortName
// verifies pruneAuthorWorkSelfReference no-ops rather than false-positiving
// when the author record has no usable SortName (e.g. an unresolved comma,
// or empty) — a malformed or absent surname must never cause the check to
// prune arbitrary subject text via an empty-string prefix match.
func TestAggregator_GetAuthorWorksForAuthor_SelfReferenceCheckDisabledWithoutSortName(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Some Book", MetadataProvider: "openlibrary",
				Genres: []string{"Tolkien, j, r. r. (john ronald ruel), 1892-1973"}},
		}},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary: primary,
		cache:   newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL26320A", Name: "J.R.R. Tolkien"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected the work to survive when SortName is unset, got %+v", got)
	}
}

func TestAggregator_GetAuthorWorksForAuthor_MergesSupplementalIntoFirstDuplicateTitle(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Dune", MetadataProvider: "openlibrary"},
			{ForeignID: "OL2W", Title: "Dune", MetadataProvider: "openlibrary"},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider: mockProvider{name: "hardcover"},
		authorWorksByName: []models.Book{
			{
				ForeignID:        "hc:dune",
				Title:            "Dune",
				ImageURL:         "https://img/dune.jpg",
				AverageRating:    4.5,
				MetadataProvider: "hardcover",
			},
		},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected duplicate primary works to remain for downstream dedup, got %d: %+v", len(got), got)
	}
	if got[0].ImageURL != "https://img/dune.jpg" || got[0].AverageRating != 4.5 {
		t.Fatalf("first duplicate did not receive supplemental metadata: %+v", got[0])
	}
	if got[1].ImageURL != "" || got[1].AverageRating != 0 {
		t.Fatalf("supplemental metadata merged into later duplicate: %+v", got[1])
	}
}

func TestAggregator_GetAuthorWorksForAuthor_EnrichesMissingCoversAfterSupplement(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Dune", MetadataProvider: "openlibrary"},
			{ForeignID: "OL2W", Title: "Heretics of Dune", MetadataProvider: "openlibrary"},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider: mockProvider{name: "hardcover"},
		authorWorksByName: []models.Book{
			{ForeignID: "hc:dune", Title: "Dune", ImageURL: "https://img/dune.jpg", MetadataProvider: "hardcover"},
		},
	}
	google := &mockProvider{
		name:        "googlebooks",
		searchBooks: []models.Book{{Title: "Heretics of Dune", ImageURL: "https://books.google.com/heretics.jpg"}},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover, google},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 works, got %d: %+v", len(got), got)
	}
	if got[0].ImageURL != "https://img/dune.jpg" {
		t.Fatalf("matched supplemental cover was not merged: %+v", got[0])
	}
	if got[1].ImageURL != "https://books.google.com/heretics.jpg" {
		t.Fatalf("missing cover was not enriched after supplement: %+v", got[1])
	}
}

func TestAggregator_GetAuthorWorksForAuthor_ContinuesWhenSupplementFails(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{{ForeignID: "OL1W", Title: "Dune", ImageURL: "cover"}}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider:         mockProvider{name: "hardcover"},
		authorWorksByNameErr: errors.New("hardcover unavailable"),
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if len(got) != 1 || got[0].ForeignID != "OL1W" {
		t.Fatalf("expected primary result after supplement failure, got %+v", got)
	}
}

func TestAggregator_GetAuthorWorksSnapshotForAuthor_IncludesSupplementsAndReportsFailures(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Dune", MetadataProvider: "openlibrary"},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider: mockProvider{name: "hardcover"},
		authorWorksByName: []models.Book{
			{ForeignID: "hc:children-of-dune", Title: "Children of Dune", MetadataProvider: "hardcover"},
		},
	}
	agg := newTestAggregator(primary, hardcover)
	author := models.Author{ForeignID: "OL123A", Name: "Frank Herbert"}

	snapshot, err := agg.GetAuthorWorksSnapshotForAuthor(context.Background(), author)
	if err != nil {
		t.Fatalf("GetAuthorWorksSnapshotForAuthor: %v", err)
	}
	if !snapshot.Complete || len(snapshot.Books) != 2 || snapshot.Books[1].ForeignID != "hc:children-of-dune" {
		t.Fatalf("complete merged snapshot = %+v", snapshot)
	}

	hardcover.authorWorksByName = nil
	hardcover.authorWorksByNameErr = errors.New("hardcover unavailable")
	snapshot, err = agg.GetAuthorWorksSnapshotForAuthor(context.Background(), author)
	if err != nil {
		t.Fatalf("GetAuthorWorksSnapshotForAuthor after failure: %v", err)
	}
	if snapshot.Complete {
		t.Fatalf("configured supplement failure was reported complete: %+v", snapshot)
	}

	hardcover.authorWorksByNameErr = ErrProviderNotConfigured
	snapshot, err = agg.GetAuthorWorksSnapshotForAuthor(context.Background(), author)
	if err != nil {
		t.Fatalf("GetAuthorWorksSnapshotForAuthor while disabled: %v", err)
	}
	if !snapshot.Complete {
		t.Fatalf("disabled supplement made the active catalogue partial: %+v", snapshot)
	}
}

func TestAggregator_GetAuthorWorksForAuthor_DoesNotCacheUnconfiguredSupplement(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Dune", ImageURL: "cover", MetadataProvider: "openlibrary"},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider:         mockProvider{name: "hardcover"},
		authorWorksByNameErr: ErrProviderNotConfigured,
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if len(got) != 1 || got[0].ForeignID != "OL1W" {
		t.Fatalf("expected primary-only result, got %+v", got)
	}

	hardcover.authorWorksByNameErr = nil
	hardcover.authorWorksByName = []models.Book{{ForeignID: "hc:children-of-dune", Title: "Children of Dune", MetadataProvider: "hardcover"}}
	got, err = agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor after config: %v", err)
	}
	if hardcover.calls != 2 {
		t.Fatalf("supplement calls = %d, want 2", hardcover.calls)
	}
	if len(got) != 2 || got[1].ForeignID != "hc:children-of-dune" {
		t.Fatalf("expected supplemental result after config, got %+v", got)
	}
}

func TestAggregator_GetAuthorWorksForAuthor_DoesNotCacheFailedSupplement(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Dune", ImageURL: "cover", MetadataProvider: "openlibrary"},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider:         mockProvider{name: "hardcover"},
		authorWorksByNameErr: errors.New("hardcover unavailable"),
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if len(got) != 1 || got[0].ForeignID != "OL1W" {
		t.Fatalf("expected primary-only result, got %+v", got)
	}

	hardcover.authorWorksByNameErr = nil
	hardcover.authorWorksByName = []models.Book{{ForeignID: "hc:dune-messiah", Title: "Dune Messiah", MetadataProvider: "hardcover"}}
	got, err = agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor after recovery: %v", err)
	}
	if hardcover.calls != 2 {
		t.Fatalf("supplement calls = %d, want 2", hardcover.calls)
	}
	if len(got) != 2 || got[1].ForeignID != "hc:dune-messiah" {
		t.Fatalf("expected supplemental result after recovery, got %+v", got)
	}
}

func TestAggregator_GetAuthorWorksForAuthor_CachesSuccessfulSupplement(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Dune", ImageURL: "cover", MetadataProvider: "openlibrary"},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider: mockProvider{name: "hardcover"},
		authorWorksByName: []models.Book{
			{ForeignID: "hc:children-of-dune", Title: "Children of Dune", MetadataProvider: "hardcover"},
		},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected merged works, got %+v", got)
	}

	hardcover.authorWorksByName = nil
	got, err = agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL123A", Name: "Frank Herbert"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor cached: %v", err)
	}
	if hardcover.calls != 1 {
		t.Fatalf("supplement calls = %d, want 1", hardcover.calls)
	}
	if len(got) != 2 || got[1].ForeignID != "hc:children-of-dune" {
		t.Fatalf("expected cached supplemental result, got %+v", got)
	}
}

// mockLangFillerProvider is a primary provider that can derive work-level
// languages by edition-sampling (the OpenLibrary capability behind #891).
type mockLangFillerProvider struct {
	mockProvider
	byForeignID map[string]string // foreignID -> derived language
	fillCalls   int
}

func (m *mockLangFillerProvider) FillMissingWorkLanguages(_ context.Context, books []models.Book) int {
	m.fillCalls++
	filled := 0
	for i := range books {
		if books[i].Language != "" {
			continue
		}
		if lang, ok := m.byForeignID[books[i].ForeignID]; ok && lang != "" {
			books[i].Language = lang
			filled++
		}
	}
	return filled
}

func TestAggregator_FillMissingAuthorWorkLanguages_DelegatesToPrimary(t *testing.T) {
	primary := &mockLangFillerProvider{
		mockProvider: mockProvider{name: "ol"},
		byForeignID:  map[string]string{"OLSPAW": "spa"},
	}
	agg := newTestAggregator(primary)

	books := []models.Book{
		{ForeignID: "OLENGW", Language: "eng"},
		{ForeignID: "OLSPAW"},
	}
	filled := agg.FillMissingAuthorWorkLanguages(context.Background(), books)
	if filled != 1 {
		t.Fatalf("expected 1 filled, got %d", filled)
	}
	if primary.fillCalls != 1 {
		t.Errorf("expected primary FillMissingWorkLanguages to be called once, got %d", primary.fillCalls)
	}
	if books[1].Language != "spa" {
		t.Errorf("expected OLSPAW language 'spa', got %q", books[1].Language)
	}
}

// mockCoverFillerProvider is a primary works provider that can backfill a
// cover-less work from its editions (the OpenLibrary capability behind #1748).
type mockCoverFillerProvider struct {
	mockWorksProvider
	byForeignID map[string]string // foreignID -> edition cover URL
	fillCalls   int
}

func (m *mockCoverFillerProvider) FillMissingWorkCovers(_ context.Context, books []models.Book) int {
	m.fillCalls++
	filled := 0
	for i := range books {
		if books[i].ImageURL != "" {
			continue
		}
		if url, ok := m.byForeignID[books[i].ForeignID]; ok && url != "" {
			books[i].ImageURL = url
			filled++
		}
	}
	return filled
}

// GetAuthorWorks runs cover enrichment, so a cover-less work whose editions
// carry a cover comes back with its ImageURL backfilled by the primary's
// edition sampler.
func TestAggregator_GetAuthorWorks_FillsMissingCoversFromPrimary(t *testing.T) {
	primary := &mockCoverFillerProvider{
		mockWorksProvider: mockWorksProvider{
			mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
				{ForeignID: "OLHASCOVERW", Title: "Has Cover", ImageURL: "http://x/y.jpg"},
				{ForeignID: "OLNOCOVERW", Title: "No Cover"},
			}},
		},
		byForeignID: map[string]string{"OLNOCOVERW": "https://covers.openlibrary.org/b/id/42-L.jpg"},
	}
	agg := &aggregatorCore{requests: &requestCache{}, primary: primary, cache: newTTLCache(time.Minute)}

	got, err := agg.GetAuthorWorks(context.Background(), "OL123A")
	if err != nil {
		t.Fatalf("GetAuthorWorks: %v", err)
	}
	if primary.fillCalls != 1 {
		t.Errorf("expected primary FillMissingWorkCovers to be called once, got %d", primary.fillCalls)
	}
	if got[0].ImageURL != "http://x/y.jpg" {
		t.Errorf("existing cover should be untouched, got %q", got[0].ImageURL)
	}
	if want := "https://covers.openlibrary.org/b/id/42-L.jpg"; got[1].ImageURL != want {
		t.Errorf("cover-less work: want %q, got %q", want, got[1].ImageURL)
	}
}

// TestPruneAuthorWorkRedundantTitles_FragmentSplitOfWholeWork covers
// OpenLibrary listing one printed volume of a larger work as its own record
// (real title from a live Tolkien sync) when the whole work is also present
// under its own title — the split records should drop, leaving the whole.
func TestPruneAuthorWorkRedundantTitles_FragmentSplitOfWholeWork(t *testing.T) {
	books := []models.Book{
		{ForeignID: "OL1W", Title: "The Silmarillion"},
		{ForeignID: "OL2W", Title: "The Silmarillion. 1/?"},
		{ForeignID: "OL3W", Title: "The Silmarillion. 2/3"},
		{ForeignID: "OL4W", Title: "The Silmarillion. 3/3"},
		{ForeignID: "OL5W", Title: "The Way of Kings, Part One"},
		{ForeignID: "OL6W", Title: "The Way of Kings, Part Two"},
	}
	got := pruneAuthorWorkRedundantTitles(books)
	// The three Silmarillion fragments collapse into the whole-work entry;
	// the Way of Kings parts survive since no whole-work entry exists for
	// them to be a redundant split of.
	if len(got) != 3 {
		t.Fatalf("expected 3 works to survive (whole Silmarillion + both Way of Kings parts), got %d: %+v", len(got), got)
	}
	for _, b := range got {
		if strings.HasPrefix(b.Title, "The Silmarillion.") {
			t.Fatalf("Silmarillion fragment split should have been dropped once the whole work is present: %+v", got)
		}
	}
}

// TestPruneAuthorWorkRedundantTitles_KeepsFragmentsWithoutWholeWork verifies
// a trilogy with no standalone whole-work or omnibus entry keeps its
// per-volume rows — the fragment marker alone is not enough to drop a title.
func TestPruneAuthorWorkRedundantTitles_KeepsFragmentsWithoutWholeWork(t *testing.T) {
	books := []models.Book{
		{ForeignID: "OL1W", Title: "The Way of Kings, Part One"},
		{ForeignID: "OL2W", Title: "The Way of Kings, Part Two"},
	}
	got := pruneAuthorWorkRedundantTitles(books)
	if len(got) != 2 {
		t.Fatalf("expected both parts to survive with no whole-work entry present, got %d: %+v", len(got), got)
	}
}

// TestPruneAuthorWorkRedundantTitles_SlashJoinedOmnibus covers OpenLibrary
// bundling several already-listed titles into one record's title field
// (real titles from live Tolkien/Nora Roberts syncs). The joined record
// should only drop when every segment is independently present.
func TestPruneAuthorWorkRedundantTitles_SlashJoinedOmnibus(t *testing.T) {
	books := []models.Book{
		{ForeignID: "OL1W", Title: "The Fellowship of the Ring"},
		{ForeignID: "OL2W", Title: "The Hobbit"},
		{ForeignID: "OL3W", Title: "Novels (Fellowship of the Ring / Hobbit)"},
		{ForeignID: "OL4W", Title: "Forever (Heart's Victory / Rules of the Game)"},
	}
	got := pruneAuthorWorkRedundantTitles(books)
	if len(got) != 3 {
		t.Fatalf("expected the fully-known joined record to drop and the partially-known one to survive, got %d: %+v", len(got), got)
	}
	for _, b := range got {
		if b.Title == "Novels (Fellowship of the Ring / Hobbit)" {
			t.Fatalf("joined record whose segments are both already listed should have been dropped: %+v", got)
		}
	}
}

func TestAggregator_FillMissingAuthorWorkLanguages_NoOpWhenUnsupported(t *testing.T) {
	// A primary that lacks the capability must be a safe no-op.
	primary := &mockProvider{name: "plain"}
	agg := newTestAggregator(primary)

	books := []models.Book{{ForeignID: "OLW"}}
	if filled := agg.FillMissingAuthorWorkLanguages(context.Background(), books); filled != 0 {
		t.Errorf("expected 0 filled for provider without capability, got %d", filled)
	}
	if books[0].Language != "" {
		t.Errorf("language should be untouched, got %q", books[0].Language)
	}
}

// TestAggregator_GetAuthorWorksUnenriched_SkipsPerWorkCoverEnrichment pins the
// contract the ABS title lookup relies on (#2578): the unenriched catalogue
// comes back without one enricher round trip per coverless work, which is what
// GetAuthorWorks does before answering. Once the enriched catalogue is cached
// it is served as is, since it is a superset of what the caller needs.
func TestAggregator_GetAuthorWorksUnenriched_SkipsPerWorkCoverEnrichment(t *testing.T) {
	primary := &mockWorksProvider{mockProvider: mockProvider{
		name: "openlibrary",
		authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Work One"},
			{ForeignID: "OL2W", Title: "Work Two"},
			{ForeignID: "OL3W", Title: "Work Three"},
		},
	}}
	enricher := &mockProvider{name: "hardcover"}
	agg := NewAggregator(primary, enricher)
	ctx := context.Background()

	works, err := agg.GetAuthorWorksUnenriched(ctx, "OL1A")
	if err != nil {
		t.Fatalf("GetAuthorWorksUnenriched: %v", err)
	}
	if len(works) != 3 {
		t.Fatalf("works = %d, want 3", len(works))
	}
	if n := len(enricher.searchBookQueries); n != 0 {
		t.Fatalf("enricher SearchBooks calls = %d, want 0 for the unenriched catalogue", n)
	}

	// The enriched path does fan out, one lookup per coverless work. This is
	// the cost the unenriched call exists to avoid.
	if _, err := agg.GetAuthorWorks(ctx, "OL1A"); err != nil {
		t.Fatalf("GetAuthorWorks: %v", err)
	}
	if n := len(enricher.searchBookQueries); n != 3 {
		t.Fatalf("enricher SearchBooks calls after GetAuthorWorks = %d, want 3", n)
	}

	// Cached now: a failing primary is not consulted again.
	primary.authorWorksErr = context.DeadlineExceeded
	cached, err := agg.GetAuthorWorksUnenriched(ctx, "OL1A")
	if err != nil {
		t.Fatalf("GetAuthorWorksUnenriched after cache fill: %v", err)
	}
	if len(cached) != 3 {
		t.Fatalf("cached works = %d, want 3", len(cached))
	}
}

// A release date the merge takes from a supplementary provider is not the
// primary's date for the work, so it is marked unknown and an author refresh
// does not write it onto an existing book (#3105).
func TestMergeAuthorWorkMetadata_SupplementDateIsMarkedUnknown(t *testing.T) {
	d := time.Date(2002, 1, 1, 0, 0, 0, 0, time.UTC)
	dst := models.Book{MetadataProvider: "openlibrary"}
	mergeAuthorWorkMetadata(&dst, models.Book{MetadataProvider: "hardcover", ReleaseDate: &d})
	if dst.ReleaseDate == nil || !slices.Contains(dst.UnknownFields, models.BookFieldReleaseDate) {
		t.Errorf("filled date not marked: date=%v unknown=%v", dst.ReleaseDate, dst.UnknownFields)
	}

	own := time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC)
	dst2 := models.Book{MetadataProvider: "openlibrary", ReleaseDate: &own}
	mergeAuthorWorkMetadata(&dst2, models.Book{MetadataProvider: "hardcover", ReleaseDate: &d})
	if len(dst2.UnknownFields) != 0 || dst2.ReleaseDate.Year() != 1999 {
		t.Errorf("the primary's own date must stay unmarked: %v %v", dst2.ReleaseDate, dst2.UnknownFields)
	}

	dst3 := models.Book{MetadataProvider: "openlibrary"}
	mergeAuthorWorkMetadata(&dst3, models.Book{MetadataProvider: "hardcover"})
	if len(dst3.UnknownFields) != 0 {
		t.Errorf("nothing was filled, nothing to mark: %v", dst3.UnknownFields)
	}
}

// otherWorlds builds the #3792 works: Stephen King's OpenLibrary list holds his
// own record for the 2026 King and Straub novel "Other Worlds Than These",
// undated because only the search page carries dates and it is not on it, and
// John Joseph Adams' 2011 anthology of the same name, which credits King as a
// contributor. Hardcover's King catalogue holds the novel, dated 2026.
func otherWorlds() (kingsOwn, anthology, hcNovel models.Book) {
	anthologyDate := time.Date(2011, 1, 1, 0, 0, 0, 0, time.UTC)
	novelDate := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	kingsOwn = models.Book{ForeignID: "OL44907743W", Title: "Other Worlds Than These", MetadataProvider: "openlibrary"}
	anthology = models.Book{
		ForeignID: "OL17400760W", Title: "Other Worlds Than These", MetadataProvider: "openlibrary",
		ImageURL: "https://covers.openlibrary.org/b/id/anthology-L.jpg", ReleaseDate: &anthologyDate,
		CreditedAuthorForeignIDs: []string{"OL6811804A", "OL19981A"},
	}
	hcNovel = models.Book{
		ForeignID: "hc:other-worlds-than-these-a-talisman-novel-2026", Title: "Other Worlds Than These",
		MetadataProvider: "hardcover", ReleaseDate: &novelDate,
		SeriesRefs: []models.SeriesRef{{ForeignID: "hc-series:4521", Title: "The Talisman", Position: "3", Primary: true}},
	}
	return kingsOwn, anthology, hcNovel
}

// TestMergeAuthorWorks_PrefersTheCandidateTheDatesDoNotRuleOut covers #3792:
// whichever order OpenLibrary lists the two same-titled works in, the
// Hardcover novel binds to King's own record and never to the anthology.
func TestMergeAuthorWorks_PrefersTheCandidateTheDatesDoNotRuleOut(t *testing.T) {
	kingsOwn, anthology, hcNovel := otherWorlds()
	for _, tc := range []struct {
		name    string
		primary []models.Book
	}{
		{"live order, King's record first", []models.Book{kingsOwn, anthology}},
		{"anthology first", []models.Book{anthology, kingsOwn}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeAuthorWorks(tc.primary, []models.Book{hcNovel})
			if len(got) != 2 {
				t.Fatalf("expected the two OpenLibrary rows and no third, got %d: %+v", len(got), got)
			}
			for _, b := range got {
				switch b.ForeignID {
				case "OL44907743W":
					if b.HardcoverForeignID != hcNovel.ForeignID || b.ReleaseDate == nil || b.ReleaseDate.Year() != 2026 {
						t.Errorf("King's record should carry the novel's Hardcover id and date: %+v", b)
					}
				case "OL17400760W":
					if b.HardcoverForeignID != "" || len(b.SeriesRefs) != 0 || b.ReleaseDate.Year() != 2011 {
						t.Errorf("the anthology picked up the novel's Hardcover data: %+v", b)
					}
				}
			}
		})
	}
}

// TestMergeAuthorWorks_PrefersADatedFitOverAnUndatedCandidate: an undated
// candidate is only a fallback when no candidate's date agrees.
func TestMergeAuthorWorks_PrefersADatedFitOverAnUndatedCandidate(t *testing.T) {
	_, _, hcNovel := otherWorlds()
	olNovel := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)
	primary := []models.Book{
		{ForeignID: "OL1W", Title: "Other Worlds Than These", MetadataProvider: "openlibrary"},
		{ForeignID: "OL44907743W", Title: "Other Worlds Than These", MetadataProvider: "openlibrary", ReleaseDate: &olNovel},
	}
	got := mergeAuthorWorks(primary, []models.Book{hcNovel})
	if got[0].HardcoverForeignID != "" || got[1].HardcoverForeignID != hcNovel.ForeignID {
		t.Fatalf("the novel should bind to the dated record that fits: %+v", got)
	}
}

// TestMergeAuthorWorks_LoneDistantCandidateStillBinds keeps one book dated two
// ways as one row. OpenLibrary dates Kafka's "The Trial" by the 1925 German
// first edition and Hardcover by an English translation; with no competing
// candidate the date gap is not evidence of a second book, and splitting it
// would mint a duplicate row with a recent date for monitoring to chase.
func TestMergeAuthorWorks_LoneDistantCandidateStillBinds(t *testing.T) {
	original := time.Date(1925, 1, 1, 0, 0, 0, 0, time.UTC)
	translation := time.Date(1998, 1, 1, 0, 0, 0, 0, time.UTC)
	primary := []models.Book{{ForeignID: "OL15011W", Title: "The Trial", MetadataProvider: "openlibrary", ReleaseDate: &original}}
	supplemental := []models.Book{{ForeignID: "hc:the-trial", Title: "The Trial", MetadataProvider: "hardcover", ReleaseDate: &translation}}
	got := mergeAuthorWorks(primary, supplemental)
	if len(got) != 1 || got[0].HardcoverForeignID != "hc:the-trial" || got[0].ReleaseDate.Year() != 1925 {
		t.Fatalf("one book dated two ways should stay one row with OpenLibrary's date, got %+v", got)
	}
}

// TestMergeAuthorWorks_CloseOrMissingDatesStillBind keeps the ordinary merge:
// the same work seen through both providers, with dates a few years apart or
// a date missing on one side, is still one row.
func TestMergeAuthorWorks_CloseOrMissingDatesStillBind(t *testing.T) {
	d := func(y int) *time.Time { t := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC); return &t }
	cases := []struct {
		name   string
		ol, hc *time.Time
	}{
		{"same year", d(2011), d(2011)},
		{"a few years apart", d(1984), d(1990)},
		{"at the limit", d(2000), d(2000 + TitleBindMaxYearGap)},
		{"no OpenLibrary date", nil, d(2026)},
		{"no Hardcover date", d(2011), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			primary := []models.Book{{ForeignID: "OL1W", Title: "The Talisman", MetadataProvider: "openlibrary", ReleaseDate: tc.ol}}
			supplemental := []models.Book{{ForeignID: "hc:the-talisman", Title: "The Talisman", MetadataProvider: "hardcover", ReleaseDate: tc.hc}}
			got := mergeAuthorWorks(primary, supplemental)
			if len(got) != 1 || got[0].HardcoverForeignID != "hc:the-talisman" {
				t.Fatalf("same work should merge into one row carrying the Hardcover id, got %+v", got)
			}
		})
	}
}

func TestCreditsShowAnotherAuthorsWork(t *testing.T) {
	const king, gaiman, preston, austen = "OL19981A", "OL26320A", "OL1394244A", "OL21594A"
	anthology := func(authorAt int) []string {
		out := make([]string, 33)
		for i := range out {
			out[i] = "OLC" + strconv.Itoa(i) + "A"
		}
		if authorAt >= 0 {
			out[authorAt] = king
		}
		return out
	}
	cases := []struct {
		name             string
		stored, incoming []string
		author           string
		want             bool
	}{
		{"33 credit anthology with King 20th against King's novel", anthology(19), []string{king, "OL32650A"}, king, true},
		{"anthology the author is not credited on at all", anthology(-1), []string{king, "OL32650A"}, king, true},
		{"eight credits, author fourth, against a sole credit", []string{"a", "b", "c", king, "e", "f", "g", "h"}, []string{king}, king, true},
		{"seven credits is one under the minimum", []string{"a", "b", "c", king, "e", "f", "g"}, []string{king}, king, false},
		{"ten credits against two is exactly five times as many", []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}, []string{king, "x"}, king, true},
		{"eight credits against two is only four times as many", []string{"a", "b", "c", "d", "e", "f", "g", "h"}, []string{king, "x"}, king, false},
		{"annotated edition, five credits with the author fourth", []string{"OLEDITORA", "OLANNOTA", "OLINTROA", austen, "OLILLUSA"}, []string{austen}, austen, false},
		{"anthology with the author in the first slots", func() []string { l := anthology(-1); l[2] = king; return l }(), []string{king}, king, false},
		{"co-authors swapped across duplicate records", []string{"OLMCKEANA", gaiman, "OLX"}, []string{gaiman, "OLMCKEANA"}, gaiman, false},
		{"Preston and Child, Child first on the stored record", []string{"OLCHILDA", preston}, []string{preston, "OLCHILDA"}, preston, false},
		{"four credits is not an anthology", []string{"a", "b", "c", "d"}, []string{king}, king, false},
		{"two records both credited to the author first", []string{gaiman}, []string{gaiman}, gaiman, false},
		{"incoming not credited to the author first", anthology(-1), []string{"OL32650A", king}, king, false},
		{"stored credits unknown", nil, []string{king}, king, false},
		{"incoming credits unknown", anthology(19), nil, king, false},
		{"author key unknown", anthology(19), []string{king}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CreditsShowAnotherAuthorsWork(tc.stored, tc.incoming, tc.author); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestAggregator_GetAuthorWorkLanguageEvidence_MergedRowAsksHardcover covers
// the language half of #3792. King's OpenLibrary record for the novel has one
// Portuguese edition and one with no language, so edition sampling calls it
// Portuguese and an English-only profile dropped it. Once mergeAuthorWorks has
// bound the row to the Hardcover novel, Hardcover is asked about it under the
// hc: id, and a definitive answer stands for the OpenLibrary row.
func TestAggregator_GetAuthorWorkLanguageEvidence_MergedRowAsksHardcover(t *testing.T) {
	provider := &mockAuthorWorkLanguageEvidenceProvider{
		mockProvider: mockProvider{name: "hardcover"},
		evidence: map[string]AuthorWorkLanguageEvidence{
			"hc:novel":    {State: AuthorWorkLanguageAllowed, Language: "eng"},
			"hc:unsure":   {State: AuthorWorkLanguageIndeterminate},
			"hc:own-work": {State: AuthorWorkLanguageNotAllowed, Language: "spa"},
		},
	}
	agg := newTestAggregator(&mockProvider{name: "openlibrary"}, provider)
	books := []models.Book{
		{ForeignID: "OL44907743W", HardcoverForeignID: "hc:novel", Language: "por"},
		{ForeignID: "OL2W", HardcoverForeignID: "hc:unsure"},
		{ForeignID: "hc:own-work"},
		{ForeignID: "OL3W"},
	}
	got, err := agg.GetAuthorWorkLanguageEvidence(context.Background(), books, []string{"eng"})
	if err != nil {
		t.Fatal(err)
	}
	if got["OL44907743W"].State != AuthorWorkLanguageAllowed {
		t.Errorf("the merged row should take Hardcover's allowed answer, got %+v", got["OL44907743W"])
	}
	if _, ok := got["OL2W"]; ok {
		t.Errorf("an indeterminate Hardcover answer must not stand for the row: %+v", got["OL2W"])
	}
	if got["hc:own-work"].State != AuthorWorkLanguageNotAllowed {
		t.Errorf("a Hardcover work's own evidence is unchanged, got %+v", got["hc:own-work"])
	}
	var alias *models.Book
	for i := range provider.books {
		if provider.books[i].ForeignID == "hc:novel" {
			alias = &provider.books[i]
		}
	}
	if alias == nil || alias.Language != "" {
		t.Errorf("Hardcover should be asked about hc:novel with no language of OpenLibrary's: %+v", provider.books)
	}
	if len(books) != 4 {
		t.Errorf("the caller's slice must not grow: %d", len(books))
	}
}
