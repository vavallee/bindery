package db

import (
	"context"
	"database/sql"
	"fmt"
)

// SeriesFillPositions contains a fileless book's positions and aliases.
type SeriesFillPositions struct {
	Positions []string
	Aliases   []string
}

// ListFilelessSeriesPositions reads positions and aliases for series fill.
// A partly imported book can still be Wanted, so check both files and paths.
func (r *SeriesRepo) ListFilelessSeriesPositions(ctx context.Context, seriesID int64) (map[int64]SeriesFillPositions, error) {
	rows, err := r.db.QueryContext(ctx, `
		WITH fileless AS (
			SELECT b.id, b.foreign_id
			FROM series_books sb
			JOIN books b ON b.id = sb.book_id
			WHERE sb.series_id = ?
			  AND COALESCE(b.file_path, '') = ''
			  AND COALESCE(b.ebook_file_path, '') = ''
			  AND COALESCE(b.audiobook_file_path, '') = ''
			  AND NOT EXISTS (SELECT 1 FROM book_files bf WHERE bf.book_id = b.id)
		)
		SELECT f.id, COALESCE(sb.position_in_series, ''), NULL
		FROM fileless f
		JOIN series_books sb ON sb.book_id = f.id
		UNION ALL
		SELECT f.id, '', bi.foreign_id
		FROM fileless f
		JOIN book_identifiers bi ON bi.book_id = f.id AND bi.foreign_id <> f.foreign_id`, seriesID)
	if err != nil {
		return nil, fmt.Errorf("list fileless book positions in series %d: %w", seriesID, err)
	}
	defer rows.Close()

	positions := make(map[int64]SeriesFillPositions)
	for rows.Next() {
		var bookID int64
		var position string
		var alias sql.NullString
		if err := rows.Scan(&bookID, &position, &alias); err != nil {
			return nil, fmt.Errorf("scan fileless book position: %w", err)
		}
		entry := positions[bookID]
		if alias.Valid {
			entry.Aliases = append(entry.Aliases, alias.String)
		} else {
			entry.Positions = append(entry.Positions, position)
		}
		positions[bookID] = entry
	}
	return positions, rows.Err()
}
