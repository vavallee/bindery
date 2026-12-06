package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

type SeriesRepo struct {
	db   *sql.DB
	exec dbExecutor
}

func NewSeriesRepo(db *sql.DB) *SeriesRepo {
	return &SeriesRepo{db: db, exec: db}
}

// WithTx returns a clone of this repo with its tx-aware methods (UnlinkBook)
// routed through tx. See dbExecutor for the rationale: MaxOpenConns=1 means a
// non-tx statement issued while a transaction is open deadlocks.
func (r *SeriesRepo) WithTx(tx *sql.Tx) *SeriesRepo {
	clone := *r
	clone.exec = tx
	return &clone
}

func (r *SeriesRepo) List(ctx context.Context) ([]models.Series, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT "+seriesColumns+" FROM series ORDER BY title")
	if err != nil {
		return nil, fmt.Errorf("list series: %w", err)
	}
	defer rows.Close()

	var series []models.Series
	for rows.Next() {
		s, err := scanSeries(rows)
		if err != nil {
			return nil, err
		}
		series = append(series, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.hydrateSeriesExtras(ctx, series); err != nil {
		return nil, err
	}
	return series, nil
}

// IDsWithBooksVisibleTo returns the ids of the series that link at least one
// book the user can see (their own or unowned; excluded books count, as they
// do in GetByIDForUser). It lets the OPDS series list scope itself with one
// query where it used to re-read every series and its books.
func (r *SeriesRepo) IDsWithBooksVisibleTo(ctx context.Context, userID int64) (map[int64]struct{}, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT sb.series_id
		FROM series_books sb
		JOIN books b ON b.id = sb.book_id
		WHERE b.owner_user_id = ? OR b.owner_user_id IS NULL`, userID)
	if err != nil {
		return nil, fmt.Errorf("list series visible to user %d: %w", userID, err)
	}
	defer rows.Close()

	ids := map[int64]struct{}{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan series id: %w", err)
		}
		ids[id] = struct{}{}
	}
	return ids, rows.Err()
}

// ListWithBooks returns all series rows with their linked books populated.
func (r *SeriesRepo) ListWithBooks(ctx context.Context) ([]models.Series, error) {
	return r.ListWithBooksForUser(ctx, 0)
}

// ListWithBooksForUser is ListWithBooks with per-user book scoping (#1457):
// books owned by another user scan as NULL (dropped like an unlinked join
// row), so a non-admin can no longer enumerate other users' titles through
// the series view. userID 0 = unscoped (admin / tenancy off). Legacy
// NULL-owned books stay visible to everyone, matching the include-NULL tier
// used by the book and history lists. A series row is stored once (one
// foreign id, one row, whoever's books link to it), but it is visible to a
// non-admin only while it links at least one book they can see; a series with
// no books at all is visible to userID 0 only.
func (r *SeriesRepo) ListWithBooksForUser(ctx context.Context, userID int64) ([]models.Series, error) {
	return r.listWithBooksForUser(ctx, userID, nil)
}

// ListPageWithBooksForUser is ListWithBooksForUser for one page of series,
// ordered by title, plus the unpaginated total (#2345). GET /series used to
// return every series with every linked book, which on a large library is a
// response proportional to the whole catalogue.
//
// It runs as two queries rather than one windowed JOIN on purpose: LIMIT
// applies to result rows, and the JOIN produces one row per book, so a single
// query would cut a series in half at the page boundary. The first query picks
// the page's series ids by title; the second is the same JOIN the unpaginated
// path uses, restricted to those ids.
//
// Total counts the series the caller can see (see seriesVisibleWhere), the
// same set the unpaginated path returns, so it always agrees with the rows it
// describes.
func (r *SeriesRepo) ListPageWithBooksForUser(ctx context.Context, userID int64, limit, offset int) ([]models.Series, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	visible, visArgs := seriesVisibleWhere("series", userID)
	var total int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM series"+visible, visArgs...).Scan(&total); err != nil { //nolint:gosec // G202: visible is a fixed predicate; the user id is a bound arg
		return nil, 0, fmt.Errorf("count series: %w", err)
	}

	ids, err := func() ([]int64, error) {
		pageArgs := append(append([]any{}, visArgs...), limit, offset)
		rows, err := r.db.QueryContext(ctx, "SELECT id FROM series"+visible+" ORDER BY title LIMIT ? OFFSET ?", pageArgs...) //nolint:gosec // G202: visible is a fixed predicate; every value is a bound arg
		if err != nil {
			return nil, fmt.Errorf("list series page ids: %w", err)
		}
		defer rows.Close()
		var out []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, fmt.Errorf("scan series page id: %w", err)
			}
			out = append(out, id)
		}
		return out, rows.Err()
	}()
	if err != nil {
		return nil, 0, err
	}
	if len(ids) == 0 {
		return []models.Series{}, total, nil
	}

	series, err := r.listWithBooksForUser(ctx, userID, ids)
	if err != nil {
		return nil, 0, err
	}
	return series, total, nil
}

// seriesVisibleWhere returns a WHERE clause (with a leading space, or empty
// for userID 0) that keeps only series linked to at least one book the user
// can see: their own or unowned. table is the alias the series row has in the
// surrounding query.
func seriesVisibleWhere(table string, userID int64) (string, []any) {
	if userID == 0 {
		return "", nil
	}
	return " WHERE " + seriesVisiblePredicate(table), []any{userID}
}

func seriesVisiblePredicate(table string) string {
	return "EXISTS (SELECT 1 FROM series_books vsb JOIN books vb ON vb.id = vsb.book_id" +
		" WHERE vsb.series_id = " + table + ".id AND (vb.owner_user_id = ? OR vb.owner_user_id IS NULL))"
}

// listWithBooksForUser backs both the full list and one page of it. A nil
// seriesIDs means every series; otherwise the JOIN is restricted to those ids,
// in the same title order.
func (r *SeriesRepo) listWithBooksForUser(ctx context.Context, userID int64, seriesIDs []int64) ([]models.Series, error) {
	bookJoin := "LEFT JOIN books b ON b.id = sb.book_id"
	args := []any{}
	if userID != 0 {
		bookJoin += " AND (b.owner_user_id = ? OR b.owner_user_id IS NULL)"
		args = append(args, userID)
	}
	// The visibility predicate comes first in the SQL, so its bound id must be
	// the first arg after the join's own.
	var conds []string
	if userID != 0 {
		conds = append(conds, seriesVisiblePredicate("s"))
		args = append(args, userID)
	}
	if seriesIDs != nil {
		placeholders := make([]string, len(seriesIDs))
		for i, id := range seriesIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		conds = append(conds, "s.id IN ("+strings.Join(placeholders, ",")+")")
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	//nolint:gosec // G202: the interpolated fragments are a fixed join clause and generated ? placeholders; every user value stays a bound arg
	rows, err := r.db.QueryContext(ctx, `
		SELECT s.id, s.foreign_id, s.title, s.description, s.monitored, s.genre_override, s.created_at,
		       sb.series_id, sb.book_id, sb.position_in_series, sb.primary_series,
		       b.id, b.foreign_id, b.author_id, b.title, b.sort_title, b.status,
		       b.monitored, b.image_url, b.release_date, b.created_at, b.updated_at, b.excluded, COALESCE(`+InLibraryPredicate("b", "")+`, 0),
		       COALESCE(b.media_type, '')
		FROM series s
		LEFT JOIN series_books sb ON sb.series_id = s.id
		`+bookJoin+where+`
		ORDER BY s.title, CAST(NULLIF(sb.position_in_series, '') AS REAL), sb.position_in_series, b.sort_title`, args...)
	if err != nil {
		return nil, fmt.Errorf("list series with books: %w", err)
	}
	defer rows.Close()

	series := make([]models.Series, 0)
	byID := make(map[int64]int)
	for rows.Next() {
		var s models.Series
		var monitored int
		var genreOverride sql.NullString
		var sbSeriesID, sbBookID, bookID, authorID sql.NullInt64
		var position sql.NullString
		var primarySeries, bookMonitored, bookExcluded sql.NullInt64
		var foreignID, title, sortTitle, status, imageURL sql.NullString
		var inLibrary bool
		var mediaType string
		var releaseDate, bookCreatedAt, bookUpdatedAt sql.NullTime
		if err := rows.Scan(
			&s.ID, &s.ForeignID, &s.Title, &s.Description, &monitored, &genreOverride, &s.CreatedAt,
			&sbSeriesID, &sbBookID, &position, &primarySeries,
			&bookID, &foreignID, &authorID, &title, &sortTitle, &status,
			&bookMonitored, &imageURL, &releaseDate, &bookCreatedAt, &bookUpdatedAt, &bookExcluded, &inLibrary,
			&mediaType,
		); err != nil {
			return nil, fmt.Errorf("scan series with books: %w", err)
		}
		s.Monitored = monitored == 1
		if err := applyGenreOverride(&s, genreOverride); err != nil {
			return nil, err
		}

		idx, ok := byID[s.ID]
		if !ok {
			idx = len(series)
			series = append(series, s)
			byID[s.ID] = idx
		}
		if !sbBookID.Valid || !bookID.Valid {
			continue
		}

		book := models.Book{
			ID:        bookID.Int64,
			ForeignID: foreignID.String,
			AuthorID:  authorID.Int64,
			Title:     title.String,
			SortTitle: sortTitle.String,
			Status:    status.String,
			Monitored: bookMonitored.Int64 == 1,
			Excluded:  bookExcluded.Int64 == 1,
			ImageURL:  imageURL.String,
			MediaType: mediaType,
		}
		if releaseDate.Valid {
			book.ReleaseDate = &releaseDate.Time
		}
		if bookCreatedAt.Valid {
			book.CreatedAt = bookCreatedAt.Time
		}
		if bookUpdatedAt.Valid {
			book.UpdatedAt = bookUpdatedAt.Time
		}
		series[idx].Books = append(series[idx].Books, models.SeriesBook{
			SeriesID:         sbSeriesID.Int64,
			BookID:           sbBookID.Int64,
			PositionInSeries: position.String,
			PrimarySeries:    primarySeries.Int64 == 1,
			InLibrary:        inLibrary,
			Book:             &book,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.hydrateSeriesExtras(ctx, series); err != nil {
		return nil, err
	}
	return series, nil
}

func (r *SeriesRepo) hydrateHardcoverLinks(ctx context.Context, series []models.Series) error {
	if len(series) == 0 {
		return nil
	}
	placeholders := make([]string, 0, len(series))
	args := make([]any, 0, len(series))
	for _, s := range series {
		placeholders = append(placeholders, "?")
		args = append(args, s.ID)
	}
	query := `
		SELECT id, series_id, hardcover_series_id, hardcover_provider_id, hardcover_slug,
		       hardcover_title, hardcover_author_name, hardcover_book_count, link_confidence,
		       linked_by, linked_at, created_at, updated_at
		FROM series_hardcover_links
		WHERE series_id IN (` + strings.Join(placeholders, ",") + `)` // #nosec G202 -- placeholders are generated from fixed ? tokens; series IDs remain bound args
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("list series hardcover links: %w", err)
	}
	defer rows.Close()

	links := make(map[int64]models.SeriesHardcoverLink)
	for rows.Next() {
		link, err := scanSeriesHardcoverLink(rows)
		if err != nil {
			return err
		}
		links[link.SeriesID] = link
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range series {
		if link, ok := links[series[i].ID]; ok {
			linkCopy := link
			series[i].HardcoverLink = &linkCopy
		}
	}
	return nil
}

func (r *SeriesRepo) SetMonitored(ctx context.Context, id int64, monitored bool) error {
	val := 0
	if monitored {
		val = 1
	}
	_, err := r.db.ExecContext(ctx, "UPDATE series SET monitored=? WHERE id=?", val, id)
	return err
}

// seriesColumns is the series row every single-table getter selects, in the
// order scanSeries reads it. Keep the two together: a getter with its own
// column list is how GetByForeignID came to drop genre_override.
const seriesColumns = "id, foreign_id, title, description, monitored, genre_override, created_at"

// scanSeries reads one seriesColumns row. The error wraps sql.ErrNoRows
// unchanged, so single-row callers can still test for it with errors.Is.
func scanSeries(row rowScanner) (models.Series, error) {
	var s models.Series
	var monitored int
	var genreOverride sql.NullString
	if err := row.Scan(&s.ID, &s.ForeignID, &s.Title, &s.Description, &monitored, &genreOverride, &s.CreatedAt); err != nil {
		return models.Series{}, fmt.Errorf("scan series: %w", err)
	}
	s.Monitored = monitored == 1
	if err := applyGenreOverride(&s, genreOverride); err != nil {
		return models.Series{}, err
	}
	return s, nil
}

// applyGenreOverride decodes the nullable genre_override column onto s. A NULL
// column means no override; a non-NULL empty array deliberately means "keep
// genres empty and locked", which is why GenreOverrideSet is tracked
// separately from the slice being empty.
func applyGenreOverride(s *models.Series, raw sql.NullString) error {
	if !raw.Valid {
		return nil
	}
	s.GenreOverrideSet = true
	if err := json.Unmarshal([]byte(raw.String), &s.GenreOverride); err != nil {
		return fmt.Errorf("decode series %d genre override: %w", s.ID, err)
	}
	if s.GenreOverride == nil {
		s.GenreOverride = []string{}
	}
	return nil
}

// ClearGenreOverride removes the override entirely, so future books in the
// series take their genres from metadata again. This is distinct from setting
// an empty override, which locks future books to no genres (#1709).
func (r *SeriesRepo) ClearGenreOverride(ctx context.Context, id int64) error {
	if _, err := r.db.ExecContext(ctx, "UPDATE series SET genre_override=NULL WHERE id=?", id); err != nil {
		return fmt.Errorf("clear series %d genre override: %w", id, err)
	}
	return nil
}

// SetGenreOverride stores the genres that should be applied to current and
// subsequently created books in a series. A non-NULL empty array deliberately
// means "keep genres empty and locked"; use ClearGenreOverride to remove the
// override instead.
func (r *SeriesRepo) SetGenreOverride(ctx context.Context, id int64, genres []string) error {
	encoded, err := json.Marshal(genres)
	if err != nil {
		return fmt.Errorf("marshal series genre override: %w", err)
	}
	if _, err := r.db.ExecContext(ctx, "UPDATE series SET genre_override=? WHERE id=?", string(encoded), id); err != nil {
		return fmt.Errorf("update series %d genre override: %w", id, err)
	}
	return nil
}

// manualSeriesPrefix starts the synthetic foreign id of a hand-made series.
// No provider ever sends one back, so a merge does not keep it as an alias.
const manualSeriesPrefix = "manual:series:"

func (r *SeriesRepo) CreateManual(ctx context.Context, title string) (*models.Series, error) {
	s := &models.Series{
		ForeignID:   fmt.Sprintf(manualSeriesPrefix+"%d", time.Now().UTC().UnixNano()),
		Title:       strings.TrimSpace(title),
		Description: "",
	}
	if err := r.Create(ctx, s); err != nil {
		return nil, err
	}
	return s, nil
}

func (r *SeriesRepo) UpdateTitle(ctx context.Context, id int64, title string) error {
	title = strings.TrimSpace(title)
	_, err := r.db.ExecContext(ctx, "UPDATE series SET title=?, search_key=? WHERE id=?", title, textutil.FoldForSearch(title), id)
	if err != nil {
		return fmt.Errorf("update series %d title: %w", id, err)
	}
	return nil
}

// ListBooksInSeries returns the books linked to a series, skipping books the
// user has excluded. Callers that act on the result (series fill, genre apply)
// must not touch excluded books, the same way the author-level listings in
// books.go filter them (#2302).
func (r *SeriesRepo) ListBooksInSeries(ctx context.Context, seriesID int64) ([]models.Book, error) {
	return r.listBooksInSeries(ctx, seriesID, false)
}

// ListBooksInSeriesIncludingExcluded is ListBooksInSeries without the excluded
// filter, for callers that must account for every book in the series regardless
// of its excluded flag (e.g. counting how many books an import-run rollback
// leaves behind, where an excluded book still keeps the series non-empty).
func (r *SeriesRepo) ListBooksInSeriesIncludingExcluded(ctx context.Context, seriesID int64) ([]models.Book, error) {
	return r.listBooksInSeries(ctx, seriesID, true)
}

func (r *SeriesRepo) listBooksInSeries(ctx context.Context, seriesID int64, includeExcluded bool) ([]models.Book, error) {
	where := "WHERE sb.series_id = ? AND b.excluded = 0"
	if includeExcluded {
		where = "WHERE sb.series_id = ?"
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT b.id, b.foreign_id, b.author_id, b.title, b.sort_title, b.status, b.monitored,
		       b.image_url, b.release_date, b.language, b.media_type, b.created_at, b.updated_at
		FROM series_books sb
		JOIN books b ON b.id = sb.book_id
		`+where, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var books []models.Book
	for rows.Next() {
		var b models.Book
		var monitored int
		var releaseDate sql.NullTime
		if err := rows.Scan(
			&b.ID, &b.ForeignID, &b.AuthorID, &b.Title, &b.SortTitle, &b.Status, &monitored,
			&b.ImageURL, &releaseDate, &b.Language, &b.MediaType, &b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			return nil, err
		}
		b.Monitored = monitored == 1
		if releaseDate.Valid {
			b.ReleaseDate = &releaseDate.Time
		}
		books = append(books, b)
	}
	return books, rows.Err()
}

func (r *SeriesRepo) GetByID(ctx context.Context, id int64) (*models.Series, error) {
	return r.GetByIDForUser(ctx, id, 0)
}

// GetByIDForUser is GetByID with per-user book scoping (#1457) — see
// ListWithBooksForUser for the semantics. For userID != 0 it returns nil, nil
// when the series links none of the caller's visible books.
func (r *SeriesRepo) GetByIDForUser(ctx context.Context, id, userID int64) (*models.Series, error) {
	s, err := scanSeries(r.db.QueryRowContext(ctx, "SELECT "+seriesColumns+" FROM series WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get series %d: %w", id, err)
	}

	// Fetch series books with minimal book data, scoped to the caller's
	// visible books when userID != 0.
	scope, args := QueryScopeForIncludingNull("b.owner_user_id", "WHERE sb.series_id = ?", userID, id)
	//nolint:gosec // scope is a fixed predicate from QueryScopeForIncludingNull; userID and id are bound via args, never concatenated into the SQL
	q := `
		SELECT sb.series_id, sb.book_id, sb.position_in_series, sb.primary_series,
		       b.id, b.foreign_id, b.author_id, b.title, b.sort_title, b.status,
		       b.monitored, b.image_url, b.created_at, b.updated_at, b.excluded,
		       COALESCE(b.owner_user_id, 0), ` + InLibraryPredicate("b", "") + `,
		       COALESCE(b.media_type, '')
		FROM series_books sb
		JOIN books b ON b.id = sb.book_id
		` + scope + `
		ORDER BY sb.position_in_series`
	bookRows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("get series %d books: %w", id, err)
	}
	defer bookRows.Close()

	for bookRows.Next() {
		var sb models.SeriesBook
		var b models.Book
		var monitored, excluded, primarySeries int
		err := bookRows.Scan(
			&sb.SeriesID, &sb.BookID, &sb.PositionInSeries, &primarySeries,
			&b.ID, &b.ForeignID, &b.AuthorID, &b.Title, &b.SortTitle, &b.Status,
			&monitored, &b.ImageURL, &b.CreatedAt, &b.UpdatedAt, &excluded,
			&b.OwnerUserID, &sb.InLibrary, &b.MediaType,
		)
		if err != nil {
			return nil, fmt.Errorf("scan series book: %w", err)
		}
		b.Monitored = monitored == 1
		b.Excluded = excluded == 1
		sb.PrimarySeries = primarySeries == 1
		sb.Book = &b
		s.Books = append(s.Books, sb)
	}

	if err := bookRows.Err(); err != nil {
		return nil, err
	}
	// A non-admin sees a series only through a book they can see. One with no
	// such book answers like a missing row, so its existence does not leak.
	if userID != 0 && len(s.Books) == 0 {
		return nil, nil
	}
	link, err := r.GetHardcoverLink(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	s.HardcoverLink = link
	mon, err := r.GetMonitoring(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	s.Monitoring = mon
	return &s, nil
}

type seriesHardcoverLinkScanner interface {
	Scan(dest ...any) error
}

func scanSeriesHardcoverLink(scanner seriesHardcoverLinkScanner) (models.SeriesHardcoverLink, error) {
	var link models.SeriesHardcoverLink
	err := scanner.Scan(
		&link.ID,
		&link.SeriesID,
		&link.HardcoverSeriesID,
		&link.HardcoverProviderID,
		&link.HardcoverSlug,
		&link.HardcoverTitle,
		&link.HardcoverAuthorName,
		&link.HardcoverBookCount,
		&link.Confidence,
		&link.LinkedBy,
		&link.LinkedAt,
		&link.CreatedAt,
		&link.UpdatedAt,
	)
	return link, err
}

func (r *SeriesRepo) GetHardcoverLink(ctx context.Context, seriesID int64) (*models.SeriesHardcoverLink, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT id, series_id, hardcover_series_id, hardcover_provider_id, hardcover_slug,
		       hardcover_title, hardcover_author_name, hardcover_book_count, link_confidence,
		       linked_by, linked_at, created_at, updated_at
		FROM series_hardcover_links
		WHERE series_id = ?`, seriesID)
	link, err := scanSeriesHardcoverLink(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get series hardcover link %d: %w", seriesID, err)
	}
	return &link, nil
}

// GetByHardcoverSeriesID returns the series already tied to a Hardcover series:
// the one whose stored link names it, else the one whose provider foreign id is
// it (or was merged into it). nil when none is. Series are global rows, so the
// lookup is not user scoped; the create-and-link route is admin only (#1706).
func (r *SeriesRepo) GetByHardcoverSeriesID(ctx context.Context, hardcoverSeriesID string) (*models.Series, error) {
	hardcoverSeriesID = strings.TrimSpace(hardcoverSeriesID)
	if hardcoverSeriesID == "" {
		return nil, nil
	}
	var id int64
	err := r.db.QueryRowContext(ctx,
		"SELECT series_id FROM series_hardcover_links WHERE hardcover_series_id = ? ORDER BY series_id LIMIT 1",
		hardcoverSeriesID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		// Only the prefixed spelling is a Hardcover id; a bare "42" could be
		// any other provider's series.
		if !strings.HasPrefix(hardcoverSeriesID, HardcoverSeriesIDPrefix) {
			return nil, nil
		}
		return r.GetByForeignID(ctx, hardcoverSeriesID)
	}
	if err != nil {
		return nil, fmt.Errorf("get series by hardcover series id %s: %w", hardcoverSeriesID, err)
	}
	return r.GetByID(ctx, id)
}

// HardcoverSeriesIDPrefix is the foreign-id prefix Bindery stores for a
// Hardcover series ("hc-series:1017"). Provider-supplied, so a series row
// carrying it already knows its Hardcover identity exactly.
const HardcoverSeriesIDPrefix = "hc-series:"

// EnsureHardcoverLinkFromForeignID records the series_hardcover_links row for
// a series whose foreign id is already a Hardcover series id, and reports
// whether it wrote one.
//
// Two pieces of state carry a series' Hardcover identity: series.foreign_id,
// written by every path that creates a series from a provider's SeriesRefs,
// and this table, which is the only thing the UI and the Hardcover fill paths
// read. Nothing on the author-sync path wrote the second, so adding a
// Hardcover author produced series with the right id and no link at all, and
// Fill silently did nothing on every one of them (#2245).
//
// No matching and no confidence score are involved: the id came from the
// provider, so the link is exact. That identity is all it is, though, so it
// records the same 0.8 the other unscored auto paths use (migration 035's
// backfill and internal/abs's catalogue link) rather than the 1 a link
// confirmed against a catalogue earns, which keeps the two apart for anything
// reading Confidence (#2784). Title, author name, slug and book count are
// left for the diff path to backfill lazily, which keeps this free of any
// upstream call at sync time. Existing links are never overwritten, so a
// manual link the user chose deliberately survives.
func (r *SeriesRepo) EnsureHardcoverLinkFromForeignID(ctx context.Context, seriesID int64, foreignID, title string) (bool, error) {
	if seriesID == 0 || !strings.HasPrefix(foreignID, HardcoverSeriesIDPrefix) {
		return false, nil
	}
	existing, err := r.GetHardcoverLink(ctx, seriesID)
	if err != nil {
		return false, err
	}
	if existing != nil {
		return false, nil
	}
	err = r.UpsertHardcoverLink(ctx, &models.SeriesHardcoverLink{
		SeriesID:          seriesID,
		HardcoverSeriesID: foreignID,
		HardcoverTitle:    strings.TrimSpace(title),
		Confidence:        0.8,
		LinkedBy:          "auto",
	})
	if errors.Is(err, ErrHardcoverIDLinked) {
		// Another series already holds this id; the unscored auto path never
		// takes it over (#3368).
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *SeriesRepo) UpsertHardcoverLink(ctx context.Context, link *models.SeriesHardcoverLink) error {
	if link == nil {
		return nil
	}
	if link.SeriesID == 0 {
		return errors.New("series id is required")
	}
	if strings.TrimSpace(link.HardcoverSeriesID) == "" {
		return errors.New("hardcover series id is required")
	}
	now := time.Now().UTC()
	if link.LinkedAt.IsZero() {
		link.LinkedAt = now
	}
	if link.LinkedBy == "" {
		link.LinkedBy = "manual"
	}
	if link.HardcoverProviderID == "" {
		link.HardcoverProviderID = strings.TrimPrefix(link.HardcoverSeriesID, HardcoverSeriesIDPrefix)
	}
	prefixed, bare := hardcoverIDForms(link.HardcoverSeriesID)
	// The guard is part of the statement, not a lookup before it, so two
	// callers racing for one Hardcover id cannot both pass it (SQLite runs a
	// statement atomically under its single writer). A series whose link
	// already names the id may always rewrite it, which keeps metadata
	// refreshes working on a library that already holds a duplicate.
	result, err := r.db.ExecContext(ctx, `
		INSERT INTO series_hardcover_links (
			series_id, hardcover_series_id, hardcover_provider_id, hardcover_slug,
			hardcover_title, hardcover_author_name, hardcover_book_count, link_confidence,
			linked_by, linked_at, created_at, updated_at
		)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM series_hardcover_links WHERE series_id = ? AND hardcover_series_id IN (?, ?))
		   OR (NOT EXISTS (SELECT 1 FROM series_hardcover_links WHERE series_id <> ? AND hardcover_series_id IN (?, ?))
		       AND NOT EXISTS (SELECT 1 FROM series WHERE id <> ? AND foreign_id = ?)
		       AND NOT EXISTS (SELECT 1 FROM series_aliases WHERE series_id <> ? AND foreign_id = ?))
		ON CONFLICT(series_id) DO UPDATE SET
			hardcover_series_id = excluded.hardcover_series_id,
			hardcover_provider_id = excluded.hardcover_provider_id,
			-- Keep a slug we already know when the caller has none, so an
			-- upsert from a path that cannot resolve one does not erase the
			-- public link (#1708).
			hardcover_slug = CASE WHEN excluded.hardcover_slug = '' THEN hardcover_slug ELSE excluded.hardcover_slug END,
			hardcover_title = excluded.hardcover_title,
			hardcover_author_name = excluded.hardcover_author_name,
			hardcover_book_count = excluded.hardcover_book_count,
			link_confidence = excluded.link_confidence,
			linked_by = excluded.linked_by,
			linked_at = excluded.linked_at,
			updated_at = excluded.updated_at`,
		link.SeriesID,
		link.HardcoverSeriesID,
		link.HardcoverProviderID,
		strings.TrimSpace(link.HardcoverSlug),
		link.HardcoverTitle,
		link.HardcoverAuthorName,
		link.HardcoverBookCount,
		link.Confidence,
		link.LinkedBy,
		link.LinkedAt,
		now,
		now,
		link.SeriesID, prefixed, bare,
		link.SeriesID, prefixed, bare,
		link.SeriesID, prefixed,
		link.SeriesID, prefixed,
	)
	if err != nil {
		return fmt.Errorf("upsert series hardcover link: %w", err)
	}
	if n, _ := result.RowsAffected(); n == 0 {
		owner, err := r.hardcoverIDOwner(ctx, link.HardcoverSeriesID, link.SeriesID)
		if err != nil {
			return err
		}
		return &HardcoverLinkConflictError{HardcoverSeriesID: link.HardcoverSeriesID, SeriesID: owner}
	}
	stored, err := r.GetHardcoverLink(ctx, link.SeriesID)
	if err != nil {
		return err
	}
	if stored != nil {
		*link = *stored
	}
	return nil
}

// ErrHardcoverIDLinked reports a Hardcover series id that another series
// already holds (#3368). Match it with errors.Is; the error is a
// *HardcoverLinkConflictError carrying that series' id.
var ErrHardcoverIDLinked = errors.New("hardcover series id is already linked to another series")

// HardcoverLinkConflictError is returned by UpsertHardcoverLink when the
// Hardcover id belongs to a different series. SeriesID is that series (0 if it
// vanished in between).
type HardcoverLinkConflictError struct {
	HardcoverSeriesID string
	SeriesID          int64
}

func (e *HardcoverLinkConflictError) Error() string {
	return fmt.Sprintf("hardcover series %s is already linked to series %d", e.HardcoverSeriesID, e.SeriesID)
}

func (e *HardcoverLinkConflictError) Is(target error) bool { return target == ErrHardcoverIDLinked }

// hardcoverIDForms returns the prefixed ("hc-series:42") and bare ("42")
// spellings of a Hardcover series id. Links are stored in whichever form the
// caller sent, so the guards compare both. Only the prefixed form is ever
// matched against series.foreign_id.
func hardcoverIDForms(id string) (prefixed, bare string) {
	bare = strings.TrimPrefix(strings.TrimSpace(id), HardcoverSeriesIDPrefix)
	return HardcoverSeriesIDPrefix + bare, bare
}

// hardcoverIDOwner returns the series other than except that holds the given
// Hardcover id: by link, by provider foreign id, or by merge alias. 0 if none.
func (r *SeriesRepo) hardcoverIDOwner(ctx context.Context, hardcoverID string, except int64) (int64, error) {
	prefixed, bare := hardcoverIDForms(hardcoverID)
	var id int64
	err := r.db.QueryRowContext(ctx, `
		SELECT series_id FROM series_hardcover_links WHERE series_id <> ? AND hardcover_series_id IN (?, ?)
		UNION ALL SELECT id FROM series WHERE id <> ? AND foreign_id = ?
		UNION ALL SELECT series_id FROM series_aliases WHERE series_id <> ? AND foreign_id = ?
		LIMIT 1`, except, prefixed, bare, except, prefixed, except, prefixed).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("find owner of hardcover series %s: %w", hardcoverID, err)
	}
	return id, nil
}

// HardcoverDuplicate is a Hardcover series id that more than one series holds.
type HardcoverDuplicate struct {
	HardcoverSeriesID string
	SeriesIDs         []int64
}

// ListHardcoverDuplicates reports Hardcover ids held by more than one series,
// counting both links and hc-series foreign ids. Read only: it is how a
// library that duplicated before the guards (#3368) can see what to merge
// (#2554). Nothing is changed.
func (r *SeriesRepo) ListHardcoverDuplicates(ctx context.Context) ([]HardcoverDuplicate, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT hc, series_id FROM (
			SELECT CASE WHEN hardcover_series_id LIKE 'hc-series:%' THEN hardcover_series_id
			            ELSE 'hc-series:' || hardcover_series_id END AS hc, series_id
			FROM series_hardcover_links
			UNION
			SELECT foreign_id, id FROM series WHERE foreign_id LIKE 'hc-series:%'
			UNION
			SELECT foreign_id, series_id FROM series_aliases WHERE foreign_id LIKE 'hc-series:%'
		) ORDER BY hc, series_id`)
	if err != nil {
		return nil, fmt.Errorf("list hardcover duplicates: %w", err)
	}
	defer rows.Close()
	groups := map[string][]int64{}
	var order []string
	for rows.Next() {
		var hc string
		var id int64
		if err := rows.Scan(&hc, &id); err != nil {
			return nil, err
		}
		if _, ok := groups[hc]; !ok {
			order = append(order, hc)
		}
		groups[hc] = append(groups[hc], id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []HardcoverDuplicate
	for _, hc := range order {
		if len(groups[hc]) > 1 {
			out = append(out, HardcoverDuplicate{HardcoverSeriesID: hc, SeriesIDs: groups[hc]})
		}
	}
	return out, nil
}

func (r *SeriesRepo) DeleteHardcoverLink(ctx context.Context, seriesID int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM series_hardcover_links WHERE series_id = ?`, seriesID)
	if err != nil {
		return fmt.Errorf("delete series hardcover link %d: %w", seriesID, err)
	}
	return nil
}

// GetByForeignID returns the series a provider foreign id names: the series
// with that id, or the series it was merged into (#2554). It resolves through
// seriesByForeignIDSQL, the one place a provider id is looked up.
func (r *SeriesRepo) GetByForeignID(ctx context.Context, foreignID string) (*models.Series, error) {
	s, err := scanSeries(r.exec.QueryRowContext(ctx,
		"SELECT "+seriesColumns+" FROM series WHERE id = ("+seriesByForeignIDSQL+")", foreignID, foreignID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get series by foreign_id %s: %w", foreignID, err)
	}
	return &s, nil
}

func (r *SeriesRepo) UpdateForeignID(ctx context.Context, id int64, foreignID string) error {
	if id == 0 {
		return nil
	}
	if err := r.refuseAlias(ctx, foreignID); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, "UPDATE series SET foreign_id=? WHERE id=?", foreignID, id)
	if err != nil {
		return fmt.Errorf("update series %d foreign_id: %w", id, err)
	}
	return nil
}

func (r *SeriesRepo) Create(ctx context.Context, s *models.Series) error {
	if err := r.refuseAlias(ctx, s.ForeignID); err != nil {
		return err
	}
	now := time.Now().UTC()
	result, err := r.db.ExecContext(ctx,
		"INSERT INTO series (foreign_id, title, search_key, description, created_at) VALUES (?, ?, ?, ?, ?)",
		s.ForeignID, s.Title, textutil.FoldForSearch(s.Title), s.Description, now)
	if err != nil {
		return fmt.Errorf("create series: %w", err)
	}
	id, _ := result.LastInsertId()
	s.ID = id
	s.CreatedAt = now
	return nil
}

// CreateOrGet inserts the series if its foreign_id does not yet exist, then
// populates s.ID with the persisted row's ID. Safe to call concurrently; the
// INSERT OR IGNORE prevents duplicate-key errors.
func (r *SeriesRepo) CreateOrGet(ctx context.Context, s *models.Series) error {
	// An empty foreign_id is never a real identity, and because this is an
	// INSERT OR IGNORE keyed on foreign_id it would silently bind every such
	// caller onto one shared row. Refuse it rather than corrupting the table;
	// the OpenLibrary slug bug that motivated this did exactly that (#1645).
	if strings.TrimSpace(s.ForeignID) == "" {
		return fmt.Errorf("upsert series %q: refusing to create a series with an empty foreign_id", s.Title)
	}
	now := time.Now().UTC()
	// A Hardcover series id another series is already linked to (a series
	// added by hand, say) names that series, not a new one (#3368). Empty for
	// any other provider's id, which disables that clause.
	hcID := ""
	if strings.HasPrefix(s.ForeignID, HardcoverSeriesIDPrefix) {
		hcID = s.ForeignID
	}
	_, hcBare := hardcoverIDForms(hcID)
	// The alias and link checks are part of the INSERT, not a lookup before
	// it: SQLite runs one statement atomically under its single writer, so a
	// refresh racing a merge (#2554) cannot recreate the row the merge just
	// removed, nor two syncs race a link into a second row.
	result, err := r.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO series (foreign_id, title, search_key, description, created_at)
		 SELECT ?, ?, ?, ?, ?
		 WHERE NOT EXISTS (SELECT 1 FROM series_aliases WHERE foreign_id = ?)
		   AND (? = '' OR NOT EXISTS (SELECT 1 FROM series_hardcover_links WHERE hardcover_series_id IN (?, ?)))`,
		s.ForeignID, s.Title, textutil.FoldForSearch(s.Title), s.Description, now, s.ForeignID, hcID, hcID, hcBare)
	if err != nil {
		return fmt.Errorf("upsert series: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected > 0 {
		id, _ := result.LastInsertId()
		s.ID = id
		s.CreatedAt = now
		return nil
	}
	// The series exists, under this id or as the series it was merged into.
	row := r.db.QueryRowContext(ctx, seriesByForeignIDSQL, s.ForeignID, s.ForeignID)
	err = row.Scan(&s.ID)
	if errors.Is(err, sql.ErrNoRows) && hcID != "" {
		// Not under this id: the series that links to it. Its own foreign id
		// differs (manual:..., or another provider's), so callers must go by
		// s.ID, which they already do.
		err = r.db.QueryRowContext(ctx,
			"SELECT series_id FROM series_hardcover_links WHERE hardcover_series_id IN (?, ?) ORDER BY series_id LIMIT 1",
			hcID, hcBare).Scan(&s.ID)
	}
	if err != nil {
		return fmt.Errorf("get existing series id: %w", err)
	}
	return nil
}

// seriesByForeignIDSQL selects the id of the series a provider foreign id
// names: the series with that id, else the series an alias of it was merged
// into (#2554). Takes the foreign id twice. It is the only lookup of a series
// by provider id (TestSeriesForeignIDLookupsGoThroughResolver), which is what
// keeps a merge from being undone by a refresh that still reports a merged-
// away id.
const seriesByForeignIDSQL = `SELECT id FROM series WHERE foreign_id = ?
	UNION ALL
	SELECT series_id FROM series_aliases WHERE foreign_id = ?
	LIMIT 1`

// refuseAlias keeps an alias id from also becoming a live series foreign id:
// the two would then name different series.
func (r *SeriesRepo) refuseAlias(ctx context.Context, foreignID string) error {
	var n int
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM series_aliases WHERE foreign_id = ?", foreignID).Scan(&n); err != nil {
		return fmt.Errorf("check series alias %q: %w", foreignID, err)
	}
	if n > 0 {
		return fmt.Errorf("series foreign id %q belongs to a merged series: %w", foreignID, ErrSeriesAlias)
	}
	return nil
}

// AliasForeignIDs returns the provider ids merged into any of seriesIDs
// (#2554), for a caller that matches provider refs against a set of series by
// foreign id and must treat a merged-away id as the series it now names.
func (r *SeriesRepo) AliasForeignIDs(ctx context.Context, seriesIDs []int64) ([]string, error) {
	if len(seriesIDs) == 0 {
		return nil, nil
	}
	args := make([]any, len(seriesIDs))
	for i, id := range seriesIDs {
		args[i] = id
	}
	rows, err := r.exec.QueryContext(ctx,
		`SELECT foreign_id FROM series_aliases WHERE series_id IN (?`+strings.Repeat(",?", len(seriesIDs)-1)+`) ORDER BY foreign_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list series aliases: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// BookSeriesExclusion is a series the user took a book out of (#2554), with
// the series it names now (following merge aliases; 0 and "" when it no
// longer exists) and the position the book had in it.
type BookSeriesExclusion struct {
	SeriesForeignID string `json:"seriesForeignId"`
	SeriesID        int64  `json:"seriesId"`
	SeriesTitle     string `json:"seriesTitle"`
	Position        string `json:"position"`
}

// ListBookSeriesExclusions lists the series a book is kept out of.
func (r *SeriesRepo) ListBookSeriesExclusions(ctx context.Context, bookID int64) ([]BookSeriesExclusion, error) {
	rows, err := r.exec.QueryContext(ctx, `
		SELECT e.series_foreign_id, COALESCE(s.id, 0), COALESCE(s.title, ''), e.position_in_series
		FROM book_series_exclusions e
		LEFT JOIN series s ON s.id = (
			SELECT id FROM series WHERE foreign_id = e.series_foreign_id
			UNION ALL SELECT series_id FROM series_aliases WHERE foreign_id = e.series_foreign_id
			LIMIT 1)
		WHERE e.book_id = ?
		ORDER BY COALESCE(s.title, e.series_foreign_id)`, bookID)
	if err != nil {
		return nil, fmt.Errorf("list series exclusions for book %d: %w", bookID, err)
	}
	defer rows.Close()
	out := []BookSeriesExclusion{}
	for rows.Next() {
		var e BookSeriesExclusion
		if err := rows.Scan(&e.SeriesForeignID, &e.SeriesID, &e.SeriesTitle, &e.Position); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ClearBookSeriesExclusions forgets every series the user took the book out
// of, so refreshes file it as the provider reports again.
func (r *SeriesRepo) ClearBookSeriesExclusions(ctx context.Context, bookID int64) error {
	if _, err := r.exec.ExecContext(ctx, `DELETE FROM book_series_exclusions WHERE book_id = ?`, bookID); err != nil {
		return fmt.Errorf("clear series exclusions for book %d: %w", bookID, err)
	}
	return nil
}

// ClearBookSeriesExclusion forgets that the user took the book out of this one
// series (by its foreign id or any id merged into it), so the next link is not
// refused. It is for an explicit request to put the book back; every
// automatic writer leaves the exclusion alone (#2554).
func (r *SeriesRepo) ClearBookSeriesExclusion(ctx context.Context, seriesID, bookID int64) error {
	if _, err := r.exec.ExecContext(ctx, `DELETE FROM book_series_exclusions WHERE book_id = ? AND series_foreign_id IN (
		SELECT foreign_id FROM series WHERE id = ?
		UNION SELECT foreign_id FROM series_aliases WHERE series_id = ?)`, bookID, seriesID, seriesID); err != nil {
		return fmt.Errorf("clear series exclusion for book %d in series %d: %w", bookID, seriesID, err)
	}
	return nil
}

// ErrSeriesAlias reports a foreign id that names a series through a merge
// alias and so cannot be given to another series.
var ErrSeriesAlias = errors.New("series foreign id is an alias")

// LinkBook inserts a series_books row joining seriesID → bookID.
// INSERT OR IGNORE makes the call idempotent: a second call with the same
// pair is a no-op, which is safe for re-runs (e.g. reconcile-series).
func (r *SeriesRepo) LinkBook(ctx context.Context, seriesID, bookID int64, position string, primary bool) error {
	_, err := r.LinkBookIfMissing(ctx, seriesID, bookID, position, primary)
	return err
}

// LinkBookIfMissing inserts a series_books row and reports whether it created
// the membership. Callers that record rollback ownership should only claim
// ownership when this returns true.
//
// It is how every automatic path (author sync and refresh, imports, list
// sync, series fill) files a book under a series, so it is also where a
// book the user took out of that series stays out (#2554): the exclusion is
// checked inside the INSERT, by the series' foreign id and its merge aliases.
func (r *SeriesRepo) LinkBookIfMissing(ctx context.Context, seriesID, bookID int64, position string, primary bool) (bool, error) {
	primaryInt := 0
	if primary {
		primaryInt = 1
	}
	result, err := r.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO series_books (series_id, book_id, position_in_series, primary_series)
		 SELECT ?, ?, ?, ?
		 WHERE NOT EXISTS (`+bookExcludedFromSeriesSQL+`)`,
		seriesID, bookID, position, primaryInt, seriesID, bookID)
	if err != nil {
		return false, fmt.Errorf("link book %d to series %d: %w", bookID, seriesID, err)
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

// LinkBookPreservingPrimary links bookID into seriesID and reports whether it
// created the membership, marking the new row primary only when the book does
// not already have a primary series elsewhere (#2525).
//
// Callers that link an already-stored book used to pass primary=true
// unconditionally, so filling an umbrella series stamped a second
// primary_series=1 row onto books that were already filed under their real
// series, and the renamer then chose between them by query-plan order. A book
// created by this same run has no other membership yet, so those sites keep
// passing true through LinkBookIfMissing.
func (r *SeriesRepo) LinkBookPreservingPrimary(ctx context.Context, seriesID, bookID int64, position string) (bool, error) {
	has, err := r.HasPrimarySeries(ctx, bookID)
	if err != nil {
		return false, err
	}
	return r.LinkBookIfMissing(ctx, seriesID, bookID, position, !has)
}

// UpdateBookLinkPosition refreshes an existing membership's position without
// touching primary_series. Re-importing a library must not silently promote a
// series the user has already demoted (#2525); UpsertBookLink rewrites both
// columns and is for callers that mean to set the flag.
func (r *SeriesRepo) UpdateBookLinkPosition(ctx context.Context, seriesID, bookID int64, position string) error {
	_, err := r.exec.ExecContext(ctx,
		`UPDATE series_books SET position_in_series = ? WHERE series_id = ? AND book_id = ?`,
		strings.TrimSpace(position), seriesID, bookID)
	if err != nil {
		return fmt.Errorf("update position for book %d in series %d: %w", bookID, seriesID, err)
	}
	return nil
}

// bookExcludedFromSeriesSQL is true when the user took the book out of the
// series (#2554), recorded under the series' foreign id or any id merged into
// it. Takes the series id, then the book id.
const bookExcludedFromSeriesSQL = `SELECT 1 FROM book_series_exclusions e
	JOIN series s ON s.id = ?
	WHERE e.book_id = ?
	  AND (e.series_foreign_id = s.foreign_id
	       OR e.series_foreign_id IN (SELECT a.foreign_id FROM series_aliases a WHERE a.series_id = s.id))`

// UpsertBookLink files a book under a series at a position because the user
// said so: adding it on the series page, or setting its series in the edit
// dialog. It clears any record of the user having taken the book out of that
// series, and when the link is primary it demotes the book's other series,
// so the book keeps exactly one primary series (#2525).
func (r *SeriesRepo) UpsertBookLink(ctx context.Context, seriesID, bookID int64, position string, primary bool) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("upsert book %d in series %d: %w", bookID, seriesID, err)
	}
	defer func() { _ = tx.Rollback() }()
	steps := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM book_series_exclusions WHERE book_id = ? AND series_foreign_id IN (
			SELECT foreign_id FROM series WHERE id = ?
			UNION SELECT foreign_id FROM series_aliases WHERE series_id = ?)`, []any{bookID, seriesID, seriesID}},
		{`INSERT INTO series_books (series_id, book_id, position_in_series, primary_series)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(series_id, book_id) DO UPDATE SET
			position_in_series = excluded.position_in_series,
			primary_series = excluded.primary_series`, []any{seriesID, bookID, strings.TrimSpace(position), boolToInt(primary)}},
	}
	if primary {
		steps = append(steps, struct {
			query string
			args  []any
		}{`UPDATE series_books SET primary_series = 0 WHERE book_id = ? AND series_id != ?`, []any{bookID, seriesID}})
	}
	for _, st := range steps {
		if _, err := tx.ExecContext(ctx, st.query, st.args...); err != nil {
			return fmt.Errorf("upsert book %d in series %d: %w", bookID, seriesID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("upsert book %d in series %d: %w", bookID, seriesID, err)
	}
	return nil
}

// RemoveBookFromSeries takes a book out of a series because the user said so,
// and records that under the series' foreign id (#2554), so a refresh or an
// import that still reports the book in that series does not put it back.
// Rollbacks and rebinds use UnlinkBook, which records nothing. Reports false
// when the book was not in the series.
func (r *SeriesRepo) RemoveBookFromSeries(ctx context.Context, seriesID, bookID int64) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("remove book %d from series %d: %w", bookID, seriesID, err)
	}
	defer func() { _ = tx.Rollback() }()
	// Record the exclusion, with the position the book had, before the
	// membership it is read from goes.
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO book_series_exclusions (book_id, series_foreign_id, position_in_series)
		SELECT sb.book_id, s.foreign_id, sb.position_in_series
		FROM series_books sb JOIN series s ON s.id = sb.series_id
		WHERE sb.series_id = ? AND sb.book_id = ? AND s.foreign_id != ''`, seriesID, bookID); err != nil {
		return false, fmt.Errorf("record book %d left series %d: %w", bookID, seriesID, err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM series_books WHERE series_id = ? AND book_id = ?`, seriesID, bookID)
	if err != nil {
		return false, fmt.Errorf("remove book %d from series %d: %w", bookID, seriesID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("remove book %d from series %d: %w", bookID, seriesID, err)
	}
	return true, nil
}

func (r *SeriesRepo) UnlinkBook(ctx context.Context, seriesID, bookID int64) error {
	_, err := r.exec.ExecContext(ctx, `DELETE FROM series_books WHERE series_id = ? AND book_id = ?`, seriesID, bookID)
	if err != nil {
		return fmt.Errorf("unlink book %d from series %d: %w", bookID, seriesID, err)
	}
	return nil
}

// ListByAuthor returns the distinct series that any of the author's books are
// linked to. Used by the per-author monitor-by-series picker (#810) and the
// API endpoint that backs it. Returns an empty slice (not nil) when the
// author has no series-linked books.
func (r *SeriesRepo) ListByAuthor(ctx context.Context, authorID int64) ([]models.Series, error) {
	return r.ListByAuthorAndUser(ctx, authorID, 0)
}

// ListByAuthorAndUser is ListByAuthor limited to the books a user can see
// (their own plus unowned ones; userID 0 leaves it unscoped, for admins and
// single-tenant deployments). A series that is linked to the author only
// through other accounts' books is left out entirely. Use it for any read that
// answers an HTTP caller, since a shared author can hold other accounts'
// books.
func (r *SeriesRepo) ListByAuthorAndUser(ctx context.Context, authorID, userID int64) ([]models.Series, error) {
	// One row per (series, author-book) membership so we can populate each
	// series' .Books. The author scope stays in the WHERE clause, so only this
	// author's books appear under each series — matching the frontend join,
	// which only resolves bookIds against the author's filtered book set.
	//
	// Because we now select per-book columns we can no longer SELECT DISTINCT
	// on series-only columns; we dedup series via a byID map (mirroring
	// ListWithBooks) and append each book to its series.
	scope, scopeArgs := QueryScopeForIncludingNull("b.owner_user_id", "WHERE b.author_id = ?", userID, authorID)
	rows, err := r.db.QueryContext(ctx, `
		SELECT s.id, s.foreign_id, s.title, s.description, s.monitored, s.genre_override, s.created_at,
		       sb.series_id, sb.book_id, sb.position_in_series, sb.primary_series,
		       b.id, b.foreign_id, b.author_id, b.title, b.sort_title, b.status,
		       b.monitored, b.image_url, b.release_date, b.created_at, b.updated_at, `+InLibraryPredicate("b", "")+`,
		       COALESCE(b.media_type, '')
		FROM series s
		JOIN series_books sb ON sb.series_id = s.id
		JOIN books b ON b.id = sb.book_id
		`+scope+`
		ORDER BY s.title, CAST(NULLIF(sb.position_in_series, '') AS REAL), sb.position_in_series, b.sort_title`, scopeArgs...) // #nosec G202 -- scope is a fixed predicate from QueryScopeForIncludingNull; ids stay bound args
	if err != nil {
		return nil, fmt.Errorf("list series by author %d: %w", authorID, err)
	}
	defer rows.Close()
	series := make([]models.Series, 0)
	byID := make(map[int64]int)
	for rows.Next() {
		var s models.Series
		var monitored int
		var genreOverride sql.NullString
		var sbSeriesID, sbBookID, bookID, bAuthorID sql.NullInt64
		var position sql.NullString
		var primarySeries, bookMonitored sql.NullInt64
		var foreignID, title, sortTitle, status, imageURL sql.NullString
		var inLibrary bool
		var mediaType string
		var releaseDate, bookCreatedAt, bookUpdatedAt sql.NullTime
		if err := rows.Scan(
			&s.ID, &s.ForeignID, &s.Title, &s.Description, &monitored, &genreOverride, &s.CreatedAt,
			&sbSeriesID, &sbBookID, &position, &primarySeries,
			&bookID, &foreignID, &bAuthorID, &title, &sortTitle, &status,
			&bookMonitored, &imageURL, &releaseDate, &bookCreatedAt, &bookUpdatedAt, &inLibrary,
			&mediaType,
		); err != nil {
			return nil, fmt.Errorf("scan series by author: %w", err)
		}
		s.Monitored = monitored == 1
		if err := applyGenreOverride(&s, genreOverride); err != nil {
			return nil, err
		}

		idx, ok := byID[s.ID]
		if !ok {
			idx = len(series)
			series = append(series, s)
			byID[s.ID] = idx
		}
		if !sbBookID.Valid || !bookID.Valid {
			continue
		}

		book := models.Book{
			ID:        bookID.Int64,
			ForeignID: foreignID.String,
			AuthorID:  bAuthorID.Int64,
			Title:     title.String,
			SortTitle: sortTitle.String,
			Status:    status.String,
			Monitored: bookMonitored.Int64 == 1,
			ImageURL:  imageURL.String,
			MediaType: mediaType,
		}
		if releaseDate.Valid {
			book.ReleaseDate = &releaseDate.Time
		}
		if bookCreatedAt.Valid {
			book.CreatedAt = bookCreatedAt.Time
		}
		if bookUpdatedAt.Valid {
			book.UpdatedAt = bookUpdatedAt.Time
		}
		series[idx].Books = append(series[idx].Books, models.SeriesBook{
			SeriesID:         sbSeriesID.Int64,
			BookID:           sbBookID.Int64,
			PositionInSeries: position.String,
			PrimarySeries:    primarySeries.Int64 == 1,
			InLibrary:        inLibrary,
			Book:             &book,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.hydrateSeriesExtras(ctx, series); err != nil {
		return nil, err
	}
	return series, nil
}

// ListBookSeriesByAuthor returns a map of book_id → list of series IDs the
// book belongs to, scoped to a single author. Used by apply-monitor-mode when
// mode=series to avoid an N+1 over GetSeriesIDsForBook (one query per book).
func (r *SeriesRepo) ListBookSeriesByAuthor(ctx context.Context, authorID int64) (map[int64][]int64, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT b.id, sb.series_id
		FROM books b
		JOIN series_books sb ON sb.book_id = b.id
		WHERE b.author_id = ?`, authorID)
	if err != nil {
		return nil, fmt.Errorf("list book→series for author %d: %w", authorID, err)
	}
	defer rows.Close()
	out := make(map[int64][]int64)
	for rows.Next() {
		var bookID, seriesID int64
		if err := rows.Scan(&bookID, &seriesID); err != nil {
			return nil, fmt.Errorf("scan book→series: %w", err)
		}
		out[bookID] = append(out[bookID], seriesID)
	}
	return out, rows.Err()
}

// BookSeriesMembership is one series_books row joined to the series it points
// at. The series foreign id travels with it because the catalogue sync decides
// whether a membership already exists by comparing against what the provider
// sent, and the provider names a series by foreign id and never by our row id.
type BookSeriesMembership struct {
	BookID          int64
	SeriesID        int64
	SeriesForeignID string
	SeriesTitle     string
	Position        string
	Primary         bool
}

// ListBookSeriesMembershipsByAuthor returns every series membership held by
// the author's books, keyed by book id. One query stands in for the
// GetSeriesIDsForBook plus HasPrimarySeries pair a catalogue sync would
// otherwise run per book while linking series onto rows that already exist
// (#2328).
//
// A manually created series carries a synthetic "manual:series:" foreign id,
// so it comes back like any other and simply never matches a provider ref. A
// row that somehow holds no foreign id at all comes back with an empty one
// rather than being dropped, because it still counts towards the book already
// having a primary series, which is the other thing the caller reads here.
func (r *SeriesRepo) ListBookSeriesMembershipsByAuthor(ctx context.Context, authorID int64) (map[int64][]BookSeriesMembership, error) {
	out, err := r.scanBookSeriesMemberships(ctx, `
		SELECT sb.book_id, sb.series_id, COALESCE(s.foreign_id, ''), COALESCE(s.title, ''),
		       COALESCE(sb.position_in_series, ''), COALESCE(sb.primary_series, 0)
		FROM books b
		JOIN series_books sb ON sb.book_id = b.id
		JOIN series s ON s.id = sb.series_id
		WHERE b.author_id = ?`, authorID)
	if err != nil {
		return nil, fmt.Errorf("list series memberships for author %d: %w", authorID, err)
	}
	return out, nil
}

// ListBookSeriesMembershipsForBook is the single-book form, for the rows an
// author-scoped snapshot cannot describe: a globally id-matched book that
// still belongs to another author, and any row whose author changed after the
// snapshot was taken (#2328).
func (r *SeriesRepo) ListBookSeriesMembershipsForBook(ctx context.Context, bookID int64) ([]BookSeriesMembership, error) {
	out, err := r.scanBookSeriesMemberships(ctx, `
		SELECT sb.book_id, sb.series_id, COALESCE(s.foreign_id, ''), COALESCE(s.title, ''),
		       COALESCE(sb.position_in_series, ''), COALESCE(sb.primary_series, 0)
		FROM series_books sb
		JOIN series s ON s.id = sb.series_id
		WHERE sb.book_id = ?`, bookID)
	if err != nil {
		return nil, fmt.Errorf("list series memberships for book %d: %w", bookID, err)
	}
	return out[bookID], nil
}

func (r *SeriesRepo) scanBookSeriesMemberships(ctx context.Context, query string, args ...any) (map[int64][]BookSeriesMembership, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]BookSeriesMembership)
	for rows.Next() {
		var m BookSeriesMembership
		var primary int
		if err := rows.Scan(&m.BookID, &m.SeriesID, &m.SeriesForeignID, &m.SeriesTitle, &m.Position, &primary); err != nil {
			return nil, fmt.Errorf("scan series membership: %w", err)
		}
		m.Primary = primary != 0
		out[m.BookID] = append(out[m.BookID], m)
	}
	return out, rows.Err()
}

// GetSeriesIDsForBook returns the IDs of every series the book currently belongs to.
func (r *SeriesRepo) GetSeriesIDsForBook(ctx context.Context, bookID int64) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT series_id FROM series_books WHERE book_id = ?`, bookID)
	if err != nil {
		return nil, fmt.Errorf("get series for book %d: %w", bookID, err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *SeriesRepo) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, "DELETE FROM series WHERE id=?", id)
	if err != nil {
		return fmt.Errorf("delete series %d: %w", id, err)
	}
	return nil
}

// GetPrimarySeriesForBook returns the title and position of the series the
// renamer should use for the given book. Returns ("", "", nil) only when the
// book is in no series at all.
//
// The ORDER BY is load bearing (#2525). series_books has no unique index on
// book_id, primary_series defaults to 1, and several link sites stamp 1
// unconditionally, so a book in an umbrella "Universe" series alongside its
// real one carries two primary rows. Without an ORDER BY the bare LIMIT 1
// returned whichever row the query planner reached first, which decided the
// {Series} segment of every renamed file and could flip on an index or
// ANALYZE change. The tie break is:
//
//  1. a primary membership beats a secondary one;
//  2. then a membership that carries a position beats one that does not,
//     because a book with a number in a series is in the sequence rather
//     than filed under an umbrella;
//  3. then the lowest series id, which is the earliest linked series.
//
// Rule 1 replaced a WHERE on primary_series = 1 (#2527). Filtering meant a
// book whose every membership was secondary matched nothing and got the same
// empty answer as a book in no series, so the renamer dropped its series
// segment entirely while the UI went on showing the series. That is reachable
// through the ABS sibling-catalog walk, which links books it is not importing
// with primary = false. primary_series breaks a tie between several
// memberships; with nothing else to choose it should not be able to suppress
// the only series a book has.
//
// The ordering only decides the cases the user has not decided.
// SetPrimarySeries demotes every sibling, so once someone picks, one row sorts
// above every other and the rest of the tie break never comes into play.
func (r *SeriesRepo) GetPrimarySeriesForBook(ctx context.Context, bookID int64) (seriesTitle, position string, err error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT s.title, sb.position_in_series
		FROM series_books sb
		JOIN series s ON s.id = sb.series_id
		WHERE sb.book_id = ?
		ORDER BY sb.primary_series DESC,
		         CASE WHEN trim(sb.position_in_series) = '' THEN 1 ELSE 0 END,
		         sb.series_id
		LIMIT 1`, bookID)
	err = row.Scan(&seriesTitle, &position)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return seriesTitle, position, err
}

// HasPrimarySeries reports whether the book already has a primary series.
// Link sites call it so that adding a book to a further series does not
// silently promote that series over the one the book was already filed
// under (#2525).
func (r *SeriesRepo) HasPrimarySeries(ctx context.Context, bookID int64) (bool, error) {
	var one int
	err := r.exec.QueryRowContext(ctx,
		`SELECT 1 FROM series_books WHERE book_id = ? AND primary_series = 1 LIMIT 1`, bookID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("primary series lookup for book %d: %w", bookID, err)
	}
	return true, nil
}

// SetPrimarySeries makes seriesID the one primary series for bookID and
// demotes every other membership the book has. Returns sql.ErrNoRows when
// the book is not a member of that series, so callers can answer 404 rather
// than silently creating nothing.
//
// The two statements run in one transaction: a demote that committed without
// its promote would leave the book with no primary series at all, and the
// renamer would then drop the {Series} segment entirely.
func (r *SeriesRepo) SetPrimarySeries(ctx context.Context, seriesID, bookID int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("set primary series: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var one int
	if err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM series_books WHERE series_id = ? AND book_id = ?`, seriesID, bookID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		return fmt.Errorf("set primary series: membership lookup: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE series_books SET primary_series = 0 WHERE book_id = ? AND series_id != ?`, bookID, seriesID); err != nil {
		return fmt.Errorf("set primary series: demote siblings: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE series_books SET primary_series = 1 WHERE book_id = ? AND series_id = ?`, bookID, seriesID); err != nil {
		return fmt.Errorf("set primary series: promote: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("set primary series: %w", err)
	}
	return nil
}

// GetBookBySeriesPosition finds the single "wanted" book at the given position
// within any series whose title matches seriesTitle (case-insensitive, trimmed).
// Returns nil when no match is found or when the result is ambiguous (more than
// one book matches), to avoid false-positive reconciliation.
func (r *SeriesRepo) GetBookBySeriesPosition(ctx context.Context, seriesTitle, position string) (*models.Book, error) {
	rows, err := r.db.QueryContext(ctx,
		"SELECT id FROM series WHERE lower(trim(title)) = lower(trim(?))", seriesTitle)
	if err != nil {
		return nil, fmt.Errorf("series title lookup: %w", err)
	}
	defer rows.Close()

	var seriesIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		seriesIDs = append(seriesIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(seriesIDs) == 0 {
		return nil, nil
	}

	var found []*models.Book
	for _, sid := range seriesIDs {
		row := r.db.QueryRowContext(ctx, `
			SELECT b.id, b.foreign_id, b.author_id, b.title, b.sort_title, b.status,
			       b.monitored, b.image_url, b.release_date, b.language, b.media_type,
			       b.created_at, b.updated_at
			FROM series_books sb
			JOIN books b ON b.id = sb.book_id
			WHERE sb.series_id = ? AND sb.position_in_series = ? AND b.status = 'wanted'`, sid, position)
		var b models.Book
		var monitored int
		var releaseDate sql.NullTime
		err := row.Scan(&b.ID, &b.ForeignID, &b.AuthorID, &b.Title, &b.SortTitle, &b.Status,
			&monitored, &b.ImageURL, &releaseDate, &b.Language, &b.MediaType, &b.CreatedAt, &b.UpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("series book scan: %w", err)
		}
		b.Monitored = monitored == 1
		if releaseDate.Valid {
			b.ReleaseDate = &releaseDate.Time
		}
		found = append(found, &b)
	}
	if len(found) != 1 {
		return nil, nil
	}
	return found[0], nil
}

// SearchTitles returns up to limit series whose title contains every word of
// query, best match first, for the header library search (#2551). userID 0 is
// unscoped; otherwise only series with at least one book the caller may see
// (owned by them or unowned, the include-NULL tier every list uses) qualify,
// so a series made entirely of another user's books never surfaces its title.
//
// The series table has no search_key column (migration 083 folded books,
// authors and aliases only), and the fold is Go code, so the match runs in Go
// over the id/title pairs rather than in SQL. Series counts are small next to
// books, the query is two columns, and that is cheaper than a migration plus
// a backfill for one typeahead. Ranking follows the tiers in searchrank.go:
// the whole field, a leading whole word, a whole word anywhere, a leading
// fragment, a fragment anywhere, and finally rows matched only word by word.
func (r *SeriesRepo) SearchTitles(ctx context.Context, query string, userID int64, limit int) ([]models.Series, error) {
	folded := textutil.FoldForSearch(query)
	if folded == "" || limit <= 0 {
		return []models.Series{}, nil
	}
	tokens := searchTokens(folded)

	q := "SELECT id, title FROM series"
	var args []any
	if userID != 0 {
		q += " WHERE EXISTS (SELECT 1 FROM series_books sb JOIN books b ON b.id = sb.book_id" +
			" WHERE sb.series_id = series.id AND (b.owner_user_id = ? OR b.owner_user_id IS NULL))"
		args = append(args, userID)
	}
	rows, err := r.db.QueryContext(ctx, q+" ORDER BY title", args...)
	if err != nil {
		return nil, fmt.Errorf("search series: %w", err)
	}
	defer rows.Close()

	type ranked struct {
		s    models.Series
		tier int
	}
	var hits []ranked
	for rows.Next() {
		var s models.Series
		if err := rows.Scan(&s.ID, &s.Title); err != nil {
			return nil, fmt.Errorf("scan series title: %w", err)
		}
		key := textutil.FoldForSearch(s.Title)
		tier, ok := seriesTitleTier(key, folded, tokens)
		if !ok {
			continue
		}
		hits = append(hits, ranked{s: s, tier: tier})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Stable, so equal tiers keep the title order the query produced.
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].tier != hits[j].tier {
			return hits[i].tier < hits[j].tier
		}
		return len(hits[i].s.Title) < len(hits[j].s.Title)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]models.Series, len(hits))
	for i, h := range hits {
		out[i] = h.s
	}
	return out, nil
}

// seriesTitleTier reports the searchrank.go tier of a folded title against a
// folded query, and false when a token of the query is missing from it.
func seriesTitleTier(key, folded string, tokens []string) (int, bool) {
	for _, tok := range tokens {
		if !strings.Contains(key, tok) {
			return 0, false
		}
	}
	padded := " " + key + " "
	switch {
	case key == folded:
		return 0, true
	case strings.HasPrefix(padded, " "+folded+" "):
		return 1, true
	case strings.Contains(padded, " "+folded+" "):
		return 2, true
	case strings.HasPrefix(key, folded):
		return 3, true
	case strings.Contains(padded, " "+folded):
		return 4, true
	case strings.Contains(key, folded):
		return 5, true
	default:
		return searchRankTiers, true
	}
}
