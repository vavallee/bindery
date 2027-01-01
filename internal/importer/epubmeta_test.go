package importer

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/isbnutil"
)

// writeTestEpub builds a minimal valid-enough EPUB (zip with container.xml +
// OPF) at a temp path and returns it.
func writeTestEpub(t *testing.T, opfPath, opfBody string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "book.epub")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)

	container := `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="` + opfPath + `" media-type="application/oebps-package+xml"/></rootfiles>
</container>`
	add := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	add("META-INF/container.xml", container)
	add(opfPath, opfBody)
	// A stored chapter, so the file is not under MinPlausibleEbookBytes: an
	// import leaves such a file out as notes (#3224).
	pad, err := zw.CreateHeader(&zip.FileHeader{Name: "chapter1.xhtml", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pad.Write(bytes.Repeat([]byte("x"), int(MinPlausibleEbookBytes))); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadEpubMetadata(t *testing.T) {
	// Standard dc: prefixed OPF with an ISBN identifier and role="aut" creator.
	opf := `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="pub-id">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
    <dc:title>Pandora's Star</dc:title>
    <dc:creator opf:role="aut">Peter F. Hamilton</dc:creator>
    <dc:identifier id="pub-id">urn:isbn:9780345472199</dc:identifier>
    <dc:language>en</dc:language>
  </metadata>
</package>`
	p := writeTestEpub(t, "OEBPS/content.opf", opf)

	meta, err := ReadEpubMetadata(p)
	if err != nil {
		t.Fatalf("ReadEpubMetadata: %v", err)
	}
	if meta.Title != "Pandora's Star" {
		t.Errorf("Title = %q, want %q", meta.Title, "Pandora's Star")
	}
	if meta.Author != "Peter F. Hamilton" {
		t.Errorf("Author = %q, want %q", meta.Author, "Peter F. Hamilton")
	}
	if meta.ISBN != "9780345472199" {
		t.Errorf("ISBN = %q, want %q", meta.ISBN, "9780345472199")
	}
	// dc:language "en" is normalised to the ISO 639-2/B code the filter uses.
	if meta.Language != "eng" {
		t.Errorf("Language = %q, want %q", meta.Language, "eng")
	}
}

func TestReadEpubMetadata_LanguageRegionSubtag(t *testing.T) {
	// A region-qualified dc:language ("de-DE") normalises to the bare 639-2/B code.
	opf := `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Der Schwarm</dc:title>
    <dc:creator>Frank Schätzing</dc:creator>
    <dc:language>de-DE</dc:language>
  </metadata>
</package>`
	p := writeTestEpub(t, "content.opf", opf)
	meta, err := ReadEpubMetadata(p)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Language != "ger" {
		t.Errorf("Language = %q, want %q", meta.Language, "ger")
	}
}

// TestReadEpubMetadata_AllLanguages: Language stays the first dc:language for
// existing callers, and Languages carries every one, normalised and deduped,
// for the import language check (#2998).
func TestReadEpubMetadata_AllLanguages(t *testing.T) {
	opf := `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Le Petit Prince</dc:title>
    <dc:language> </dc:language>
    <dc:language>fr</dc:language>
    <dc:language>en-GB</dc:language>
    <dc:language>fr-CA</dc:language>
  </metadata>
</package>`
	p := writeTestEpub(t, "content.opf", opf)
	meta, err := ReadEpubMetadata(p)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Language != "fre" {
		t.Errorf("Language = %q, want %q (the first declared)", meta.Language, "fre")
	}
	if want := []string{"fre", "eng"}; !slices.Equal(meta.Languages, want) {
		t.Errorf("Languages = %v, want %v", meta.Languages, want)
	}
}

func TestReadEpubMetadata_PrefersAutCreator(t *testing.T) {
	// First creator is an illustrator; the role="aut" creator must win.
	opf := `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
    <dc:title>The Way of Kings</dc:title>
    <dc:creator opf:role="ill">Some Illustrator</dc:creator>
    <dc:creator opf:role="aut">Brandon Sanderson</dc:creator>
  </metadata>
</package>`
	p := writeTestEpub(t, "content.opf", opf)
	meta, err := ReadEpubMetadata(p)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Author != "Brandon Sanderson" {
		t.Errorf("Author = %q, want %q (role=aut should win)", meta.Author, "Brandon Sanderson")
	}
	if want := []string{"Some Illustrator", "Brandon Sanderson"}; !slices.Equal(meta.Authors, want) {
		t.Errorf("Authors = %v, want %v", meta.Authors, want)
	}
}

// TestReadEpubMetadata_AllCreators pins multi-creator extraction: Author stays
// the primary creator (preferring role="aut") for existing callers, while
// Authors holds every unique dc:creator in document order regardless of role.
func TestReadEpubMetadata_AllCreators(t *testing.T) {
	t.Run("multiple untagged creators", func(t *testing.T) {
		opf := `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Fail-Safe</dc:title>
    <dc:creator> </dc:creator>
    <dc:creator>Eugene Burdick</dc:creator>
    <dc:creator>Harvey Wheeler</dc:creator>
    <dc:creator>Eugene Burdick</dc:creator>
  </metadata>
</package>`
		meta, err := ReadEpubMetadata(writeTestEpub(t, "content.opf", opf))
		if err != nil {
			t.Fatal(err)
		}
		if meta.Author != "Eugene Burdick" {
			t.Errorf("Author = %q, want %q", meta.Author, "Eugene Burdick")
		}
		if want := []string{"Eugene Burdick", "Harvey Wheeler"}; !slices.Equal(meta.Authors, want) {
			t.Errorf("Authors = %v, want %v", meta.Authors, want)
		}
	})

	t.Run("mixed roles keep every creator while Author prefers role=aut", func(t *testing.T) {
		opf := `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
    <dc:title>The President Is Missing</dc:title>
    <dc:creator opf:role="ill">Cover Artist</dc:creator>
    <dc:creator opf:role="aut">Bill Clinton</dc:creator>
    <dc:creator opf:role="edt">Series Editor</dc:creator>
    <dc:creator opf:role="aut">James Patterson</dc:creator>
    <dc:creator opf:role="aut">Bill Clinton</dc:creator>
  </metadata>
</package>`
		meta, err := ReadEpubMetadata(writeTestEpub(t, "content.opf", opf))
		if err != nil {
			t.Fatal(err)
		}
		if meta.Author != "Bill Clinton" {
			t.Errorf("Author = %q, want %q", meta.Author, "Bill Clinton")
		}
		if want := []string{"Cover Artist", "Bill Clinton", "Series Editor", "James Patterson"}; !slices.Equal(meta.Authors, want) {
			t.Errorf("Authors = %v, want %v", meta.Authors, want)
		}
	})
}

func TestReadEpubMetadata_NonEpubFails(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "notazip.epub")
	if err := os.WriteFile(p, []byte("this is not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEpubMetadata(p); err == nil {
		t.Error("expected error reading a non-zip .epub, got nil")
	}
}

func TestExtractISBN(t *testing.T) {
	cases := []struct{ in, want13, want10 string }{
		{"urn:isbn:9780345472199", "9780345472199", ""},
		{"isbn:0345472195", "", "0345472195"},
		{"9780345472199", "9780345472199", ""},
		{"0-345-47219-5", "", "0345472195"},
		{"urn:uuid:1234", "", ""},
		{"123456789X", "", "123456789X"},
		// An ISBN pasted into an OPF with a Unicode dash instead of a hyphen,
		// and a Calibre-style value with the ISBN split by spaces.
		{"urn:isbn:978–0–345–47219–9", "9780345472199", ""},
		{"ISBN 978 0 345 47219 9", "9780345472199", ""},
		// A full UUID's hex tail contains a ten-digit run; it is glued to
		// letters, so it is not an ISBN-10.
		{"urn:uuid:1e2b3c4d-5678-90ab-cdef-1234567890ab", "", ""},
	}
	for _, c := range cases {
		g13, g10 := extractISBN(c.in)
		if g13 != c.want13 || g10 != c.want10 {
			t.Errorf("extractISBN(%q) = (%q,%q), want (%q,%q)", c.in, g13, g10, c.want13, c.want10)
		}
	}
}

// TestExtractISBNMatchesISBNUtil pins extractISBN to the shared scanner. The
// twin of this test lives in internal/metadata/dnb: an ISBN must come out the
// same whether Bindery read it from an EPUB's OPF or from a DNB MARC record,
// and the only way to keep that true is for neither to own a scanner.
func TestExtractISBNMatchesISBNUtil(t *testing.T) {
	for _, in := range []string{
		"urn:isbn:9780345472199",
		"isbn:0345472195",
		"0-345-47219-5",
		"9783499015717 (pbk.)",
		"978 3 446 12345 6",
		"3-499-01571-X",
		"urn:uuid:1e2b3c4d-5678-90ab-cdef-1234567890ab",
		"123456789X",
		"no digits here",
		"",
	} {
		g13, g10 := extractISBN(in)
		w13, w10 := isbnutil.Extract(in)
		if g13 != w13 || g10 != w10 {
			t.Errorf("extractISBN(%q) = (%q,%q), isbnutil.Extract = (%q,%q)", in, g13, g10, w13, w10)
		}
	}
}

func TestIsEpubFile(t *testing.T) {
	if !IsEpubFile("/x/Book.EPUB") {
		t.Error("IsEpubFile should be case-insensitive on extension")
	}
	if IsEpubFile("/x/Book.mobi") {
		t.Error("mobi is not an epub")
	}
}

// A file whose unique creators fit under the cap, or whose extra entries are
// only repeats of ones already kept, has lost nothing, so it is not truncated.
func TestParseOPFMetadata_AuthorsTruncatedOnlyWhenACreatorWasLeftOut(t *testing.T) {
	build := func(unique, repeats int) string {
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Anthology</dc:title>`)
		for i := 0; i < unique; i++ {
			fmt.Fprintf(&b, `<dc:creator>Contributor %d</dc:creator>`, i)
		}
		for i := 0; i < repeats; i++ {
			b.WriteString(`<dc:creator>  CONTRIBUTOR 0 </dc:creator>`)
		}
		b.WriteString(`</metadata></package>`)
		return b.String()
	}
	for _, tc := range []struct {
		name            string
		unique, repeats int
		want            bool
	}{
		{"exactly at the cap", maxEbookMetadataCreators, 0, false},
		{"repeats past the cap", maxEbookMetadataCreators, 20, false},
		{"one unique creator past the cap", maxEbookMetadataCreators + 1, 0, true},
		{"far past the cap", 500, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta, err := parseOPFMetadata(strings.NewReader(build(tc.unique, tc.repeats)))
			if err != nil {
				t.Fatalf("parseOPFMetadata: %v", err)
			}
			if meta.AuthorsTruncated != tc.want {
				t.Errorf("AuthorsTruncated = %v, want %v (len(Authors) = %d)", meta.AuthorsTruncated, tc.want, len(meta.Authors))
			}
		})
	}
}

func TestParseOPFMetadata_ManyCreatorsBoundedAndDeduped(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf"><dc:title>Anthology</dc:title>`)
	// Case and whitespace variants of the first entry must collapse into one slot.
	b.WriteString(`<dc:creator opf:role="ill">Alice   Smith</dc:creator>`)
	b.WriteString(`<dc:creator opf:role="ill">alice smith</dc:creator>`)
	b.WriteString(`<dc:creator opf:role="ill">  ALICE  SMITH  </dc:creator>`)
	for i := 1; i < 5000; i++ {
		fmt.Fprintf(&b, `<dc:creator opf:role="ill">Contributor %d</dc:creator>`, i)
	}
	// An explicit role="aut" past the Authors cap must still win Author.
	b.WriteString(`<dc:creator opf:role="aut">Primary Author</dc:creator>`)
	b.WriteString(`</metadata></package>`)

	meta, err := parseOPFMetadata(strings.NewReader(b.String()))
	if err != nil {
		t.Fatalf("parseOPFMetadata: %v", err)
	}
	if len(meta.Authors) != maxEbookMetadataCreators {
		t.Fatalf("len(Authors) = %d, want cap %d", len(meta.Authors), maxEbookMetadataCreators)
	}
	if meta.Authors[0] != "Alice   Smith" {
		t.Errorf("Authors[0] = %q, want first-seen spelling", meta.Authors[0])
	}
	if meta.Authors[1] != "Contributor 1" {
		t.Errorf("Authors[1] = %q, want Contributor 1 (case/whitespace duplicates collapsed)", meta.Authors[1])
	}
	if meta.Author != "Primary Author" {
		t.Errorf("Author = %q, want Primary Author (explicit role=aut)", meta.Author)
	}
	if !meta.AuthorsTruncated {
		t.Error("AuthorsTruncated = false, want true: unique creators were left out past the cap")
	}

	// splitCreators must also cap a single giant delimited creator string.
	parts := make([]string, 500)
	for i := range parts {
		parts[i] = fmt.Sprintf("Author %d", i)
	}
	split := splitCreators(strings.Join(parts, "; "))
	if len(split) != maxEbookMetadataCreators+1 {
		t.Errorf("len(splitCreators(500)) = %d, want %d (whole + cap)", len(split), maxEbookMetadataCreators+1)
	}
}
