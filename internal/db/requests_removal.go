package db

import (
	"context"
	"fmt"
	"strings"
)

// Removal requests (migration 147). A removal row is a request of kind
// 'book_removal' whose foreign_id is the foreign id of a book in the library.

// OwnerRequestCreatedBook reports whether this very book row was brought into
// the library by an approved book request of ownerID: the request points at
// the row (result_book_id) and its approval inserted it (created_book). It is
// what "a book they requested" means for a removal that approves itself.
//
// The match is on the row, never on the foreign id. A book that was deleted
// and added again is a new row that no old request points at (the foreign key
// nulls result_book_id on delete), so a stale approval proves nothing about
// the copy an admin added since. A request that only widened the format of a
// book already in the library, or resolved against one, has created_book 0,
// as does every request approved before migration 147. An author request
// never counts: it asked for a catalogue, not for this book.
func (r *RequestRepo) OwnerRequestCreatedBook(ctx context.Context, ownerID, bookID int64) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM requests
		WHERE owner_user_id = ? AND kind = 'book' AND status = 'approved'
		  AND result_book_id = ? AND created_book = 1`, ownerID, bookID).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("owner book request lookup: %w", err)
	}
	return n > 0, nil
}

// OtherRequestersForRemovals returns, for each removal request id given, the
// usernames of the other accounts that asked for the book it names, in name
// order. A removal with no other requester has no entry.
//
// Another account asked for the book when it has a book request for it that
// was not declined (approved, or still waiting, which says the book is wanted
// just the same), or an approved author request for the book's author, whose
// approval brought the author's books in. The removal's own owner is never
// listed. One query for the whole set, never one per row. Admin use and the
// self service check only: the names are other accounts'.
func (r *RequestRepo) OtherRequestersForRemovals(ctx context.Context, removalIDs []int64) (map[int64][]string, error) {
	out := map[int64][]string{}
	if len(removalIDs) == 0 {
		return out, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(removalIDs)), ",")
	args := make([]any, len(removalIDs))
	for i, id := range removalIDs {
		args[i] = id
	}
	// #nosec G202 -- placeholders is a run of "?," built from a count, never input.
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT rem.id, COALESCE(u.username, '')
		FROM requests rem
		JOIN books bk ON bk.foreign_id = rem.foreign_id
		JOIN requests o ON o.owner_user_id <> rem.owner_user_id AND o.status <> 'declined' AND (
		        (o.kind = 'book' AND (o.result_book_id = bk.id OR o.foreign_id = rem.foreign_id))
		     OR (o.kind = 'author' AND o.status = 'approved' AND o.result_author_id = bk.author_id))
		LEFT JOIN users u ON u.id = o.owner_user_id
		WHERE rem.kind = 'book_removal' AND rem.id IN (`+placeholders+`)
		ORDER BY rem.id, 2`, args...)
	if err != nil {
		return nil, fmt.Errorf("removal other requesters: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var username string
		if err := rows.Scan(&id, &username); err != nil {
			return nil, err
		}
		out[id] = append(out[id], username)
	}
	return out, rows.Err()
}
