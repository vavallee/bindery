package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// AuthorAliasRepo owns the author_aliases table plus the cross-table Merge
// operation. Merge needs access to authors + books too, so it takes the
// relevant column updates inline rather than reaching back into AuthorRepo
// and BookRepo (which would drag two repos into the transaction boundary
// for no benefit).
type AuthorAliasRepo struct {
	db *sql.DB
	// listForBackfill replaces ListByAuthor inside BackfillLatinAlternateNames
	// when set. Tests only: it lets a test fail the read while the insert
	// would still succeed.
	listForBackfill func(ctx context.Context, authorID int64) ([]models.AuthorAlias, error)
}

func NewAuthorAliasRepo(db *sql.DB) *AuthorAliasRepo {
	return &AuthorAliasRepo{db: db}
}

// ListByAuthor returns every alias row pointing at the given canonical
// author, newest first.
func (r *AuthorAliasRepo) ListByAuthor(ctx context.Context, authorID int64) ([]models.AuthorAlias, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, author_id, name, COALESCE(source_ol_id, ''), created_at
		FROM author_aliases WHERE author_id = ? ORDER BY created_at DESC, id DESC`, authorID)
	if err != nil {
		return nil, fmt.Errorf("list aliases for author %d: %w", authorID, err)
	}
	defer rows.Close()

	var out []models.AuthorAlias
	for rows.Next() {
		var a models.AuthorAlias
		if err := rows.Scan(&a.ID, &a.AuthorID, &a.Name, &a.SourceOLID, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan alias: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *AuthorAliasRepo) List(ctx context.Context) ([]models.AuthorAlias, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, author_id, name, COALESCE(source_ol_id, ''), created_at
		FROM author_aliases ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list aliases: %w", err)
	}
	defer rows.Close()

	var out []models.AuthorAlias
	for rows.Next() {
		var a models.AuthorAlias
		if err := rows.Scan(&a.ID, &a.AuthorID, &a.Name, &a.SourceOLID, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan alias: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// findAliasesByIdentity returns every alias row whose name is the SAME PERSON
// as name under the author-identity alphabet (textutil.NormalizeAuthorName,
// alphabet 2 in internal/textutil/fold.go), oldest row first.
//
// The comparison happens in Go, on rows the database hands back unfiltered,
// for the reason spelled out on AuthorRepo.GetByDNBSyntheticName (#1647): the
// predicate this replaces was `LOWER(name) = LOWER(?)`, and SQLite's LOWER()
// folds the 26 ASCII letters and nothing else — in LOWER, in COLLATE NOCASE
// and in LIKE alike (sqlite.org/datatype3.html). An alias stored as
// "östergaard" was therefore invisible to a lookup for "Östergaard", and a
// name arriving decomposed (macOS, and several providers) was invisible to the
// composed spelling of itself. That is the identity half of #1660; #2447 fixed
// the search half.
//
// It deliberately does NOT narrow the scan with the search_key column #2447
// added. search_key holds textutil.FoldForSearch, a lossy RECALL key, and
// using it as a blocking key is only sound if identity-equality IMPLIES
// search-key equality. It does not: NormalizeAuthorName strips every combining
// mark, while FoldForSearch is script-aware and keeps the marks that are part
// of the letter, so "ハード"/"ハート", "Толстой"/"Толстои" and the Hebrew and
// Arabic pairs are one identity under two search keys. Filtering on it would
// silently drop true matches — see
// normdrift.TestSearchKeyIsNotAnAuthorIdentityBlockingKey, which owns the
// counterexamples. Nothing else in the schema is a sound blocking key either,
// so this is a table scan; the alias table is small (one row per merged-away
// name) and no hot path reaches it.
func findAliasesByIdentity(ctx context.Context, exec dbExecutor, name string) ([]models.AuthorAlias, error) {
	return findAliasesByIdentityFor(ctx, exec, name, 0)
}

// findAliasesByIdentityFor is findAliasesByIdentity limited to the aliases of
// the account that owns authorID (#4691). Uniqueness of a name is per owner
// since migration 151, so a write for one account's author must not see, or be
// refused by, another account's alias for the same name. An authorID of 0
// reads every owner, which is what a lookup with no account behind it does.
func findAliasesByIdentityFor(ctx context.Context, exec dbExecutor, name string, authorID int64) ([]models.AuthorAlias, error) {
	key := textutil.NormalizeAuthorName(name)
	if key == "" {
		return nil, nil
	}
	query := `
		SELECT id, author_id, name, COALESCE(source_ol_id, ''), created_at
		FROM author_aliases ORDER BY id`
	var args []any
	// With tenancy off there is one library and the owner column says nothing
	// about who may see an alias: a UI created author carries the session user's
	// id and an imported one has none, so scoping by it would let the same name
	// sit on both and make every lookup ambiguous.
	if authorID != 0 && auth.EnforceTenancy() {
		query = `
		SELECT id, author_id, name, COALESCE(source_ol_id, ''), created_at
		FROM author_aliases
		WHERE COALESCE(owner_user_id, 0) = COALESCE((SELECT owner_user_id FROM authors WHERE id = ?), 0)
		ORDER BY id`
		args = append(args, authorID)
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("scan aliases for %q: %w", name, err)
	}
	defer rows.Close()

	var out []models.AuthorAlias
	for rows.Next() {
		var a models.AuthorAlias
		if err := rows.Scan(&a.ID, &a.AuthorID, &a.Name, &a.SourceOLID, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan alias: %w", err)
		}
		if textutil.NormalizeAuthorName(a.Name) == key {
			out = append(out, a)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan aliases for %q: %w", name, err)
	}
	return out, nil
}

// resolveAliasByIdentity picks the single alias row that identifies name, or
// nil when nothing matches OR when the matching rows point at two different
// authors.
//
// Returning nil for an ambiguous match is the deliberate part. The rows are
// evidence that some name identifies one person; when they disagree about
// which person, there is no answer, and picking whichever row the query
// planner returned first would bind a book or an import to an author chosen by
// row order. Create refuses to build that state (see createTx), so it can only
// arrive from rows written before this check existed, or from a Merge that
// carried one in — the warning below is how an operator finds them.
//
// Among rows that DO agree, an exact-spelling match wins over a folded one and
// the oldest row wins otherwise, so repeated lookups are stable.
func resolveAliasByIdentity(ctx context.Context, exec dbExecutor, name string) (*models.AuthorAlias, error) {
	matches, err := findAliasesByIdentity(ctx, exec, name)
	if err != nil || len(matches) == 0 {
		return nil, err
	}
	best := &matches[0]
	for i := range matches {
		if matches[i].AuthorID != best.AuthorID {
			slog.Warn("author alias is ambiguous: the same name identifies two authors, so the lookup is refusing to guess",
				"name", name, "alias", matches[i].Name, "authorID", matches[i].AuthorID,
				"otherAlias", best.Name, "otherAuthorID", best.AuthorID)
			return nil, nil
		}
		if matches[i].Name == name && best.Name != name {
			best = &matches[i]
		}
	}
	out := *best
	return &out, nil
}

// LookupByName returns the canonical author id for the given name, or nil if
// no alias matches. The comparison is trimmed and folded through the
// author-identity alphabet, so the caller doesn't need to normalise before
// calling: case, punctuation, accents and Unicode form are all handled.
// Returns nil when the name matches aliases belonging to two different
// authors (see resolveAliasByIdentity).
func (r *AuthorAliasRepo) LookupByName(ctx context.Context, name string) (*int64, error) {
	alias, err := r.GetByName(ctx, name)
	if err != nil || alias == nil {
		return nil, err
	}
	id := alias.AuthorID
	return &id, nil
}

// GetByName returns the whole alias row for the given name, or nil when no
// alias matches. Same comparison as LookupByName; callers that must weigh an
// alias's provenance before trusting it need source_ol_id, which LookupByName
// throws away.
func (r *AuthorAliasRepo) GetByName(ctx context.Context, name string) (*models.AuthorAlias, error) {
	normalized := strings.TrimSpace(name)
	if normalized == "" {
		return nil, nil
	}
	return resolveAliasByIdentity(ctx, r.db, normalized)
}

// Create inserts an alias row. Idempotent on `name` — a duplicate name for
// the *same* author is a no-op; a duplicate name for a *different* author of
// the same owner returns an error (the caller is trying to point one alias at
// two authors, which would make LookupByName ambiguous). Another owner's alias
// of the same name does not count (#4691): each account's copy of an author
// keeps its own aliases.
func (r *AuthorAliasRepo) Create(ctx context.Context, a *models.AuthorAlias) error {
	return r.createTx(ctx, r.db, a)
}

func (r *AuthorAliasRepo) createTx(ctx context.Context, exec dbExecutor, a *models.AuthorAlias) error {
	now := time.Now().UTC()
	name := strings.TrimSpace(a.Name)
	if name == "" {
		return fmt.Errorf("alias name required")
	}

	// Look first, insert second. The check used to run only AFTER an
	// `INSERT OR IGNORE` was ignored, which meant it only ever fired on a
	// byte-identical name: `name` is UNIQUE under the default BINARY
	// collation, so "Östergaard" and "östergaard" inserted happily as two
	// rows and could point at two different authors, which is precisely the
	// ambiguity the refusal below exists to prevent. Folding the check
	// through the identity alphabet closes that (#1660).
	existing, err := findAliasesByIdentityFor(ctx, exec, name, a.AuthorID)
	if err != nil {
		return fmt.Errorf("create alias %q: %w", name, err)
	}
	if bound, err := bindExistingAlias(a, name, existing); err != nil || bound {
		return err
	}

	result, err := exec.ExecContext(ctx, `
		INSERT OR IGNORE INTO author_aliases (author_id, name, search_key, source_ol_id, created_at, owner_user_id)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, (SELECT owner_user_id FROM authors WHERE id = ?))`,
		a.AuthorID, name, textutil.FoldForSearch(name), a.SourceOLID, now, a.AuthorID)
	if err != nil {
		return fmt.Errorf("create alias %q: %w", name, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check alias insertion %q: %w", name, err)
	}
	if affected > 0 {
		id, err := result.LastInsertId()
		if err != nil {
			return fmt.Errorf("get alias id %q: %w", name, err)
		}
		a.ID = id
		a.Name = name
		a.CreatedAt = now
		return nil
	}
	// Ignored despite the check above: another writer inserted the same name
	// between the two statements. Re-read and apply the same rules.
	existing, err = findAliasesByIdentityFor(ctx, exec, name, a.AuthorID)
	if err != nil {
		return fmt.Errorf("read existing alias %q: %w", name, err)
	}
	if bound, err := bindExistingAlias(a, name, existing); err != nil || bound {
		return err
	}
	return fmt.Errorf("read existing alias %q: insert was ignored but no row matches", name)
}

// ReviewChoiceResult says what SaveReviewChoice did with a name.
type ReviewChoiceResult struct {
	// Saved is true when the name now points at the chosen author as a review
	// choice, or already pointed at it under a provider source.
	Saved bool
	// Replaced lists the aliases the choice took from other authors, as they
	// were before the move.
	Replaced []models.AuthorAlias
	// Conflict is the alias of another author that the choice did not take,
	// because that alias is still honoured for its holder. Nothing was written
	// when it is set, and ConflictAuthorName is the holder's name.
	Conflict           *models.AuthorAlias
	ConflictAuthorName string
}

// SaveReviewChoice records that a person linked name to the author in the
// Audiobookshelf review queue, as an alias with the source
// models.AuthorAliasSourceReview.
//
// The choice takes the name from another author when that author's alias is
// one no importer honours any more (see reviewChoiceKeeps): an earlier review
// choice, or an alias with no source, or the "abs" source, whose name does not
// resemble its holder's. Those are the aliases that sent the item to review in
// the first place, so leaving one in place would drop the choice and ask again
// on the next import (#4463).
//
// It does not take a name another author holds on better grounds: a provider
// source, or a name that still binds to its holder. Reassigning one of those
// would silently break every lookup for the holder, so the result names the
// alias in Conflict and nothing is written. The caller has to tell the person.
func (r *AuthorAliasRepo) SaveReviewChoice(ctx context.Context, authorID int64, name string) (ReviewChoiceResult, error) {
	return saveReviewChoice(ctx, r.db, authorID, name)
}

func saveReviewChoice(ctx context.Context, exec dbExecutor, authorID int64, name string) (ReviewChoiceResult, error) {
	var result ReviewChoiceResult
	name = strings.TrimSpace(name)
	if authorID == 0 || name == "" {
		return result, nil
	}
	existing, err := findAliasesByIdentityFor(ctx, exec, name, authorID)
	if err != nil {
		return result, fmt.Errorf("save review choice %q: %w", name, err)
	}
	holderNames := map[int64]string{}
	for i := range existing {
		alias := existing[i]
		if alias.AuthorID == authorID {
			continue
		}
		holderName, ok := holderNames[alias.AuthorID]
		if !ok {
			err := exec.QueryRowContext(ctx, "SELECT name FROM authors WHERE id = ?", alias.AuthorID).Scan(&holderName)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return result, fmt.Errorf("save review choice %q: read author %d: %w", name, alias.AuthorID, err)
			}
			holderNames[alias.AuthorID] = holderName
		}
		if reviewChoiceKeeps(alias, holderName) {
			result.Conflict = &alias
			result.ConflictAuthorName = holderName
			return result, nil
		}
	}
	for _, alias := range existing {
		if alias.AuthorID == authorID && !reviewChoiceRemarks(alias) {
			// The chosen author's own alias under a provider source. It is
			// honoured already and still needed for lookups by that id.
			continue
		}
		if _, err := exec.ExecContext(ctx,
			"UPDATE author_aliases SET author_id = ?, source_ol_id = ? WHERE id = ?",
			authorID, models.AuthorAliasSourceReview, alias.ID); err != nil {
			return result, fmt.Errorf("move review choice %q: %w", alias.Name, err)
		}
		if alias.AuthorID != authorID {
			result.Replaced = append(result.Replaced, alias)
		}
	}
	// Every row that could be marked was marked above, so on a conflict there
	// is nothing left to update: the row is this author's under a provider id,
	// which stays.
	if _, err := exec.ExecContext(ctx, `
		INSERT INTO author_aliases (author_id, name, search_key, source_ol_id, created_at, owner_user_id)
		VALUES (?, ?, ?, ?, ?, (SELECT owner_user_id FROM authors WHERE id = ?))
		ON CONFLICT(COALESCE(owner_user_id, 0), name) DO NOTHING`,
		authorID, name, textutil.FoldForSearch(name), models.AuthorAliasSourceReview, time.Now().UTC(), authorID); err != nil {
		return result, fmt.Errorf("save review choice %q: %w", name, err)
	}
	result.Saved = true
	return result, nil
}

// reviewChoiceKeeps reports whether another author's alias stands against a
// review choice for the same name. holderName is the name of the author the
// alias points at, empty when that author is gone.
//
// It must keep every alias a reader still honours for the holder, so it is the
// union of their rules: a source other than "abs" (the Audiobookshelf
// importer's trustedAuthorAlias and the Calibre importer's aliasBindsAuthor),
// the stored name rule (trustedAuthorAlias for aliases with no source or the
// "abs" source), and textutil.LatinAliasBinds (aliasBindsAuthor and the search
// path for aliases with no source). An earlier review choice is the one source
// that never stands: the latest choice wins.
func reviewChoiceKeeps(alias models.AuthorAlias, holderName string) bool {
	source := strings.TrimSpace(alias.SourceOLID)
	if source == models.AuthorAliasSourceReview {
		return false
	}
	if source != "" && !strings.EqualFold(source, "abs") {
		return true
	}
	if strings.TrimSpace(holderName) == "" {
		return false
	}
	return textutil.StoredAuthorNameTrusted(alias.Name, holderName) || textutil.LatinAliasBinds(holderName, alias.Name)
}

// reviewChoiceRemarks reports whether an alias the chosen author already holds
// gets the review mark: one with no source, the "abs" source, or the mark
// itself. A provider id stays.
func reviewChoiceRemarks(alias models.AuthorAlias) bool {
	source := strings.TrimSpace(alias.SourceOLID)
	return source == "" || source == models.AuthorAliasSourceReview || strings.EqualFold(source, "abs")
}

// bindExistingAlias decides what an already-present alias means for a Create.
// It reports whether a was bound to one of the existing rows (making the
// Create a no-op), and errors when any of them points at a different author.
//
// The refusal is deliberate and predates this change: reassigning an alias
// outside Merge silently breaks every lookup for its previous owner. What is
// new is that it now fires on a name that merely IDENTIFIES the same person
// rather than only on a byte-identical one.
//
// A same-author row that is spelled differently is NOT a no-op: it falls
// through to the insert. The alias table doubles as the register of spellings
// an indexer might use — the names go out as MatchCriteria.AuthorAliases, and
// release matching (alphabet 1) expands umlauts where identity strips them, so
// "Jorg Muller" earns its own row next to "Jörg Müller". Only an exact repeat
// of a name already on file is idempotent, as before.
func bindExistingAlias(a *models.AuthorAlias, name string, existing []models.AuthorAlias) (bool, error) {
	var same *models.AuthorAlias
	for i := range existing {
		if existing[i].AuthorID != a.AuthorID {
			return false, fmt.Errorf("alias %q already points at author %d (refusing to reassign to %d)",
				name, existing[i].AuthorID, a.AuthorID)
		}
		if existing[i].Name == name && same == nil {
			same = &existing[i]
		}
	}
	if same == nil {
		return false, nil
	}
	a.ID = same.ID
	a.Name = same.Name
	a.CreatedAt = same.CreatedAt
	return true, nil
}

// Delete removes a single alias row by id.
func (r *AuthorAliasRepo) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, "DELETE FROM author_aliases WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete alias %d: %w", id, err)
	}
	return nil
}

// DeleteForAuthor removes a single alias row only when it belongs to authorID.
// The boolean return distinguishes "not found for this author" from database
// errors so API callers can return 404 without a separate ownership check.
func (r *AuthorAliasRepo) DeleteForAuthor(ctx context.Context, authorID, id int64) (bool, error) {
	result, err := r.db.ExecContext(ctx, "DELETE FROM author_aliases WHERE id = ? AND author_id = ?", id, authorID)
	if err != nil {
		return false, fmt.Errorf("delete alias %d for author %d: %w", id, authorID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check alias deletion %d for author %d: %w", id, authorID, err)
	}
	return affected > 0, nil
}

// MergeOptions controls how field-level settings are carried from source to
// target during Merge. `OverwriteDefaults` means "copy source.monitored /
// *_profile_id / root_folder_id onto target only if target's value looks
// unset (nil pointer, or monitored matching the seeded default of true)".
// Set to false to leave target untouched.
type MergeOptions struct {
	OverwriteDefaults bool
}

// MergeResult describes what Merge changed, for logging and UI confirmation.
type MergeResult struct {
	BooksReparented int64
	AliasesMigrated int64
	AliasesCreated  int64
	// AliasesSkipped lists names the merge could not record as an alias on
	// the target because another author already holds that name (alias names
	// are unique across the instance).
	AliasesSkipped []string
	// IdentifiersDropped lists source's provider ids that were not moved to
	// the target because another author in the target's account already
	// holds them (#3555).
	IdentifiersDropped []string
	TargetUpdated      bool
}

// Merge collapses sourceID into targetID:
//   - every book pointing at sourceID is reparented to targetID
//   - every alias pointing at sourceID is repointed at targetID
//   - every author identifier pointing at sourceID is repointed at targetID
//   - source.name (+ source.foreign_id if set) become alias rows on target
//   - target.monitored / *_profile_id / root_folder_id are copied from source
//     only where target's value is a default (per MergeOptions)
//   - sourceID is deleted
//
// Executes in a single transaction: any child-update failure rolls back
// everything. source and target must be different and both must exist.
func (r *AuthorAliasRepo) Merge(ctx context.Context, sourceID, targetID int64, opts MergeOptions) (*MergeResult, error) {
	if sourceID == targetID {
		return nil, fmt.Errorf("merge source and target must differ (both = %d)", sourceID)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin merge tx: %w", err)
	}
	defer func() {
		// Safe to call after Commit — the driver returns ErrTxDone which we
		// ignore. Guards the error paths below.
		_ = tx.Rollback()
	}()

	source, err := loadAuthorForMerge(ctx, tx, sourceID)
	if err != nil {
		return nil, fmt.Errorf("load merge source %d: %w", sourceID, err)
	}
	target, err := loadAuthorForMerge(ctx, tx, targetID)
	if err != nil {
		return nil, fmt.Errorf("load merge target %d: %w", targetID, err)
	}

	result := &MergeResult{}

	// Reparent books. FK has no ON DELETE action that would interfere — the
	// cascade is authors → books, and we're updating books away before the
	// source author row is removed.
	booksRes, err := tx.ExecContext(ctx,
		"UPDATE books SET author_id = ?, updated_at = ? WHERE author_id = ?",
		targetID, timeValueArg(time.Now().UTC()), sourceID)
	if err != nil {
		return nil, fmt.Errorf("reparent books: %w", err)
	}

	// An approved author request points at the author it added. Follow the
	// merge, as foldCollidingAuthors does: left behind, the foreign key would
	// null it when the source row is deleted, and the request would stop
	// showing its books' progress and stop marking those books as asked for
	// by its owner (which keeps a removal request for one of them in front
	// of an admin).
	if _, err := tx.ExecContext(ctx,
		"UPDATE requests SET result_author_id = ? WHERE result_author_id = ?", targetID, sourceID); err != nil {
		return nil, fmt.Errorf("repoint author requests: %w", err)
	}
	if result.BooksReparented, err = booksRes.RowsAffected(); err != nil {
		return nil, fmt.Errorf("count reparented books: %w", err)
	}

	// Migrate existing aliases on source to target, skipping any name target
	// already carries. Because (owner, name) is UNIQUE, a collision with a
	// pre-existing alias on target would 2067 us; and a name target already
	// holds is already represented, so moving it would leave two rows saying
	// the same thing.
	//
	// The skip used to be a `LOWER(existing.name) = LOWER(...)` subquery,
	// which folds ASCII only, so a source alias "östergaard" was migrated on
	// top of target's "Östergaard" and the pair then made every lookup for
	// that name ambiguous. The comparison now runs in Go through the identity
	// alphabet, for the reason given on findAliasesByIdentity (#1660).
	if result.AliasesMigrated, err = migrateAliases(ctx, tx, sourceID, targetID); err != nil {
		return nil, err
	}

	// Drop any source aliases that collided with an existing target alias —
	// their name is already represented and the FK will cascade them when we
	// delete source, but we prefer an explicit cleanup so the author row
	// delete below is pure.
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM author_aliases WHERE author_id = ?", sourceID); err != nil {
		return nil, fmt.Errorf("drop orphan source aliases: %w", err)
	}

	// Record source.name + source.foreign_id as aliases on target, unless
	// they already exist.
	if alias, err := insertMergeAlias(ctx, tx, targetID, source.Name, source.ForeignID); err != nil {
		return nil, fmt.Errorf("record source name alias: %w", err)
	} else if alias {
		result.AliasesCreated++
	} else if name := strings.TrimSpace(source.Name); name != "" {
		// Ignored because the name is already an alias. That is fine when
		// target holds it; when another author does, the pen name is not
		// recorded anywhere, so tell the caller (#3565).
		var holder int64
		scoped := 0
		if auth.EnforceTenancy() {
			scoped = 1
		}
		if err := tx.QueryRowContext(ctx,
			`SELECT author_id FROM author_aliases
			 WHERE name = ?
			   AND (? = 0 OR COALESCE(owner_user_id, 0) = COALESCE((SELECT owner_user_id FROM authors WHERE id = ?), 0))
			 ORDER BY id LIMIT 1`,
			name, scoped, targetID).Scan(&holder); err != nil {
			return nil, fmt.Errorf("check alias holder %q: %w", name, err)
		}
		if holder != targetID {
			result.AliasesSkipped = append(result.AliasesSkipped, name)
		}
	}

	// Propagate monitored/profile fields. Target's seeded defaults
	// (monitored=1, nil profile / root-folder ids) lose to whatever source
	// had, on the theory that the user configured the source intentionally
	// and expects those settings to survive the merge. Disabled by option so
	// the API can flip it off if the UI explicitly says "keep target's
	// settings".
	if opts.OverwriteDefaults {
		updated, err := applyMergeFieldCopy(ctx, tx, source, target)
		if err != nil {
			return nil, err
		}
		result.TargetUpdated = updated
	}

	// Since authors are keyed per owner (#3555) two accounts' rows for one
	// author carry the same provider ids, and an admin can merge across
	// accounts. Each identifier goes through the per owner rule: one target
	// already has, or one another author in target's account holds, is dropped
	// rather than moved, so a merge never leaves two authors in one account
	// holding the same id.
	dropped, err := moveAuthorIdentifiersTx(ctx, tx, sourceID, targetID, time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("migrate author identifiers: %w", err)
	}
	result.IdentifiersDropped = dropped
	if len(dropped) > 0 {
		slog.Info("author merge: dropped identifiers another author in the target's account holds",
			"source_author_id", sourceID, "target_author_id", targetID, "identifiers", dropped)
	}

	// Finally, remove the source author. FK cascade handles any stragglers
	// (books/aliases have already been moved). Tags and other author-scoped
	// rows that use ON DELETE CASCADE vanish automatically — that's the
	// desired outcome since they were source-specific.
	if _, err := tx.ExecContext(ctx, "DELETE FROM authors WHERE id = ?", sourceID); err != nil {
		return nil, fmt.Errorf("delete source author: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit merge: %w", err)
	}
	return result, nil
}

// migrateAliases repoints source's alias rows at target, skipping the ones
// whose name already identifies the same person as an alias target holds.
// Returns the number of rows moved. Skipped rows are left for Merge's
// subsequent blanket delete of source's aliases.
func migrateAliases(ctx context.Context, tx *sql.Tx, sourceID, targetID int64) (int64, error) {
	targetAliases, err := listAliasIdentities(ctx, tx, targetID)
	if err != nil {
		return 0, fmt.Errorf("migrate aliases: %w", err)
	}
	held := make(map[string]struct{}, len(targetAliases))
	for _, alias := range targetAliases {
		held[alias.key] = struct{}{}
	}

	candidates, err := listAliasIdentities(ctx, tx, sourceID)
	if err != nil {
		return 0, fmt.Errorf("migrate aliases: %w", err)
	}

	var migrated int64
	for _, c := range candidates {
		// A key already held by target — or by an earlier row in this same
		// loop, so two source spellings of one name do not both land.
		if _, dup := held[c.key]; dup {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE author_aliases
			 SET author_id = ?, owner_user_id = (SELECT owner_user_id FROM authors WHERE id = ?)
			 WHERE id = ?`, targetID, targetID, c.id); err != nil {
			return 0, fmt.Errorf("migrate aliases: %w", err)
		}
		held[c.key] = struct{}{}
		migrated++
	}
	return migrated, nil
}

// aliasIdentity is an alias row reduced to what the merge needs: its id and
// the identity key its name folds onto.
type aliasIdentity struct {
	id  int64
	key string
}

// listAliasIdentities returns authorID's alias rows, oldest first.
func listAliasIdentities(ctx context.Context, exec dbExecutor, authorID int64) ([]aliasIdentity, error) {
	rows, err := exec.QueryContext(ctx,
		"SELECT id, name FROM author_aliases WHERE author_id = ? ORDER BY id", authorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []aliasIdentity
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out = append(out, aliasIdentity{id: id, key: textutil.NormalizeAuthorName(name)})
	}
	return out, rows.Err()
}

// insertMergeAlias records the source author's name (and optionally its
// foreign OL id) as an alias on target. Returns true if a new row landed.
func insertMergeAlias(ctx context.Context, tx *sql.Tx, targetID int64, name, foreignID string) (bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return false, nil
	}
	now := time.Now().UTC()
	// The index only keeps a name unique within one owner. With tenancy off the
	// whole instance is one scope, so refuse a name held by any owner here.
	anyOwner := ""
	if !auth.EnforceTenancy() {
		anyOwner = " WHERE NOT EXISTS (SELECT 1 FROM author_aliases WHERE name = ?)"
	}
	args := []any{targetID, name, textutil.FoldForSearch(name), foreignID, now, targetID}
	if anyOwner != "" {
		args = append(args, name)
	}
	res, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO author_aliases (author_id, name, search_key, source_ol_id, created_at, owner_user_id)
		SELECT ?, ?, ?, NULLIF(?, ''), ?, (SELECT owner_user_id FROM authors WHERE id = ?)`+anyOwner, args...)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check alias insertion: %w", err)
	}
	return affected > 0, nil
}

// applyMergeFieldCopy carries source.monitored / profile / root_folder onto
// target when target's current value is the seeded default. Returns true
// when any column was actually written.
//
// Each field is UPDATEd individually with a fixed SQL literal (rather than
// a single dynamically-composed UPDATE) to keep the SQL out of gosec's
// concatenation heuristic and to keep the code trivially auditable.
func applyMergeFieldCopy(ctx context.Context, tx *sql.Tx, source, target *mergeAuthor) (bool, error) {
	now := time.Now().UTC()
	var wrote bool

	apply := func(query string, args ...any) error {
		if _, err := tx.ExecContext(ctx, query, append(args, now, target.ID)...); err != nil {
			return fmt.Errorf("copy merge fields onto target: %w", err)
		}
		wrote = true
		return nil
	}

	// Target monitored=true is the seeded default (migration 001); if the
	// user explicitly unmonitored the target, keep it.
	if target.Monitored && !source.Monitored {
		if err := apply("UPDATE authors SET monitored = 0, updated_at = ? WHERE id = ?"); err != nil {
			return false, err
		}
	}
	if target.QualityProfileID == nil && source.QualityProfileID != nil {
		if err := apply("UPDATE authors SET quality_profile_id = ?, updated_at = ? WHERE id = ?", *source.QualityProfileID); err != nil {
			return false, err
		}
	}
	if target.MetadataProfileID == nil && source.MetadataProfileID != nil {
		if err := apply("UPDATE authors SET metadata_profile_id = ?, updated_at = ? WHERE id = ?", *source.MetadataProfileID); err != nil {
			return false, err
		}
	}
	if target.RootFolderID == nil && source.RootFolderID != nil {
		if err := apply("UPDATE authors SET root_folder_id = ?, updated_at = ? WHERE id = ?", *source.RootFolderID); err != nil {
			return false, err
		}
	}
	return wrote, nil
}

// mergeAuthor is the slim row shape Merge needs — just the id + fields it
// might carry across. Avoids coupling this file to AuthorRepo's scanners.
type mergeAuthor struct {
	ID                int64
	Name              string
	ForeignID         string
	Monitored         bool
	QualityProfileID  *int64
	MetadataProfileID *int64
	RootFolderID      *int64
}

func loadAuthorForMerge(ctx context.Context, tx *sql.Tx, id int64) (*mergeAuthor, error) {
	row := tx.QueryRowContext(ctx, `
		SELECT id, foreign_id, name, monitored, quality_profile_id, metadata_profile_id, root_folder_id
		FROM authors WHERE id = ?`, id)
	var a mergeAuthor
	var monitored int
	err := row.Scan(&a.ID, &a.ForeignID, &a.Name, &monitored, &a.QualityProfileID, &a.MetadataProfileID, &a.RootFolderID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("author %d not found", id)
	}
	if err != nil {
		return nil, err
	}
	a.Monitored = monitored == 1
	return &a, nil
}

// resyncAliasOwnersSQL brings author_aliases.owner_user_id back in line with
// the author each alias points at, after a statement that moved authors between
// owners (a user delete that reassigns or rehomes their authors, #4691).
//
// A moving alias whose name the new owner already holds is dropped, the way
// Merge drops a name the target already carries: first against an alias that
// already sits under the new owner, so the receiving account keeps its own, and
// then among the moving ones, keeping the oldest. The last statement copies the
// owner across. "Moving" is an alias whose stored owner differs from its
// author's.
var resyncAliasOwnersSQL = []string{`
	DELETE FROM author_aliases WHERE id IN (
		SELECT al.id
		FROM author_aliases al
		JOIN authors a ON a.id = al.author_id
		WHERE COALESCE(al.owner_user_id, 0) <> COALESCE(a.owner_user_id, 0)
		  AND EXISTS (
			SELECT 1 FROM author_aliases settled
			WHERE settled.name = al.name AND settled.id <> al.id
			  AND COALESCE(settled.owner_user_id, 0) = COALESCE(a.owner_user_id, 0)))`, `
	DELETE FROM author_aliases WHERE id IN (
		SELECT al.id
		FROM author_aliases al
		JOIN authors a ON a.id = al.author_id
		JOIN author_aliases older ON older.name = al.name AND older.id < al.id
		JOIN authors oa ON oa.id = older.author_id
		WHERE COALESCE(al.owner_user_id, 0) <> COALESCE(a.owner_user_id, 0)
		  AND COALESCE(older.owner_user_id, 0) <> COALESCE(oa.owner_user_id, 0)
		  AND COALESCE(a.owner_user_id, 0) = COALESCE(oa.owner_user_id, 0))`, `
	UPDATE author_aliases
	SET owner_user_id = (SELECT a.owner_user_id FROM authors a WHERE a.id = author_aliases.author_id)
	WHERE COALESCE(owner_user_id, 0) <>
	      COALESCE((SELECT a.owner_user_id FROM authors a WHERE a.id = author_aliases.author_id), 0)`,
}
