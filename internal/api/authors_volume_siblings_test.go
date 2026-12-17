package api

import (
	"context"
	"slices"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// volumeSyncFixture is one author in a fresh database with the catalogue sync
// wired to a stub provider.
type volumeSyncFixture struct {
	ctx    context.Context
	books  *db.BookRepo
	author *models.Author
	h      *AuthorHandler
	stub   *stubMetaProvider
}

func newVolumeSyncFixture(t *testing.T, monitored bool) *volumeSyncFixture {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	author := &models.Author{
		ForeignID: "OL3086289A", Name: "Drew Hayes", SortName: "Hayes, Drew",
		MetadataProvider: "openlibrary", Monitored: monitored,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	stub := &stubMetaProvider{}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub),
		db.NewSettingsRepo(database), db.NewMetadataProfileRepo(database), nil)
	return &volumeSyncFixture{ctx: ctx, books: bookRepo, author: author, h: h, stub: stub}
}

func volumeWork(id, title string) models.Book {
	return models.Book{
		ForeignID: id, Title: title, SortTitle: title, Language: "eng",
		MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted,
		MetadataProvider: "openlibrary",
	}
}

func (f *volumeSyncFixture) addRow(t *testing.T, id, title string) *models.Book {
	t.Helper()
	b := volumeWork(id, title)
	b.AuthorID = f.author.ID
	b.Genres = []string{}
	if err := f.books.Create(f.ctx, &b); err != nil {
		t.Fatal(err)
	}
	return &b
}

func (f *volumeSyncFixture) titles(t *testing.T) []string {
	t.Helper()
	rows, err := f.books.ListByAuthor(f.ctx, f.author.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(rows))
	for i := range rows {
		out[i] = rows[i].Title
	}
	slices.Sort(out)
	return out
}

// TestFetchAuthorBooks_BareRecordBesideNumberedVolumes is the half of #4500
// the OpenLibrary client cannot settle. When a record of a numbered set
// reaches the sync with the plain title (its sampled editions carry no
// number, or the editions lookup failed), the title index used to accept the
// one-sided subtitle and bind it to whichever numbered sibling the run saw
// first, or bind the numbered ones to it.
func TestFetchAuthorBooks_BareRecordBesideNumberedVolumes(t *testing.T) {
	year := func(n string) models.Book { return volumeWork("OL"+n+"W", "Super Powereds: Year "+n) }
	bare := volumeWork("OL1W", "Super Powereds")

	tests := []struct {
		name     string
		existing [][2]string // foreign id, title
		works    []models.Book
		want     []string
	}{
		{
			name:  "bare record after a numbered one",
			works: []models.Book{year("2"), bare, year("3"), year("4")},
			want:  []string{"Super Powereds", "Super Powereds: Year 2", "Super Powereds: Year 3", "Super Powereds: Year 4"},
		},
		{
			name:  "bare record first",
			works: []models.Book{bare, year("2"), year("3"), year("4")},
			want:  []string{"Super Powereds", "Super Powereds: Year 2", "Super Powereds: Year 3", "Super Powereds: Year 4"},
		},
		{
			name:  "two bare records still merge with each other",
			works: []models.Book{year("2"), bare, volumeWork("OL9W", "Super Powereds"), year("3")},
			want:  []string{"Super Powereds", "Super Powereds: Year 2", "Super Powereds: Year 3"},
		},
		{
			name:     "library row with the plain title and no provider id",
			existing: [][2]string{{"abs:item-1", "Super Powereds"}},
			works:    []models.Book{year("2"), year("3")},
			want:     []string{"Super Powereds", "Super Powereds: Year 2", "Super Powereds: Year 3"},
		},
		{
			name:     "numbered rows in the library, bare record incoming",
			existing: [][2]string{{"OL2W", "Super Powereds: Year 2"}, {"OL3W", "Super Powereds: Year 3"}},
			works:    []models.Book{year("2"), year("3"), bare},
			want:     []string{"Super Powereds", "Super Powereds: Year 2", "Super Powereds: Year 3"},
		},
		// The other side: a one-sided subtitle is still one book wherever the
		// title has no numbered set.
		{
			name:     "subtitled row, plain record",
			existing: [][2]string{{"abs:dune", "Dune: A Novel"}},
			works:    []models.Book{volumeWork("OL20W", "Dune")},
			want:     []string{"Dune: A Novel"},
		},
		{
			name:  "plain and subtitled records of one work",
			works: []models.Book{volumeWork("OL20W", "Dune"), volumeWork("OL21W", "Dune: A Novel")},
			want:  []string{"Dune"},
		},
		{
			name:     "a single numbered record is not a set",
			existing: [][2]string{{"abs:saga", "Saga"}},
			works:    []models.Book{volumeWork("OL30W", "Saga: Volume 1")},
			want:     []string{"Saga"},
		},
		{
			name:     "two records of the same volume are not a set",
			existing: [][2]string{{"abs:saga", "Saga"}},
			works:    []models.Book{volumeWork("OL30W", "Saga: Volume 1"), volumeWork("OL31W", "Saga: volume 1")},
			want:     []string{"Saga"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newVolumeSyncFixture(t, true)
			for _, row := range tt.existing {
				f.addRow(t, row[0], row[1])
			}
			f.stub.works = tt.works
			f.h.FetchAuthorBooks(f.author, false, models.MediaTypeEbook)

			if got := f.titles(t); !slices.Equal(got, tt.want) {
				t.Errorf("books = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestFetchAuthorBooks_ExcludedBareTitleDoesNotBlockNumberedVolumes: excluding
// the merged "Super Powereds" book must not stop Year 2 and Year 3 from being
// created, and an ordinary one-sided subtitle is still covered by an exclusion.
func TestFetchAuthorBooks_ExcludedBareTitleDoesNotBlockNumberedVolumes(t *testing.T) {
	f := newVolumeSyncFixture(t, true)
	for _, row := range [][2]string{{"abs:sp", "Super Powereds"}, {"abs:dune", "Dune: A Novel"}} {
		b := f.addRow(t, row[0], row[1])
		if err := f.books.SetExcluded(f.ctx, b.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	f.stub.works = []models.Book{
		volumeWork("OL2W", "Super Powereds: Year 2"),
		volumeWork("OL3W", "Super Powereds: Year 3"),
		volumeWork("OL20W", "Dune"),
	}
	f.h.FetchAuthorBooks(f.author, false, models.MediaTypeEbook)

	want := []string{"Super Powereds: Year 2", "Super Powereds: Year 3"}
	if got := f.titles(t); !slices.Equal(got, want) {
		t.Errorf("books = %q, want %q", got, want)
	}
}

// TestRefreshAuthorBooks_RepairingAMergedVolumeSet runs the repair the #4500
// changelog entry describes for a library that an earlier release already
// merged: one "Super Powereds" row holding all four work ids as aliases.
func TestRefreshAuthorBooks_RepairingAMergedVolumeSet(t *testing.T) {
	works := []models.Book{
		volumeWork("OL1W", "Super Powereds: Year 1"),
		volumeWork("OL2W", "Super Powereds: Year 2"),
		volumeWork("OL3W", "Super Powereds: Year 3"),
		volumeWork("OL4W", "Super Powereds: Year 4"),
	}
	split := []string{"Super Powereds: Year 1", "Super Powereds: Year 2", "Super Powereds: Year 3", "Super Powereds: Year 4"}
	merged := []string{"Super Powereds"}

	// mergedLibrary builds the state the old release left behind, with one
	// unrelated book so the author is not the never-populated repair case.
	mergedLibrary := func(t *testing.T, f *volumeSyncFixture) *models.Book {
		t.Helper()
		row := f.addRow(t, "OL2W", "Super Powereds")
		for _, id := range []string{"OL1W", "OL3W", "OL4W"} {
			if err := f.books.UpsertBookIdentifier(f.ctx, row.ID, id); err != nil {
				t.Fatal(err)
			}
		}
		f.stub.works = works
		return row
	}
	deleteBook := func(t *testing.T, f *volumeSyncFixture, id int64) {
		t.Helper()
		if _, err := NewBookHandler(f.books, nil, nil, nil).deleteBookCore(f.ctx, id, false); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a refresh alone leaves the merged book", func(t *testing.T) {
		f := newVolumeSyncFixture(t, true)
		mergedLibrary(t, f)
		f.h.RefreshAuthorBooks(f.author, false, models.MediaTypeEbook)
		if got := f.titles(t); !slices.Equal(got, merged) {
			t.Errorf("books = %q, want %q", got, merged)
		}
	})

	t.Run("monitored author: delete then refresh", func(t *testing.T) {
		f := newVolumeSyncFixture(t, true)
		row := mergedLibrary(t, f)
		deleteBook(t, f, row.ID)
		// The aliases have to go with the row, or the four works would keep
		// resolving to a book that no longer exists.
		for _, id := range []string{"OL1W", "OL2W", "OL3W", "OL4W"} {
			if b, err := f.books.GetByAnyForeignID(f.ctx, id); err != nil || b != nil {
				t.Fatalf("id %s still resolves after the delete: %+v, %v", id, b, err)
			}
		}
		f.h.RefreshAuthorBooks(f.author, false, models.MediaTypeEbook)
		if got := f.titles(t); !slices.Equal(got, split) {
			t.Errorf("books = %q, want %q", got, split)
		}
	})

	t.Run("unmonitored author: delete then refresh adds nothing", func(t *testing.T) {
		f := newVolumeSyncFixture(t, false)
		row := mergedLibrary(t, f)
		deleteBook(t, f, row.ID)
		f.h.RefreshAuthorBooks(f.author, false, models.MediaTypeEbook)
		if got := f.titles(t); len(got) != 0 {
			t.Errorf("books = %q, want none: an unmonitored author takes no new books on refresh", got)
		}
	})

	t.Run("monitored author with new books off: delete then refresh adds nothing", func(t *testing.T) {
		f := newVolumeSyncFixture(t, true)
		f.author.MonitorNewItems = models.AuthorMonitorNewItemsNone
		row := mergedLibrary(t, f)
		deleteBook(t, f, row.ID)
		f.h.RefreshAuthorBooks(f.author, false, models.MediaTypeEbook)
		if got := f.titles(t); len(got) != 0 {
			t.Errorf("books = %q, want none", got)
		}
	})
}

// TestRefreshAuthorBooks_VolumeSetLeavesOtherSubtitlesAlone: a numbered set
// under a title only separates the numbered titles from the plain one. A
// subtitle that describes the book ("A Novel", "The Complete and Uncut
// Edition") is still the plain title's own book, a subtitle that numbers an
// edition is not a volume, and a book made by hand is still left alone.
func TestRefreshAuthorBooks_VolumeSetLeavesOtherSubtitlesAlone(t *testing.T) {
	tests := []struct {
		name     string
		existing [][2]string // foreign id, title
		works    []models.Book
		want     []string
	}{
		{
			name:     "descriptive subtitle in the library, plain record and volumes incoming",
			existing: [][2]string{{"abs:stand", "The Stand: The Complete and Uncut Edition"}},
			works: []models.Book{
				volumeWork("OL40W", "The Stand"),
				volumeWork("OL41W", "The Stand: Volume 1"),
				volumeWork("OL42W", "The Stand: Volume 2"),
			},
			want: []string{"The Stand: The Complete and Uncut Edition", "The Stand: Volume 1", "The Stand: Volume 2"},
		},
		{
			name:     "plain title in the library, descriptive subtitle and volumes incoming",
			existing: [][2]string{{"abs:1q84", "1Q84"}},
			works: []models.Book{
				volumeWork("OL50W", "1Q84: A Novel"),
				volumeWork("OL51W", "1Q84: Volume 1"),
				volumeWork("OL52W", "1Q84: Volume 2"),
			},
			want: []string{"1Q84", "1Q84: Volume 1", "1Q84: Volume 2"},
		},
		{
			name:     "numbered editions are not volumes",
			existing: [][2]string{{"abs:calc", "Calculus"}},
			works:    []models.Book{volumeWork("OL60W", "Calculus: Edition 7"), volumeWork("OL61W", "Calculus: Edition 8")},
			want:     []string{"Calculus"},
		},
		{
			name:     "a book made by hand keeps numbered works out, as before",
			existing: [][2]string{{"manual:1", "Super Powereds"}},
			works:    []models.Book{volumeWork("OL2W", "Super Powereds: Year 2"), volumeWork("OL3W", "Super Powereds: Year 3")},
			want:     []string{"Super Powereds"},
		},
		{
			// The set exists in the library alone: the fetch has no numbered
			// title, so only the stored rows can say that "Saga" is one.
			name:     "set formed by library rows only",
			existing: [][2]string{{"abs:s1", "Saga: Volume 1"}, {"abs:s2", "Saga: Volume 2"}},
			works:    []models.Book{volumeWork("OL70W", "Saga")},
			want:     []string{"Saga", "Saga: Volume 1", "Saga: Volume 2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newVolumeSyncFixture(t, true)
			for _, row := range tt.existing {
				f.addRow(t, row[0], row[1])
			}
			f.stub.works = tt.works
			f.h.RefreshAuthorBooks(f.author, false, models.MediaTypeEbook)

			if got := f.titles(t); !slices.Equal(got, tt.want) {
				t.Errorf("books = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRefreshAuthorBooks_ExcludedNumberedVolumeKeepsThePlainRecordOut is the
// other direction of the exclusion rule. The plain record may be the very
// volume the user excluded, so an excluded "Saga: Volume 1" keeps a plain
// "Saga" out as it always did, while "Saga: Volume 2" is still created.
func TestRefreshAuthorBooks_ExcludedNumberedVolumeKeepsThePlainRecordOut(t *testing.T) {
	f := newVolumeSyncFixture(t, true)
	b := f.addRow(t, "abs:1", "Saga: Volume 1")
	if err := f.books.SetExcluded(f.ctx, b.ID, true); err != nil {
		t.Fatal(err)
	}
	f.stub.works = []models.Book{volumeWork("OL70W", "Saga"), volumeWork("OL72W", "Saga: Volume 2")}
	f.h.RefreshAuthorBooks(f.author, false, models.MediaTypeEbook)

	want := []string{"Saga: Volume 2"}
	if got := f.titles(t); !slices.Equal(got, want) {
		t.Errorf("books = %q, want %q", got, want)
	}
}
