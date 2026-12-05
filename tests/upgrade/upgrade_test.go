//go:build upgrade

// Package upgrade checks that a database written by an older release upgrades
// cleanly to the current commit (#4307).
//
// For each release under test it builds that release's own internal/db from the
// git tag and lets it create a database, so the starting schema and
// schema_migrations rows are what that release really wrote, including the
// positional version numbers early releases recorded. It seeds rows, opens the
// file with the current db.Open, and then requires that:
//
//   - the schema is identical to that of a freshly created database,
//   - the same migration versions are recorded,
//   - every seeded row is still there with its old values,
//   - integrity_check and foreign_key_check are clean,
//   - a second open succeeds.
//
// Run it with `make upgrade-test`. It needs the full tag history and network
// access to the Go module proxy for the old releases' dependencies.
package upgrade

import (
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// oldestSupportedRelease is the oldest release whose database must upgrade
// straight to the current commit. The job reads it from here and nowhere else.
//
// v1.13.0 is the first release that records migrations by filename number.
// Earlier ones record positions, which 010_noop.sql makes look like filename
// numbers, so they are never reconciled and one applied migration runs again.
// Where that migration cannot be repeated the database no longer opens
// ("duplicate column name"): databases last opened by v0.14.0, v0.19.0 to
// v0.22.0, v1.0.0 to v1.1.7, v1.2.0, v1.2.2 to v1.2.7 and v1.12.0 to v1.12.3.
// The other releases below v1.13.0 open, which is all that was checked for
// them. Lower this when that is fixed, and keep testdata/seed_base.sql within
// the tables the new floor has.
const oldestSupportedRelease = "v1.13.0"

// recentSeedFrom is the first release that testdata/seed_recent.sql applies to.
// It only moves if that file starts using newer columns.
const recentSeedFrom = "v1.54.0"

// recentLines is how many of the newest minor release lines are tested, each at
// its latest patch, in addition to oldestSupportedRelease.
const recentLines = 2

//go:embed testdata/seed_base.sql
var seedBase string

//go:embed testdata/seed_recent.sql
var seedRecent string

// expectedChanges lists the seeded values a migration or startup backfill is
// meant to rewrite: "table[primary key].column" to the new value as SQLite's
// quote() prints it. A change to any other value, or to a different value than
// the one listed, fails. A new migration that rewrites data on purpose adds its
// line here.
var expectedChanges = map[string]string{
	// Migration 122 turns upgrades off on the profiles that shipped with it on.
	"quality_profiles[1].upgrade_allowed": "0",
	"quality_profiles[2].upgrade_allowed": "0",
	"quality_profiles[3].upgrade_allowed": "0",
}

// droppedColumns lists what a migration removes on purpose, values and all.
var droppedColumns = map[string]bool{
	// Migration 049 removed the unused tags feature.
	"indexers.tags":         true,
	"download_clients.tags": true,
	// Migration 129 dropped the custom_formats table.
	"custom_formats.id":         true,
	"custom_formats.name":       true,
	"custom_formats.conditions": true,
	"custom_formats.created_at": true,
}

// generator is compiled inside the old release's source tree.
const generator = `package main

import (
	"fmt"
	"os"

	"github.com/vavallee/bindery/internal/db"
)

func main() {
	database, err := db.Open(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := database.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`

func TestReleasesUnderTest(t *testing.T) {
	got, err := releasesUnderTest([]string{
		"v0.9.0", oldestSupportedRelease, "v98.9.3", "v99.0.0", "v99.1.0", "v99.1.10", "v99.1.9", "v99.2.0-rc1", "vnext",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "[v99.1.10 v99.0.0 " + oldestSupportedRelease + "]"; fmt.Sprint(got) != want {
		t.Errorf("picked %v, want %s", got, want)
	}
	if got, err := releasesUnderTest([]string{"v99.1.0", "v99.0.0"}); err == nil {
		t.Errorf("picked %v without the oldest supported tag present", got)
	}
}

func TestUpgradeFromReleases(t *testing.T) {
	root := strings.TrimSpace(run(t, ".", "git", "rev-parse", "--show-toplevel"))
	releases, err := releasesUnderTest(strings.Fields(run(t, root, "git", "tag", "--merged", "HEAD", "--list", "v*")))
	if err != nil {
		t.Fatalf("%v (is the checkout shallow? the tags are needed)", err)
	}
	t.Logf("releases under test: %v", releases)

	fresh := open(t, filepath.Join(t.TempDir(), "fresh.db"))
	defer fresh.Close()
	wantSchema := schema(t, fresh)
	wantVersions := column(t, fresh, `SELECT version FROM schema_migrations ORDER BY version`)

	for _, release := range releases {
		t.Run(release.String(), func(t *testing.T) {
			path := createWithRelease(t, root, release.String())
			before := seed(t, path, release)

			upgraded := open(t, path)
			diffMaps(t, "schema", wantSchema, schema(t, upgraded))
			if got := column(t, upgraded, `SELECT version FROM schema_migrations ORDER BY version`); !slices.Equal(got, wantVersions) {
				t.Errorf("schema_migrations versions = %v, want %v", got, wantVersions)
			}
			checkRows(t, upgraded, before)
			if got := column(t, upgraded, `PRAGMA integrity_check`); !slices.Equal(got, []string{"ok"}) {
				t.Errorf("integrity_check: %v", got)
			}
			if got := column(t, upgraded, `SELECT "table" || ' rowid ' || COALESCE(rowid, '?') FROM pragma_foreign_key_check`); len(got) != 0 {
				t.Errorf("foreign_key_check violations: %v", got)
			}
			if err := upgraded.Close(); err != nil {
				t.Fatal(err)
			}
			// The next boot must find nothing left to do.
			again := open(t, path)
			checkRows(t, again, before)
			if err := again.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type version [3]int

func (v version) String() string { return fmt.Sprintf("v%d.%d.%d", v[0], v[1], v[2]) }

func (v version) compare(o version) int { return slices.Compare(v[:], o[:]) }

var releaseTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

func parseVersion(tag string) (version, bool) {
	m := releaseTag.FindStringSubmatch(tag)
	if m == nil {
		return version{}, false
	}
	var v version
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return version{}, false
		}
		v[i] = n
	}
	return v, true
}

// releasesUnderTest picks the oldest supported release plus the latest patch of
// each of the newest recentLines minor lines.
func releasesUnderTest(tags []string) ([]version, error) {
	oldest, ok := parseVersion(oldestSupportedRelease)
	if !ok {
		return nil, fmt.Errorf("oldestSupportedRelease %q is not a release tag", oldestSupportedRelease)
	}
	var all []version
	for _, tag := range tags {
		if v, ok := parseVersion(tag); ok && v.compare(oldest) >= 0 {
			all = append(all, v)
		}
	}
	slices.SortFunc(all, func(a, b version) int { return b.compare(a) })
	if len(all) == 0 || all[len(all)-1] != oldest {
		return nil, fmt.Errorf("tag %s not found", oldest)
	}
	var picked []version
	for _, v := range all {
		if len(picked) == recentLines {
			break
		}
		if n := len(picked); n == 0 || picked[n-1][0] != v[0] || picked[n-1][1] != v[1] {
			picked = append(picked, v)
		}
	}
	if !slices.Contains(picked, oldest) {
		picked = append(picked, oldest)
	}
	if len(picked) != recentLines+1 {
		return nil, fmt.Errorf("found only %v, want %d releases", picked, recentLines+1)
	}
	return picked, nil
}

// createWithRelease builds the tagged release's database package and returns the
// path of a database it created.
func createWithRelease(t *testing.T, root, tag string) string {
	t.Helper()
	src, work := t.TempDir(), t.TempDir()
	archive := filepath.Join(work, "src.tar")
	run(t, root, "git", "archive", "-o", archive, tag, "go.mod", "go.sum", "internal")
	run(t, src, "tar", "-xf", archive)
	mainDir := filepath.Join(src, "cmd", "upgradeseed")
	if err := os.MkdirAll(mainDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "main.go"), []byte(generator), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(work, "bindery.db")
	run(t, src, "go", "run", "./cmd/upgradeseed", path)
	return path
}

func run(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, stderr.String())
	}
	return string(out)
}

func open(t *testing.T, path string) *sql.DB {
	t.Helper()
	database, err := db.Open(path)
	if err != nil {
		t.Fatalf("open with the current code: %v", err)
	}
	return database
}

type table struct {
	columns, key []string
	// rows maps a primary key to the quoted value of every column.
	rows map[string]map[string]string
}

// seed writes the representative rows into the old database and returns a
// snapshot of everything it then holds, the release's own default rows
// included.
func seed(t *testing.T, path string, release version) map[string]table {
	t.Helper()
	// db.Open above registered the "sqlite" driver.
	database, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	scripts := []string{seedBase}
	from, ok := parseVersion(recentSeedFrom)
	if !ok {
		t.Fatalf("recentSeedFrom %q is not a release tag", recentSeedFrom)
	}
	if release.compare(from) >= 0 {
		scripts = append(scripts, seedRecent)
	}
	for _, script := range scripts {
		if _, err := database.Exec(script); err != nil {
			t.Fatalf("seed %s: %v", release, err)
		}
	}

	names := column(t, database, `SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite_%' AND name <> 'schema_migrations' ORDER BY name`)
	out := map[string]table{}
	for _, name := range names {
		tbl := table{
			columns: column(t, database, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, name),
			key:     column(t, database, `SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk`, name),
		}
		if len(tbl.key) == 0 {
			t.Fatalf("table %s has no primary key to follow its rows by", name)
		}
		tbl.rows = readRows(t, database, name, tbl.key, tbl.columns)
		out[name] = tbl
	}
	// A seed file that stopped covering the core tables would pass silently.
	for _, name := range []string{"users", "authors", "books", "editions", "series_books", "downloads", "history", "indexers", "download_clients", "settings"} {
		if len(out[name].rows) == 0 {
			t.Fatalf("no seeded rows in %s", name)
		}
	}
	return out
}

func readRows(t *testing.T, database *sql.DB, name string, key, columns []string) map[string]map[string]string {
	t.Helper()
	selected := make([]string, 0, len(key)+len(columns))
	for _, c := range slices.Concat(key, columns) {
		selected = append(selected, `quote("`+c+`")`)
	}
	rows, err := database.Query(`SELECT ` + strings.Join(selected, ", ") + ` FROM "` + name + `"`)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	defer rows.Close()
	out := map[string]map[string]string{}
	for rows.Next() {
		values := make([]string, len(selected))
		dest := make([]any, len(selected))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatalf("scan %s: %v", name, err)
		}
		row := map[string]string{}
		for i, c := range columns {
			row[c] = values[len(key)+i]
		}
		out[strings.Join(values[:len(key)], ",")] = row
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return out
}

// checkRows requires every row of the snapshot to still exist with its old
// values. Rows and columns added by the upgrade are not looked at.
func checkRows(t *testing.T, database *sql.DB, before map[string]table) {
	t.Helper()
	for name, old := range before {
		if len(old.rows) == 0 {
			continue
		}
		present := column(t, database, `SELECT name FROM pragma_table_info(?)`, name)
		var kept []string
		for _, c := range old.columns {
			if slices.Contains(present, c) {
				kept = append(kept, c)
			} else if !droppedColumns[name+"."+c] {
				t.Errorf("%s.%s is gone, with the values it held", name, c)
			}
		}
		if len(present) == 0 {
			continue
		}
		now := readRows(t, database, name, old.key, kept)
		for key, row := range old.rows {
			got, ok := now[key]
			if !ok {
				t.Errorf("%s[%s] was lost in the upgrade: %v", name, key, row)
				continue
			}
			for _, c := range kept {
				id := fmt.Sprintf("%s[%s].%s", name, key, c)
				if want, listed := expectedChanges[id]; got[c] != row[c] && (!listed || got[c] != want) {
					t.Errorf("%s changed from %s to %s", id, row[c], got[c])
				}
			}
		}
	}
}

var (
	sqlComment = regexp.MustCompile(`--[^\n]*`)
	sqlSpace   = regexp.MustCompile(`\s+`)
	sqlPunct   = regexp.MustCompile(` ?([(),]) ?`)
)

// schema describes every table, index, view and trigger. Comments and layout are
// dropped so that rewording a migration comment is not a schema difference.
func schema(t *testing.T, database *sql.DB) map[string]string {
	t.Helper()
	rows, err := database.Query(`SELECT type || ' ' || name, COALESCE(sql, '') FROM sqlite_master`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var object, ddl string
		if err := rows.Scan(&object, &ddl); err != nil {
			t.Fatal(err)
		}
		ddl = sqlSpace.ReplaceAllString(sqlComment.ReplaceAllString(ddl, ""), " ")
		out[object] = strings.TrimSpace(sqlPunct.ReplaceAllString(ddl, "$1"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func diffMaps(t *testing.T, what string, fresh, upgraded map[string]string) {
	t.Helper()
	names := map[string]bool{}
	for k := range fresh {
		names[k] = true
	}
	for k := range upgraded {
		names[k] = true
	}
	sorted := make([]string, 0, len(names))
	for k := range names {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		f, inFresh := fresh[k]
		u, inUpgraded := upgraded[k]
		switch {
		case !inUpgraded:
			t.Errorf("%s: %s is missing from the upgraded database", what, k)
		case !inFresh:
			t.Errorf("%s: %s exists only in the upgraded database", what, k)
		case f != u:
			t.Errorf("%s: %s differs\n   fresh: %s\nupgraded: %s", what, k, f, u)
		}
	}
}

func column(t *testing.T, database *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := database.Query(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return out
}
