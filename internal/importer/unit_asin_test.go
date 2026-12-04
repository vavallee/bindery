package importer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

func writeTagged(t *testing.T, path, asin string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buildID3v23("Chapter", "Carrie Summers", asin), 0o600); err != nil {
		t.Fatal(err)
	}
}

// seedSibling adds a book by the same author as b, with the given ASIN.
func seedSibling(t *testing.T, books *db.BookRepo, ctx context.Context, b *models.Book, title, asin string) *models.Book {
	t.Helper()
	sib := &models.Book{AuthorID: b.AuthorID, Title: title, ForeignID: "lb-" + title, ASIN: asin, Status: "wanted"}
	if err := books.Create(ctx, sib); err != nil {
		t.Fatal(err)
	}
	return sib
}

func TestIsASINNumeric(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		"177424845X": true,
		"0306406152": true,
		"1774248450": false, // wrong check digit
		"1234567890": false,
		"0000000000": false,
		"1111111111": false,
		"17742484X5": false,
		"177424845x": false,
	} {
		if got := isASIN(in); got != want {
			t.Errorf("isASIN(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestNameASIN(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Citadel of Smoke - Carrie Summers [B07X7KKYSC]": "B07X7KKYSC",
		"Some Book [177424845X]":                         "177424845X",
		"Some Book [177424845X].m4b":                     "177424845X",
		"THE NEW BEGINNINGS [B07X7KKYSC]":                "B07X7KKYSC",
		"THE NEW BEGINNINGS":                             "",
		// Ordinary numbers are not ids: unbracketed, or a failed check digit.
		"Some Book 177424845X":   "",
		"Some Book 0306406152":   "",
		"Some Book [1234567890]": "",
		"Some Book (2019)":       "",
	} {
		if got := nameASIN("/in/" + name); got != want {
			t.Errorf("nameASIN(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestLookupBatchLayout_ASIN(t *testing.T) {
	t.Parallel()
	s, books, authors, ctx := scannerFixture(t, t.TempDir())
	root := t.TempDir()
	in := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }

	tagged := in("tagged.mp3")
	writeTagged(t, tagged, "B07X7KKYSC")
	numeric := in("Citadel of Smoke - Carrie Summers.mp3")
	writeTagged(t, numeric, "177424845X")
	named := in("Citadel of Smoke [B07X7KKYSC]")
	writeTagged(t, filepath.Join(named, "01.mp3"), "")
	both := in("Title [B000000001]")
	writeTagged(t, filepath.Join(both, "01.mp3"), "B000000002")
	discs := in("Discs")
	writeTagged(t, filepath.Join(discs, "CD1", "01.mp3"), "B000000003")
	writeTagged(t, filepath.Join(discs, "CD2", "01.mp3"), "B000000003")
	writeFileAt(t, filepath.Join(discs, "CD2", "._01.mp3"))
	// Several books loose in one folder: no track speaks for the others.
	mixed := in("Mixed")
	writeTagged(t, filepath.Join(mixed, "a.mp3"), "B000000004")
	writeTagged(t, filepath.Join(mixed, "b.mp3"), "B000000005")
	partly := in("Partly")
	writeTagged(t, filepath.Join(partly, "a.mp3"), "B000000004")
	writeTagged(t, filepath.Join(partly, "b.mp3"), "")
	ebook := in("Ebook [B07X7KKYSC].epub")
	writeFileAt(t, ebook)

	paths := []string{tagged, numeric, named, both, discs, mixed, partly, ebook}
	want := []string{"B07X7KKYSC", "177424845X", "B07X7KKYSC", "B000000002", "B000000003", "", "", ""}
	res, err := s.LookupBatchLayout(ctx, root, paths)
	if err != nil {
		t.Fatal(err)
	}
	for i := range paths {
		if res[i].ASIN != want[i] {
			t.Errorf("%s: ASIN = %q, want %q", filepath.Base(paths[i]), res[i].ASIN, want[i])
		}
		if res[i].Match != "none" {
			t.Errorf("%s: match = %q, want none with an empty catalogue", filepath.Base(paths[i]), res[i].Match)
		}
	}

	// A catalogue book carrying the tag's ASIN is matched, whatever the names say.
	book := seedLayoutBook(t, books, authors, ctx, "Carrie Summers", "Citadel of Smoke")
	book.ASIN = "177424845X"
	if err := books.Update(ctx, book); err != nil {
		t.Fatal(err)
	}
	res, err = s.LookupBatchLayout(ctx, root, []string{numeric})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Match != "confident" || res[0].Book == nil || res[0].Book.ID != book.ID {
		t.Errorf("match = %q book = %v, want confident id=%d", res[0].Match, res[0].Book, book.ID)
	}
}

// m4bASIN is an M4B as real taggers write it: moov/udta/meta/ilst holding a
// "----" atom whose data atoms carry a type and four locale bytes.
func m4bASIN(values ...string) []byte {
	body := [][]byte{
		atom("mean", []byte{0, 0, 0, 0}, []byte("com.apple.iTunes")),
		atom("name", []byte{0, 0, 0, 0}, []byte("ASIN")),
	}
	for _, v := range values {
		body = append(body, dataAtom(1, []byte(v)))
	}
	return mp4File(atom("----", body...))
}

func TestReadAudioTags_MP4ASIN(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		values []string
		want   string
	}{
		"one value":    {[]string{"B07X7KKYSC"}, "B07X7KKYSC"},
		"numeric":      {[]string{"177424845X"}, "177424845X"},
		"two values":   {[]string{"B07X7KKYSC", "B07X7KKYSC"}, "B07X7KKYSC"},
		"junk first":   {[]string{"n/a", "B07X7KKYSC"}, "B07X7KKYSC"},
		"not an asin":  {[]string{"n/a"}, ""},
		"placeholder":  {[]string{"0000000000"}, ""},
		"nul trailing": {[]string{"B07X7KKYSC\x00"}, "B07X7KKYSC"},
	} {
		got, err := readAudioTagsFrom(bytes.NewReader(m4bASIN(tc.values...)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.ASIN != tc.want {
			t.Errorf("%s: ASIN = %q, want %q", name, got.ASIN, tc.want)
		}
	}
}

func TestLookupBatchLayout_UnprovenTagASIN(t *testing.T) {
	t.Parallel()
	s, books, authors, ctx := scannerFixture(t, t.TempDir())
	dune := seedLayoutBook(t, books, authors, ctx, "Frank Herbert", "Dune")
	sparrow := seedLayoutBook(t, books, authors, ctx, "Mary Doria Russell", "The Sparrow")
	other := seedLayoutBook(t, books, authors, ctx, "Carrie Summers", "Citadel of Smoke")
	other.ASIN = "B07X7KKYSC"
	if err := books.Update(ctx, other); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	file := func(name, asin string) string {
		p := filepath.Join(root, name)
		writeTagged(t, p, asin)
		return p
	}
	lookup := func(paths ...string) []LookupResult {
		t.Helper()
		res, err := s.LookupBatchLayout(ctx, root, paths)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	ids := func(bs []models.Book) (out []int64) {
		for _, b := range bs {
			out = append(out, b.ID)
		}
		return out
	}
	wantChoice := func(r LookupResult, want ...int64) {
		t.Helper()
		if r.Match != "ambiguous" || r.Book != nil || !slices.Equal(ids(r.Candidates), want) {
			t.Errorf("%s: match = %q book = %v candidates = %v, want ambiguous %v", r.ParsedTitle, r.Match, r.Book, ids(r.Candidates), want)
		}
	}
	wantConfident := func(r LookupResult) {
		t.Helper()
		if r.Match != "confident" || r.Book == nil || r.Book.ID != other.ID {
			t.Errorf("%s: match = %q book = %v, want confident id=%d", r.ParsedTitle, r.Match, r.Book, other.ID)
		}
	}

	// The tag points at another book than the name does.
	res := lookup(file("Dune - Frank Herbert.mp3", "B07X7KKYSC"), file("The Sparrow - Mary Doria Russell.mp3", "B07X7KKYSC"))
	wantChoice(res[0], other.ID, dune.ID)
	wantChoice(res[1], other.ID, sparrow.ID)

	// Agreement, either way round, and a name carrying the same ASIN.
	wantConfident(lookup(file("Citadel of Smoke - Carrie Summers.mp3", "B07X7KKYSC"))[0])
	wantConfident(lookup(file("Carrie Summers - Citadel of Smoke.mp3", "B07X7KKYSC"))[0])
	wantConfident(lookup(file("Whatever [B07X7KKYSC].mp3", "B07X7KKYSC"))[0])

	// The titles differ only after a colon, so neither contradicts the book,
	// but one ASIN cannot be both. The unit whose name states the ASIN stays
	// matched.
	res = lookup(
		file("Citadel of Smoke: Book One.mp3", "B07X7KKYSC"),
		file("Citadel of Smoke: Book Two.mp3", "B07X7KKYSC"),
		file("Third [B07X7KKYSC].mp3", "B07X7KKYSC"),
	)
	wantChoice(res[0], other.ID)
	wantChoice(res[1], other.ID)
	wantConfident(res[2])

	// One unit alone, same author: only the title says it is another book.
	// Overlapping titles are not one work.
	herbert := seedSibling(t, books, ctx, dune, "Children of Dune", "B000000009")
	res = lookup(file("Dune - Frank Herbert.mp3", "B000000009"))
	wantChoice(res[0], herbert.ID, dune.ID)
}

func TestTagASINContradicted(t *testing.T) {
	t.Parallel()
	book := models.Book{Title: "Children of Dune", AuthorID: 1}
	names := map[int64]string{1: "Frank Herbert"}
	for name, tc := range map[string]struct {
		title, author string
		want          bool
	}{
		"same":                {"Children of Dune", "Frank Herbert", false},
		"overlapping title":   {"Dune", "Frank Herbert", true},
		"subtitle dropped":    {"Children of Dune: Book Three", "", false},
		"annotation":          {"Children of Dune (Unabridged)", "", false},
		"other author":        {"Children of Dune", "Mary Doria Russell", true},
		"no evidence":         {"", "", false},
		"backwards name":      {"Frank Herbert", "Children of Dune", false},
		"title only":          {"Children of Dune", "", false},
		"author only matches": {"", "Frank Herbert", false},
	} {
		if got := tagASINContradicted(book, tc.title, tc.author, names); got != tc.want {
			t.Errorf("%s: contradicted = %v, want %v", name, got, tc.want)
		}
	}
}

// A tag that names another book than the folders do is a hint, not a match
// (#4200). M4B tags are read since the fix above, which is what exposed this.
func TestScanLibrary_TagASINContradictedByFolders(t *testing.T) {
	libDir := t.TempDir()
	p := filepath.Join(libDir, "Frank Herbert", "Dune", "Dune.m4b")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, m4bASIN("B000000009"), 0o600); err != nil {
		t.Fatal(err)
	}

	s, books, authors, ctx := scannerFixture(t, libDir)
	dune := seedLayoutBook(t, books, authors, ctx, "Frank Herbert", "Dune")
	children := seedSibling(t, books, ctx, dune, "Children of Dune", "B000000009")

	s.ScanLibrary(ctx)

	got, err := books.GetByID(ctx, children.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.AudiobookFilePath != "" {
		t.Errorf("Children of Dune was given %q on the strength of a tag the folders contradict", got.AudiobookFilePath)
	}
	got, err = books.GetByID(ctx, dune.ID)
	if err != nil {
		t.Fatal(err)
	}
	// An audiobook is recorded as its folder.
	if want := filepath.Dir(p); got.AudiobookFilePath != want {
		t.Errorf("Dune AudiobookFilePath = %q, want %q", got.AudiobookFilePath, want)
	}
}

func TestScanLibrary_NumericTagKeepsNameB0ASIN(t *testing.T) {
	libDir := t.TempDir()
	p := filepath.Join(libDir, "Download", "part1 [B07X7KKYSC].mp3")
	writeTagged(t, p, "177424845X")

	s, books, authors, ctx := scannerFixture(t, libDir)
	book := seedLayoutBook(t, books, authors, ctx, "Carrie Summers", "Citadel of Smoke")
	book.ASIN = "B07X7KKYSC"
	if err := books.Update(ctx, book); err != nil {
		t.Fatal(err)
	}

	s.ScanLibrary(ctx)

	got, err := books.GetByID(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.AudiobookFilePath != p {
		t.Errorf("AudiobookFilePath = %q, want %q", got.AudiobookFilePath, p)
	}
	if id := unitASIN(p); id.asin != "B07X7KKYSC" || id.fromTag {
		t.Errorf("unitASIN = %+v, want the name's B07X7KKYSC", id)
	}
}
