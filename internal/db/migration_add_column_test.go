package db

import (
	"strings"
	"testing"
)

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

// TestApplyMigrationSkipsASecondPlainAddColumn is the applyMigration path the
// pre-migration re-apply hits. OpenMemory has already migrated, so the
// statements use a scratch table and versions that are not in
// schema_migrations. The version insert then cannot be what makes the second
// add succeed or fail: a repeated nullable TEXT column is skipped and the
// migration commits, and a different type still fails with the duplicate
// column error before that insert.
func TestApplyMigrationSkipsASecondPlainAddColumn(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	mustExec(t, database, `CREATE TABLE add_column_probe (id INTEGER)`)
	mustExec(t, database, `ALTER TABLE add_column_probe ADD COLUMN label TEXT`)

	const again = `-- +migrate Up
ALTER TABLE add_column_probe ADD COLUMN label TEXT;
`
	if err := applyMigration(database, 9101, "9101_add_label_again.sql", again); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('add_column_probe') WHERE name = 'label'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("label columns = %d, want 1", n)
	}
	var applied int
	if err := database.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 9101`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Fatalf("schema_migrations rows for 9101 = %d, want 1", applied)
	}

	const wrongType = `-- +migrate Up
ALTER TABLE add_column_probe ADD COLUMN label INTEGER;
`
	err = applyMigration(database, 9102, "9102_add_label_integer.sql", wrongType)
	if err == nil || !strings.Contains(err.Error(), "duplicate column name") {
		t.Fatalf("different type error = %v, want duplicate column name", err)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 9102`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 0 {
		t.Fatalf("failed migration recorded version 9102 (count=%d)", applied)
	}
	var colType string
	if err := database.QueryRow(`SELECT type FROM pragma_table_info('add_column_probe') WHERE name = 'label'`).Scan(&colType); err != nil {
		t.Fatal(err)
	}
	if colType != "TEXT" {
		t.Fatalf("label type = %s, want TEXT", colType)
	}
}
