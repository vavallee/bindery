package db

import (
	"context"
	"fmt"
	"strings"
)

// ResolvedAuthorForeignIDs returns the authors a user picked in the review
// queue for this ABS author name in one library. Rows the user resolved and
// that were later dismissed do not count.
func (r *ABSReviewItemRepo) ResolvedAuthorForeignIDs(ctx context.Context, sourceID, libraryID, primaryAuthor string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT primary_author, resolved_author_foreign_id
		FROM abs_review_queue
		WHERE source_id = ? AND library_id = ?
		  AND resolved_author_foreign_id != '' AND status != 'dismissed'`,
		strings.TrimSpace(sourceID), strings.TrimSpace(libraryID))
	if err != nil {
		return nil, fmt.Errorf("list resolved abs review authors: %w", err)
	}
	defer rows.Close()

	primaryAuthor = strings.TrimSpace(primaryAuthor)
	var out []string
	for rows.Next() {
		var name, foreignID string
		if err := rows.Scan(&name, &foreignID); err != nil {
			return nil, fmt.Errorf("scan resolved abs review author: %w", err)
		}
		// Compared here and not in SQL: SQLite folds only ASCII case.
		if strings.EqualFold(strings.TrimSpace(name), primaryAuthor) {
			out = append(out, foreignID)
		}
	}
	return out, rows.Err()
}
