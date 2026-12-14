package indexer

import (
	"context"
	"errors"
	"testing"
	"time"
)

// flakySuccessStore fails the first success write.
type flakySuccessStore struct {
	fakeHealthStore
	calls int
}

func (f *flakySuccessStore) RecordSearchSuccess(ctx context.Context, id int64, at time.Time) error {
	f.calls++
	if f.calls == 1 {
		return errors.New("database is locked")
	}
	return f.fakeHealthStore.RecordSearchSuccess(ctx, id, at)
}

// A test the user ran is written even when the snapshot, updated before a write
// that then failed, already says the indexer is healthy (#4449).
func TestNoteTestSuccess_IgnoresThrottle(t *testing.T) {
	store := &flakySuccessStore{}
	s := NewSearcher().WithHealth(store)
	s.health.recordSuccess(context.Background(), testIndexer)

	s.NoteTestSuccess(context.Background(), testIndexer)

	if _, successes := store.snapshot(); len(successes) != 1 {
		t.Fatalf("successes written = %v, want one", successes)
	}
}

func TestNoteTestSuccess_WithoutHealthStore(t *testing.T) {
	NewSearcher().NoteTestSuccess(context.Background(), testIndexer)
}
