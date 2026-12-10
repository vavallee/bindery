package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ImportItemProgressRepo stores which items of a library import have been
// dealt with since the last completed run (#4264).
type ImportItemProgressRepo struct {
	db *sql.DB
}

func NewImportItemProgressRepo(db *sql.DB) *ImportItemProgressRepo {
	return &ImportItemProgressRepo{db: db}
}

// InputHash returns the hash recorded for an item, or "" when there is none.
func (r *ImportItemProgressRepo) InputHash(ctx context.Context, sourceID, libraryID, itemID string) (string, error) {
	var hash string
	err := r.db.QueryRowContext(ctx, `
		SELECT input_hash FROM import_item_progress
		WHERE source_id = ? AND library_id = ? AND item_id = ?`,
		sourceID, libraryID, itemID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get import item progress: %w", err)
	}
	return hash, nil
}

// Record marks an item as dealt with.
func (r *ImportItemProgressRepo) Record(ctx context.Context, sourceID, libraryID, itemID, inputHash string) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO import_item_progress (source_id, library_id, item_id, input_hash)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(source_id, library_id, item_id) DO UPDATE SET input_hash = excluded.input_hash`,
		sourceID, libraryID, itemID, inputHash)
	if err != nil {
		return fmt.Errorf("record import item progress: %w", err)
	}
	return nil
}

// Clear forgets every item of one library.
func (r *ImportItemProgressRepo) Clear(ctx context.Context, sourceID, libraryID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM import_item_progress WHERE source_id = ? AND library_id = ?`, sourceID, libraryID)
	if err != nil {
		return fmt.Errorf("clear import item progress: %w", err)
	}
	return nil
}
