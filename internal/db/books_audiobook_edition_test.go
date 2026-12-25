package db

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func TestSetAudiobookEdition(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	books := NewBookRepo(database)
	author := &models.Author{ForeignID: "OL-AE", Name: "AE", SortName: "AE", MetadataProvider: "ol", Monitored: true}
	if err := NewAuthorRepo(database).Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "hc:ae", AuthorID: author.ID, Title: "Signal", SortTitle: "Signal",
		Status: models.BookStatusWanted, Monitored: true, MediaType: models.MediaTypeAudiobook,
		MetadataProvider: "hardcover", Genres: []string{},
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetAudiobookEdition(ctx, 0, models.AudiobookEditionNone); err == nil {
		t.Fatal("book id 0 was accepted")
	}
	for _, bad := range []string{"NONE", "Available", "yes", " none"} {
		if err := books.SetAudiobookEdition(ctx, book.ID, bad); err == nil {
			t.Fatalf("value %q was accepted", bad)
		}
	}

	before, err := books.GetByID(ctx, book.ID)
	if err != nil || before == nil {
		t.Fatal(err)
	}
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	raw := audiobookEditionRaw(t, database, book.ID)
	if !raw.Valid || raw.String != models.AudiobookEditionNone {
		t.Fatalf("column = %#v, want none", raw)
	}
	locked, err := books.GetByID(ctx, book.ID)
	if err != nil || locked == nil {
		t.Fatal(err)
	}
	if locked.UpdatedAtRaw != before.UpdatedAtRaw {
		t.Fatalf("updated_at changed from %q to %q", before.UpdatedAtRaw, locked.UpdatedAtRaw)
	}
	if ok, err := books.UpdateIfUnchanged(ctx, locked, before.UpdatedAtRaw); err != nil || !ok {
		t.Fatalf("optimistic lock after the signal write: ok=%v err=%v", ok, err)
	}
	if got := audiobookEditionRaw(t, database, book.ID); !got.Valid || got.String != models.AudiobookEditionNone {
		t.Fatalf("full-row update stored %#v, want none", got)
	}

	if err := books.SetAudiobookEdition(ctx, book.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := audiobookEditionRaw(t, database, book.ID); got.Valid {
		t.Fatalf("empty value stored %q, want NULL", got.String)
	}
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionAvailable); err != nil {
		t.Fatal(err)
	}
	wiped, err := books.GetByID(ctx, book.ID)
	if err != nil || wiped == nil {
		t.Fatal(err)
	}
	wiped.AudiobookEdition = ""
	wiped.Description = "edited"
	if err := books.Update(ctx, wiped); err != nil {
		t.Fatal(err)
	}
	if got := audiobookEditionRaw(t, database, book.ID); !got.Valid || got.String != models.AudiobookEditionAvailable {
		t.Fatalf("save with a blank in-memory signal stored %#v, want available", got)
	}
}

func audiobookEditionRaw(t *testing.T, database *sql.DB, id int64) sql.NullString {
	t.Helper()
	var raw sql.NullString
	if err := database.QueryRow(`SELECT audiobook_edition FROM books WHERE id = ?`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestIDsWithNoAudiobookEdition_EmptyDoesNotQuery(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	books := NewBookRepo(database)
	database.Close()
	for _, ids := range [][]int64{nil, {}} {
		got, err := books.IDsWithNoAudiobookEdition(context.Background(), ids)
		if err != nil || len(got) != 0 {
			t.Fatalf("ids %v: got %v err %v, want an empty map and no query", ids, got, err)
		}
	}
}

func TestNoAudiobookEditionNote(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	books := NewBookRepo(database)
	author := &models.Author{ForeignID: "OL-NOTE", Name: "Note", SortName: "Note", MetadataProvider: "ol", Monitored: true}
	if err := NewAuthorRepo(database).Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	type row struct {
		title    string
		foreign  string
		provider string
		media    string
		asin     string
		narrator string
		duration int
		column   string // "" leaves the column NULL; otherwise the stored word
		path     string // books.audiobook_file_path
		file     string // book_files path; format audiobook unless ebookFile
		ebook    bool
		idProv   string
		want     bool
	}
	rows := []row{
		{title: "Bare", foreign: "hc:bare", provider: "hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone, want: true},
		{title: "Both", foreign: "hc:both", provider: "hardcover", media: models.MediaTypeBoth, column: models.AudiobookEditionNone, want: true},
		{title: "Prefix", foreign: "hc:prefix", provider: "", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone, want: true},
		{title: "Case", foreign: "hc:case", provider: "Hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone, want: true},
		{title: "Blank ASIN", foreign: "hc:blank-asin", provider: "hardcover", media: models.MediaTypeAudiobook, asin: "   ", column: models.AudiobookEditionNone, want: true},
		{title: "Blank Narrator", foreign: "hc:blank-narr", provider: "hardcover", media: models.MediaTypeAudiobook, narrator: "  ", column: models.AudiobookEditionNone, want: true},
		{title: "Negative", foreign: "hc:neg", provider: "hardcover", media: models.MediaTypeAudiobook, duration: -1, column: models.AudiobookEditionNone, want: true},
		{title: "Ebook File", foreign: "hc:ebook-file", provider: "hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone, file: "/lib/ebook.epub", ebook: true, want: true},
		{title: "Available", foreign: "hc:available", provider: "hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionAvailable},
		{title: "Unknown", foreign: "hc:unknown", provider: "hardcover", media: models.MediaTypeAudiobook},
		{title: "Ebook", foreign: "hc:ebook", provider: "hardcover", media: models.MediaTypeEbook, column: models.AudiobookEditionNone},
		{title: "ASIN", foreign: "hc:asin", provider: "hardcover", media: models.MediaTypeAudiobook, asin: "B001", column: models.AudiobookEditionNone},
		{title: "Narrator", foreign: "hc:narr", provider: "hardcover", media: models.MediaTypeAudiobook, narrator: "Nora", column: models.AudiobookEditionNone},
		{title: "Duration", foreign: "hc:dur", provider: "hardcover", media: models.MediaTypeAudiobook, duration: 90, column: models.AudiobookEditionNone},
		{title: "Stored File", foreign: "hc:stored", provider: "hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone, path: "/lib/stored.m4b"},
		{title: "File Row", foreign: "hc:filerow", provider: "hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone, file: "/lib/row.m4b"},
		{title: "Audible Provider", foreign: "hc:audible-prov", provider: "audible", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone},
		{title: "Audnex ID", foreign: "audnex:work", provider: "hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone},
		{title: "Audible Identifier", foreign: "hc:aud-id", provider: "hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone, idProv: "Audible"},
		{title: "Audnex Identifier", foreign: "hc:nx-id", provider: "hardcover", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone, idProv: "audnex"},
		{title: "OpenLibrary", foreign: "OL1W", provider: "openlibrary", media: models.MediaTypeAudiobook, column: models.AudiobookEditionNone},
	}

	var ids []int64
	var wantIDs []int64
	var wantTitles []string
	for _, row := range rows {
		b := &models.Book{
			ForeignID: row.foreign, AuthorID: author.ID, Title: row.title, SortTitle: row.title,
			Status: models.BookStatusWanted, Monitored: true, MediaType: row.media,
			MetadataProvider: row.provider, ASIN: row.asin, Narrator: row.narrator,
			DurationSeconds: row.duration, AudiobookFilePath: row.path, Genres: []string{},
		}
		if err := books.Create(ctx, b); err != nil {
			t.Fatalf("create %s: %v", row.title, err)
		}
		if row.column != "" {
			if err := books.SetAudiobookEdition(ctx, b.ID, row.column); err != nil {
				t.Fatal(err)
			}
		}
		if row.path != "" {
			if _, err := database.Exec(`UPDATE books SET audiobook_file_path = ? WHERE id = ?`, row.path, b.ID); err != nil {
				t.Fatal(err)
			}
		}
		if row.file != "" {
			format := "audiobook"
			if row.ebook {
				format = "ebook"
			}
			if _, err := database.Exec(`INSERT INTO book_files (book_id, format, path) VALUES (?, ?, ?)`, b.ID, format, row.file); err != nil {
				t.Fatal(err)
			}
		}
		if row.idProv != "" {
			if _, err := database.Exec(`INSERT INTO book_identifiers (book_id, provider, foreign_id) VALUES (?, ?, ?)`, b.ID, row.idProv, row.idProv+":"+row.foreign); err != nil {
				t.Fatal(err)
			}
		}
		ids = append(ids, b.ID)
		if row.want {
			wantIDs = append(wantIDs, b.ID)
			wantTitles = append(wantTitles, row.title)
		}
	}
	slices.Sort(wantTitles)

	flagged, err := books.IDsWithNoAudiobookEdition(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	var gotIDs []int64
	for id, ok := range flagged {
		if ok {
			gotIDs = append(gotIDs, id)
		}
	}
	slices.Sort(gotIDs)
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("flagged ids = %v, want %v", gotIDs, wantIDs)
	}

	titles := func(list []models.Book) []string {
		out := make([]string, len(list))
		for i, b := range list {
			out[i] = b.Title
		}
		slices.Sort(out)
		return out
	}
	only, total, err := books.ListPageFiltered(ctx, BookListFilter{Status: models.BookStatusWanted, NoAudioEdition: NoAudioEditionOnly}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != len(wantTitles) || !slices.Equal(titles(only), wantTitles) {
		t.Fatalf("only total %d titles %v, want %v", total, titles(only), wantTitles)
	}
	hide, hideTotal, err := books.ListPageFiltered(ctx, BookListFilter{Status: models.BookStatusWanted, NoAudioEdition: NoAudioEditionHide}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if hideTotal != len(rows)-len(wantTitles) {
		t.Fatalf("hide total %d, want %d", hideTotal, len(rows)-len(wantTitles))
	}
	for _, title := range titles(hide) {
		if slices.Contains(wantTitles, title) {
			t.Errorf("hide included %s", title)
		}
	}
	for _, filter := range []string{"", "maybe", "ONLY"} {
		_, n, err := books.ListPageFiltered(ctx, BookListFilter{Status: models.BookStatusWanted, NoAudioEdition: filter}, 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		if n != len(rows) {
			t.Errorf("filter %q total %d, want %d (no narrowing)", filter, n, len(rows))
		}
	}

	// The id query and the list filter name the same books.
	if len(flagged) != len(only) {
		t.Fatalf("id stamp %d rows, list filter %d", len(flagged), len(only))
	}
	for _, b := range only {
		if !flagged[b.ID] {
			t.Errorf("list returned %s but the id query did not", b.Title)
		}
	}
}

func TestMigrate150ExistingRowsStayUnknown(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	const file = "150_books_audiobook_edition.sql"
	content, err := migrationsFS.ReadFile("migrations/" + file)
	if err != nil {
		t.Fatal(err)
	}
	idx := strings.Index(string(content), "-- +migrate Down")
	if idx < 0 {
		t.Fatal("migration 150 has no Down section")
	}
	for _, stmt := range splitSQLStatements(string(content)[idx+len("-- +migrate Down"):]) {
		mustExec(t, database, stmt)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('books') WHERE name = 'audiobook_edition'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("Down left books.audiobook_edition in place")
	}

	books := NewBookRepo(database)
	author := &models.Author{ForeignID: "OL-M150", Name: "M150", SortName: "M150", MetadataProvider: "ol", Monitored: true}
	if err := NewAuthorRepo(database).Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "OL-OLD", AuthorID: author.ID, Title: "Already There", SortTitle: "Already There",
		Status: models.BookStatusWanted, Monitored: true, MediaType: models.MediaTypeAudiobook, Genres: []string{},
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	mustExec(t, database, `DELETE FROM schema_migrations WHERE version = ?`, migrationVersionForTest(t, file))
	if err := migrate(database); err != nil {
		t.Fatalf("migrate 150: %v", err)
	}
	if got := audiobookEditionRaw(t, database, book.ID); got.Valid {
		t.Fatalf("existing row after upgrade = %q, want NULL", got.String)
	}
	loaded, err := books.GetByID(ctx, book.ID)
	if err != nil || loaded == nil || loaded.AudiobookEdition != "" {
		t.Fatalf("scan after upgrade = %+v (%v), want empty", loaded, err)
	}
}
