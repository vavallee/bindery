package migrate

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/jobs"
)

// waitGoodreads polls userID's job until it reaches status.
func waitGoodreads(t *testing.T, imp *GoodreadsImporter, userID int64, status string) GoodreadsStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := imp.Status(userID)
		if s.Status == status {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %q, want %q", s.Status, status)
		}
		time.Sleep(time.Millisecond)
	}
}

// gatedImporter reports one finished row, then waits for release or cancel.
func gatedImporter() (*GoodreadsImporter, chan struct{}) {
	release := make(chan struct{})
	imp := NewGoodreadsImporter(nil, nil, nil, nil)
	imp.withResolveFn(func(ctx context.Context, _ []GoodreadsRow, opts GoodreadsImportOptions, _ time.Duration) []GoodreadsResolvedRow {
		opts.progress(1)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	})
	return imp, release
}

var jobRows = []GoodreadsRow{
	{Title: "A", ExclusiveShelf: GoodreadsShelfToRead},
	{Title: "B"},
	{Title: "C", ExclusiveShelf: GoodreadsShelfRead},
}

func startGoodreads(t *testing.T, imp *GoodreadsImporter, userID int64) {
	t.Helper()
	if err := imp.Start(context.Background(), userID, jobRows, GoodreadsImportOptions{}); err != nil {
		t.Fatalf("start: %v", err)
	}
}

func TestGoodreadsJob_ProgressSecondStartAndScoping(t *testing.T) {
	imp, release := gatedImporter()
	startGoodreads(t, imp, 1)

	for _, user := range []int64{1, 2} {
		err := imp.Start(context.Background(), user, jobRows, GoodreadsImportOptions{})
		if !errors.Is(err, ErrGoodreadsRunning) {
			t.Fatalf("second start by user %d = %v, want ErrGoodreadsRunning", user, err)
		}
	}
	for imp.Status(1).Done != 1 {
		time.Sleep(time.Millisecond)
	}
	if s := imp.Status(1); s.Status != GoodreadsRunning || s.Total != 2 || s.OtherRunning {
		t.Fatalf("owner status = %+v", s)
	}
	if s := imp.Status(2); s.Status != GoodreadsIdle || !s.OtherRunning || s.Total != 0 || s.Preview != nil {
		t.Fatalf("other user's status = %+v", s)
	}
	// Another user's own cancel does not touch the run.
	imp.Cancel(2)
	if s := imp.Status(1); s.Status != GoodreadsRunning {
		t.Fatalf("status after another user's cancel = %q", s.Status)
	}

	close(release)
	done := waitGoodreads(t, imp, 1, GoodreadsCompleted)
	if done.Preview == nil || done.Done != 2 || done.ExpiresAt == nil {
		t.Fatalf("completed status = %+v", done)
	}
	if s := imp.Status(2); s.Status != GoodreadsIdle || s.Preview != nil {
		t.Fatalf("other user sees %+v", s)
	}
	imp.Cancel(1)
	if s := imp.Status(1); s.Status != GoodreadsIdle {
		t.Fatalf("status after discard = %q", s.Status)
	}
}

func TestGoodreadsJob_Cancel(t *testing.T) {
	imp, _ := gatedImporter()
	startGoodreads(t, imp, 1)
	imp.Cancel(1)
	if s := waitGoodreads(t, imp, 1, GoodreadsCancelled); s.Preview != nil {
		t.Fatal("a cancelled run must not keep a preview")
	}
	startGoodreads(t, imp, 2)
	imp.CancelOthers(1)
	waitGoodreads(t, imp, 2, GoodreadsCancelled)
}

func TestGoodreadsJob_PanicFreesTheSlot(t *testing.T) {
	imp := NewGoodreadsImporter(nil, nil, nil, nil)
	imp.withResolveFn(func(context.Context, []GoodreadsRow, GoodreadsImportOptions, time.Duration) []GoodreadsResolvedRow {
		panic("boom")
	})
	startGoodreads(t, imp, 1)
	waitGoodreads(t, imp, 1, GoodreadsFailed)
	startGoodreads(t, imp, 1)
	waitGoodreads(t, imp, 1, GoodreadsFailed)
}

func TestGoodreadsJob_ShutdownCancels(t *testing.T) {
	imp, _ := gatedImporter()
	group := jobs.NewGroup(context.Background())
	imp.WithJobs(group)
	startGoodreads(t, imp, 1)
	if left := group.Shutdown(5 * time.Second); len(left) != 0 {
		t.Fatalf("still running: %v", left)
	}
	waitGoodreads(t, imp, 1, GoodreadsCancelled)
	startGoodreads(t, imp, 1) // refused by the closed group, not left running
	waitGoodreads(t, imp, 1, GoodreadsCancelled)
}

func TestGoodreadsJob_ExpiryAndBound(t *testing.T) {
	imp, release := gatedImporter()
	close(release)
	for user := int64(1); user <= goodreadsMaxFinished+1; user++ {
		startGoodreads(t, imp, user)
		waitGoodreads(t, imp, user, GoodreadsCompleted)
		time.Sleep(2 * time.Millisecond) // distinct finish times
	}
	if s := imp.Status(1); s.Status != GoodreadsIdle {
		t.Fatalf("oldest preview kept past the bound: %q", s.Status)
	}

	imp.ttl = 10 * time.Millisecond
	startGoodreads(t, imp, 9)
	waitGoodreads(t, imp, 9, GoodreadsIdle)
	if _, err := imp.Commit(context.Background(), 9, "anything"); !errors.Is(err, ErrGoodreadsPreviewNotFound) {
		t.Fatalf("commit after expiry = %v", err)
	}
}
