package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
)

// Evidence that file n+1 of a positional history already ran, by what it
// leaves behind. Each query takes the entry's object and returns non zero when
// it did.
const (
	objectExists = "SELECT COUNT(*) FROM sqlite_master WHERE name = ?"
	// installUsed is for a file n+1 that leaves nothing to look for. A release
	// that has booted wrote its session secret, and a first boot that stopped
	// during migrations never got that far. An upgrade by this runner that
	// stopped at n on a booted install looks the same, so it only counts on a
	// history this runner has not taken over (see markHistoryTakenOver).
	installUsed = `SELECT NOT EXISTS (SELECT 1 FROM pragma_user_version WHERE user_version > 0)
		AND (EXISTS (SELECT 1 FROM users) OR EXISTS (SELECT 1 FROM settings WHERE key = ?))`
	sessionKey = "auth.session_secret"

	// markHistoryTakenOver records, in the database header, that this runner has
	// started applying files. From then on a history of 1..n means file n+1 has
	// not run, whatever else the database holds.
	markHistoryTakenOver = "PRAGMA user_version = 1"
)

// positionalTails maps the highest version a positional runner recorded to the
// check that file n+1 ran. Those releases numbered migrations by position over
// a set with one number missing, so position n was file n+1: v0.14.0 had a file
// 10 (010_calibre_sync) but no 14, and the releases from v0.16.0 on had no file
// 10. (v0.15.x, at 17, had no gap, but its file 10 held what is now file 18.)
// The n here are every release's last position from v0.14.0 on, and 23, where
// the old pre-flight before 025 stopped a library with no users. Without this,
// file n+1 runs again: some cannot (#4355), and the rest rewrite data the
// operator has changed since.
var positionalTails = map[int]struct{ query, object string }{
	16: {objectExists, "idx_downloads_torrent_id"},                                                                  // v0.14.0
	17: {installUsed, sessionKey},                                                                                   // v0.15.x to v0.17.0
	19: {installUsed, sessionKey},                                                                                   // v0.18.0, v0.18.1, v1.2.1
	20: {objectExists, "pending_releases"},                                                                          // v0.18.2, v0.18.3
	21: {"SELECT COUNT(*) FROM pragma_table_info('series') WHERE name = ?", "monitored"},                            // v0.19.0, v0.19.1
	22: {"SELECT COUNT(*) FROM pragma_table_info('metadata_profiles') WHERE name = ?", "unknown_language_behavior"}, // v0.19.2 to v0.22.0
	23: {objectExists, "idx_users_oidc"},                                                                            // stopped there by an old 025 pre-flight
	24: {objectExists, "idx_root_folders_owner"},                                                                    // v1.0.0 to v1.1.7
	27: {objectExists, "idx_book_files_book_id"},                                                                    // v1.2.0, v1.2.2 to v1.2.7
	// 034 only widens a CHECK constraint.
	33: {"SELECT COUNT(*) FROM sqlite_master WHERE name = ? AND sql LIKE '%''resolving''%'", "abs_metadata_conflicts"}, // v1.3.x
	34: {objectExists, "idx_series_hardcover_links_hardcover_series_id"},                                               // v1.4.0 to v1.8.1
	37: {installUsed, sessionKey},                                                                                      // v1.9.0
	38: {installUsed, sessionKey},                                                                                      // v1.9.1 to v1.11.2
	39: {"SELECT COUNT(*) FROM pragma_table_info('download_clients') WHERE name = ?", "path_remap"},                    // v1.12.x
}

// recordPositionalTail records file n+1 as applied on a database whose history
// a positional runner wrote as 1..n. Those numbers all look like filename
// numbers, so reconcileMigrationVersions cannot tell them apart and the apply
// loop would run file n+1 again.
//
// The check is what makes this safe: a current build interrupted during a first
// boot or an upgrade also records 1..n, but file n+1 has not run there.
// recorded must be ascending.
func recordPositionalTail(database *sql.DB, recorded []int) error {
	n := len(recorded)
	tail, ok := positionalTails[n]
	// Versions are unique and positive, so n of them ending at n are 1..n.
	if !ok || recorded[0] != 1 || recorded[n-1] != n {
		return nil
	}
	// Boot has no request to inherit a context from.
	ctx := context.Background()
	var found int
	if err := database.QueryRowContext(ctx, tail.query, tail.object).Scan(&found); err != nil {
		return fmt.Errorf("check whether migration %d ran: %w", n+1, err)
	}
	if found == 0 {
		return nil
	}
	// One transaction with the mark: apart, a stop in between would leave
	// 1..n+1 unmarked, and n+2 could be taken as run too.
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record positional migration %d: %w", n+1, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", n+1); err != nil {
		return fmt.Errorf("record positional migration %d: %w", n+1, err)
	}
	if _, err := tx.ExecContext(ctx, markHistoryTakenOver); err != nil {
		return fmt.Errorf("record positional migration %d: %w", n+1, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record positional migration %d: %w", n+1, err)
	}
	slog.Info("recorded a migration that an old release applied under another number", "version", n+1)
	return nil
}

// takeOverHistory is the last step before the apply loop: it makes the repair
// the loop depends on, then marks the history so a run that stops part way is
// never read as a positional one.
func takeOverHistory(database *sql.DB) error {
	if err := ensureDualFormatColumns(database); err != nil {
		return err
	}
	// Write the mark once. An up to date database must not need a write here.
	ctx := context.Background()
	var mark int
	if err := database.QueryRowContext(ctx, "PRAGMA user_version").Scan(&mark); err != nil {
		return fmt.Errorf("read migration history mark: %w", err)
	}
	if mark != 0 {
		return nil
	}
	if _, err := database.ExecContext(ctx, markHistoryTakenOver); err != nil {
		return fmt.Errorf("mark migration history: %w", err)
	}
	return nil
}

// ensureDualFormatColumns runs migration 012 on a database that recorded it but
// never had it: a v0.9.x database upgraded straight to v0.16.0 or later counted
// it among the eleven positions already applied, and migration 026 then fails
// for want of the columns.
func ensureDualFormatColumns(database *sql.DB) error {
	// Boot has no request to inherit a context from.
	ctx := context.Background()
	var skipped bool
	if err := database.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = 12)
		AND NOT EXISTS (SELECT 1 FROM pragma_table_info('books') WHERE name = 'ebook_file_path')`).Scan(&skipped); err != nil {
		return fmt.Errorf("look for books.ebook_file_path: %w", err)
	}
	if !skipped {
		return nil
	}
	content, err := migrationsFS.ReadFile("migrations/012_dual_format.sql")
	if err != nil {
		return fmt.Errorf("read migration 012: %w", err)
	}
	statements, _ := parseMigration(string(content))
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("repair migration 012: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("repair migration 012: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("repair migration 012: %w", err)
	}
	slog.Warn("added the per format file path columns an old upgrade skipped")
	return nil
}
