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
	target := &models.Notification{Name: "ntfy", URL: "https://example.com/hook"}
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
	if err := repo.MarkFailed(ctx, first.ID+2, "http_status", 410, true, now); err != nil {
		t.Fatal(err)
	}
	if row, err := repo.NextDue(ctx, target.ID, now); err != nil || row != nil {
		t.Fatalf("next after marking = %+v, %v", row, err)
	}

	rows, err := repo.List(ctx, false, 10)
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
	if problems, err := repo.List(ctx, true, 10); err != nil || len(problems) != 2 {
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
	if rows, err := repo.List(ctx, false, 10); err != nil || len(rows) != 1 || rows[0].Subject != "retried" {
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
	_, listErr := repo.List(ctx, false, 1)
	for name, err := range map[string]error{
		"enqueue":   repo.Enqueue(ctx, 1, "grabbed", "", "", now),
		"due":       dueErr,
		"next":      nextErr,
		"delivered": repo.MarkDelivered(ctx, 1, now),
		"retry":     repo.MarkRetry(ctx, 1, "", 0, now, now),
		"failed":    repo.MarkFailed(ctx, 1, "", 0, false, now),
		"trim":      repo.Trim(ctx, now),
		"list":      listErr,
	} {
		if err == nil {
			t.Errorf("%s: no error on a closed database", name)
		}
	}
}
