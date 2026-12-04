package importer

import (
	"os"
	"path/filepath"
	"testing"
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

func TestIsASINNumeric(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		"177424845X": true,
		"0306406152": true,
		"1774248450": false, // wrong check digit
		"1234567890": false,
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
	numeric := in("numeric.mp3")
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
