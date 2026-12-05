package db

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

func TestNotificationDeliveryRepo_Lifecycle(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	target := &models.Notification{Name: "ntfy", URL: "https://example.com/hook", Enabled: true}
	if err := NewNotificationRepo(database).Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	repo := NewNotificationDeliveryRepo(database)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, subject := range []string{"sent", "retried", "dropped"} {
		if err := repo.Enqueue(ctx, target.ID, "grabbed", subject, `{"a":1}`, now); err != nil {
			t.Fatal(err)
		}
	}

	if ids, err := repo.DueTargets(ctx, now.Add(-time.Second)); err != nil || len(ids) != 0 {
		t.Fatalf("due before time = %v, %v", ids, err)
	}
	if ids, err := repo.DueTargets(ctx, now); err != nil || len(ids) != 1 || ids[0] != target.ID {
		t.Fatalf("due = %v, %v", ids, err)
	}
	first, err := repo.NextDue(ctx, target.ID, now)
	if err != nil || first == nil || first.Payload != `{"a":1}` {
		t.Fatalf("next = %+v, %v", first, err)
	}

	if err := repo.MarkDelivered(ctx, first.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkRetry(ctx, first.ID+1, "timeout", 0, now.Add(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkFailed(ctx, first.ID+2, "http_status", 410, now); err != nil {
		t.Fatal(err)
	}
	if row, err := repo.NextDue(ctx, target.ID, now); err != nil || row != nil {
		t.Fatalf("next after marking = %+v, %v", row, err)
	}

	rows, err := repo.List(ctx, false, now, 10)
	if err != nil || len(rows) != 3 {
		t.Fatalf("list = %+v, %v", rows, err)
	}
	dropped, retried, sent := rows[0], rows[1], rows[2]
	if dropped.State != models.NotificationDeliveryFailed || dropped.StatusCode != 410 || dropped.Attempts != 1 || dropped.NextAttemptAt != nil {
		t.Errorf("failed row = %+v", dropped)
	}
	if retried.State != models.NotificationDeliveryPending || retried.NextAttemptAt == nil || !retried.NextAttemptAt.Equal(now.Add(time.Minute)) {
		t.Errorf("retry row = %+v", retried)
	}
	if sent.State != models.NotificationDeliveryDelivered || sent.DeliveredAt == nil || sent.NotificationName != "ntfy" {
		t.Errorf("delivered row = %+v", sent)
	}
	if problems, err := repo.List(ctx, true, now, 10); err != nil || len(problems) != 2 {
		t.Fatalf("problems = %+v, %v", problems, err)
	}
	var kept int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification_deliveries WHERE payload <> ''`).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("payloads kept = %d, %v; want only the pending row", kept, err)
	}

	// Trim removes finished rows and never a pending one.
	if err := repo.Trim(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if rows, err := repo.List(ctx, false, now, 10); err != nil || len(rows) != 1 || rows[0].Subject != "retried" {
		t.Fatalf("after trim = %+v, %v", rows, err)
	}
}

func TestNotificationDeliveryRepo_ClosedDatabase(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	database.Close()
	ctx := context.Background()
	repo := NewNotificationDeliveryRepo(database)
	now := time.Now()
	_, dueErr := repo.DueTargets(ctx, now)
	_, nextErr := repo.NextDue(ctx, 1, now)
	_, listErr := repo.List(ctx, false, now, 1)
	for name, err := range map[string]error{
		"enqueue":   repo.Enqueue(ctx, 1, "grabbed", "", "", now),
		"due":       dueErr,
		"next":      nextErr,
		"delivered": repo.MarkDelivered(ctx, 1, now),
		"retry":     repo.MarkRetry(ctx, 1, "", 0, now, now),
		"failed":    repo.MarkFailed(ctx, 1, "", 0, now),
		"expire":    repo.Expire(ctx, now, now),
		"bound":     repo.Bound(ctx, 1, 1, now),
		"trim":      repo.Trim(ctx, now),
		"list":      listErr,
	} {
		if err == nil {
			t.Errorf("%s: no error on a closed database", name)
		}
	}
}

// TestNotificationDeliveryRepo_QueueLimits covers the age and size limits,
// disabling a target, and which waiting rows count as problems (#4059).
func TestNotificationDeliveryRepo_QueueLimits(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	targets := NewNotificationRepo(database)
	target := &models.Notification{Name: "ntfy", URL: "https://example.com/hook", Enabled: true}
	if err := targets.Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	repo := NewNotificationDeliveryRepo(database)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	add := func(subject string, at time.Time) {
		t.Helper()
		if err := repo.Enqueue(ctx, target.ID, "grabbed", subject, `{}`, at); err != nil {
			t.Fatal(err)
		}
	}
	list := func(problemsOnly bool) []models.NotificationDelivery {
		t.Helper()
		rows, err := repo.List(ctx, problemsOnly, now.Add(-5*time.Minute), 100)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	add("old", now.Add(-25*time.Hour))
	add("stuck", now.Add(-time.Hour))
	add("a", now)
	add("b", now)

	if got := list(true); len(got) != 2 || got[0].Subject != "stuck" || got[1].Subject != "old" {
		t.Fatalf("problems = %+v, want the untried rows that have waited", got)
	}
	if err := repo.Expire(ctx, now.Add(-24*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if got := list(false)[3]; got.State != models.NotificationDeliveryFailed || got.ErrorCode != "expired" || got.Attempts != 0 {
		t.Fatalf("old row = %+v, want expired", got)
	}
	if err := repo.Bound(ctx, target.ID, 2, now); err != nil {
		t.Fatal(err)
	}
	rows := list(false)
	if rows[0].State != "pending" || rows[1].State != "pending" || rows[2].ErrorCode != "overflow" {
		t.Fatalf("after bound = %+v, want the two newest pending", rows)
	}
	// A late result for a row already given up does not rewrite it.
	if err := repo.MarkRetry(ctx, rows[2].ID, "timeout", 0, now, now); err != nil {
		t.Fatal(err)
	}
	if got := list(false)[2]; got.ErrorCode != "overflow" || got.Attempts != 0 {
		t.Fatalf("given up row rewritten: %+v", got)
	}

	target.Enabled = false
	if err := targets.Update(ctx, target); err != nil {
		t.Fatal(err)
	}
	add("while off", now)
	rows = list(false)
	if len(rows) != 4 || rows[0].State != "failed" || rows[0].ErrorCode != "disabled" || rows[1].ErrorCode != "disabled" {
		t.Fatalf("after disable = %+v, want the queue given up and nothing added", rows)
	}
	target.Enabled = true
	if err := targets.Update(ctx, target); err != nil {
		t.Fatal(err)
	}
	if row, err := repo.NextDue(ctx, target.ID, now); err != nil || row != nil {
		t.Fatalf("re-enabled target still has %+v, %v", row, err)
	}
}

// An expired row that was tried keeps why its last attempt failed.
func TestNotificationDeliveryRepo_ExpireKeepsTheLastFailure(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	target := &models.Notification{Name: "ntfy", URL: "https://example.com/hook", Enabled: true}
	if err := NewNotificationRepo(database).Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	repo := NewNotificationDeliveryRepo(database)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := repo.Enqueue(ctx, target.ID, "grabbed", "x", `{}`, now); err != nil {
		t.Fatal(err)
	}
	row, err := repo.NextDue(ctx, target.ID, now)
	if err != nil || row == nil {
		t.Fatalf("next = %+v, %v", row, err)
	}
	if err := repo.MarkRetry(ctx, row.ID, "http_status", 502, now.Add(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	if err := repo.Expire(ctx, now.Add(time.Second), now); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.List(ctx, false, now, 10)
	if err != nil || len(rows) != 1 || rows[0].State != models.NotificationDeliveryFailed ||
		rows[0].ErrorCode != "http_status" || rows[0].StatusCode != 502 {
		t.Fatalf("rows = %+v, %v; want failed with the 502 kept", rows, err)
	}
}

// Disabling a target and giving up its queue happen together or not at all.
func TestNotificationRepo_DisableIsAtomicWithDroppingTheQueue(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	targets := NewNotificationRepo(database)
	target := &models.Notification{Name: "ntfy", URL: "https://example.com/hook", Enabled: true}
	if err := targets.Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	if err := NewNotificationDeliveryRepo(database).Enqueue(ctx, target.ID, "grabbed", "x", `{}`, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `CREATE TRIGGER block_drop BEFORE UPDATE ON notification_deliveries
		BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	target.Enabled = false
	if err := targets.Update(ctx, target); err == nil {
		t.Fatal("update succeeded although the queue could not be dropped")
	}
	stored, err := targets.GetByID(ctx, target.ID)
	if err != nil || stored == nil || !stored.Enabled {
		t.Fatalf("stored = %+v, %v; want it still enabled", stored, err)
	}
}
