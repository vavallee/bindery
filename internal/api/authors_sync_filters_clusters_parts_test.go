package api

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// thinClusterTestWorks is the catalogue for the MinEditionCount tests (#2235).
// "Thin Novel" sits below a floor of 3 and is the work the filter drops.
// "Fat Novel" clears it. "Unknown Novel" reports no edition count at all —
// the Hardcover-primary shape — and must pass. "Clustered Novel" appears as
// two works under one title, one thin (1) and one well-editioned (5): the
// filter judges the cluster's best-known count, so both survive.
func thinClusterTestWorks() []models.Book {
	return []models.Book{
		{ForeignID: "OL990W", Title: "Thin Novel", SortTitle: "thin novel", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			EditionCount: 1},
		{ForeignID: "OL991W", Title: "Fat Novel", SortTitle: "fat novel", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			EditionCount: 5},
		{ForeignID: "OL992W", Title: "Unknown Novel", SortTitle: "unknown novel", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL993W", Title: "Clustered Novel", SortTitle: "clustered novel", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			EditionCount: 1},
		{ForeignID: "OL994W", Title: "Clustered Novel", SortTitle: "clustered novel", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			EditionCount: 5},
	}
}

// TestFetchAuthorBooks_SkipsThinCluster verifies that once a metadata
// profile's MinEditionCount is set, works whose title cluster reports fewer
// editions than the floor are dropped, while works clearing the floor, works
// with no known edition count (unknown, not zero), and a title cluster that
// carries at least one well-editioned work all come through.
func TestFetchAuthorBooks_SkipsThinCluster(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.MinEditionCount = 3
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL990A", Name: "Editions Author", SortName: "Author, Editions",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works := thinClusterTestWorks()
	agg := metadata.NewAggregator(&stubMetaProvider{works: works})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}

	if byTitle["Thin Novel"] {
		t.Error("work below the edition-count floor should have been skipped, but was created")
	}
	for _, want := range []string{"Fat Novel", "Unknown Novel", "Clustered Novel"} {
		if !byTitle[want] {
			t.Errorf("work %q should have been created, but was skipped", want)
		}
	}

	summary := h.syncSummaries.get(author.ID)
	if summary == nil {
		t.Fatal("expected a recorded sync summary, got nil")
	}
	if want := 1; summary.SkippedThinCluster != want {
		t.Errorf("summary.SkippedThinCluster = %d, want %d", summary.SkippedThinCluster, want)
	}
	if summary.SkippedTotal() < summary.SkippedThinCluster {
		t.Errorf("summary.SkippedTotal() = %d should include SkippedThinCluster = %d", summary.SkippedTotal(), summary.SkippedThinCluster)
	}
	sampleTitles := make(map[string]bool, len(summary.SkippedThinClusterSample))
	for _, b := range summary.SkippedThinClusterSample {
		sampleTitles[b.Title] = true
	}
	if !sampleTitles["Thin Novel"] {
		t.Errorf("expected %q in summary.SkippedThinClusterSample, got %+v", "Thin Novel", summary.SkippedThinClusterSample)
	}
}

// TestFetchAuthorBooks_ThinClusterKeptWhenZero verifies the inverse of
// TestFetchAuthorBooks_SkipsThinCluster: with MinEditionCount left at its
// default (0), no work is dropped by the edition-count filter — it is
// opt-in, and a profile without it pays nothing.
func TestFetchAuthorBooks_ThinClusterKeptWhenZero(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL991A", Name: "Editions Author Two", SortName: "Author, Editions Two",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works := thinClusterTestWorks()
	agg := metadata.NewAggregator(&stubMetaProvider{works: works})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Four books, not five: the two "Clustered Novel" works share a title,
	// and the sync's pre-existing title dedup folds the second into the
	// first (matched, not created). That merge is independent of the
	// edition-count filter — the point here is that nothing is DROPPED.
	if len(got) != 4 {
		t.Errorf("got %d books, want 4 (MinEditionCount defaults to 0, nothing should be dropped; the twin Clustered Novel works merge via title dedup)", len(got))
	}
	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedThinCluster != 0 {
		t.Errorf("summary.SkippedThinCluster = %d, want 0 (filter is opt-in)", summary.SkippedThinCluster)
	}
}

// TestFetchAuthorBooks_ThinClusterExemptsAlreadyTrackedBook verifies that the
// edition-count filter screens works out of discovery without stopping the
// maintenance of a book the user already owns: a thin work that resolves to
// an existing row is refreshed, not dropped, and not counted as skipped.
func TestFetchAuthorBooks_ThinClusterExemptsAlreadyTrackedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.MinEditionCount = 3
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL992A", Name: "Editions Author Three", SortName: "Author, Editions Three",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	owned := &models.Book{
		ForeignID: "OL990W", Title: "Thin Novel", SortTitle: "thin novel",
		AuthorID: author.ID, Language: "eng", Status: models.BookStatusWanted,
		MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{
		{ForeignID: "OL990W", Title: "Thin Novel", SortTitle: "thin novel", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			EditionCount: 1, AverageRating: 4.2, RatingsCount: 250},
	}
	agg := metadata.NewAggregator(&stubMetaProvider{works: works})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	updated, err := bookRepo.GetByForeignID(ctx, "OL990W")
	if err != nil {
		t.Fatal(err)
	}
	if updated == nil {
		t.Fatal("already-tracked thin work was deleted, want it kept")
	}
	if updated.RatingsCount != 250 {
		t.Errorf("RatingsCount = %d, want 250 (already-tracked book should still receive updates)", updated.RatingsCount)
	}

	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedThinCluster != 0 {
		t.Errorf("summary.SkippedThinCluster = %d, want 0 (already-tracked book must not be counted as skipped)", summary.SkippedThinCluster)
	}
}

// TestFetchAuthorBooks_ThinClusterSingleWorkExempt verifies the #1612
// exemption on the edition-count filter: an explicit add of one specific
// work must not be vetoed by catalogue-sync heuristics, so a single-work run
// creates the requested work even when it sits below the profile's floor.
func TestFetchAuthorBooks_ThinClusterSingleWorkExempt(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.MinEditionCount = 3
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL993A", Name: "Editions Author Four", SortName: "Author, Editions Four",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{
		{ForeignID: "OL990W", Title: "Thin Novel", SortTitle: "thin novel", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			EditionCount: 1},
	}
	agg := metadata.NewAggregator(&stubMetaProvider{works: works})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.fetchAuthorBooks(ctx, author, catalogueSyncOptions{mediaType: models.MediaTypeEbook, onlyForeignID: "OL990W"})

	created, err := bookRepo.GetByForeignID(ctx, "OL990W")
	if err != nil {
		t.Fatal(err)
	}
	if created == nil {
		t.Fatal("explicitly added single work was vetoed by the edition-count filter, want it created (#1612)")
	}
}

// TestIsPartBookTitle is a fast, DB-free check of partBookTitleRe against
// every noise pattern denoise_author.py was built to catch (confirmed
// against real OpenLibrary titles pulled during development) plus the
// false-positive traps ("Catch 22", "Fahrenheit 451") that motivated
// excluding a bare trailing number from the pattern set.
func TestIsPartBookTitle(t *testing.T) {
	cases := []struct {
		title string
		want  bool
	}{
		{"Expanse Hardcover Boxed Set : Leviathan Wakes, Caliban's War, Abaddon's Gate", true},
		{"Expanse Series, Collection Set of 3 Books. Leviathan Wakes, Caliban's War, Abaddon's Gate", true},
		{"Leviathan Falls - Carton of 10 Signed Copies", true},
		{"Memory's Legion - Carton of 10 Signed Copies", true},
		{"The Silmarillion Omnibus", true},
		{"Books 1-3", true},
		{"The Martian / Artemis / Project Hail Mary", true},
		{"J.R.R. Tolkien-4 Vol. (Boxed)", true},
		{"Skyward Series 3 Books Set", true},
		{"The Hobbit & The Lord of the Rings [collection/set]", true},
		{"Novels (Fellowship of the Ring / Hobbit)", true},
		{"Forever (Heart's Victory / Rules of the Game)", true},
		// Real maintainer-reported false positives (vavallee, PR #1968
		// review) — all five are genuine single books the pre-fix regex
		// wrongly caught. "The Omnibus of Crime" and "Omnibus Press
		// Presents..." use "Omnibus" as their own subject/imprint, not to
		// describe a bundle (see hasNonLeadingOmnibus). "He/She/It" and
		// "Rock/Paper/Scissors" use "/" as the title's own punctuation with
		// no surrounding spaces, unlike real anthology naming.
		{"The Omnibus of Crime", false},
		{"Omnibus Press Presents...", false},
		{"He/She/It", false},
		{"Rock/Paper/Scissors", false},
		// Narrowed on review: a bare "boxed" or a single keyword anywhere
		// inside brackets is broader than the real patterns that motivated
		// them ("(Boxed)" in parens; "[collection/set]" as a joined pair).
		// "Boxed In" and the "[Set in ...]" case genuinely false-positived
		// under the pre-narrowing regex (confirmed); "[51 stories]" was
		// already safe and is kept as a sanity check on bracket notation
		// that doesn't contain any of the keywords at all.
		{"Boxed In", false},
		{"Collected Short Stories [51 stories]", false},
		{"A Novel [Set in Wartime London]", false},
		// Known residual, not fixed: a genuine single-volume edition
		// bundling several distinct classic works, spaced and 3+ segments —
		// indistinguishable by title text alone from a real anthology
		// bundle. See isPartBookTitle's doc comment.
		{"The Anti-Christ / Ecce Homo / Twilight of the Idols", true},
		// Known residual, not fixed: hasNonLeadingOmnibus assumes real
		// non-bundle usage of "omnibus" always leads the title ("The Omnibus
		// of Crime") and real bundle-descriptor usage always trails it ("The
		// Dune Omnibus"). Both real books below break that assumption —
		// "omnibus" trails but is used metaphorically/idiomatically, not to
		// describe a bundle of separately-catalogued works — so they're
		// wrongly caught. Left as a documented gap for the maintainer to
		// weigh in on (PR #1968) rather than chased further: the real
		// distinguishing signal ("does this book actually bundle other
		// separately-catalogued works") isn't recoverable from title text
		// alone for a bare keyword the way it is for the slash-joined case
		// (pruneAuthorWorkRedundantTitles can check named segments against
		// known titles; a bare word names nothing to check). Hardcover's
		// IsCompilation classification (pruneAuthorWorkCompilations) gets
		// both of these right when configured; this gap only bites
		// OpenLibrary-only installs.
		{"The New Turing Omnibus", true},   // A.K. Dewdney's real standalone CS survey book.
		{"Thrown under the omnibus", true}, // P.J. O'Rourke's real standalone essay collection; "omnibus" = bus pun.
		{"Leviathan Wakes", false},
		{"Abaddon's Gate", false},
		{"The Butcher of Anderson Station", false},
		{"Caliban's War", false},
		{"Catch 22", false},
		{"Fahrenheit 451", false},
		{"", false},
	}
	for _, c := range cases {
		if got := isPartBookTitle(c.title); got != c.want {
			t.Errorf("isPartBookTitle(%q) = %v, want %v", c.title, got, c.want)
		}
	}
}

// partBookTestWorks returns a fixed mix of box-set/omnibus/carton titles
// (which SkipPartBooks should drop) alongside real single-book titles that
// happen to share substrings with the noise (a bare "Abaddon's Gate" next to
// a box set whose title contains "Abaddon's Gate" as a substring) so a
// regression that over-matches real titles would be caught, not just one
// that under-matches junk.
func partBookTestWorks() []models.Book {
	titles := []string{
		"Expanse Hardcover Boxed Set : Leviathan Wakes, Caliban's War, Abaddon's Gate",
		"Expanse Series, Collection Set of 3 Books. Leviathan Wakes, Caliban's War, Abaddon's Gate",
		"Leviathan Falls - Carton of 10 Signed Copies",
		"The Martian / Artemis / Project Hail Mary",
		"Leviathan Wakes",
		"Abaddon's Gate",
		"Catch 22",
	}
	works := make([]models.Book, len(titles))
	for i, title := range titles {
		works[i] = models.Book{
			ForeignID: fmt.Sprintf("OL9%02dW", i), Title: title, SortTitle: strings.ToLower(title),
			Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted,
			MetadataProvider: "openlibrary",
		}
	}
	return works
}

// TestFetchAuthorBooks_SkipsPartBooks verifies that once a metadata profile's
// SkipPartBooks is enabled, box-set/omnibus/carton/anthology "works" are
// dropped from author sync (matching skipPartBooks's name for the first
// time — see partBookTitleRe), while real single-book titles that merely
// share a substring with the junk (e.g. "Abaddon's Gate" appearing inside a
// box-set title) still come through, and titles that resemble the pattern
// only by coincidence (e.g. "Catch 22") are unaffected.
func TestFetchAuthorBooks_SkipsPartBooks(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.SkipPartBooks = true
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL910A", Name: "Part-Book Author", SortName: "Author, Part-Book",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	agg := metadata.NewAggregator(&stubMetaProvider{works: partBookTestWorks()})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}

	for _, junk := range []string{
		"Expanse Hardcover Boxed Set : Leviathan Wakes, Caliban's War, Abaddon's Gate",
		"Expanse Series, Collection Set of 3 Books. Leviathan Wakes, Caliban's War, Abaddon's Gate",
		"Leviathan Falls - Carton of 10 Signed Copies",
		"The Martian / Artemis / Project Hail Mary",
	} {
		if byTitle[junk] {
			t.Errorf("part-book title %q should have been skipped, but was created", junk)
		}
	}
	for _, real := range []string{"Leviathan Wakes", "Abaddon's Gate", "Catch 22"} {
		if !byTitle[real] {
			t.Errorf("real single-book title %q should have been created, but was skipped", real)
		}
	}

	// Only the ambiguous title reaches this counter now. The three
	// unambiguous box-set titles never arrive: since #1780 the aggregator
	// prunes those from every author catalogue before the sync loop sees
	// them, whatever the profile says (pruneAuthorWorkBundleTitles). What
	// this setting still contributes, and therefore still reports, is the
	// lower-confidence tier.
	summary := h.syncSummaries.get(author.ID)
	if summary == nil {
		t.Fatal("expected a recorded sync summary, got nil")
	}
	if want := 1; summary.SkippedPartBooks != want {
		t.Errorf("summary.SkippedPartBooks = %d, want %d", summary.SkippedPartBooks, want)
	}
	if summary.SkippedTotal() < summary.SkippedPartBooks {
		t.Errorf("summary.SkippedTotal() = %d should include SkippedPartBooks = %d", summary.SkippedTotal(), summary.SkippedPartBooks)
	}
	sampleTitles := make(map[string]bool, len(summary.SkippedPartBooksSample))
	for _, b := range summary.SkippedPartBooksSample {
		sampleTitles[b.Title] = true
	}
	for _, junk := range []string{
		"The Martian / Artemis / Project Hail Mary",
	} {
		if !sampleTitles[junk] {
			t.Errorf("expected %q in summary.SkippedPartBooksSample, got %+v", junk, summary.SkippedPartBooksSample)
		}
	}
}

// TestFetchAuthorBooks_PartBooksKeptWhenSkipDisabled verifies what the
// SkipPartBooks setting is still responsible for. With it left at its default
// (false), the lower-confidence titles the setting owns are cataloged exactly
// as before: it stays opt-in, not a behavior change for profiles that never
// touch it.
//
// The unambiguously-titled box sets are gone from this list even so (#1780).
// They are pruned from the author catalogue itself, one layer up in the
// aggregator, because leaving them to a setting that is DEFAULT 0 in the
// seeded profile meant an untouched settings page was all it took for a
// default install to fill with bundle rows.
func TestFetchAuthorBooks_PartBooksKeptWhenSkipDisabled(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL911A", Name: "Part-Book Author Two", SortName: "Author, Part-Book Two",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	agg := metadata.NewAggregator(&stubMetaProvider{works: partBookTestWorks()})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}
	for _, kept := range []string{
		// The ambiguous tier: still the setting's business, still opt-in.
		"The Martian / Artemis / Project Hail Mary",
		"Leviathan Wakes",
		"Abaddon's Gate",
		"Catch 22",
	} {
		if !byTitle[kept] {
			t.Errorf("%q should still be cataloged with SkipPartBooks off, but was dropped", kept)
		}
	}
	for _, dropped := range []string{
		"Expanse Hardcover Boxed Set : Leviathan Wakes, Caliban's War, Abaddon's Gate",
		"Expanse Series, Collection Set of 3 Books. Leviathan Wakes, Caliban's War, Abaddon's Gate",
		"Leviathan Falls - Carton of 10 Signed Copies",
	} {
		if byTitle[dropped] {
			t.Errorf("unambiguous box-set title %q should be pruned regardless of the setting, but was created", dropped)
		}
	}
	if want := 4; len(got) != want {
		t.Errorf("got %d books, want %d", len(got), want)
	}

	// The setting itself skipped nothing: the box sets never reached its
	// counter, they were pruned from the catalogue before the sync loop ran.
	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedPartBooks != 0 {
		t.Errorf("summary.SkippedPartBooks = %d, want 0 (filter is opt-in)", summary.SkippedPartBooks)
	}
}

// TestFetchAuthorBooks_SkipPartBooksExemptsAlreadyTrackedBook verifies that
// SkipPartBooks does not stop maintaining a book the user already owns: a
// part-book-titled work that is already in the library must keep receiving
// updates (ratings here) and must not be counted as skipped, even though a
// fresh candidate with the same title would be filtered out (vavallee, PR
// review — filtering screens works out of discovery, it must not also stop
// maintaining ones already accepted).
//
// Uses an ambiguous-tier title, the half of the detector this setting still
// owns. The unconditional tier cannot offer the same exemption, because it
// runs in the aggregator where there is no view of the library; see
// TestFetchAuthorBooks_UnconditionalBundlePruneKeepsOwnedBook for what
// happens there instead.
func TestFetchAuthorBooks_SkipPartBooksExemptsAlreadyTrackedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.SkipPartBooks = true
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL912A", Name: "Part-Book Author Three", SortName: "Author, Part-Book Three",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	owned := &models.Book{
		ForeignID: "OL913W", Title: "The Martian / Artemis / Project Hail Mary", SortTitle: "the martian / artemis / project hail mary",
		AuthorID: author.ID, Language: "eng", Status: models.BookStatusWanted,
		MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}

	agg := metadata.NewAggregator(&stubMetaProvider{works: []models.Book{
		{ForeignID: "OL913W", Title: "The Martian / Artemis / Project Hail Mary", SortTitle: "the martian / artemis / project hail mary",
			Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			AverageRating: 4.2, RatingsCount: 250},
	}})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	updated, err := bookRepo.GetByForeignID(ctx, "OL913W")
	if err != nil {
		t.Fatal(err)
	}
	if updated == nil {
		t.Fatal("already-tracked part-book title was deleted, want it kept")
	}
	if updated.RatingsCount != 250 {
		t.Errorf("RatingsCount = %d, want 250 (already-tracked book should still receive updates)", updated.RatingsCount)
	}

	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedPartBooks != 0 {
		t.Errorf("summary.SkippedPartBooks = %d, want 0 (already-tracked book must not be counted as skipped)", summary.SkippedPartBooks)
	}
}

// TestFetchAuthorBooks_UnconditionalBundlePruneKeepsOwnedBook records what the
// unconditional box-set prune (#1780) does to a bundle the user already owns.
// The row and its files stay: nothing deletes a book for being absent from a
// catalogue fetch. What it loses is refreshes, because the catalogue no longer
// offers the work at all and the sync loop only updates what it is handed.
//
// This is not new in kind. A user with a Hardcover token has had exactly this
// since pruneAuthorWorkCompilations landed: an owned box set Hardcover flags
// as a compilation is dropped from the list the same way, ownership included.
// #1780 extends it to the OpenLibrary-only install that never had an enricher
// to do the flagging.
func TestFetchAuthorBooks_UnconditionalBundlePruneKeepsOwnedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL914A", Name: "Part-Book Author Four", SortName: "Author, Part-Book Four",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	owned := &models.Book{
		ForeignID: "OL915W", Title: "Leviathan Falls - Carton of 10 Signed Copies", SortTitle: "leviathan falls - carton of 10 signed copies",
		AuthorID: author.ID, Language: "eng", Status: models.BookStatusWanted,
		MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}

	agg := metadata.NewAggregator(&stubMetaProvider{works: []models.Book{
		{ForeignID: "OL915W", Title: "Leviathan Falls - Carton of 10 Signed Copies", SortTitle: "leviathan falls - carton of 10 signed copies",
			Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary",
			AverageRating: 4.2, RatingsCount: 250},
	}})
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	updated, err := bookRepo.GetByForeignID(ctx, "OL915W")
	if err != nil {
		t.Fatal(err)
	}
	if updated == nil {
		t.Fatal("owned box-set title was deleted, want it kept")
	}
	if updated.RatingsCount != 0 {
		t.Errorf("RatingsCount = %d, want 0 (the work is no longer offered by the catalogue, so nothing refreshes it)", updated.RatingsCount)
	}
}
