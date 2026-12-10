package abs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
)

// meteredHardcover is a Hardcover stub with a daily allowance of book lookups.
type meteredHardcover struct {
	*countingProvider
	budget int32 // zero means unlimited
}

func (p *meteredHardcover) CheckQuota(context.Context) error {
	if p.budget > 0 && p.isbnLookups.Load() >= p.budget {
		return &metadata.DailyQuotaError{ResetAt: time.Date(2026, 9, 19, 1, 0, 0, 0, time.UTC)}
	}
	return nil
}

// newResumeFixture is an importer wired as BookOrbit's is: item progress, and
// an enumerator that always starts from the first item.
func newResumeFixture(t *testing.T) (*Importer, *db.BookRepo) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("open memory db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	books := db.NewBookRepo(database)
	importer := NewImporter(
		db.NewAuthorRepo(database), db.NewAuthorAliasRepo(database), books, db.NewEditionRepo(database),
		db.NewSeriesRepo(database), db.NewSettingsRepo(database), db.NewABSImportRunRepo(database),
		db.NewABSImportRunEntityRepo(database), db.NewABSProvenanceRepo(database), nil, nil,
	).WithItemProgress(db.NewImportItemProgressRepo(database))
	return importer, books
}

// unmatchedItems are books Hardcover does not know, so each import of one
// costs a lookup however often it has been imported.
func unmatchedItems() []NormalizedLibraryItem {
	var items []NormalizedLibraryItem
	for _, spec := range [][2]string{
		{"Artemis", "9781402894626"},
		{"Randomize", "9780306406157"},
		{"The Egg", "9783161484100"},
		{"Cheshire Crossing", "9780141439518"},
		{"The Martian", "9780061120084"},
	} {
		item := linkedLookupItem("item-"+spec[1], spec[0], spec[1])
		item.Series = nil
		items = append(items, item)
	}
	return items
}

func runResume(t *testing.T, importer *Importer, provider *meteredHardcover, items []NormalizedLibraryItem, mutate func(*ImportConfig)) (*ImportStats, error) {
	t.Helper()
	provider.isbnLookups.Store(0) // a new day
	importer.WithMetadata(metadata.NewAggregator(provider))
	importer.enumerateFn = func(ctx context.Context, _ string, fn func(context.Context, NormalizedLibraryItem) error) (EnumerationStats, error) {
		for _, item := range items {
			if err := fn(ctx, item); err != nil {
				return EnumerationStats{}, err
			}
		}
		return EnumerationStats{ItemsSeen: len(items)}, nil
	}
	cfg := ImportConfig{
		SourceID:  "bookorbit",
		BaseURL:   "https://books.example.com",
		APIKey:    "secret",
		LibraryID: items[0].LibraryID,
		Label:     "BookOrbit",
		Enabled:   true,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return importer.Run(context.Background(), cfg)
}

func TestImporter_QuotaStoppedRunsFinishALargeLibrary(t *testing.T) {
	importer, books := newResumeFixture(t)
	provider := &meteredHardcover{countingProvider: newCountingHardcover(), budget: 3}
	items := unmatchedItems()

	var stats *ImportStats
	runs := 0
	for {
		runs++
		var err error
		stats, err = runResume(t, importer, provider, items, nil)
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), "quota") || runs == 5 {
			t.Fatalf("run %d did not finish: %v", runs, err)
		}
	}
	all, err := books.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != len(items) || stats.ResumeSkipped == 0 {
		t.Fatalf("books = %d, last run %s", len(all), stats)
	}

	// The run reached the end, so the next one looks at every item again.
	provider.budget = 0
	stats, err = runResume(t, importer, provider, items, nil)
	if err != nil || stats.ResumeSkipped != 0 || provider.isbnLookups.Load() != int32(len(items)) {
		t.Fatalf("run after a completed one: err %v, lookups %d, %s", err, provider.isbnLookups.Load(), stats)
	}
}

func TestImporter_ResumedRunReexaminesWhatNeedsIt(t *testing.T) {
	// Each case starts after a run that the quota stopped on the third item,
	// so the first two are recorded.
	for _, tc := range []struct {
		name    string
		change  func(t *testing.T, books *db.BookRepo, items []NormalizedLibraryItem) []NormalizedLibraryItem
		cfg     func(*ImportConfig)
		skipped int
	}{
		{name: "unchanged", skipped: 2},
		{name: "changed item", skipped: 1, change: func(_ *testing.T, _ *db.BookRepo, items []NormalizedLibraryItem) []NormalizedLibraryItem {
			items[0].Description = "A new blurb."
			return items
		}},
		{name: "new item", skipped: 2, change: func(_ *testing.T, _ *db.BookRepo, items []NormalizedLibraryItem) []NormalizedLibraryItem {
			added := linkedLookupItem("item-new", "Project Hail Mary", linkedLookupISBN)
			added.Series = nil
			return slices.Insert(items, 0, added)
		}},
		{name: "deleted book", skipped: 1, change: func(t *testing.T, books *db.BookRepo, items []NormalizedLibraryItem) []NormalizedLibraryItem {
			all, err := books.List(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			for _, book := range all {
				if book.Title == "Artemis" {
					if err := books.Delete(context.Background(), book.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			return items
		}},
		{name: "path remap", cfg: func(c *ImportConfig) { c.PathRemap = "/books:/library" }},
		{name: "full", cfg: func(c *ImportConfig) { c.Full = true }},
		{name: "dry run", cfg: func(c *ImportConfig) { c.DryRun = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			importer, books := newResumeFixture(t)
			provider := &meteredHardcover{countingProvider: newCountingHardcover(), budget: 3}
			items := unmatchedItems()
			if _, err := runResume(t, importer, provider, items, nil); err == nil {
				t.Fatal("first run was not stopped by the quota")
			}
			if tc.change != nil {
				items = tc.change(t, books, items)
			}
			provider.budget = 0
			stats, err := runResume(t, importer, provider, items, tc.cfg)
			if err != nil {
				t.Fatalf("second run: %v", err)
			}
			if stats.ResumeSkipped != tc.skipped || stats.Failed != 0 {
				t.Fatalf("resumeSkipped = %d, want %d: %s", stats.ResumeSkipped, tc.skipped, stats)
			}
		})
	}
}

func TestImporter_ResumedRunRetriesAFailedItem(t *testing.T) {
	importer, _ := newResumeFixture(t)
	provider := &meteredHardcover{countingProvider: newCountingHardcover(), budget: 2}
	items := unmatchedItems()
	items[0].Authors = nil // fails, and so is never recorded
	for run := 1; run <= 2; run++ {
		stats, err := runResume(t, importer, provider, items, nil)
		if err == nil || stats.Failed != 1 {
			t.Fatalf("run %d: err %v, %s", run, err, stats)
		}
	}
}

// A fixed mount or root folder is picked up by the resumed run, not only by
// the one after it.
func TestImporter_ResumedRunAttachesAFileThatBecameVisible(t *testing.T) {
	importer, books := newResumeFixture(t)
	dir := t.TempDir()
	importer.WithStoragePaths(dir, "", nil)
	provider := &meteredHardcover{countingProvider: newCountingHardcover(), budget: 2}
	items := unmatchedItems()
	items[0].EbookPath = filepath.Join(dir, "artemis.epub")
	items[0].Path, items[0].AudioFiles = "", nil
	stats, err := runResume(t, importer, provider, items, nil)
	if err == nil || stats.PendingManual == 0 || stats.OwnedMarked != 0 {
		t.Fatalf("first run: err %v, %s", err, stats)
	}

	if err := os.WriteFile(items[0].EbookPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	provider.budget = 0
	stats, err = runResume(t, importer, provider, items, nil)
	if err != nil || stats.ResumeSkipped != 1 || stats.OwnedMarked != 1 {
		t.Fatalf("second run: err %v, %s", err, stats)
	}
	all, err := books.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, book := range all {
		if book.Title != "Artemis" {
			continue
		}
		files, err := books.ListFiles(context.Background(), book.ID)
		if err != nil || len(files) != 1 || files[0].Path != items[0].EbookPath {
			t.Fatalf("files = %v, %v", files, err)
		}
		return
	}
	t.Fatal("Artemis was not imported")
}

func TestImporter_FullRunThatCannotReadItsSourceKeepsProgress(t *testing.T) {
	importer, _ := newResumeFixture(t)
	provider := &meteredHardcover{countingProvider: newCountingHardcover(), budget: 3}
	items := unmatchedItems()
	if _, err := runResume(t, importer, provider, items, nil); err == nil {
		t.Fatal("first run was not stopped by the quota")
	}

	importer.enumerateFn = func(context.Context, string, func(context.Context, NormalizedLibraryItem) error) (EnumerationStats, error) {
		return EnumerationStats{}, errors.New("source is down")
	}
	if _, err := importer.Run(context.Background(), ImportConfig{
		SourceID: "bookorbit", BaseURL: "https://books.example.com", APIKey: "secret",
		LibraryID: items[0].LibraryID, Enabled: true, Full: true,
	}); err == nil {
		t.Fatal("full run did not fail")
	}

	provider.budget = 0
	stats, err := runResume(t, importer, provider, items, nil)
	if err != nil || stats.ResumeSkipped != 2 {
		t.Fatalf("run after the failed full run: err %v, %s", err, stats)
	}
}
