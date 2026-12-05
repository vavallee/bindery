package db

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// TestProwlarrRepo_Coverage covers CRUD, the last sync stamp and the boolean
// column mapping for prowlarr_instances.
func TestProwlarrRepo_Coverage(t *testing.T) {
	t.Parallel()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	repo := NewProwlarrRepo(database)

	if got, err := repo.GetByID(ctx, 1); err != nil || got != nil {
		t.Fatalf("GetByID(missing) = %+v, %v; want nil,nil", got, err)
	}
	if list, err := repo.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("List(empty) = %+v, %v", list, err)
	}

	a := &models.ProwlarrInstance{Name: "A", URL: "http://a", APIKey: "ka", SyncOnStartup: true, Enabled: true}
	b := &models.ProwlarrInstance{Name: "B", URL: "http://b", APIKey: "kb"}
	for _, p := range []*models.ProwlarrInstance{a, b} {
		if err := repo.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		if p.ID == 0 || p.CreatedAt.IsZero() {
			t.Fatalf("Create did not populate id/timestamps: %+v", p)
		}
	}
	// url is NOT NULL; a NULL there is a constraint error. The struct always
	// carries a string, so drive it through SQL to confirm the schema guard.
	if _, err := database.ExecContext(ctx, `INSERT INTO prowlarr_instances (url, created_at, updated_at) VALUES (NULL, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`); err == nil {
		t.Error("NULL url should violate NOT NULL")
	}

	list, err := repo.List(ctx)
	if err != nil || len(list) != 2 || list[0].ID != a.ID || list[1].ID != b.ID {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if !list[0].SyncOnStartup || !list[0].Enabled || list[1].SyncOnStartup || list[1].Enabled {
		t.Fatalf("boolean mapping wrong: %+v", list)
	}
	if list[0].LastSyncAt != nil {
		t.Fatalf("LastSyncAt before any sync = %v, want nil", list[0].LastSyncAt)
	}

	b.Name = "B2"
	b.Enabled = true
	before := b.UpdatedAt
	if err := repo.Update(ctx, b); err != nil {
		t.Fatal(err)
	}
	if b.UpdatedAt.Before(before) {
		t.Errorf("Update did not advance UpdatedAt")
	}
	got, err := repo.GetByID(ctx, b.ID)
	if err != nil || got == nil || got.Name != "B2" || !got.Enabled || got.APIKey != "kb" {
		t.Fatalf("GetByID after Update = %+v, %v", got, err)
	}

	syncAt := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	if err := repo.SetLastSyncAt(ctx, a.ID, syncAt); err != nil {
		t.Fatal(err)
	}
	got, err = repo.GetByID(ctx, a.ID)
	if err != nil || got == nil || got.LastSyncAt == nil || !got.LastSyncAt.Equal(syncAt) {
		t.Fatalf("LastSyncAt = %+v, %v; want %v", got, err, syncAt)
	}

	// Deleting an instance nulls the indexers that pointed at it.
	if _, err := database.ExecContext(ctx, `INSERT INTO indexers (name, url, api_key, prowlarr_instance_id) VALUES ('ix', 'http://ix', '', ?)`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByID(ctx, a.ID); got != nil {
		t.Fatalf("instance still present after Delete: %+v", got)
	}
	var linked int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM indexers WHERE prowlarr_instance_id IS NOT NULL`).Scan(&linked); err != nil {
		t.Fatal(err)
	}
	if linked != 0 {
		t.Errorf("indexers still linked to a deleted instance: %d", linked)
	}
}
