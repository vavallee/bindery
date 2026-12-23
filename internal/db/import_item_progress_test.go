package db

import (
	"context"
	"testing"
)

func TestImportItemProgressRepo(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repo := NewImportItemProgressRepo(database)
	ctx := context.Background()

	want := func(libraryID, hash string) {
		t.Helper()
		got, err := repo.InputHash(ctx, "src", libraryID, "item")
		if err != nil || got != hash {
			t.Fatalf("InputHash(%s) = %q, %v, want %q", libraryID, got, err, hash)
		}
	}
	want("a", "")
	for _, rec := range [][2]string{{"a", "h1"}, {"a", "h2"}, {"b", "h3"}} {
		if err := repo.Record(ctx, "src", rec[0], "item", rec[1]); err != nil {
			t.Fatal(err)
		}
	}
	want("a", "h2")
	if err := repo.Clear(ctx, "src", "a"); err != nil {
		t.Fatal(err)
	}
	want("a", "")
	want("b", "h3")

	_ = database.Close()
	if _, err := repo.InputHash(ctx, "src", "b", "item"); err == nil {
		t.Error("InputHash on a closed database: no error")
	}
	if err := repo.Record(ctx, "src", "b", "item", "h"); err == nil {
		t.Error("Record on a closed database: no error")
	}
	if err := repo.Clear(ctx, "src", "b"); err == nil {
		t.Error("Clear on a closed database: no error")
	}
}
