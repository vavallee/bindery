package migrate

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// gatedCSV imports through a provider that answers every name at once except
// "Slow Author", which waits for release or cancel.
func gatedCSV(t *testing.T) (*CSVImporter, *db.AuthorRepo, chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	repo := db.NewAuthorRepo(newTestDB(t))
	agg := metadata.NewAggregator(&stubProvider{
		searchAuthorsFn: func(ctx context.Context, q string) ([]models.Author, error) {
			if q == "Slow Author" {
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return []models.Author{{Name: q, SortName: q, ForeignID: "OL-" + q}}, nil
		},
	})
	return NewCSVImporter(repo, nil, agg, nil), repo, release
}

const slowList = "Andy Weir\nSlow Author\nFrank Herbert\n"

func startCSV(ctx context.Context, t *testing.T, imp *CSVImporter, userID int64) {
	t.Helper()
	if err := imp.Start(ctx, userID, strings.NewReader(slowList)); err != nil {
		t.Fatalf("start: %v", err)
	}
}

func waitCSV(t *testing.T, imp *CSVImporter, userID int64, ok func(CSVStatus) bool) CSVStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := imp.Status(userID)
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %+v", s)
		}
		time.Sleep(time.Millisecond)
	}
}

func atSlowRow(s CSVStatus) bool { return s.Status == JobRunning && s.Done == 1 }

func ended(status string) func(CSVStatus) bool {
	return func(s CSVStatus) bool { return s.Status == status }
}

func TestCSVJob_ProgressSecondStartAndScoping(t *testing.T) {
	imp, _, release := gatedCSV(t)
	startCSV(context.Background(), t, imp, 1)

	for _, user := range []int64{1, 2} {
		err := imp.Start(context.Background(), user, strings.NewReader(slowList))
		if !errors.Is(err, ErrCSVRunning) {
			t.Fatalf("second start by user %d = %v, want ErrCSVRunning", user, err)
		}
	}
	if s := waitCSV(t, imp, 1, atSlowRow); s.Total != 3 || s.Result != nil || s.OtherRunning {
		t.Fatalf("owner status = %+v", s)
	}
	if s := imp.Status(2); s.Status != JobIdle || !s.OtherRunning || s.Total != 0 || s.Result != nil {
		t.Fatalf("other user's status = %+v", s)
	}
	imp.Cancel(2)
	if s := imp.Status(1); s.Status != JobRunning {
		t.Fatalf("status after another user's cancel = %q", s.Status)
	}
	// Dismiss never stops a run.
	imp.Dismiss(1)

	close(release)
	done := waitCSV(t, imp, 1, ended(JobCompleted))
	if done.Result == nil || done.Result.Added != 3 || done.Done != 3 {
		t.Fatalf("completed status = %+v", done)
	}
	if s := imp.Status(2); s.Status != JobIdle || s.Result != nil {
		t.Fatalf("other user sees %+v", s)
	}
	// A late stop keeps the result.
	imp.Cancel(1)
	if s := imp.Status(1); s.Result == nil {
		t.Fatal("result dropped by a late cancel")
	}
	imp.Dismiss(1)
	if s := imp.Status(1); s.Status != JobIdle {
		t.Fatalf("status after dismiss = %q", s.Status)
	}
}

// A stop keeps the authors already added and does not report the interrupted
// row as a bad name.
func TestCSVJob_CancelKeepsAddedRows(t *testing.T) {
	for name, stop := range map[string]func(*CSVImporter){
		"own":   func(imp *CSVImporter) { imp.Cancel(1) },
		"other": func(imp *CSVImporter) { imp.CancelOthers(2) },
	} {
		t.Run(name, func(t *testing.T) {
			imp, repo, _ := gatedCSV(t)
			startCSV(context.Background(), t, imp, 1)
			waitCSV(t, imp, 1, atSlowRow)
			stop(imp)
			s := waitCSV(t, imp, 1, ended(JobCancelled))
			if s.Result == nil || s.Result.Requested != 3 || s.Result.Added != 1 || s.Result.Errors != 0 || len(s.Result.Failures) != 0 {
				t.Fatalf("result = %+v", s.Result)
			}
			if n := authorCount(t, repo); n != 1 {
				t.Fatalf("authors = %d, want 1", n)
			}
		})
	}
}

// The request that started the import ending must not stop it, and shutdown
// must.
func TestCSVJob_OutlivesRequestAndStopsOnShutdown(t *testing.T) {
	imp, _, release := gatedCSV(t)
	request, endRequest := context.WithCancel(context.Background())
	startCSV(context.WithoutCancel(request), t, imp, 1)
	endRequest()
	waitCSV(t, imp, 1, atSlowRow)
	close(release)
	waitCSV(t, imp, 1, ended(JobCompleted))

	imp, _, _ = gatedCSV(t)
	group := jobs.NewGroup(context.Background())
	imp.WithJobs(group)
	startCSV(context.Background(), t, imp, 1)
	waitCSV(t, imp, 1, atSlowRow)
	if left := group.Shutdown(5 * time.Second); len(left) != 0 {
		t.Fatalf("still running: %v", left)
	}
	waitCSV(t, imp, 1, ended(JobCancelled))
}
