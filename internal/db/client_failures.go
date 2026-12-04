package db

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// The queries behind releasefail.AssessClient (#4272).

// ClientFailureRun is ReleaseFailureRun for usenet: the downloadFailed events
// of class for the release since it last imported, at least minGap apart.
// Grabs do not end the run, because every usenet attempt has a grab of its own
// and one that was recorded without being counted says nothing either way.
func (r *HistoryRepo) ClientFailureRun(ctx context.Context, guid, title string, bookID *int64, since time.Time,
	class string, minGap time.Duration) (run FailureRun, err error) {
	rows, err := r.db.QueryContext(ctx, `SELECT event_type, created_at FROM history
		WHERE created_at > ? AND (
			(event_type = ? AND json_extract(data, '$.guid') = ? AND json_extract(data, '$.class') = ?)
			OR (event_type = ? AND (json_extract(data, '$.guid') = ?
				OR (COALESCE(json_extract(data, '$.guid'), '') = '' AND source_title = ? AND ? != '' AND book_id IS ?)))
		) ORDER BY created_at ASC, id ASC`,
		since, models.HistoryEventDownloadFailed, guid, class,
		models.HistoryEventBookImported, guid, title, title, bookID)
	if err != nil {
		return FailureRun{}, fmt.Errorf("client failure run: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var typ string
		var at time.Time
		if err := rows.Scan(&typ, &at); err != nil {
			return FailureRun{}, fmt.Errorf("client failure run: %w", err)
		}
		if typ == models.HistoryEventBookImported {
			run = FailureRun{}
			continue
		}
		if run.Last.IsZero() || at.Sub(run.Last) >= minGap {
			if run.Count == 0 {
				run.First = at
			}
			run.Count++
			run.Last = at
		}
	}
	if err := rows.Err(); err != nil {
		return FailureRun{}, fmt.Errorf("client failure run: %w", err)
	}
	return run, nil
}

// ClientFailuresElsewhere is IndexerFailuresElsewhere for a download client
// ("clientId" on the event).
func (r *HistoryRepo) ClientFailuresElsewhere(ctx context.Context, clientID int64, excludeGUID string, classes []string, since time.Time) (int, error) {
	classJSON, err := json.Marshal(classes)
	if err != nil {
		return 0, fmt.Errorf("client failures elsewhere: %w", err)
	}
	var n int
	err = r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM history
		WHERE event_type = ? AND created_at > ?
		AND CAST(json_extract(data, '$.clientId') AS TEXT) = ?
		AND COALESCE(json_extract(data, '$.guid'), '') != ?
		AND json_extract(data, '$.class') IN (SELECT value FROM json_each(?))`,
		models.HistoryEventDownloadFailed, since, fmt.Sprint(clientID), excludeGUID, string(classJSON)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("client failures elsewhere: %w", err)
	}
	return n, nil
}

// ClientCompletedElsewhere reports whether the download client finished a job
// for a release other than excludeGUID after since: the evidence that the
// client is working.
func (r *DownloadRepo) ClientCompletedElsewhere(ctx context.Context, clientID int64, excludeGUID string, since time.Time) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM downloads WHERE download_client_id = ? AND guid != ? AND completed_at > ?`,
		clientID, excludeGUID, since.UTC()).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("client completed elsewhere: %w", err)
	}
	return n > 0, nil
}
