package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

func (r *BookRepo) GetByID(ctx context.Context, id int64) (*models.Book, error) {
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE books.id = ?", []any{id})
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// GetByIDs loads multiple books in a single query, each with its minimal
// Author projection populated the same way GetByID does (id, foreignId, name,
// sortName — see the scan loop). Returns a map keyed by book id; ids with no
// matching row are simply absent and order is not significant. Used to enrich
// queue/pending/history items with linkable book + author info without an
// N+1 of GetByID.
func (r *BookRepo) GetByIDs(ctx context.Context, ids []int64) (map[int64]*models.Book, error) {
	if len(ids) == 0 {
		return map[int64]*models.Book{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+
		" WHERE books.id IN ("+strings.Join(placeholders, ",")+")", args)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*models.Book, len(books))
	for i := range books {
		out[books[i].ID] = &books[i]
	}
	return out, nil
}

// BookRef is the part of a book a list row links to: its id and title and its
// author's id and name. See BookRepo.RefsByIDs.
type BookRef struct {
	ID         int64
	Title      string
	AuthorID   int64
	AuthorName string
}

// bookRefsChunk is how many ids one RefsByIDs statement names, well under
// SQLite's bound parameter limit.
const bookRefsChunk = 500

// RefsByIDs returns the title and author of each book in ids, keyed by book
// id. It is GetByIDs for a caller that only links to the book: four columns
// instead of the whole row, and none of the file path subqueries bookColumns
// runs per book. The queue endpoint asks for one ref per listed download on
// every 5 second poll, and loading whole books for that was half its cost.
//
// Unscoped like GetByIDs. An id with no row is absent from the map, repeated
// ids are answered once, and a book whose author row is gone keeps its
// author_id with an empty name, which is what GetByIDs yields for it.
func (r *BookRepo) RefsByIDs(ctx context.Context, ids []int64) (map[int64]BookRef, error) {
	out := make(map[int64]BookRef, len(ids))
	for start := 0; start < len(ids); start += bookRefsChunk {
		chunk := ids[start:min(start+bookRefsChunk, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		if err := r.refsChunk(ctx, args, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *BookRepo) refsChunk(ctx context.Context, args []any, out map[int64]BookRef) error {
	//nolint:gosec // G202: the statement is fixed text plus generated ? placeholders; every id is bound via args
	q := "SELECT books.id, books.title, books.author_id, COALESCE(au.name, '') FROM books " + bookJoins +
		" WHERE books.id IN (?" + strings.Repeat(",?", len(args)-1) + ")"
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("book refs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref BookRef
		if err := rows.Scan(&ref.ID, &ref.Title, &ref.AuthorID, &ref.AuthorName); err != nil {
			return fmt.Errorf("scan book ref: %w", err)
		}
		out[ref.ID] = ref
	}
	return rows.Err()
}

// GetByForeignIDs loads the books with the given foreign ids in one query,
// unscoped like GetByForeignID, keyed by foreign id. Blank and repeated ids are
// ignored and ids with no row are absent. It lets a page of requests be checked
// against the library without a lookup per row (#3835).
func (r *BookRepo) GetByForeignIDs(ctx context.Context, foreignIDs []string) (map[string]*models.Book, error) {
	out := make(map[string]*models.Book, len(foreignIDs))
	seen := make(map[string]bool, len(foreignIDs))
	var placeholders []string
	var args []any
	for _, id := range foreignIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	if len(args) == 0 {
		return out, nil
	}
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+
		" WHERE books.foreign_id IN ("+strings.Join(placeholders, ",")+")", args)
	if err != nil {
		return nil, err
	}
	for i := range books {
		out[books[i].ForeignID] = &books[i]
	}
	return out, nil
}

func (r *BookRepo) GetByForeignID(ctx context.Context, foreignID string) (*models.Book, error) {
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE books.foreign_id = ?", []any{foreignID})
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// GetByForeignIDForUser is GetByForeignID constrained to books the given user
// owns. Unlike GetByForeignID (global, used on the add/write path where the
// caller already controls ownership), this is the lookup used to enrich a
// series-diff view with a link to an *existing* library book, so it should not
// surface another user's book into one tenant's series page (#1210).
//
// Scoping is conditional, matching every other ownership-scoped read in this
// package: when userID > 0 (a per-user cookie identity under EnforceTenancy)
// the owner_user_id predicate is applied; when userID is 0 — the admin-
// equivalent modes (auth disabled, local-only, or API-key) — the predicate is
// omitted via QueryScopeFor and behaviour matches the global GetByForeignID.
// It is not an absolute cross-tenant guard; it is exactly as strong as the
// rest of the library reads in those modes.
func (r *BookRepo) GetByForeignIDForUser(ctx context.Context, foreignID string, userID int64) (*models.Book, error) {
	where, args := QueryScopeFor("books.owner_user_id", "WHERE books.foreign_id = ?", userID, foreignID)
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where, args)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// GetByForeignIDVisibleTo is GetByForeignID constrained to books the user can
// see in their library list: owned by userID or with a NULL owner, via
// QueryScopeForIncludingNull (userID 0 is unscoped). It backs the Add Book
// conflict gate (#1227), which has to agree with the list the user is looking
// at: a NULL owned row (anything created by a local only or API key request)
// is in that list, so re-adding it must be a conflict too. GetByForeignIDForUser
// stays deliberately strict for its own callers.
func (r *BookRepo) GetByForeignIDVisibleTo(ctx context.Context, foreignID string, userID int64) (*models.Book, error) {
	where, args := QueryScopeForIncludingNull("books.owner_user_id", "WHERE books.foreign_id = ?", userID, foreignID)
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where, args)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// LibraryIDsByForeignIDsForUser maps each of the given foreign ids that is in
// the user's library to its book id, in one query. It exists so a metadata
// search response can say "this result is already in your library" without a
// lookup per row (#1227). Scoping matches the library list and
// GetByForeignIDVisibleTo: owner equal to userID or NULL when userID > 0,
// global otherwise. Ids with no visible row are simply absent from the map.
func (r *BookRepo) LibraryIDsByForeignIDsForUser(ctx context.Context, foreignIDs []string, userID int64) (map[string]int64, error) {
	out := make(map[string]int64, len(foreignIDs))
	ids := make([]string, 0, len(foreignIDs))
	seen := make(map[string]bool, len(foreignIDs))
	for _, id := range foreignIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(ids))
	inArgs := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		inArgs[i] = id
	}
	where, args := QueryScopeForIncludingNull("books.owner_user_id",
		"WHERE books.foreign_id IN ("+strings.Join(placeholders, ",")+")", userID, inArgs...)
	//nolint:gosec // G202: where is generated ? placeholders plus the fixed QueryScopeForIncludingNull predicate; every foreign id and the user id are bound via args
	rows, err := r.db.QueryContext(ctx, "SELECT books.foreign_id, books.id FROM books "+where, args...)
	if err != nil {
		return nil, fmt.Errorf("library ids by foreign id: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var foreignID string
		var id int64
		if err := rows.Scan(&foreignID, &id); err != nil {
			return nil, fmt.Errorf("scan library id: %w", err)
		}
		out[foreignID] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library ids by foreign id: %w", err)
	}
	return out, nil
}

// GetByCalibreID returns the Bindery book row that currently points at the
// given Calibre book id, or nil if none. The library import flow uses this
// as its primary idempotency key — a second import pass sees the existing
// row and updates in place instead of duplicating.
func (r *BookRepo) GetByCalibreID(ctx context.Context, calibreID int64) (*models.Book, error) {
	books, err := r.query(ctx, bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" WHERE calibre_id = ?", []any{calibreID})
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}
