package db

import (
	"context"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
)

// FindByAuthorAndDedupKey locates a book under authorID whose stored canonical
// dedup_key equals the key computed for `title` by indexer.CanonicalDedupKey.
// It is the unscoped form of FindByAuthorAndDedupKeyVisibleTo, which the add
// and list-sync paths call (#940): because every writer computes the key with
// the same function and the key is persisted at create time, a book added
// from one source binds to the existing row from another regardless of order,
// subtitle, case, bracketed qualifier, or umlaut form.
//
// An empty computed key (blank/whitespace title) never matches: the early
// return avoids a query that would otherwise collapse every untitled row under
// an author into one. A row whose stored dedup_key is still NULL/empty
// (pre-backfill) likewise cannot match a non-empty computed key, so it is never
// falsely merged.
//
// When several rows qualify, an exact-key match is returned in preference to a
// subtitle-divergent one; see dedupCandidates.
func (r *BookRepo) FindByAuthorAndDedupKey(ctx context.Context, authorID int64, title string) (*models.Book, error) {
	return r.FindByAuthorAndDedupKeyVisibleTo(ctx, authorID, title, 0)
}

// FindByAuthorAndDedupKeyVisibleTo is FindByAuthorAndDedupKey restricted to the
// books userID can see: owned by that user or with a NULL owner, via
// QueryScopeForIncludingNull. userID 0 is unscoped and behaves exactly like
// FindByAuthorAndDedupKey.
//
// Scoping by author alone is not enough for a caller that is about to create a
// row on one user's behalf: an author can legitimately be shared (NULL owner),
// and the books hanging off it are not. The Hardcover list syncer uses this so
// one user's library row cannot silently cancel another user's import (#2766).
// It matches GetByForeignIDVisibleTo rather than the stricter
// GetByForeignIDForUser because an unowned book is in everybody's library list,
// so deduping against it is right for every caller.
func (r *BookRepo) FindByAuthorAndDedupKeyVisibleTo(ctx context.Context, authorID int64, title string, userID int64) (*models.Book, error) {
	books, err := r.dedupCandidates(ctx, authorID, title, userID)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, nil
	}
	return &books[0], nil
}

// FindAllByAuthorAndDedupKeyVisibleTo is FindByAuthorAndDedupKeyVisibleTo
// returning every candidate, for a caller that wants to pick among them (the
// hand-made add accepts only an exact key match, #3840).
func (r *BookRepo) FindAllByAuthorAndDedupKeyVisibleTo(ctx context.Context, authorID int64, title string, userID int64) ([]models.Book, error) {
	return r.dedupCandidates(ctx, authorID, title, userID)
}

// FindAllByAuthorAndDedupKey returns every book under authorID that describes
// the same work as `title`. The ABS importer uses it to detect the *ambiguous*
// case (more than one local row qualifies) and route to review instead of
// guessing which row to bind.
func (r *BookRepo) FindAllByAuthorAndDedupKey(ctx context.Context, authorID int64, title string) ([]models.Book, error) {
	return r.dedupCandidates(ctx, authorID, title, 0)
}

// dedupCandidates is the shared two-tier work-identity lookup behind both
// FindByAuthorAndDedupKey and FindAllByAuthorAndDedupKey (#2042).
//
// The stored dedup_key is lossless — it never truncates a subtitle — so an
// equality probe alone would miss the very real case where one source spells
// out a subtitle the other drops ("Mistborn: The Final Empire" from Calibre vs
// "Mistborn" from an audiobook shelf). Candidates are therefore gathered on
// three index-friendly predicates against books(author_id, dedup_key):
//
//  1. dedup_key = <canonical key>   — the same work, spelled the same way;
//  2. dedup_key = <main-title key>  — the stored row dropped the subtitle;
//  3. dedup_key in [main+" ", main+"!") — the stored row carries a subtitle
//     this title omits. The bound is a prefix range rather than a LIKE so
//     SQLite uses the index; '!' is the byte after ' ', and keys are
//     space-normalized, so the range is exactly "main followed by more words".
//
// Predicates 2 and 3 are deliberately over-inclusive — "The Eye of the World"
// prefix-matches "The Eye of the World War". Every candidate is therefore
// re-adjudicated in Go by indexer.CompareTitles against the stored title, and
// anything it calls TitlesDifferent is dropped. That is what stops the old
// truncating key from merging "Star Wars: A New Hope" onto "Star Wars: The
// Empire Strikes Back".
//
// Exact (TitlesSame) matches shadow TitlesNeedCorroboration ones: if any row is
// an unambiguous match, the weaker candidates are not returned at all. This
// keeps the ABS ambiguity check honest — one exact match plus one
// subtitle-divergent near-miss is not an ambiguous pair.
//
// Callers that reach the TitlesNeedCorroboration tier are choosing to bind on a
// one-sided subtitle. The ABS importer corroborates with series name and
// sequence before accepting (see findBookByNormalizedTitle); callers without a
// corroborating signal (Calibre, the API add-book path) accept it, which
// preserves the pre-#2042 behaviour for that case — it is overwhelmingly one
// work whose publisher subtitle one source omitted.
//
// One one-sided subtitle is never a candidate: the plain title against a
// numbered title of a set (#4500). When the rows gathered here, with the
// title asked about, hold at least two different volume subtitles under the
// main title ("Super Powereds: Year 2" and ": Year 3"), a plain "Super
// Powereds" is not known to be either of them, and a caller that binds on the
// first candidate (the Calibre import retitles the row and gives it the file)
// would put one book's data on another. indexer.VolumeSets makes the call,
// the same rule the catalogue sync uses, so a title with one numbered row
// only, or a subtitle that describes the book, binds as before. With the pair
// refused the caller finds nothing and creates its own row.
//
// userID scopes the candidate set to the books that user can see (owned or
// NULL owner); 0 leaves it unscoped, which is what every caller but the
// Hardcover list syncer passes.
func (r *BookRepo) dedupCandidates(ctx context.Context, authorID int64, title string, userID int64) ([]models.Book, error) {
	key := indexer.CanonicalDedupKey(title)
	if key == "" {
		return nil, nil
	}
	mainKey := indexer.MainTitleKey(title)
	if mainKey == "" {
		mainKey = key
	}
	where, args := QueryScopeForIncludingNull("books.owner_user_id",
		"WHERE author_id = ? AND (books.dedup_key = ? OR books.dedup_key = ?"+
			" OR (books.dedup_key >= ? AND books.dedup_key < ?))",
		userID, authorID, key, mainKey, mainKey+" ", mainKey+"!")
	books, err := r.query(ctx,
		bookCTE+" SELECT "+bookColumns+" FROM books "+bookJoins+" "+where, args)
	if err != nil {
		return nil, err
	}
	// Predicates 2 and 3 return every row under the main title, which is all
	// the evidence there is for a numbered set.
	sets := indexer.NewVolumeSets()
	sets.Add(title)
	for i := range books {
		sets.Add(books[i].Title)
	}
	var exact, corroborate []models.Book
	for i := range books {
		switch indexer.CompareTitles(title, books[i].Title) {
		case indexer.TitlesSame:
			exact = append(exact, books[i])
		case indexer.TitlesNeedCorroboration:
			if sets.Separates(title, books[i].Title) {
				continue
			}
			corroborate = append(corroborate, books[i])
		}
	}
	if len(exact) > 0 {
		return exact, nil
	}
	return corroborate, nil
}
