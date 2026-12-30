package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

var clock = time.Date(2026, time.March, 14, 9, 30, 0, 0, time.UTC)

func seeded(t *testing.T, scenario string) (*Manifest, *db.BookRepo, string) {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "bindery.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	lib := filepath.Join(dir, "library")
	m, err := Seed(context.Background(), database, Options{
		Scenario: scenario, Now: clock, LibraryDir: lib, AdminUser: "admin", AdminPass: "a", RequesterPW: "r",
		IndexerURL: "http://127.0.0.1:1", QBitPort: 2, FastHash: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, db.NewBookRepo(database), lib
}

// TestPopulatedCoversTheRequiredCases pins the catalogue the specs depend on.
func TestPopulatedCoversTheRequiredCases(t *testing.T) {
	ctx := context.Background()
	m, books, _ := seeded(t, ScenarioPopulated)

	byTitle := map[string]*models.Book{}
	for title, id := range m.Books {
		b, err := books.GetByID(ctx, id)
		if err != nil || b == nil {
			t.Fatalf("book %q: %v", title, err)
		}
		byTitle[title] = b
	}

	statuses := map[string]bool{}
	var unmonitored, monitored, excluded, onlyEbook, onlyAudio, both, neither bool
	for _, b := range byTitle {
		statuses[b.Status] = true
		unmonitored = unmonitored || !b.Monitored
		monitored = monitored || b.Monitored
		excluded = excluded || b.Excluded
		e, a := b.EbookFilePath != "", b.AudiobookFilePath != ""
		switch {
		case e && a:
			both = true
		case e:
			onlyEbook = true
		case a:
			onlyAudio = true
		default:
			neither = true
		}
	}
	for _, s := range []string{models.BookStatusWanted, models.BookStatusImported, models.BookStatusSkipped} {
		if !statuses[s] {
			t.Errorf("no book with status %q", s)
		}
	}
	for name, ok := range map[string]bool{
		"unmonitored": unmonitored, "monitored": monitored, "excluded": excluded,
		"ebook only": onlyEbook, "audiobook only": onlyAudio, "both formats": both, "no files": neither,
	} {
		if !ok {
			t.Errorf("no %s book", name)
		}
	}

	// Every path the manifest names is a real file or folder.
	for title, paths := range m.Files {
		for _, p := range paths {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("%s: %v", title, err)
			}
		}
	}

	// The queue's downloading book is wanted, so the page that says "downloading"
	// has a book that is not yet on disk.
	if got := byTitle["Wind and Truth"]; got.Status != models.BookStatusWanted || got.EbookFilePath != "" {
		t.Errorf("Wind and Truth: status %q, ebook %q", got.Status, got.EbookFilePath)
	}
	// A series with a gap: positions 1, 2, 3 and 5.
	if _, ok := m.Series["The Stormlight Archive"]; !ok {
		t.Error("no Stormlight series")
	}
	if _, ok := m.Authors["Фёдор Достоевский"]; !ok {
		t.Error("no non ASCII author")
	}
	if _, ok := m.Books[longTitle]; !ok {
		t.Error("no very long title")
	}
	if _, ok := m.Books["Mistborn: The Final Empire"]; !ok {
		t.Error("no title with a colon")
	}
}

// TestCalendarDatesFollowTheClock proves nothing is dated by a fixed day: the
// wanted books are released on offsets from the clock passed in.
func TestCalendarDatesFollowTheClock(t *testing.T) {
	ctx := context.Background()
	m, books, _ := seeded(t, ScenarioPopulated)
	b, err := books.GetByID(ctx, m.Books["Record of a Spaceborn Few"])
	if err != nil {
		t.Fatal(err)
	}
	if b.ReleaseDate == nil || !b.ReleaseDate.Equal(clock) {
		t.Errorf("release %v, want the clock %v", b.ReleaseDate, clock)
	}
	b, _ = books.GetByID(ctx, m.Books["Going Postal"])
	if want := clock.AddDate(0, 0, -12); !b.ReleaseDate.Equal(want) {
		t.Errorf("release %v, want %v", b.ReleaseDate, want)
	}
}

func TestWithClientsAddsAnIndexerAndAClient(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if _, err := Seed(ctx, database, Options{Scenario: ScenarioWithClients, Now: clock, LibraryDir: dir, AdminUser: "a", AdminPass: "p", RequesterPW: "r", IndexerURL: "http://127.0.0.1:9", QBitPort: 8, FastHash: true}); err != nil {
		t.Fatal(err)
	}
	clients, _ := db.NewDownloadClientRepo(database).List(ctx)
	indexers, _ := db.NewIndexerRepo(database).List(ctx)
	if len(clients) != 1 || clients[0].Port != 8 || len(indexers) != 1 || indexers[0].URL != "http://127.0.0.1:9" {
		t.Errorf("clients %+v, indexers %+v", clients, indexers)
	}
}

func TestWithClientsNeedsTheMockAddresses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if _, err := Seed(ctx, database, Options{Scenario: ScenarioWithClients, Now: clock, LibraryDir: dir, AdminUser: "a", AdminPass: "p", RequesterPW: "r", FastHash: true}); err == nil {
		t.Fatal("with-clients without the mock addresses should fail")
	}
}

func TestPopulatedHasNoClient(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if _, err := Seed(ctx, database, Options{Scenario: ScenarioPopulated, Now: clock, LibraryDir: dir, AdminUser: "a", AdminPass: "p", RequesterPW: "r", FastHash: true}); err != nil {
		t.Fatal(err)
	}
	clients, _ := db.NewDownloadClientRepo(database).List(ctx)
	indexers, _ := db.NewIndexerRepo(database).List(ctx)
	if len(clients) != 0 || len(indexers) != 0 {
		t.Errorf("populated has %d clients and %d indexers", len(clients), len(indexers))
	}
}

func TestUnknownScenario(t *testing.T) {
	if _, err := Seed(context.Background(), nil, Options{Scenario: "nope"}); err == nil {
		t.Fatal("expected an error")
	}
}
