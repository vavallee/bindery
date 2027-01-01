package db

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
)

// restorePre151Aliases runs migration 151's Down section, which puts
// author_aliases back as 150 left it (name UNIQUE, no owner column), and
// forgets that 151 was applied.
func restorePre151Aliases(t *testing.T, database *sql.DB) {
	t.Helper()
	content, err := migrationsFS.ReadFile("migrations/151_author_aliases_per_owner.sql")
	if err != nil {
		t.Fatal(err)
	}
	s := string(content)
	idx := strings.Index(s, "-- +migrate Down")
	if idx < 0 {
		t.Fatal("migration 151 has no Down section")
	}
	for _, stmt := range splitSQLStatements(s[idx+len("-- +migrate Down"):]) {
		mustExec(t, database, stmt)
	}
	mustExec(t, database, `DELETE FROM schema_migrations WHERE version = ?`,
		migrationVersionForTest(t, "151_author_aliases_per_owner.sql"))
}

// TestMigrate151AliasesKeepRowsAndGainTheirAuthorsOwner: the rebuild must carry
// every alias across with its id, take the owner of the author it points at
// (NULL for a shared author), keep the id high water mark, and then accept the
// same name under another owner while still refusing it twice in one.
func TestMigrate151AliasesKeepRowsAndGainTheirAuthorsOwner(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()

	users := NewUserRepo(database)
	alice, err := users.Create(ctx, "m151-alice", "x")
	if err != nil {
		t.Fatal(err)
	}
	authors := NewAuthorRepo(database)
	owned := seedOwnedAuthor(t, authors, alice.ID, "OL-M151-A", "Owned Author")
	shared := seedOwnedAuthor(t, authors, 0, "OL-M151-S", "Shared Author")

	restorePre151Aliases(t, database)
	mustExec(t, database, `INSERT INTO author_aliases (author_id, name, search_key, source_ol_id) VALUES (?, 'Alias One', 'alias one', 'OL1')`, owned.ID)
	mustExec(t, database, `INSERT INTO author_aliases (author_id, name, search_key) VALUES (?, 'Alias Two', 'alias two')`, shared.ID)
	mustExec(t, database, `INSERT INTO author_aliases (author_id, name) VALUES (?, 'Deleted Later')`, shared.ID)
	mustExec(t, database, `DELETE FROM author_aliases WHERE name = 'Deleted Later'`)

	if err := migrate(database); err != nil {
		t.Fatalf("rerun migration 151: %v", err)
	}

	type row struct {
		id     int64
		name   string
		key    string
		source sql.NullString
		owner  sql.NullInt64
	}
	read := func(name string) row {
		var r row
		if err := database.QueryRow(`SELECT id, name, search_key, source_ol_id, owner_user_id FROM author_aliases WHERE name = ?`, name).
			Scan(&r.id, &r.name, &r.key, &r.source, &r.owner); err != nil {
			t.Fatalf("read %q: %v", name, err)
		}
		return r
	}
	one, two := read("Alias One"), read("Alias Two")
	if one.key != "alias one" || one.source.String != "OL1" {
		t.Errorf("Alias One lost columns: %+v", one)
	}
	if !one.owner.Valid || one.owner.Int64 != alice.ID {
		t.Errorf("Alias One owner = %+v, want %d", one.owner, alice.ID)
	}
	if two.owner.Valid {
		t.Errorf("Alias Two owner = %+v, want NULL for a shared author", two.owner)
	}

	// The counter survives: a deleted row's id is not handed out again.
	mustExec(t, database, `INSERT INTO author_aliases (author_id, name, owner_user_id) VALUES (?, 'Alias Three', ?)`, owned.ID, alice.ID)
	if three := read("Alias Three"); three.id <= two.id+1 {
		t.Errorf("new alias id = %d, want above the deleted row's id %d", three.id, two.id+1)
	}

	// (owner, name) is the key now.
	bob, err := users.Create(ctx, "m151-bob", "x")
	if err != nil {
		t.Fatal(err)
	}
	bobCopy := seedOwnedAuthor(t, authors, bob.ID, "OL-M151-A", "Owned Author")
	if _, err := database.Exec(`INSERT INTO author_aliases (author_id, name, owner_user_id) VALUES (?, 'Alias One', ?)`, bobCopy.ID, bob.ID); err != nil {
		t.Errorf("same name under another owner refused: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO author_aliases (author_id, name, owner_user_id) VALUES (?, 'Alias One', ?)`, owned.ID, alice.ID); err == nil {
		t.Error("same name twice under one owner was accepted")
	}
	if _, err := database.Exec(`INSERT INTO author_aliases (author_id, name) VALUES (?, 'Alias Two')`, shared.ID); err == nil {
		t.Error("same name twice among shared authors was accepted")
	}
}
