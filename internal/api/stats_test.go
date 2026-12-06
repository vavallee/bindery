package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
)

type statsEnv struct {
	ctx        context.Context
	database   *sql.DB
	settings   *db.SettingsRepo
	h          *StatsHandler
	alice, bob int64
	series     int64
	n          int
}

// newStatsEnv seeds one shared author with an imported book each for nobody,
// alice and bob, all in one series, plus a wanted book of bob's under bob's
// own author.
func newStatsEnv(t *testing.T) *statsEnv {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	ctx := context.Background()
	users := db.NewUserRepo(database)
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := users.Create(ctx, "bob", "h2")
	if err != nil {
		t.Fatal(err)
	}
	e := &statsEnv{ctx: ctx, database: database, settings: db.NewSettingsRepo(database), alice: alice.ID, bob: bob.ID}
	e.h = NewStatsHandler(db.NewStatsRepo(database), db.NewBookRepo(database), e.settings, true)
	e.exec(t, `INSERT INTO authors (id, foreign_id, name, sort_name, monitored, owner_user_id) VALUES (1, 'OL-S', 'Shared', 'Shared', 1, NULL)`)
	e.exec(t, `INSERT INTO authors (id, foreign_id, name, sort_name, monitored, owner_user_id) VALUES (2, 'OL-B', 'Bob Own', 'Bob Own', 1, ?)`, bob.ID)
	e.exec(t, `INSERT INTO series (id, foreign_id, title) VALUES (1, 'S-1', 'Mixed')`)
	e.series = 1
	for _, owner := range []any{nil, alice.ID, bob.ID} {
		id := e.book(t, 1, "imported", owner)
		e.file(t, id, "ebook")
		e.exec(t, `INSERT INTO series_books (series_id, book_id, position_in_series) VALUES (1, ?, ?)`, id, fmt.Sprint(id))
	}
	e.book(t, 2, "wanted", bob.ID)
	return e
}

func (e *statsEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.database.ExecContext(e.ctx, q, args...); err != nil {
		t.Fatal(err)
	}
}

func (e *statsEnv) book(t *testing.T, authorID int64, status string, owner any) int64 {
	t.Helper()
	e.n++
	fp := ""
	if status == "imported" {
		fp = fmt.Sprintf("/lib/%d", e.n)
	}
	res, err := e.database.ExecContext(e.ctx,
		`INSERT INTO books (foreign_id, author_id, title, sort_title, status, monitored, file_path, owner_user_id, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, 1, ?, ?, strftime('%Y-%m-%dT%H:%M:%fZ','now'), strftime('%Y-%m-%dT%H:%M:%fZ','now'))`,
		fmt.Sprintf("OL-B%d", e.n), authorID, fmt.Sprintf("Book %d", e.n), fmt.Sprintf("Book %d", e.n), status, fp, owner)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (e *statsEnv) file(t *testing.T, bookID int64, format string) {
	t.Helper()
	e.n++
	e.exec(t, `INSERT INTO book_files (book_id, format, path) VALUES (?, ?, ?)`, bookID, format, fmt.Sprintf("/lib/f%d.%s", e.n, format))
}

type statsBody struct {
	Totals  db.CollectionTotals  `json:"totals"`
	Formats db.CollectionFormats `json:"formats"`
	Growth  []db.MonthCount      `json:"growth"`
	Series  db.CollectionSeries  `json:"series"`
	Authors []db.AuthorProgress  `json:"authors"`
	Recent  []recentBook         `json:"recent"`
}

func (e *statsEnv) get(t *testing.T, handler http.Handler, user int64, role string) (int, statsBody) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, covAuRequest(http.MethodGet, "/api/v1/stats/collection", "", nil, user, role))
	var body statsBody
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
	}
	return rec.Code, body
}

func (e *statsEnv) collection(t *testing.T, user int64, role string) statsBody {
	t.Helper()
	code, body := e.get(t, http.HandlerFunc(e.h.Collection), user, role)
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	return body
}

// TestStatsCollection_ScopedToCaller: with tenancy on a user's figures cover
// their own and unowned rows only, and an admin sees every row.
func TestStatsCollection_ScopedToCaller(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	e := newStatsEnv(t)

	al := e.collection(t, e.alice, auth.RoleUser)
	if al.Totals != (db.CollectionTotals{Authors: 1, MonitoredAuthors: 1, BooksInLibrary: 2, Wanted: 0, SeriesTracked: 1}) {
		t.Errorf("alice totals %+v", al.Totals)
	}
	if len(al.Recent) != 2 || len(al.Authors) != 1 || al.Authors[0].Owned != 2 {
		t.Errorf("alice recent %d authors %+v, want 2 recent and Shared with 2", len(al.Recent), al.Authors)
	}
	if n := al.Growth[len(al.Growth)-1].Count; n != 2 {
		t.Errorf("alice growth this month %d, want 2", n)
	}

	admin := e.collection(t, e.alice, auth.RoleAdmin)
	if admin.Totals != (db.CollectionTotals{Authors: 2, MonitoredAuthors: 2, BooksInLibrary: 3, Wanted: 1, SeriesTracked: 1}) {
		t.Errorf("admin totals %+v", admin.Totals)
	}
	if len(admin.Recent) != 3 {
		t.Errorf("admin recent %d, want 3", len(admin.Recent))
	}
}

// TestStatsCollection_TenancyOffIsUnscoped: without tenancy every caller sees
// the whole library, as on every list page.
func TestStatsCollection_TenancyOffIsUnscoped(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	e := newStatsEnv(t)
	got := e.collection(t, e.alice, auth.RoleUser)
	if got.Totals.BooksInLibrary != 3 || got.Totals.Authors != 2 || got.Totals.Wanted != 1 {
		t.Errorf("totals %+v, want the whole library", got.Totals)
	}
}

// TestStatsCollection_RequesterForbidden runs the route through the real
// requester guard: it is not on the allow list, so a requester gets 403.
func TestStatsCollection_RequesterForbidden(t *testing.T) {
	e := newStatsEnv(t)
	guarded := auth.RestrictRequester(http.HandlerFunc(e.h.Collection))
	if code, _ := e.get(t, guarded, e.alice, auth.RoleRequester); code != http.StatusForbidden {
		t.Fatalf("requester got %d, want 403", code)
	}
	if code, _ := e.get(t, guarded, e.alice, auth.RoleUser); code != http.StatusOK {
		t.Fatalf("user got %d, want 200", code)
	}
}

// TestStatsCollection_CacheRefreshesOnNewFile: a repeat request is served
// from the cache, and a new book_files row moves the stamp so the next
// request recomputes.
func TestStatsCollection_CacheRefreshesOnNewFile(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	e := newStatsEnv(t)
	first := e.collection(t, 0, auth.RoleAdmin)
	e.collection(t, 0, auth.RoleAdmin)
	if e.h.builds != 1 {
		t.Fatalf("builds %d after two identical requests, want 1", e.h.builds)
	}
	if first.Formats.Audiobook != 0 {
		t.Fatalf("fixture: audiobook %d", first.Formats.Audiobook)
	}
	// The ebook-only shared book gains an audiobook file.
	e.file(t, 1, "audiobook")
	got := e.collection(t, 0, auth.RoleAdmin)
	if e.h.builds != 2 || got.Formats.Both != 1 {
		t.Fatalf("after new file: builds %d formats %+v, want a rebuild with one dual format book", e.h.builds, got.Formats)
	}
}

// TestStatsCollection_HardcoverTotalsFollowTheSetting: a linked Hardcover
// count raises a series' total only when enhanced Hardcover is on (env,
// token and admin switch), exactly as the Series page decides.
func TestStatsCollection_HardcoverTotalsFollowTheSetting(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	e := newStatsEnv(t)
	e.exec(t, `INSERT INTO series_hardcover_links (series_id, hardcover_series_id, hardcover_book_count) VALUES (1, 'hc-1', 5)`)

	off := e.collection(t, 0, auth.RoleAdmin)
	if off.Series.Complete != 1 || len(off.Series.NearlyComplete) != 0 {
		t.Fatalf("hardcover off: %+v, want the series complete on local books", off.Series)
	}
	if err := e.settings.Set(e.ctx, SettingHardcoverAPIToken, "token"); err != nil {
		t.Fatal(err)
	}
	if err := e.settings.Set(e.ctx, SettingHardcoverEnhancedSeriesEnabled, "true"); err != nil {
		t.Fatal(err)
	}
	on := e.collection(t, 0, auth.RoleAdmin)
	if on.Series.Complete != 0 || len(on.Series.NearlyComplete) != 1 || on.Series.NearlyComplete[0].Total != 5 || on.Series.NearlyComplete[0].Missing != 2 {
		t.Fatalf("hardcover on: %+v, want 3 of 5", on.Series)
	}
}

type yearBody struct {
	Year *db.YearCollection `json:"year"`
}

func (e *statsEnv) year(t *testing.T, user int64, role, query string) (int, yearBody) {
	t.Helper()
	rec := httptest.NewRecorder()
	e.h.Collection(rec, covAuRequest(http.MethodGet, "/api/v1/stats/collection"+query, "", nil, user, role))
	var body yearBody
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
	}
	return rec.Code, body
}

// TestStatsCollection_YearValidation: a year outside 1970 to next year, or
// not a number, is a 400; no year leaves the block out.
func TestStatsCollection_YearValidation(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	e := newStatsEnv(t)
	e.h.now = func() time.Time { return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC) }
	for _, q := range []string{"?year=1969", "?year=2028", "?year=abc", "?year=20x6", "?year=-1"} {
		if code, _ := e.year(t, 0, auth.RoleAdmin, q); code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", q, code)
		}
	}
	for _, q := range []string{"?year=1970", "?year=2027"} {
		if code, body := e.year(t, 0, auth.RoleAdmin, q); code != http.StatusOK || body.Year == nil {
			t.Errorf("%s: status %d block %v, want 200 with a year block", q, code, body.Year)
		}
	}
	if code, body := e.year(t, 0, auth.RoleAdmin, ""); code != http.StatusOK || body.Year != nil {
		t.Errorf("no year: status %d block %+v, want 200 without a year block", code, body.Year)
	}
}

// TestStatsCollection_YearScopedAndCached: the year block follows the
// caller's scope, and is cached per year beside the base figures.
func TestStatsCollection_YearScopedAndCached(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	e := newStatsEnv(t)
	e.exec(t, `UPDATE book_files SET created_at = '2026-03-04 10:00:00'`)
	e.exec(t, `UPDATE books SET image_url = 'https://covers.example/x.jpg'`)
	e.h.now = func() time.Time { return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC) }

	_, al := e.year(t, e.alice, auth.RoleUser, "?year=2026")
	if al.Year == nil || al.Year.Acquired != 2 || al.Year.ByMonth[2].Count != 2 {
		t.Fatalf("alice year %+v, want her own and the unowned book in March", al.Year)
	}
	if len(al.Year.Covers) != 2 || al.Year.Covers[0].ImageURL != ProxyImageURL("https://covers.example/x.jpg") {
		t.Errorf("alice covers %+v, want two proxied covers", al.Year.Covers)
	}
	_, admin := e.year(t, e.alice, auth.RoleAdmin, "?year=2026")
	if admin.Year.Acquired != 3 {
		t.Errorf("admin acquired %d, want 3", admin.Year.Acquired)
	}

	builds := e.h.builds
	e.year(t, e.alice, auth.RoleUser, "?year=2026")
	if e.h.builds != builds {
		t.Errorf("repeat year request rebuilt: builds %d, want %d", e.h.builds, builds)
	}
	_, prev := e.year(t, e.alice, auth.RoleUser, "?year=2025")
	if e.h.builds != builds+1 || prev.Year.Year != 2025 || prev.Year.Acquired != 0 {
		t.Errorf("another year: builds %d (want %d) block %+v, want only the 2025 block built, empty", e.h.builds, builds+1, prev.Year)
	}
}

// TestStatsCollection_YearsNeverEvictBaseFigures: one user stepping through
// every accepted year fills only the year cache, which stays capped, and
// another user's base figures are still served from the cache afterwards.
func TestStatsCollection_YearsNeverEvictBaseFigures(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	e := newStatsEnv(t)
	e.h.now = func() time.Time { return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC) }
	e.collection(t, e.alice, auth.RoleUser)
	builds := e.h.builds

	// Bob and an admin (the unscoped view) each walk every accepted year:
	// well over a hundred year blocks.
	for _, role := range []string{auth.RoleUser, auth.RoleAdmin} {
		for y := statsYearMin; y <= 2027; y++ {
			if code, body := e.year(t, e.bob, role, fmt.Sprintf("?year=%d", y)); code != http.StatusOK || body.Year == nil {
				t.Fatalf("%s year %d: status %d", role, y, code)
			}
		}
	}
	if n := len(e.h.yearCache); n > statsYearCacheMaxEntries {
		t.Errorf("year cache holds %d, want at most %d", n, statsYearCacheMaxEntries)
	}
	if n := len(e.h.cache); n != 3 {
		t.Errorf("base cache holds %d, want alice, bob and the unscoped view", n)
	}
	before := e.h.builds
	e.collection(t, e.alice, auth.RoleUser)
	if e.h.builds != before {
		t.Errorf("alice's base figures were rebuilt after bob's years (builds %d, want %d)", e.h.builds, before)
	}
	if before <= builds {
		t.Fatalf("fixture: bob's years built nothing")
	}
}
