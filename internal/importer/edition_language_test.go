package importer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

func TestResolveCalibreEdition_PrefersBookLanguage(t *testing.T) {
	ed := func(title, language string) models.Edition {
		return models.Edition{Title: title, Language: language, Publisher: title}
	}
	noMetadata := models.Edition{Title: "bare"}
	for _, tc := range []struct {
		name     string
		language string
		editions []models.Edition
		want     string
	}{
		{"translation listed first", "eng", []models.Edition{ed("czech", "cze"), ed("english", "eng"), ed("english 2", "eng")}, "english"},
		{"own language beats an earlier unknown", "eng", []models.Edition{ed("unknown", ""), ed("english", "eng")}, "english"},
		{"unknown beats a translation", "eng", []models.Edition{ed("czech", "cze"), ed("unknown", ""), ed("unknown 2", "")}, "unknown"},
		{"undetermined counts as unknown", "eng", []models.Edition{ed("czech", "cze"), ed("undetermined", "und")}, "undetermined"},
		{"codes are normalised", "en", []models.Edition{ed("czech", "cze"), ed("english", "eng")}, "english"},
		{"only translations keeps the first", "eng", []models.Edition{ed("czech", "cze"), ed("german", "ger")}, "czech"},
		{"book language unknown keeps the first", "", []models.Edition{ed("czech", "cze"), ed("unknown", ""), ed("english", "eng")}, "czech"},
		{"editions without metadata are passed over", "eng", []models.Edition{noMetadata, ed("czech", "cze")}, "czech"},
		{"no metadata anywhere keeps the first", "eng", []models.Edition{noMetadata}, "bare"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, book, editions := editionLanguageFixture(t, tc.language, tc.editions)
			got := s.resolveCalibreEdition(t.Context(), nil, book)
			if got == nil || got.Title != tc.want {
				t.Fatalf("edition = %+v, want %q", got, tc.want)
			}

			// An edition the user selected still wins, whatever its language.
			for i := range editions {
				book.SelectedEditionID = &editions[i].ID
				if got := s.resolveCalibreEdition(t.Context(), nil, book); got == nil || got.ID != editions[i].ID {
					t.Errorf("selected edition %q lost to %+v", editions[i].Title, got)
				}
			}
		})
	}
}

func editionLanguageFixture(t *testing.T, language string, editions []models.Edition) (*Scanner, *models.Book, []models.Edition) {
	t.Helper()
	book := &models.Book{
		ForeignID: "OL-edition-lang", Title: "Recursion", SortTitle: "recursion",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Language: language,
	}
	s, _, _, _, _, database := languageFixtureDB(t, t.TempDir(), book)
	repo := db.NewEditionRepo(database)
	s.WithEditions(repo)
	for i := range editions {
		editions[i].ForeignID = "E-" + editions[i].Title
		editions[i].BookID = book.ID
		if err := repo.Upsert(t.Context(), &editions[i]); err != nil {
			t.Fatal(err)
		}
	}
	return s, book, editions
}

// A provider can list a translation before the editions in the book's own
// language. Reorganize wrote that translation's ISBN, publisher and language
// into the metadata.opf of a book Bindery itself has as English.
func TestReorganizeOPF_TranslationListedFirst(t *testing.T) {
	env, libraryDir, _, ctx := reorgFixture(t)
	setOPF(t, env, "true")
	book, p, fileID := placedBook(t, env, libraryDir)
	if err := env.books.SetLanguage(ctx, book.ID, "eng"); err != nil {
		t.Fatal(err)
	}
	env.s.WithEditions(env.editions)
	for _, e := range []*models.Edition{
		{ForeignID: "E-cze", BookID: book.ID, Title: "Moje kniha", Language: "cze", Publisher: "Host", ISBN13: strPtr("9788075776297")},
		{ForeignID: "E-eng", BookID: book.ID, Title: "My Book", Language: "eng", Publisher: "Worldbuilders Press", ISBN13: strPtr("9781680680591")},
	} {
		if err := env.editions.Upsert(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	if res := env.s.ApplyReorganize(ctx, []int64{fileID}); res[0].Sidecar != ReorgSidecarWritten {
		t.Fatalf("apply = %+v, want the sidecar written", res[0])
	}
	wantSidecarEdition(t, filepath.Dir(p), "en", "Worldbuilders Press", "9781680680591")
}

// The file's own language replaces the provider's at import (#1933), after the
// edition was first picked. The sidecar has to describe an edition in the
// language the book ends up with.
func TestTryImportInternal_SidecarEditionFollowsCorrectedLanguage(t *testing.T) {
	downloadPath := t.TempDir()
	writeEpubWithLanguage(t, filepath.Join(downloadPath, "Recursion.epub"), "es")
	book := &models.Book{
		ForeignID: "OL-lang-sidecar", Title: "Recursion", SortTitle: "recursion",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Language: "eng",
	}
	s, dl, books, _, ctx, database := languageFixtureDB(t, t.TempDir(), book)
	settings, editions := db.NewSettingsRepo(database), db.NewEditionRepo(database)
	s.WithSettings(settings).WithEditions(editions)
	if err := settings.Set(ctx, "import.write_opf_sidecar", "true"); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*models.Edition{
		{ForeignID: "E-eng", BookID: book.ID, Title: "Recursion", Language: "eng", Publisher: "Crown", ISBN13: strPtr("9781524759780")},
		{ForeignID: "E-spa", BookID: book.ID, Title: "Recursión", Language: "spa", Publisher: "Nocturna", ISBN13: strPtr("9788417834593")},
	} {
		if err := editions.Upsert(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	s.tryImportInternal(ctx, dl, downloadPath, "qbittorrent", "abc123", "", nil, nil)

	files, err := books.ListFiles(ctx, book.ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("files = %+v, err %v, want one imported file", files, err)
	}
	wantSidecarEdition(t, filepath.Dir(files[0].Path), "es", "Nocturna", "9788417834593")
}

func wantSidecarEdition(t *testing.T, dir, language, publisher, isbn string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "metadata.opf"))
	if err != nil {
		t.Fatal(err)
	}
	p := parseOPFProbe(t, data)
	if p.Metadata.Language != language || p.Metadata.Publisher != publisher {
		t.Errorf("language, publisher = %q, %q, want %q, %q", p.Metadata.Language, p.Metadata.Publisher, language, publisher)
	}
	got := ""
	for _, id := range p.Metadata.Identifiers {
		if id.Scheme == "ISBN" {
			got = id.Value
		}
	}
	if got != isbn {
		t.Errorf("ISBN = %q, want %q", got, isbn)
	}
}
