package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// addColumnAlreadyPresent reports whether stmt is a plain
// "ALTER TABLE ... ADD [COLUMN] name type" whose nullable, default-free
// column is already on the table with the same type.
//
// The pre-migration checks delete schema_migrations from version 147 up and
// apply every later migration again. CREATE TABLE IF NOT EXISTS survives
// that; a bare ADD COLUMN does not, and this SQLite rejects ADD COLUMN IF
// NOT EXISTS. Skipping the add leaves the one column in place. A column of
// a different type, or one that is NOT NULL or has a default, is not
// skipped, so that statement still fails.
func addColumnAlreadyPresent(tx *sql.Tx, stmt string) (bool, error) {
	table, column, colType, plain := addedColumn(stmt)
	if !plain {
		return false, nil
	}
	var gotType string
	var notNull, noDefault int
	// Migrations run at startup, before any request context exists.
	err := tx.QueryRowContext(context.Background(), fmt.Sprintf(
		`SELECT type, "notnull", dflt_value IS NULL FROM pragma_table_info('%s') WHERE name = ?`,
		table,
	), column).Scan(&gotType, &notNull, &noDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if notNull != 0 || noDefault == 0 || !strings.EqualFold(gotType, colType) {
		return false, nil
	}
	return true, nil
}

// addedColumn parses a single-column ADD with nothing after the type.
// plain is false for any other statement, so those still run as written.
func addedColumn(stmt string) (table, column, colType string, plain bool) {
	fields := strings.Fields(stmt)
	if len(fields) < 5 || !strings.EqualFold(fields[0], "ALTER") || !strings.EqualFold(fields[1], "TABLE") {
		return "", "", "", false
	}
	table = strings.Trim(fields[2], `"'`)
	i := 3
	if !strings.EqualFold(fields[i], "ADD") {
		return "", "", "", false
	}
	i++
	if i < len(fields) && strings.EqualFold(fields[i], "COLUMN") {
		i++
	}
	if i+1 >= len(fields) {
		return "", "", "", false
	}
	column = strings.Trim(fields[i], `"'`)
	colType = fields[i+1]
	if len(fields) != i+2 || !plainIdent(table) || !plainIdent(column) || !plainIdent(colType) {
		return "", "", "", false
	}
	return table, column, colType, true
}

func plainIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !unicode.IsLetter(r) && r != '_' && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}
