package importer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// writeEpubIn drops an EPUB with a title, creator and language into the
// download folder. "" omits the title or creator element.
func (f *contentFixture) writeEpubIn(t *testing.T, name, title, creator, lang string) {
	t.Helper()
	var meta strings.Builder
	if title != "" {
		meta.WriteString("<dc:title>" + title + "</dc:title>\n")
	}
	if creator != "" {
		meta.WriteString("<dc:creator>" + creator + "</dc:creator>\n")
	}
	meta.WriteString("<dc:language>" + lang + "</dc:language>\n")
	opf := `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
` + meta.String() + `  </metadata>
</package>`
	data, err := os.ReadFile(writeTestEpub(t, "content.opf", opf))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// libraryTitles returns the dc:title of every ebook file recorded for the book.
func (f *contentFixture) libraryTitles(t *testing.T) []string {
	t.Helper()
	files, err := f.books.ListFiles(context.Background(), f.book.ID)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, bf := range files {
		meta, err := ReadEbookMetadata(bf.Path)
		if err != nil {
			t.Fatalf("read %s: %v", bf.Path, err)
		}
		titles = append(titles, meta.Title)
	}
	return titles
}

func hungerGames(t *testing.T) *contentFixture {
	f := newContentFixture(t, "The Hunger Games", "Suzanne Collins")
	f.setMode(t, ebookCheckKey, "block")
	return f
}

// #4518: the only EPUB is an unrelated book whose creator is "."; the dot used
// to count as an author that agrees, so nothing was flagged.
func TestEbookContentCheck_JunkCreatorDoesNotHideAnUnrelatedTitle(t *testing.T) {
	for _, creator := range []string{".", "-", "?", "...", "Unknown", "Various", "Anonymous"} {
		t.Run(creator, func(t *testing.T) {
			f := hungerGames(t)
			f.writeEpubIn(t, "17_Damonenstories.epub", "17 Dämonenstories", creator, "en")
			f.importDownload(t)
			dl, book := f.reload(t)
			if dl.Status != models.StateImportBlocked {
				t.Fatalf("status = %q (%s), want blocked", dl.Status, dl.ErrorMessage)
			}
			if book.Status != models.BookStatusWanted {
				t.Errorf("book status = %q, want wanted", book.Status)
			}
			if n := f.bookFileCount(t); n != 0 {
				t.Errorf("%d file(s) recorded for a refused download", n)
			}
		})
	}
}

// #4518: several EPUBs, one is the book. Only that one may be placed, and the
// unrelated ones must not take the destination first.
func TestEbookContentCheck_MultiEpubImportsOnlyTheMatchingFile(t *testing.T) {
	f := hungerGames(t)
	f.writeEpubIn(t, "a_17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
	f.writeEpubIn(t, "b_other.epub", "Dark Matter", "Blake Crouch", "en")
	f.writeEpubIn(t, "c_wanted.epub", "The Hunger Games", "Suzanne Collins", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
	got := f.libraryTitles(t)
	if len(got) != 1 || got[0] != "The Hunger Games" {
		t.Fatalf("library holds %v, want only The Hunger Games", got)
	}
	cc, ok := f.eventData(t, models.HistoryEventBookImported)["contentCheck"].(map[string]any)
	if !ok {
		t.Fatal("the import did not record that files were left out")
	}
	if cc["skippedFiles"] == nil {
		t.Errorf("contentCheck names no skipped files: %v", cc)
	}
}

// An unrelated file and a file with no metadata: the file with no metadata has
// said nothing against the book, the unrelated one must still not be placed.
func TestEbookContentCheck_MultiEpubNeverPlacesTheUnrelatedOne(t *testing.T) {
	f := hungerGames(t)
	f.writeEpubIn(t, "a_17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
	f.writeEpubIn(t, "b_blank.epub", "", "", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
	for _, title := range f.libraryTitles(t) {
		if strings.Contains(title, "Dämonen") {
			t.Fatalf("the unrelated EPUB was placed as the book: %q", title)
		}
	}
}

// A translated title by the right author is the same book and must not block,
// alone or next to unrelated files.
func TestEbookContentCheck_TranslatedTitleWithTheAuthorIsNotBlocked(t *testing.T) {
	f := hungerGames(t)
	f.writeEpubIn(t, "a_17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
	f.writeEpubIn(t, "b_panem.epub", "Die Tribute von Panem", "Suzanne Collins", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
	got := f.libraryTitles(t)
	if len(got) != 1 || got[0] != "Die Tribute von Panem" {
		t.Fatalf("library holds %v, want only Die Tribute von Panem", got)
	}
}

func TestEbookContentCheck_TranslatedTitleAloneIsNotBlocked(t *testing.T) {
	f := hungerGames(t)
	f.writeEpubIn(t, "panem.epub", "Die Tribute von Panem", "Collins, Suzanne", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
}

// A junk creator beside a title that is a variant of the book is still imported:
// only a title sharing nothing with the book counts as unrelated.
func TestEbookContentCheck_JunkCreatorWithATitleVariantImports(t *testing.T) {
	for _, title := range []string{"The Hunger Games (Book 1)", "Hunger Games, The", "Hunger Games Trilogy Book One"} {
		f := hungerGames(t)
		f.writeEpubIn(t, "book.epub", title, ".", "en")
		f.importDownload(t)
		f.reloadAssertImported(t)
	}
}

// Warn mode keeps importing and noting, as documented.
func TestEbookContentCheck_WarnStillImportsTheUnrelatedFile(t *testing.T) {
	f := newContentFixture(t, "The Hunger Games", "Suzanne Collins")
	f.writeEpubIn(t, "17.epub", "17 Dämonenstories", ".", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
	if _, has := f.eventData(t, models.HistoryEventBookImported)["contentCheck"]; !has {
		t.Error("warn mode did not record the finding")
	}
}

func (f *contentFixture) reloadAssertImported(t *testing.T) {
	t.Helper()
	dl, book := f.reload(t)
	if dl.Status != models.StateImported {
		t.Fatalf("status = %q (%s), want imported", dl.Status, dl.ErrorMessage)
	}
	if book.Status != models.BookStatusImported {
		t.Errorf("book status = %q, want imported", book.Status)
	}
}

// Two EPUBs share one destination and the first placed wins. A file whose own
// metadata names the book goes ahead of one that only has a fitting file name.
func TestEbookContentCheck_AFileThatNamesTheBookIsPlacedBeforeOneWithoutMetadata(t *testing.T) {
	f := hungerGames(t)
	f.writeEpubIn(t, "The Hunger Games.epub", "", "", "en")
	f.writeEpubIn(t, "zzz.epub", "The Hunger Games", "Suzanne Collins", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
	got := f.libraryTitles(t)
	if len(got) != 1 || got[0] != "The Hunger Games" {
		t.Fatalf("library holds %v, want the file that names the book", got)
	}
}
