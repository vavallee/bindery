package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
)

// positionalTails maps the highest version a positional runner recorded to the
// last schema object that file n+1 creates. Those releases numbered migrations
// by position over a set with one number missing, so position n was file n+1:
// v0.14.0 had a file 10 (010_calibre_sync) but no 14, and the later releases
// here had no file 10. The n here are the ones where file n+1 cannot run a
// second time (#4355).
var positionalTails = map[int]struct{ query, object string }{
	16: {"SELECT COUNT(*) FROM sqlite_master WHERE name = ?", "idx_downloads_torrent_id"},                           // v0.14.0
	21: {"SELECT COUNT(*) FROM pragma_table_info('series') WHERE name = ?", "monitored"},                            // v0.19.0, v0.19.1
	22: {"SELECT COUNT(*) FROM pragma_table_info('metadata_profiles') WHERE name = ?", "unknown_language_behavior"}, // v0.19.2 to v0.22.0
	24: {"SELECT COUNT(*) FROM sqlite_master WHERE name = ?", "idx_root_folders_owner"},                             // v1.0.0 to v1.1.7
	27: {"SELECT COUNT(*) FROM sqlite_master WHERE name = ?", "idx_book_files_book_id"},                             // v1.2.0, v1.2.2 to v1.2.7
	39: {"SELECT COUNT(*) FROM pragma_table_info('download_clients') WHERE name = ?", "path_remap"},                 // v1.12.0 to v1.12.3
}

// recordPositionalTail records file n+1 as applied on a database whose history
// a positional runner wrote as 1..n. Those numbers all look like filename
// numbers, so reconcileMigrationVersions cannot tell them apart and the apply
// loop would run file n+1 again.
//
// The schema check is what makes this safe: a current build interrupted during
// its first boot also records 1..n, but does not yet have file n+1's objects.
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
		return fmt.Errorf("look for %s: %w", tail.object, err)
	}
	if found == 0 {
		return nil
	}
	if _, err := database.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", n+1); err != nil {
		return fmt.Errorf("record positional migration %d: %w", n+1, err)
	}
	slog.Info("recorded a migration that an old release applied under another number", "version", n+1)
	return nil
}
