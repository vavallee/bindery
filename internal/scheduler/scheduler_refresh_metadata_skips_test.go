package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// TestRefreshMetadata_SkipsCalibreForeignID verifies that authors whose
// ForeignID has the "calibre:" prefix are skipped before any metadata call.
func TestRefreshMetadata_SkipsCalibreForeignID(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	repo := db.NewAuthorRepo(database)
	_ = repo.Create(ctx, &models.Author{
		ForeignID:        "calibre:author:42",
		Name:             "Calibre Author",
		SortName:         "Calibre Author",
		MetadataProvider: "calibre",
		Monitored:        true,
	})

	// meta is nil; hitting GetAuthor would panic, so the calibre-skip guard
	// must run before any provider call.
	s := &Scheduler{authors: repo, meta: nil}
	s.refreshMetadata()
}

// TestRefreshMetadata_SkipsManualForeignID is the same guard for an author made
// by hand (#3840): no provider answers for a "manual:" id, so the reload guard
// must stop it before any provider call.
func TestRefreshMetadata_SkipsManualForeignID(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	defer database.Close()

	repo := db.NewAuthorRepo(database)
	_ = repo.Create(context.Background(), &models.Author{
		ForeignID:        "manual:author:dan-abnett",
		Name:             "Dan Abnett",
		SortName:         "Abnett, Dan",
		MetadataProvider: models.ManualMetadataProvider,
		Monitored:        true,
	})

	s := &Scheduler{authors: repo, meta: nil}
	s.refreshMetadata()
}

func TestHasCalibrePrefix(t *testing.T) {
	for id, want := range map[string]bool{
		"calibre:author:1": true, "manual:author:x": true, "MANUAL:author:x": true, "OL1A": false, "": false,
	} {
		if got := hasCalibrePrefix(id); got != want {
			t.Errorf("hasCalibrePrefix(%q) = %v, want %v", id, got, want)
		}
	}
}

// TestRefreshMetadata_CalibreAggregatorNotCalled is a sanity check that the
// metadata.Aggregator constructor works and Scheduler wiring matches.
func TestRefreshMetadata_UsesAggregator(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	defer database.Close()

	// Zero authors → no aggregator calls.
	agg := metadata.NewAggregator(&mockMetaProvider{})
	s := &Scheduler{
		authors: db.NewAuthorRepo(database),
		meta:    agg,
	}
	s.refreshMetadata()

	// Use time import so future assertions can reference it if added.
	_ = time.Now()
}
