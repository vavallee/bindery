package db

import "testing"

// TestMigrate150ReapplyLeavesTheColumn is the second pass the pre-migration
// checks make: the database is already migrated, version 150 is forgotten,
// and migrate runs again. The column is already there, so that pass has to
// succeed and leave a single column.
func TestMigrate150ReapplyLeavesTheColumn(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	const file = "150_books_audiobook_edition.sql"
	mustExec(t, database, `DELETE FROM schema_migrations WHERE version = ?`, migrationVersionForTest(t, file))
	if err := migrate(database); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('books') WHERE name = 'audiobook_edition'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("audiobook_edition columns = %d, want 1", n)
	}
}

// TestAddColumnAlreadyPresentSkipsOnlyTheSameNullableColumn locks the
// second-apply rule: the same nullable column is skipped, and a different
// type, a constraint, or a missing column is not.
func TestAddColumnAlreadyPresentSkipsOnlyTheSameNullableColumn(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	mustExec(t, database, `CREATE TABLE add_column_probe (id INTEGER)`)
	mustExec(t, database, `ALTER TABLE add_column_probe ADD COLUMN label TEXT`)
	mustExec(t, database, `ALTER TABLE add_column_probe ADD COLUMN note INTEGER NOT NULL DEFAULT 0`)

	tx, err := database.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })

	cases := []struct {
		stmt string
		skip bool
	}{
		{`ALTER TABLE add_column_probe ADD COLUMN label TEXT`, true},
		{`ALTER TABLE add_column_probe ADD COLUMN note TEXT`, false},
		{`ALTER TABLE add_column_probe ADD COLUMN note INTEGER NOT NULL DEFAULT 0`, false},
		{`ALTER TABLE add_column_probe ADD COLUMN missing TEXT`, false},
		{`UPDATE add_column_probe SET label = label`, false},
	}
	for _, tc := range cases {
		present, err := addColumnAlreadyPresent(tx, tc.stmt)
		if err != nil {
			t.Fatalf("%s: %v", tc.stmt, err)
		}
		if present != tc.skip {
			t.Fatalf("%s: skip = %v, want %v", tc.stmt, present, tc.skip)
		}
	}
}
