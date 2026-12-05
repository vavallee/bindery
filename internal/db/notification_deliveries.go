package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// NotificationDeliveryRepo is the notification_deliveries outbox (#4059).
// Every method is a single statement, so none of them holds a transaction
// across a webhook call. Times are written with calibreDeliveryTime, the
// fixed width shape that compares and sorts as text.
type NotificationDeliveryRepo struct {
	db *sql.DB
}

func NewNotificationDeliveryRepo(db *sql.DB) *NotificationDeliveryRepo {
	return &NotificationDeliveryRepo{db: db}
}

// Enqueue adds one pending row, due at now. It adds nothing when the target
// is disabled or gone, which a caller holding an older list cannot know.
func (r *NotificationDeliveryRepo) Enqueue(ctx context.Context, notificationID int64, eventType, subject, payload string, now time.Time) error {
	ts := calibreDeliveryTime(now)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO notification_deliveries
			(notification_id, event_type, subject, payload, next_attempt_at, created_at, updated_at)
		SELECT id, ?, ?, ?, ?, ?, ? FROM notifications WHERE id = ? AND enabled = 1`,
		eventType, subject, payload, ts, ts, ts, notificationID)
	if err != nil {
		return fmt.Errorf("notification deliveries enqueue: %w", err)
	}
	return nil
}

// DueTargets returns the ids of the targets that have a row due at now.
func (r *NotificationDeliveryRepo) DueTargets(ctx context.Context, now time.Time) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT notification_id FROM notification_deliveries
		WHERE state = 'pending' AND next_attempt_at <= ?
		ORDER BY notification_id`, calibreDeliveryTime(now))
	if err != nil {
		return nil, fmt.Errorf("notification deliveries due targets: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("notification deliveries due targets: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// NextDue returns the oldest due row of one target with its payload, or nil
// when none is due.
func (r *NotificationDeliveryRepo) NextDue(ctx context.Context, notificationID int64, now time.Time) (*models.NotificationDelivery, error) {
	var d models.NotificationDelivery
	err := r.db.QueryRowContext(ctx, `
		SELECT id, notification_id, event_type, payload, attempts FROM notification_deliveries
		WHERE state = 'pending' AND notification_id = ? AND next_attempt_at <= ?
		ORDER BY id LIMIT 1`, notificationID, calibreDeliveryTime(now)).
		Scan(&d.ID, &d.NotificationID, &d.EventType, &d.Payload, &d.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("notification deliveries next due: %w", err)
	}
	return &d, nil
}

// MarkDelivered records a successful attempt and drops the payload.
func (r *NotificationDeliveryRepo) MarkDelivered(ctx context.Context, id int64, now time.Time) error {
	ts := calibreDeliveryTime(now)
	_, err := r.db.ExecContext(ctx, `
		UPDATE notification_deliveries
		SET state = 'delivered', attempts = attempts + 1, error_code = '', status_code = 0,
		    payload = '', delivered_at = ?, updated_at = ?
		WHERE id = ?`, ts, ts, id)
	if err != nil {
		return fmt.Errorf("notification deliveries mark delivered: %w", err)
	}
	return nil
}

// MarkRetry records a failed attempt; the row stays pending until next.
func (r *NotificationDeliveryRepo) MarkRetry(ctx context.Context, id int64, code string, status int, next, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE notification_deliveries
		SET attempts = attempts + 1, error_code = ?, status_code = ?, next_attempt_at = ?, updated_at = ?
		WHERE id = ? AND state = 'pending'`, code, status, calibreDeliveryTime(next), calibreDeliveryTime(now), id)
	if err != nil {
		return fmt.Errorf("notification deliveries mark retry: %w", err)
	}
	return nil
}

// MarkFailed gives a row up after a last attempt and drops the payload.
func (r *NotificationDeliveryRepo) MarkFailed(ctx context.Context, id int64, code string, status int, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE notification_deliveries
		SET state = 'failed', attempts = attempts + 1, error_code = ?, status_code = ?,
		    payload = '', updated_at = ?
		WHERE id = ? AND state = 'pending'`, code, status, calibreDeliveryTime(now), id)
	if err != nil {
		return fmt.Errorf("notification deliveries mark failed: %w", err)
	}
	return nil
}

// Expire gives up the pending rows created before cutoff, tried or not. A row
// that was tried keeps its last error_code and status_code; one that never
// was gets "expired".
func (r *NotificationDeliveryRepo) Expire(ctx context.Context, cutoff, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE notification_deliveries
		SET state = 'failed', error_code = CASE WHEN attempts > 0 THEN error_code ELSE 'expired' END,
		    payload = '', updated_at = ?
		WHERE state = 'pending' AND created_at < ?`,
		calibreDeliveryTime(now), calibreDeliveryTime(cutoff))
	if err != nil {
		return fmt.Errorf("notification deliveries expire: %w", err)
	}
	return nil
}

// Bound keeps the newest keep pending rows of one target and gives up the
// older ones.
func (r *NotificationDeliveryRepo) Bound(ctx context.Context, notificationID int64, keep int, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE notification_deliveries
		SET state = 'failed', error_code = 'overflow', status_code = 0, payload = '', updated_at = ?
		WHERE state = 'pending' AND notification_id = ? AND id <= (
			SELECT id FROM notification_deliveries
			WHERE state = 'pending' AND notification_id = ?
			ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		calibreDeliveryTime(now), notificationID, notificationID, keep)
	if err != nil {
		return fmt.Errorf("notification deliveries bound: %w", err)
	}
	return nil
}

// Trim deletes delivered and failed rows last touched before cutoff.
func (r *NotificationDeliveryRepo) Trim(ctx context.Context, cutoff time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		DELETE FROM notification_deliveries WHERE state <> 'pending' AND updated_at < ?`,
		calibreDeliveryTime(cutoff))
	if err != nil {
		return fmt.Errorf("notification deliveries trim: %w", err)
	}
	return nil
}

// List returns the newest rows first, without payloads. problemsOnly keeps
// the rows that were given up on, and the waiting ones that have failed at
// least once or were created before stuckBefore.
func (r *NotificationDeliveryRepo) List(ctx context.Context, problemsOnly bool, stuckBefore time.Time, limit int) ([]models.NotificationDelivery, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT d.id, d.notification_id, n.name, d.event_type, d.subject, d.state, d.attempts,
		       d.error_code, d.status_code, d.next_attempt_at, d.created_at, d.updated_at, d.delivered_at
		FROM notification_deliveries d
		JOIN notifications n ON n.id = d.notification_id
		WHERE ? = 0 OR d.state = 'failed'
		   OR (d.state = 'pending' AND (d.attempts > 0 OR d.created_at < ?))
		ORDER BY d.id DESC LIMIT ?`, problemsOnly, calibreDeliveryTime(stuckBefore), limit)
	if err != nil {
		return nil, fmt.Errorf("notification deliveries list: %w", err)
	}
	defer rows.Close()
	out := []models.NotificationDelivery{}
	for rows.Next() {
		var d models.NotificationDelivery
		var next, created, updated, delivered sql.NullString
		if err := rows.Scan(&d.ID, &d.NotificationID, &d.NotificationName, &d.EventType, &d.Subject,
			&d.State, &d.Attempts, &d.ErrorCode, &d.StatusCode, &next, &created, &updated, &delivered); err != nil {
			return nil, fmt.Errorf("notification deliveries list: %w", err)
		}
		// A next attempt only means something while the row is waiting.
		if d.State != models.NotificationDeliveryPending {
			next = sql.NullString{}
		}
		for _, c := range []struct {
			raw sql.NullString
			dst **time.Time
		}{{next, &d.NextAttemptAt}, {created, &d.CreatedAt}, {updated, &d.UpdatedAt}, {delivered, &d.DeliveredAt}} {
			t, err := parseFlexibleTime(c.raw)
			if err != nil {
				return nil, fmt.Errorf("notification deliveries list: %w", err)
			}
			*c.dst = t
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
