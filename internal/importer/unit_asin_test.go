package importer

import (
	"os"
	"path/filepath"
	"testing"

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

func TestIsUnitASIN(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		"B07X7KKYSC":  true,
		"177424845X":  true,
		"0306406152":  true,
		"1774248450":  false, // wrong check digit
		"1234567890":  false,
		"0000000000":  false,
		"1111111111":  false,
		"17742484X5":  false,
		"177424845x":  false,
		"0-306-40615": false,
	} {
		if got := isUnitASIN(in); got != want {
			t.Errorf("isUnitASIN(%q) = %v, want %v", in, got, want)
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
	s, _, _, ctx := scannerFixture(t, t.TempDir())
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

}

// A tag ASIN, or a numeric one in a name, offers its library book and never
// decides the match. A "B..." ASIN written in the name matches as before.
func TestLookupBatchLayout_ASINCandidate(t *testing.T) {
	t.Parallel()
	s, books, authors, ctx := scannerFixture(t, t.TempDir())
	book := seedLayoutBook(t, books, authors, ctx, "Carrie Summers", "Citadel of Smoke")
	book.ASIN = "B07X7KKYSC"
	if err := books.Update(ctx, book); err != nil {
		t.Fatal(err)
	}
	numbered := &models.Book{AuthorID: book.AuthorID, Title: "Numbered", ForeignID: "lb-n", ASIN: "177424845X", Status: "wanted"}
	if err := books.Create(ctx, numbered); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	file := func(name, asin string) string {
		p := filepath.Join(root, name)
		writeTagged(t, p, asin)
		return p
	}
	paths := []string{
		// The tag agrees with the name, and still does not decide.
		file("Unrelated Words.mp3", "B07X7KKYSC"),
		file("Defiance of the Fall 2.mp3", "B07X7KKYSC"),
		file("Numbered Thing [177424845X].mp3", ""),
		// Written in the name: main's match.
		file("Whatever [B07X7KKYSC].mp3", ""),
		// The title match is confident without the ASIN, and stands.
		file("Numbered - Carrie Summers.mp3", "B07X7KKYSC"),
	}
	res, err := s.LookupBatchLayout(ctx, root, paths)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{book.ID, book.ID, numbered.ID} {
		r := res[i]
		if r.Match != "ambiguous" || r.Book != nil || len(r.Candidates) != 1 || r.Candidates[0].ID != want {
			t.Errorf("%s: match = %q book = %v candidates = %d, want ambiguous offering id=%d", filepath.Base(paths[i]), r.Match, r.Book != nil, len(r.Candidates), want)
		}
	}
	for i, want := range map[int]int64{3: book.ID, 4: numbered.ID} {
		if r := res[i]; r.Match != "confident" || r.Book == nil || r.Book.ID != want {
			t.Errorf("%s: match = %q, want confident id=%d", filepath.Base(paths[i]), r.Match, want)
		}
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

func TestUnitTagASIN_MP4(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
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
		p := filepath.Join(dir, name+".m4b")
		if err := os.WriteFile(p, m4bASIN(tc.values...), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := unitTagASIN(p); got != tc.want {
			t.Errorf("%s: ASIN = %q, want %q", name, got, tc.want)
		}
	}
}

// The library scan is as it was before Manual Import read these tags: an M4B
// freeform ASIN and a numeric ID3 ASIN do not reach it.
func TestScanLibrary_NewASINFormsDoNotReachTheScan(t *testing.T) {
	for name, tc := range map[string]struct {
		file, asin string
		data       []byte
	}{
		"m4b":     {"opaque.m4b", "B07X7KKYSC", m4bASIN("B07X7KKYSC")},
		"numeric": {"opaque.mp3", "177424845X", buildID3v23("", "", "177424845X")},
	} {
		t.Run(name, func(t *testing.T) {
			libDir := t.TempDir()
			p := filepath.Join(libDir, "Download", tc.file)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			tags, err := ReadAudioTags(p)
			if err != nil {
				t.Fatal(err)
			}
			if tags.ASIN != "" {
				t.Errorf("ReadAudioTags ASIN = %q, want none", tags.ASIN)
			}

			s, books, authors, ctx := scannerFixture(t, libDir)
			book := seedLayoutBook(t, books, authors, ctx, "Carrie Summers", "Citadel of Smoke")
			book.ASIN = tc.asin
			if err := books.Update(ctx, book); err != nil {
				t.Fatal(err)
			}
			s.ScanLibrary(ctx)

			got, err := books.GetByID(ctx, book.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.AudiobookFilePath != "" {
				t.Errorf("scan gave the book %q on the strength of its ASIN tag", got.AudiobookFilePath)
			}
		})
	}
}
