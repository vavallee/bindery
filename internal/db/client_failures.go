package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
// of this media type for a release other than excludeGUID after since: the
// evidence that the client is working.
func (r *DownloadRepo) ClientCompletedElsewhere(ctx context.Context, clientID int64, excludeGUID, mediaType string, since time.Time) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM downloads WHERE download_client_id = ? AND guid != ?
			AND COALESCE(media_type, '') = ? AND completed_at > ?`,
		clientID, excludeGUID, mediaType, since.UTC()).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("client completed elsewhere: %w", err)
	}
	return n > 0, nil
}

// LastClientBlock is the time of the newest downloadFailed event of the book
// and media type whose data has key set to value, zero if there is none.
func (r *HistoryRepo) LastClientBlock(ctx context.Context, bookID int64, mediaType, key, value string) (time.Time, error) {
	var at time.Time
	err := r.db.QueryRowContext(ctx, `SELECT created_at FROM history
		WHERE event_type = ? AND book_id = ?
		AND json_extract(data, '$.' || ?) = ?
		AND COALESCE(json_extract(data, '$.mediaType'), '') = ?
		ORDER BY created_at DESC LIMIT 1`,
		models.HistoryEventDownloadFailed, bookID, key, value, mediaType).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("last client block: %w", err)
	}
	return at, nil
}

// BookImportedSince reports whether a download of the book and media type was
// imported after since.
func (r *DownloadRepo) BookImportedSince(ctx context.Context, bookID int64, mediaType string, since time.Time) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM downloads WHERE book_id = ? AND COALESCE(media_type, '') = ? AND imported_at > ?`,
		bookID, mediaType, since.UTC()).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("book imported since: %w", err)
	}
	return n > 0, nil
}
