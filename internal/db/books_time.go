package db

import (
	"database/sql"
	"fmt"
	"log/slog"
	"time"
)

// timeArg formats a *time.Time argument for SQLite as RFC3339Nano (in UTC).
// The modernc.org/sqlite driver round-trips that shape cleanly back into
// time.Time on Scan. Passing the raw *time.Time would make database/sql
// fall through to time.Time.String(), which produces
// `2006-01-02 15:04:05 +0000 UTC`; that shape fails to Scan back, which is
// the root cause of #914 (book list 500s after Calibre imports).
//
// Nil and zero values are returned as nil so the column is stored as NULL.
func timeArg(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// timeValueArg is the non-pointer sibling of timeArg, used for columns that
// are always populated (created_at, updated_at).
func timeValueArg(t time.Time) any {
	return timeValueText(t)
}

// timeValueText is timeValueArg's string form, for callers that must record
// the exact text they stored.
func timeValueText(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// timeParseLayouts is the ordered set of layouts parseFlexibleTime walks
// when decoding a time string from SQLite. The list covers every shape
// Bindery has historically written into time columns plus the formats
// Calibre's own metadata.db has shipped over the years:
//
//   - RFC3339Nano / RFC3339: the canonical shape (what timeArg now writes).
//   - Go's default time.String() output, with and without sub-second
//     precision: written by older Bindery versions that handed a raw
//     time.Time to ExecContext, which is the #914 corruption.
//   - Calibre's pubdate shape with a `+00:00` offset and no `T` separator.
//   - SQLite's CURRENT_TIMESTAMP shape (no zone).
var timeParseLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999 -0700 MST",
	"2006-01-02 15:04:05 -0700 MST",
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05-07:00",
	"2006-01-02 15:04:05+00:00",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

// parseFlexibleTime parses a time string scanned out of SQLite, tolerating
// every layout Bindery or Calibre has ever written into a time column.
// Returns (nil, nil) for the empty / NULL case and a UTC-normalised
// *time.Time on a successful parse.
//
// The fallback shields the Books page (#914) from rows whose release_date
// or last_metadata_refresh_at were written by an older Bindery build that
// stored `2006-01-02 15:04:05 +0000 UTC` (Go's default time.String shape),
// which the modernc.org/sqlite driver refuses to Scan back into time.Time.
func parseFlexibleTime(s sql.NullString) (*time.Time, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	for _, layout := range timeParseLayouts {
		if t, err := time.Parse(layout, s.String); err == nil {
			u := t.UTC()
			return &u, nil
		}
	}
	return nil, fmt.Errorf("cannot parse time %q", s.String)
}

// parseFlexibleTimeValue is the non-pointer flavour, used for columns
// that are always populated (created_at, updated_at). A failed parse or
// a NULL row produces the zero time.Time rather than an error so a single
// corrupt row does not kill the entire list query.
func parseFlexibleTimeValue(s sql.NullString, columnHint string) time.Time {
	t, err := parseFlexibleTime(s)
	if err != nil {
		slog.Warn("unparseable time value, substituting zero", "column", columnHint, "value", s.String, "error", err)
		return time.Time{}
	}
	if t == nil {
		return time.Time{}
	}
	return *t
}
