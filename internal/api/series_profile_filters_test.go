package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func expanseCatalog() *metadata.SeriesCatalog {
	author := &models.Author{ForeignID: "hc:james-s-a-corey", Name: "James S. A. Corey", SortName: "Corey, James S. A.", MetadataProvider: "hardcover"}
	released := time.Date(2011, 6, 15, 0, 0, 0, 0, time.UTC)
	entry := func(foreignID, providerID, title, position string, dated bool) metadata.SeriesCatalogBook {
		b := models.Book{ForeignID: foreignID, Title: title, SortTitle: title, MetadataProvider: "hardcover", Author: author}
		if dated {
			b.ReleaseDate = &released
		}
		return metadata.SeriesCatalogBook{ForeignID: foreignID, ProviderID: providerID, Title: title, Position: position, Book: b}
	}
	books := []metadata.SeriesCatalogBook{
		entry("hc:leviathan-wakes", "1001", "Leviathan Wakes", "1", true),
		entry("hc:calibans-war", "1002", "Caliban's War", "2", false),
		entry("hc:abaddons-gate", "1003", "Abaddon's Gate", "3", true),
		entry("hc:the-expanse-books-1-3", "1004", "The Expanse Books 1-3", "0", true),
	}
	return &metadata.SeriesCatalog{
		ForeignID: "hc-series:expanse", ProviderID: "777", Title: "The Expanse",
		AuthorName: "James S. A. Corey", BookCount: len(books), Books: books,
	}
}

// profileSeriesFixture is enhancedSeriesFixture with the metadata profile
// repo wired, and the seeded default profile set to skip part books and
// undated works.
func profileSeriesFixture(t *testing.T, catalog *metadata.SeriesCatalog, searcher BookSearcher) (*SeriesHandler, *db.SeriesRepo, *db.AuthorRepo, *db.BookRepo) {
	t.Helper()
	return profileSeriesFixtureWith(t, catalog, searcher, func(p *models.MetadataProfile) {
		p.SkipPartBooks = true
		p.SkipMissingDate = true
		// Hardcover series entries carry no language. Under "unknown fails" a
		// fill must still create them; the language is resolved later.
		p.UnknownLanguageBehavior = models.UnknownLanguageFail
	})
}

func profileSeriesFixtureWith(t *testing.T, catalog *metadata.SeriesCatalog, searcher BookSearcher, configure func(*models.MetadataProfile)) (*SeriesHandler, *db.SeriesRepo, *db.AuthorRepo, *db.BookRepo) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	seriesRepo := db.NewSeriesRepo(database)
	bookRepo := db.NewBookRepo(database)
	authorRepo := db.NewAuthorRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	profiles := db.NewMetadataProfileRepo(database)
	if err := settingsRepo.Set(ctx, SettingHardcoverAPIToken, "hc-secret"); err != nil {
		t.Fatal(err)
	}
	if err := settingsRepo.Set(ctx, SettingHardcoverEnhancedSeriesEnabled, "true"); err != nil {
		t.Fatal(err)
	}
	p, err := profiles.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || p == nil {
		t.Fatalf("default profile: %v %v", p, err)
	}
	configure(p)
	if err := profiles.Update(ctx, p); err != nil {
		t.Fatal(err)
	}
	provider := &stubSeriesProvider{catalogs: map[string]*metadata.SeriesCatalog{catalog.ForeignID: catalog}}
	h := NewSeriesHandler(seriesRepo, bookRepo, authorRepo, metadata.NewAggregator(provider).WithAudnexClient(nil), searcher).
		WithHardcoverFeatureSettings(settingsRepo, true).
		WithMetadataProfiles(profiles)
	return h, seriesRepo, authorRepo, bookRepo
}

// TestSeriesFillAppliesMetadataProfileFilters is the #2208 series fill
// regression test. ensureHardcoverCatalogBook consulted no metadata profile,
// so "add all" created the part books and undated works the author's profile
// screens out, and the re-queue loop re-monitored stored rows the profile
// rejects. An explicit add of one named book stays exempt, as a single work
// add from an author page is (#1612).
func TestSeriesFillAppliesMetadataProfileFilters(t *testing.T) {
	catalog := expanseCatalog()
	h, seriesRepo, authorRepo, bookRepo := profileSeriesFixture(t, catalog, newMockBookSearcher())
	ctx := context.Background()
	series := linkedSeries(t, seriesRepo, catalog)

	// A box set row an earlier fill created, which the user has since
	// unmonitored. Fill must not put it back on Wanted.
	author := &models.Author{ForeignID: "hc:james-s-a-corey", Name: "James S. A. Corey", SortName: "Corey, James S. A.", MetadataProvider: "hardcover"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	released := time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC)
	boxSet := &models.Book{
		ForeignID: "hc:the-expanse-books-4-6", AuthorID: author.ID, Title: "The Expanse Books 4-6", SortTitle: "The Expanse Books 4-6",
		Status: models.BookStatusWanted, Monitored: false, MediaType: models.MediaTypeEbook,
		Genres: []string{}, MetadataProvider: "hardcover", ReleaseDate: &released,
	}
	if err := bookRepo.Create(ctx, boxSet); err != nil {
		t.Fatal(err)
	}
	if err := seriesRepo.LinkBook(ctx, series.ID, boxSet.ID, "4.5", true); err != nil {
		t.Fatal(err)
	}
	// An undated novella the user added and monitored by hand. It is already
	// being sought, so fill queues it as before and does not report it as
	// skipped on every run.
	handPicked := &models.Book{
		ForeignID: "hc:the-churn", AuthorID: author.ID, Title: "The Churn", SortTitle: "The Churn",
		Status: models.BookStatusWanted, Monitored: true, MediaType: models.MediaTypeEbook,
		Genres: []string{}, MetadataProvider: "hardcover",
	}
	if err := bookRepo.Create(ctx, handPicked); err != nil {
		t.Fatal(err)
	}
	if err := seriesRepo.LinkBook(ctx, series.ID, handPicked.ID, "3.5", true); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.Fill(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/series/1/fill", nil), "id", strconv.FormatInt(series.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]int
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	for _, fid := range []string{"hc:leviathan-wakes", "hc:abaddons-gate"} {
		got, err := bookRepo.GetByForeignID(ctx, fid)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil {
			t.Errorf("%s passes every filter but was not created", fid)
		}
	}
	for _, fid := range []string{"hc:calibans-war", "hc:the-expanse-books-1-3"} {
		got, err := bookRepo.GetByForeignID(ctx, fid)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			t.Errorf("fill created %q although the metadata profile filters it out", got.Title)
		}
	}
	stored, err := bookRepo.GetByID(ctx, boxSet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Monitored {
		t.Error("fill re-monitored a stored box set the metadata profile filters out")
	}
	if body["queued"] != 3 || body["skippedByProfile"] != 3 {
		t.Errorf("response = %+v, want queued 3 (two created, the hand picked novella) and skippedByProfile 3", body)
	}

	// The per row add names one book on purpose and is not screened.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/series/1/fill",
		bytes.NewBufferString(`{"foreignBookId":"hc:calibans-war","providerId":"1002","position":"2"}`))
	h.Fill(rec, withURLParam(req, "id", strconv.FormatInt(series.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("explicit add: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got, err := bookRepo.GetByForeignID(ctx, "hc:calibans-war"); err != nil || got == nil {
		t.Errorf("explicit add of a filtered book did not create it: %v %v", got, err)
	}
}

// TestSeriesFillWithoutProfileRepoFiltersNothing pins the fallback: a handler
// with no profile repo wired behaves as before rather than guessing.
func TestSeriesFillWithoutProfileRepoFiltersNothing(t *testing.T) {
	catalog := expanseCatalog()
	h, seriesRepo, _, bookRepo, _ := enhancedSeriesFixture(t, catalog, newMockBookSearcher())
	series := linkedSeries(t, seriesRepo, catalog)

	rec := httptest.NewRecorder()
	h.Fill(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/series/1/fill", nil), "id", strconv.FormatInt(series.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := bookRepo.GetByForeignID(context.Background(), "hc:calibans-war")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Error("an undated book was filtered with no profile repo wired")
	}
}

func jerichoQuinnCatalog() *metadata.SeriesCatalog {
	author := &models.Author{ForeignID: "hc:marc-cameron", Name: "Marc Cameron", SortName: "Cameron, Marc", MetadataProvider: "hardcover"}
	released := time.Date(2018, 6, 1, 0, 0, 0, 0, time.UTC)
	entry := func(foreignID, providerID, title, position string) metadata.SeriesCatalogBook {
		b := models.Book{ForeignID: foreignID, Title: title, SortTitle: title, MetadataProvider: "hardcover", Author: author, ReleaseDate: &released}
		return metadata.SeriesCatalogBook{ForeignID: foreignID, ProviderID: providerID, Title: title, Position: position, Book: b}
	}
	books := []metadata.SeriesCatalogBook{
		entry("hc:brute-force", "2001", "Brute Force", "7"),
		entry("hc:dead-drop", "2002", "Dead Drop", "7.5"),
		entry("hc:field-of-fire", "2003", "Field of Fire", "8"),
		entry("hc:rogue-mission", "2004", "Rogue Mission", "8.5"),
	}
	books[3].Book.AllSeriesRefs = []models.SeriesRef{
		{ForeignID: "hc-series:jericho-quinn-novellas", Title: "Jericho Quinn Novellas", Position: "2", Primary: true},
		{ForeignID: "hc-series:jericho-quinn", Title: "Jericho Quinn", Position: "8.5"},
	}
	return &metadata.SeriesCatalog{
		ForeignID: "hc-series:jericho-quinn", ProviderID: "888", Title: "Jericho Quinn",
		AuthorName: "Marc Cameron", BookCount: len(books), Books: books,
	}
}

func TestSeriesFillSkipsFractionalSeriesPositions(t *testing.T) {
	catalog := jerichoQuinnCatalog()
	// The catalogue lists the book that has a file at a fractional position,
	// so only the exemption for books with files keeps it from being skipped.
	hardTarget := catalog.Books[0]
	hardTarget.ForeignID, hardTarget.ProviderID, hardTarget.Title, hardTarget.Position = "hc:hard-target", "2005", "Hard Target", "3.5"
	hardTarget.Book.ForeignID, hardTarget.Book.Title, hardTarget.Book.SortTitle = "hc:hard-target", "Hard Target", "Hard Target"
	catalog.Books = append(catalog.Books, hardTarget)
	catalog.BookCount = len(catalog.Books)
	h, seriesRepo, authorRepo, bookRepo := profileSeriesFixtureWith(t, catalog, newMockBookSearcher(), func(p *models.MetadataProfile) {
		p.SkipFractionalSeriesPositions = true
	})
	ctx := context.Background()
	series := linkedSeries(t, seriesRepo, catalog)

	author := &models.Author{ForeignID: "hc:marc-cameron", Name: "Marc Cameron", SortName: "Cameron, Marc", MetadataProvider: "hardcover"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	stored := func(foreignID, title, position string, monitored bool, mediaType string) *models.Book {
		t.Helper()
		b := &models.Book{
			ForeignID: foreignID, AuthorID: author.ID, Title: title, SortTitle: title,
			Status: models.BookStatusWanted, Monitored: monitored, MediaType: mediaType,
			Genres: []string{}, MetadataProvider: "hardcover",
		}
		if err := bookRepo.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		if err := seriesRepo.LinkBook(ctx, series.ID, b.ID, position, true); err != nil {
			t.Fatal(err)
		}
		return b
	}
	unmonitoredNovella := stored("hc:the-triple-frontier", "The Triple Frontier", "6.5", false, models.MediaTypeEbook)
	numberedElsewhere := stored("hc:stone-cross-story", "Stone Cross Story", "5.5", false, models.MediaTypeEbook)
	handPicked := stored("hc:dead-ground", "Dead Ground", "4.5", true, models.MediaTypeEbook)
	// A partly imported book is still Wanted.
	halfOwned := stored("hc:hard-target", "Hard Target", "3.5", false, models.MediaTypeBoth)
	if err := bookRepo.AddBookFile(ctx, halfOwned.ID, models.MediaTypeEbook, "/books/hard-target.epub"); err != nil {
		t.Fatal(err)
	}

	novellas := &models.Series{ForeignID: "hc-series:jericho-quinn-novellas", Title: "Jericho Quinn Novellas"}
	if err := seriesRepo.Create(ctx, novellas); err != nil {
		t.Fatal(err)
	}
	if err := seriesRepo.LinkBook(ctx, novellas.ID, numberedElsewhere.ID, "1", false); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.Fill(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/series/1/fill", nil), "id", strconv.FormatInt(series.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]int
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	for _, fid := range []string{"hc:brute-force", "hc:field-of-fire", "hc:rogue-mission"} {
		if got, err := bookRepo.GetByForeignID(ctx, fid); err != nil || got == nil {
			t.Errorf("%s is a numbered volume in some series but was not created: %v %v", fid, got, err)
		}
	}
	if got, err := bookRepo.GetByForeignID(ctx, "hc:dead-drop"); err != nil || got != nil {
		t.Errorf("fill created the novella at 7.5 although the metadata profile filters it out: %v %v", got, err)
	}
	for _, tc := range []struct {
		book          *models.Book
		wantMonitored bool
	}{
		{unmonitoredNovella, false},
		{numberedElsewhere, true},
		{handPicked, true},
		{halfOwned, true},
	} {
		got, err := bookRepo.GetByID(ctx, tc.book.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Monitored != tc.wantMonitored {
			t.Errorf("%q monitored = %v after fill, want %v", tc.book.Title, got.Monitored, tc.wantMonitored)
		}
	}
	if body["queued"] != 6 || body["skippedByProfile"] != 2 {
		t.Errorf("response = %+v, want queued 6 (three created, the novella numbered in another series, the hand picked one, the one with a file) and skippedByProfile 2", body)
	}

	// A repeat fill must recover the whole number from the catalogue.
	rogue, err := bookRepo.GetByForeignID(ctx, "hc:rogue-mission")
	if err != nil || rogue == nil {
		t.Fatalf("load Rogue Mission: %v %v", rogue, err)
	}
	if _, err := bookRepo.UnmonitorNotImported(ctx, []int64{rogue.ID}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.Fill(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/series/1/fill", nil), "id", strconv.FormatInt(series.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("second fill: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got, err := bookRepo.GetByID(ctx, rogue.ID); err != nil || got == nil || !got.Monitored {
		t.Errorf("second fill skipped Rogue Mission, which is 2 in the novellas series: %+v %v", got, err)
	}

	// The per row add names one book on purpose and is not screened.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/series/1/fill",
		bytes.NewBufferString(`{"foreignBookId":"hc:dead-drop","providerId":"2002","position":"7.5"}`))
	h.Fill(rec, withURLParam(req, "id", strconv.FormatInt(series.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("explicit add: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got, err := bookRepo.GetByForeignID(ctx, "hc:dead-drop"); err != nil || got == nil {
		t.Errorf("explicit add of a novella did not create it: %v %v", got, err)
	}
}

func TestSeriesFillUsesHardcoverAliasForFractionalPositions(t *testing.T) {
	catalog := jerichoQuinnCatalog()
	h, seriesRepo, authorRepo, bookRepo := profileSeriesFixtureWith(t, catalog, newMockBookSearcher(), func(p *models.MetadataProfile) {
		p.SkipFractionalSeriesPositions = true
	})
	ctx := context.Background()
	series := linkedSeries(t, seriesRepo, catalog)

	author := &models.Author{ForeignID: "OL12345A", Name: "Marc Cameron", MetadataProvider: "openlibrary"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	// The local row only has the 8.5 link. Hardcover also lists it at 2 in
	// another series, and the Hardcover ID is recorded as an alias.
	book := &models.Book{
		ForeignID: "OL12345W", AuthorID: author.ID, Title: "Rogue Mission",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.UpsertBookIdentifier(ctx, book.ID, "hc:rogue-mission"); err != nil {
		t.Fatal(err)
	}
	if err := seriesRepo.LinkBook(ctx, series.ID, book.ID, "8.5", true); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.Fill(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/series/1/fill", nil), "id", strconv.FormatInt(series.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("fill: %d %s", rec.Code, rec.Body.String())
	}
	if got, err := bookRepo.GetByID(ctx, book.ID); err != nil || got == nil || !got.Monitored {
		t.Fatalf("fill skipped the OpenLibrary row for a whole-numbered work: %+v %v", got, err)
	}
}

func TestSeriesFillWithUnavailablePositions(t *testing.T) {
	for _, tc := range []struct {
		name         string
		linked       bool
		catalogErr   error
		positionsErr bool
		wantQueued   int
		wantSkipped  int
	}{
		{name: "series has no Hardcover link", wantSkipped: 1},
		{name: "Hardcover has no catalog", linked: true, wantSkipped: 1},
		{name: "Hardcover request fails", linked: true, catalogErr: errors.New("hardcover unavailable"), wantQueued: 1},
		{name: "local positions query fails", linked: true, positionsErr: true, wantQueued: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			provider := &stubSeriesProvider{catalogErr: tc.catalogErr}
			f := covSrNewSeriesFixture(t, provider)
			profiles := db.NewMetadataProfileRepo(f.database)
			profile, err := profiles.GetByID(ctx, models.DefaultMetadataProfileID)
			if err != nil || profile == nil {
				t.Fatalf("default profile: %v %v", profile, err)
			}
			profile.SkipFractionalSeriesPositions = true
			if err := profiles.Update(ctx, profile); err != nil {
				t.Fatal(err)
			}
			f.h.WithMetadataProfiles(profiles)
			series := f.createSeries(t, "hc-series:jericho-quinn", "Jericho Quinn")
			wantCatalogCalls := 0
			if tc.linked {
				f.link(t, series.ID, series.ForeignID)
				wantCatalogCalls = 1
			}
			author := &models.Author{ForeignID: "hc:marc-cameron", Name: "Marc Cameron", MetadataProvider: "hardcover"}
			if err := f.authors.Create(ctx, author); err != nil {
				t.Fatal(err)
			}
			book := &models.Book{
				AuthorID: author.ID, ForeignID: "hc:dead-drop", Title: "Dead Drop",
				Status: models.BookStatusSkipped, MediaType: models.MediaTypeEbook, MetadataProvider: "hardcover",
			}
			if err := f.books.Create(ctx, book); err != nil {
				t.Fatal(err)
			}
			if err := f.series.LinkBook(ctx, series.ID, book.ID, "7.5", true); err != nil {
				t.Fatal(err)
			}
			if tc.positionsErr {
				// Break the position lookup while leaving the series and book reads intact.
				if _, err := f.database.ExecContext(ctx, `ALTER TABLE book_identifiers RENAME TO unavailable_book_identifiers`); err != nil {
					t.Fatal(err)
				}
			}

			rec := httptest.NewRecorder()
			f.h.Fill(rec, covSrSeriesRequest(http.MethodPost, "", map[string]string{"id": strconv.FormatInt(series.ID, 10)}))
			if rec.Code != http.StatusOK {
				t.Fatalf("fill: %d %s", rec.Code, rec.Body.String())
			}
			if provider.catalogCalls != wantCatalogCalls {
				t.Fatalf("Hardcover catalog calls = %d, want %d", provider.catalogCalls, wantCatalogCalls)
			}
			var body map[string]int
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["queued"] != tc.wantQueued || body["skippedByProfile"] != tc.wantSkipped {
				t.Errorf("response = %+v, want queued %d and skippedByProfile %d", body, tc.wantQueued, tc.wantSkipped)
			}
			got, err := f.books.GetByID(ctx, book.ID)
			if err != nil || got == nil {
				t.Fatalf("load stored book: %v %v", got, err)
			}
			if wantMonitored := tc.wantQueued > 0; got.Monitored != wantMonitored {
				t.Errorf("book monitored = %v, want %v", got.Monitored, wantMonitored)
			}
		})
	}
}

func TestCatalogSeriesPositionsUsesBothBookIDs(t *testing.T) {
	catalog := &metadata.SeriesCatalog{Books: []metadata.SeriesCatalogBook{
		{
			ForeignID: "hc:2004",
			Position:  "8.5",
			Book: models.Book{
				ForeignID:     "hc:rogue-mission",
				AllSeriesRefs: []models.SeriesRef{{Position: "2"}},
			},
		},
		{Position: "9"},
	}}
	got := catalogSeriesPositions(catalog)
	if len(got) != 2 {
		t.Errorf("catalog positions = %v, want entries for both known IDs only", got)
	}
	for _, id := range []string{"hc:2004", "hc:rogue-mission"} {
		if want := []string{"2", "8.5"}; !slices.Equal(got[id], want) {
			t.Errorf("positions for %q = %v, want %v", id, got[id], want)
		}
	}
}
