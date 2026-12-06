package db

import (
	"context"
	"testing"
)

func TestAuthorRepo_GetByForeignIDNotFound(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	repo := NewAuthorRepo(database)

	got, err := repo.GetByForeignID(context.Background(), "does-not-exist")
	if err != nil {
		t.Fatalf("GetByForeignID missing: %v", err)
	}
	if got != nil {
		t.Errorf("expected nil for missing author, got %+v", got)
	}
}
