package db

import (
	"context"
	"fmt"
)

// ForgetCandidate is one tracked book_files row with the book fields the
// bulk "forget missing files" action shows and records.
type ForgetCandidate struct {
	FileID      int64
	BookID      int64
	Title       string
	Format      string
	Path        string
	OwnerUserID int64
}

// ListForgetCandidates returns every book_files row of the given formats,
// optionally narrowed to one author, scoped to the caller's own books.
//
// formats holds "ebook", "audiobook" or both. scopeUserID is the value of
// auth.ListScopeUserID: 0 sees every book, any other value sees that user's
// books plus unowned ones, the same rule as the library list queries.
// authorID 0 means the whole library.
//
// It only reads. Whether a row's file is gone is the caller's call, because
// that needs the library root health check the database layer cannot make.
func (r *BookFileRepo) ListForgetCandidates(ctx context.Context, formats []string, authorID, scopeUserID int64) ([]ForgetCandidate, error) {
	if len(formats) == 0 {
		return nil, nil
	}
	where := "WHERE bf.format IN ("
	args := make([]any, 0, len(formats)+2)
	for i, f := range formats {
		if i > 0 {
			where += ","
		}
		where += "?"
		args = append(args, f)
	}
	where += ")"
	if authorID != 0 {
		where += " AND b.author_id = ?"
		args = append(args, authorID)
	}
	where, args = QueryScopeForIncludingNull("b.owner_user_id", where, scopeUserID, args...)

	rows, err := r.db.QueryContext(ctx,
		`SELECT bf.id, bf.book_id, b.title, bf.format, bf.path, COALESCE(b.owner_user_id, 0)
		 FROM book_files bf JOIN books b ON b.id = bf.book_id `+where+` ORDER BY bf.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("forget candidates: %w", err)
	}
	defer rows.Close()
	var out []ForgetCandidate
	for rows.Next() {
		var c ForgetCandidate
		if err := rows.Scan(&c.FileID, &c.BookID, &c.Title, &c.Format, &c.Path, &c.OwnerUserID); err != nil {
			return nil, fmt.Errorf("forget candidates scan: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListForgetCandidates is BookFileRepo.ListForgetCandidates through the book
// repo the API handlers already hold.
func (r *BookRepo) ListForgetCandidates(ctx context.Context, formats []string, authorID, scopeUserID int64) ([]ForgetCandidate, error) {
	return r.files.ListForgetCandidates(ctx, formats, authorID, scopeUserID)
}
