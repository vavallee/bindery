package importer

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// writePDFIn drops a PDF big enough to count as a book into the download folder.
func (f *contentFixture) writePDFIn(t *testing.T, name string) {
	t.Helper()
	data := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("0 obj\n"), 2000)...)
	data = append(data, []byte("%%EOF\n")...)
	if err := os.WriteFile(filepath.Join(f.dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *contentFixture) downloadFolderHas(t *testing.T, name string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(f.dir, name))
	return err == nil
}

func (f *contentFixture) libraryHoldsExtension(t *testing.T, ext string) bool {
	t.Helper()
	files, err := f.books.ListFiles(t.Context(), f.book.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, bf := range files {
		if strings.EqualFold(filepath.Ext(bf.Path), ext) {
			return true
		}
	}
	return false
}

func skippedFilesOf(t *testing.T, f *contentFixture) any {
	t.Helper()
	cc, _ := f.eventData(t, models.HistoryEventBookImported)["contentCheck"].(map[string]any)
	return cc["skippedFiles"]
}

// #4553: the book has no series links, so the check cannot say Catching Fire is
// book 2. It is still a catalogue book of the same author with a title the
// wanted book does not match, and a sibling file in the release is not shown to
// be anything else. Block mode places the sibling and leaves Catching Fire.
func TestEbookContentCheck_SiblingBookLosesToAFileNotShownToBeAnotherBook(t *testing.T) {
	for _, creator := range []string{"Suzanne Collins", "Collins, Suzanne"} {
		t.Run(creator, func(t *testing.T) {
			f := hungerGames(t)
			f.addCatalogueBook(t, "OL-CC-B2", "Catching Fire")
			f.writeEpubIn(t, "a_catching_fire.epub", "Catching Fire", creator, "en")
			f.writeEpubIn(t, "b_panem.epub", "Die Tribute von Panem", creator, "en")
			f.importDownload(t)
			f.reloadAssertImported(t)
			got := f.libraryTitles(t)
			if len(got) != 1 || got[0] != "Die Tribute von Panem" {
				t.Fatalf("library holds %v, want only Die Tribute von Panem", got)
			}
			if skippedFilesOf(t, f) == nil {
				t.Error("History does not say a file was left out")
			}
			if !f.downloadFolderHas(t, "a_catching_fire.epub") {
				t.Error("the skipped file was removed from the download folder")
			}
		})
	}
}

// The wanted book's own file with a subtitle or a series number is a title
// match, so it wins over a sibling that sorts first.
func TestEbookContentCheck_SiblingBookLosesToANumberedTitle(t *testing.T) {
	for _, title := range []string{"The Hunger Games (Book 1)", "The Hunger Games: A Novel"} {
		f := hungerGames(t)
		f.addCatalogueBook(t, "OL-CC-B2", "Catching Fire")
		f.writeEpubIn(t, "a_catching_fire.epub", "Catching Fire", "Suzanne Collins", "en")
		f.writeEpubIn(t, "b_wanted.epub", title, "Suzanne Collins", "en")
		f.importDownload(t)
		f.reloadAssertImported(t)
		got := f.libraryTitles(t)
		if len(got) != 1 || got[0] != title {
			t.Fatalf("library holds %v, want only %q", got, title)
		}
	}
}

// A sibling that is not in the catalogue is not shown to be another book, so
// nothing is skipped on its account. This is the limit of the rule.
func TestEbookContentCheck_UnknownSiblingIsNotSkipped(t *testing.T) {
	f := hungerGames(t)
	f.writeEpubIn(t, "a_catching_fire.epub", "Catching Fire", "Suzanne Collins", "en")
	f.writeEpubIn(t, "b_panem.epub", "Die Tribute von Panem", "Suzanne Collins", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
	if skippedFilesOf(t, f) != nil {
		t.Error("a file was skipped with no catalogue evidence")
	}
}

// Without a competing file the check cannot tell a sibling from a duplicate row
// of the wanted book in the catalogue, so a lone sibling is noted and imported
// as before. Series links make this refuse (see the Block tests in
// content_check_samefauthor_test.go).
func TestEbookContentCheck_LoneSiblingWithoutSeriesLinksIsOnlyNoted(t *testing.T) {
	f := hungerGames(t)
	f.addCatalogueBook(t, "OL-CC-B2", "Catching Fire")
	f.writeEpubIn(t, "catching_fire.epub", "Catching Fire", "Suzanne Collins", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
	cc, _ := f.eventData(t, models.HistoryEventBookImported)["contentCheck"].(map[string]any)
	if cc == nil || cc["uncertain"] != true {
		t.Errorf("the finding was not noted as uncertain: %v", cc)
	}
}

// Two siblings and nothing else: neither is a better candidate, so the release
// is noted and imported as before.
func TestEbookContentCheck_TwoSiblingsAreOnlyNoted(t *testing.T) {
	f := hungerGames(t)
	f.addCatalogueBook(t, "OL-CC-B2", "Catching Fire")
	f.addCatalogueBook(t, "OL-CC-B3", "Mockingjay")
	f.writeEpubIn(t, "a_catching_fire.epub", "Catching Fire", "Suzanne Collins", "en")
	f.writeEpubIn(t, "b_mockingjay.epub", "Mockingjay", "Suzanne Collins", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
}

// Warn mode never skips a file.
func TestEbookContentCheck_WarnDoesNotSkipTheSibling(t *testing.T) {
	f := newContentFixture(t, "The Hunger Games", "Suzanne Collins")
	f.addCatalogueBook(t, "OL-CC-B2", "Catching Fire")
	f.writeEpubIn(t, "a_catching_fire.epub", "Catching Fire", "Suzanne Collins", "en")
	f.writeEpubIn(t, "b_panem.epub", "Die Tribute von Panem", "Suzanne Collins", "en")
	f.importDownload(t)
	f.reloadAssertImported(t)
	if skippedFilesOf(t, f) != nil {
		t.Error("warn mode skipped a file")
	}
}

// Nothing in the release matches: the sibling and a junk file. The release is
// refused, the book stays Wanted, and every file is kept.
func TestEbookContentCheck_SiblingAndJunkOnlyIsRefusedAndKept(t *testing.T) {
	f := hungerGames(t)
	f.addCatalogueBook(t, "OL-CC-B2", "Catching Fire")
	f.writeEpubIn(t, "a_catching_fire.epub", "Catching Fire", "Suzanne Collins", "en")
	f.writeEpubIn(t, "b_junk.epub", "17 Dämonenstories", ".", "en")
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
	for _, name := range []string{"a_catching_fire.epub", "b_junk.epub"} {
		if !f.downloadFolderHas(t, name) {
			t.Errorf("%s was removed from the download folder", name)
		}
	}
	if !strings.Contains(dl.ErrorMessage, "Dämonenstories") && !strings.Contains(dl.ErrorMessage, "Catching Fire") {
		t.Errorf("the reason names neither file: %q", dl.ErrorMessage)
	}
}

// #4554: the other file of the release is a PDF the check cannot read. It has
// not been shown to be another book, so the unrelated EPUB is left out and the
// PDF imports.
func TestEbookContentCheck_UnrelatedEpubBesideAnUnreadFormatImportsTheOtherFormat(t *testing.T) {
	for _, name := range []string{"The Hunger Games.pdf", "The Hunger Games.cbz", "The Hunger Games.cbr", "The Hunger Games.fb2", "The Hunger Games.djvu", "The Hunger Games.lit"} {
		t.Run(filepath.Ext(name), func(t *testing.T) {
			f := hungerGames(t)
			f.writeEpubIn(t, "17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
			f.writePDFIn(t, name)
			f.importDownload(t)
			f.reloadAssertImported(t)
			if f.libraryHoldsExtension(t, ".epub") {
				t.Error("the unrelated EPUB was placed")
			}
			if !f.libraryHoldsExtension(t, filepath.Ext(name)) {
				t.Errorf("the %s was not imported", filepath.Ext(name))
			}
			if skippedFilesOf(t, f) == nil {
				t.Error("History does not say a file was left out")
			}
			if !f.downloadFolderHas(t, "17_Damonenstories.epub") {
				t.Error("the skipped EPUB was removed from the download folder")
			}
		})
	}
}

// A Kindle file that names the book already kept the release; this pins it.
func TestEbookContentCheck_UnrelatedEpubBesideTheRightMobiImportsTheMobi(t *testing.T) {
	f := hungerGames(t)
	f.writeEpubIn(t, "17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
	data := buildMobi(mobiFile{dbName: "hg", fullName: []byte("The Hunger Games"), encoding: 65001,
		exth: []exthRecord{{typ: 100, val: []byte("Suzanne Collins")}, {typ: 503, val: []byte("The Hunger Games")}}})
	data = append(data, bytes.Repeat([]byte{0}, 5000)...)
	if err := os.WriteFile(filepath.Join(f.dir, "book.azw3"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	f.importDownload(t)
	f.reloadAssertImported(t)
	if f.libraryHoldsExtension(t, ".epub") {
		t.Error("the unrelated EPUB was placed")
	}
}

// Only an unrelated EPUB: still refused. A plain text file beside it is not a
// book that could take its place.
func TestEbookContentCheck_UnrelatedEpubAloneOrBesideTextIsStillRefused(t *testing.T) {
	for _, extra := range []string{"", "readme.txt", "notes.rtf"} {
		f := hungerGames(t)
		f.writeEpubIn(t, "17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
		if extra != "" {
			if err := os.WriteFile(filepath.Join(f.dir, extra), bytes.Repeat([]byte("x"), 6000), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		f.importDownload(t)
		dl, book := f.reload(t)
		if dl.Status != models.StateImportBlocked {
			t.Fatalf("%q: status = %q (%s), want blocked", extra, dl.Status, dl.ErrorMessage)
		}
		if book.Status != models.BookStatusWanted {
			t.Errorf("%q: book status = %q, want wanted", extra, book.Status)
		}
	}
}

// The hand off to an external drop folder takes the same decision.
func TestEbookContentCheck_ExternalDropLeavesTheUnrelatedEpubBesideAPDF(t *testing.T) {
	f := hungerGames(t)
	drop := f.externalDrop(t)
	f.writeEpubIn(t, "17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
	f.writePDFIn(t, "Hunger Games.pdf")
	f.importExternal(t)
	dl, _ := f.reload(t)
	if dl.Status != models.StateImportExternal {
		t.Fatalf("status = %q (%s), want the drop to go ahead", dl.Status, dl.ErrorMessage)
	}
	var names []string
	for _, p := range dropCheckFilesUnder(t, drop) {
		names = append(names, filepath.Base(p))
	}
	if len(names) != 1 || !strings.HasSuffix(names[0], ".pdf") {
		t.Fatalf("drop folder holds %v, want only the PDF", names)
	}
}

// The sibling is left out and the only other file is in a language the profile
// does not allow, so nothing can be placed. The row must end blocked with a
// reason and the files kept, not sit in "importing" with no message.
func TestEbookContentCheck_SiblingLeftOutAndNothingElseAllowedEndsBlocked(t *testing.T) {
	f := hungerGames(t)
	f.addCatalogueBook(t, "OL-CC-B2", "Catching Fire")
	f.writeEpubIn(t, "a_catching_fire.epub", "Catching Fire", "Suzanne Collins", "en")
	f.writeEpubIn(t, "b_panem.epub", "Die Tribute von Panem", "Suzanne Collins", "de")
	f.importDownload(t)
	dl, book := f.reload(t)
	if dl.Status != models.StateImportBlocked || dl.ErrorMessage == "" {
		t.Fatalf("status = %q (%q), want blocked with a reason", dl.Status, dl.ErrorMessage)
	}
	if strings.Contains(dl.ErrorMessage, "already in the library") || !strings.Contains(dl.ErrorMessage, "language or format settings") {
		t.Errorf("the reason names the wrong cause: %q", dl.ErrorMessage)
	}
	if book.Status != models.BookStatusWanted {
		t.Errorf("book status = %q, want wanted", book.Status)
	}
	if n := f.bookFileCount(t); n != 0 {
		t.Errorf("%d file(s) recorded", n)
	}
	for _, name := range []string{"a_catching_fire.epub", "b_panem.epub"} {
		if !f.downloadFolderHas(t, name) {
			t.Errorf("%s was removed from the download folder", name)
		}
	}
}

// Warn mode never refuses and never skips: an unrelated EPUB beside a PDF still
// imports as before and the finding is noted.
func TestEbookContentCheck_WarnKeepsNotingAnUnrelatedEpubBesideAPDF(t *testing.T) {
	f := newContentFixture(t, "The Hunger Games", "Suzanne Collins")
	f.writeEpubIn(t, "17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
	f.writePDFIn(t, "The Hunger Games.pdf")
	f.importDownload(t)
	f.reloadAssertImported(t)
	cc, _ := f.eventData(t, models.HistoryEventBookImported)["contentCheck"].(map[string]any)
	if cc == nil || cc["mismatches"] == nil {
		t.Errorf("warn mode did not note the unrelated EPUB: %v", cc)
	}
	if skippedFilesOf(t, f) != nil {
		t.Error("warn mode skipped a file")
	}
}

// An unread file never stands in for a probable sibling (review of #4570, S8).
// The wanted book's own EPUB can look like another catalogue book when the
// catalogue holds a duplicate row of it, and a sample PDF must not push it out.
func TestEbookContentCheck_AnUnreadFileNeverDisplacesAProbableSibling(t *testing.T) {
	for _, pdf := range []string{"leseprobe.pdf", "The Hunger Games.pdf"} {
		t.Run(pdf, func(t *testing.T) {
			f := hungerGames(t)
			f.addCatalogueBook(t, "OL-CC-B2", "Die Tribute von Panem")
			f.writeEpubIn(t, "panem.epub", "Die Tribute von Panem", "Suzanne Collins", "en")
			f.writePDFIn(t, pdf)
			f.importDownload(t)
			f.reloadAssertImported(t)
			if !f.libraryHoldsExtension(t, ".epub") {
				t.Error("the right EPUB was left out because of an unread file")
			}
			if skippedFilesOf(t, f) != nil {
				t.Error("a file was skipped on the strength of an unread file")
			}
		})
	}
}

// #4554 name rule: an unread file keeps a release with an unrelated EPUB only
// when its name plausibly names the wanted book. Anything else keeps the old
// refusal, and Match to book or Warn mode is the way out.
func TestEbookContentCheck_UnreadFileKeepsTheReleaseOnlyWhenItsNameFitsTheBook(t *testing.T) {
	cases := []struct {
		name    string
		imports bool
	}{
		{"The Hunger Games.pdf", true},
		{"Hunger Games.pdf", true},
		{"Suzanne.Collins.-.The.Hunger.Games.2008.pdf", true},
		{"hunger_games_(retail).pdf", true},
		{"Collins, Suzanne - The Hunger Games.pdf", true},
		{"Collins - Games.pdf", false},
		{"Hunger Games Trilogy.pdf", false},
		{"Collins, Suzanne - The Hunger Games 2 - Catching Fire.pdf", false},
		{"Catching Fire.pdf", false},
		{"Collins - Catching Fire.pdf", false},
		{"Mockingjay.pdf", false},
		{"leseprobe.pdf", false},
		{"book.pdf", false},
		{"Suzanne Collins.pdf", false},
		{"Collins - The.pdf", false},
		{"Games.pdf", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := hungerGames(t)
			f.writeEpubIn(t, "17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
			f.writePDFIn(t, tc.name)
			f.importDownload(t)
			dl, book := f.reload(t)
			if tc.imports {
				f.reloadAssertImported(t)
				return
			}
			if dl.Status != models.StateImportBlocked {
				t.Fatalf("status = %q (%s), want blocked", dl.Status, dl.ErrorMessage)
			}
			if book.Status != models.BookStatusWanted || f.bookFileCount(t) != 0 {
				t.Errorf("book %q with %d files, want wanted and none", book.Status, f.bookFileCount(t))
			}
			if !f.downloadFolderHas(t, tc.name) || !f.downloadFolderHas(t, "17_Damonenstories.epub") {
				t.Error("a file was removed from the download folder")
			}
		})
	}
}

// The book's original title counts too.
func TestEbookContentCheck_UnreadFileNamedForTheOriginalTitleKeepsTheRelease(t *testing.T) {
	f := hungerGames(t)
	f.book.OriginalTitle = "Tribute Chronicles"
	if err := f.books.Update(t.Context(), f.book); err != nil {
		t.Fatal(err)
	}
	f.writeEpubIn(t, "17_Damonenstories.epub", "17 Dämonenstories", ".", "en")
	f.writePDFIn(t, "Tribute Chronicles.pdf")
	f.importDownload(t)
	f.reloadAssertImported(t)
}

// A definite mismatch and a probable sibling, with a PDF named for the book:
// the PDF keeps the release and the definite mismatch is left out, but the PDF
// is no reason to leave the probable sibling out (it is only noted, as before).
func TestEbookContentCheck_PDFDoesNotLeaveOutAProbableSiblingBesideADefiniteMismatch(t *testing.T) {
	f := hungerGames(t)
	f.addCatalogueBook(t, "OL-CC-B2", "Catching Fire")
	f.writeEpubIn(t, "a_junk.epub", "17 Dämonenstories", ".", "en")
	f.writeEpubIn(t, "b_catching_fire.epub", "Catching Fire", "Suzanne Collins", "en")
	f.writePDFIn(t, "The Hunger Games.pdf")
	f.importDownload(t)
	f.reloadAssertImported(t)
	files, err := f.books.ListFiles(t.Context(), f.book.ID)
	if err != nil {
		t.Fatal(err)
	}
	var epubTitles []string
	for _, bf := range files {
		if strings.EqualFold(filepath.Ext(bf.Path), ".epub") {
			meta, err := ReadEbookMetadata(bf.Path)
			if err != nil {
				t.Fatal(err)
			}
			epubTitles = append(epubTitles, meta.Title)
		}
	}
	if len(epubTitles) != 1 || epubTitles[0] != "Catching Fire" {
		t.Errorf("EPUBs placed = %v, want only the probable sibling Catching Fire", epubTitles)
	}
}

// Strict name rule at unit level: the stem, minus the author, format and noise
// words and a year, must equal the title (or original title, or the title
// without its subtitle or bracketed suffix). Series siblings must fail it.
func TestUnreadFileNamesTheBook_IsStrict(t *testing.T) {
	cases := []struct {
		title, original, author string
		file                    string
		want                    bool
	}{
		// The reviewer's wrong-book probes: same series, same author.
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "Harry Potter and the Prisoner of Azkaban.pdf", false},
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "Harry Potter and the Goblet of Fire.pdf", false},
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "Rowling - Harry Potter 03.pdf", false},
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "J.K. Rowling - Harry Potter and the Prisoner of Azkaban.pdf", false},
		{"A Court of Mist and Fury", "", "Sarah J. Maas", "A Court of Wings and Ruin.pdf", false},
		{"A Court of Mist and Fury", "", "Sarah J. Maas", "Sarah J. Maas - A Court of Thorns and Roses.pdf", false},
		{"Dune", "", "Frank Herbert", "Dune Messiah.pdf", false},
		{"Dune", "", "Frank Herbert", "Children of Dune.pdf", false},
		{"Dune Messiah", "", "Frank Herbert", "Dune.pdf", false},
		{"The Hunger Games", "", "Suzanne Collins", "Hunger Games Trilogy.pdf", false},
		{"Die Verwandlung", "", "Franz Kafka", "Der Prozess.pdf", false},
		{"Die Verwandlung", "", "Franz Kafka", "Das Schloss.pdf", false},
		{"Die Verwandlung", "", "Franz Kafka", "Kafka - Der Prozess.pdf", false},
		{"Neuromancer", "", "William Gibson", "Count Zero.pdf", false},
		{"Neuromancer", "", "William Gibson", "Gibson, William - Count Zero.pdf", false},
		{"Neuromancer", "", "William Gibson", "Gibson.pdf", false},
		{"The Hunger Games", "", "Suzanne Collins", "Die Tribute von Panem.pdf", false},
		// Names that are the book.
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "Harry Potter and the Chamber of Secrets.pdf", true},
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "Rowling, J.K. - Harry Potter and the Chamber of Secrets (retail).pdf", true},
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "J.K. Rowling - Harry Potter and the Chamber of Secrets.pdf", true},
		{"A Court of Mist and Fury", "", "Sarah J. Maas", "Sarah J. Maas - A Court of Mist and Fury.pdf", true},
		{"Dune", "", "Frank Herbert", "Dune.pdf", true},
		{"Dune", "", "Frank Herbert", "Frank Herbert - Dune (1965).pdf", true},
		{"Dune", "", "Frank Herbert", "Herbert - Dune.epub.pdf", true},
		{"Dune (Dune Chronicles, #1)", "", "Frank Herbert", "Dune.pdf", false},
		{"Dune (Dune Chronicles, #1)", "", "Frank Herbert", "Dune (Dune Chronicles, #1).pdf", true},
		{"Die Verwandlung", "", "Franz Kafka", "Kafka - Die Verwandlung.pdf", true},
		{"Neuromancer", "", "William Gibson", "Neuromancer.pdf", true},
		{"Dune", "", "Frank Herbert", "Dune - Herbert.pdf", true},
		{"Dune", "", "Frank Herbert", "Herbert Frank - Dune.pdf", true},
		{"Gibson Girl", "", "Charles Gibson", "Gibson Girl.pdf", true},
		{"Dune", "", "Frank Herbert", "Dune 1965.pdf", true},
		{"Dune", "", "Frank Herbert", "Dune 3000.pdf", false},
		{"Dune", "", "Frank Herbert", "pdf.pdf", false},
		{"Mistborn: The Final Empire", "", "Brandon Sanderson", "Mistborn.pdf", false},
		{"Mistborn: The Final Empire", "", "Brandon Sanderson", "Mistborn The Final Empire.pdf", true},
		{"Mistborn: The Final Empire", "", "Brandon Sanderson", "Mistborn The Final Empire OCR.pdf", true},
		{"The Hunger Games", "", "Suzanne Collins", "hunger games ebook 2008.pdf", true},
		{"Die Tribute von Panem", "The Hunger Games", "Suzanne Collins", "The Hunger Games.pdf", true},
		// A colon prefix is not the book: the series name is not the volume.
		{"The Hunger Games: Catching Fire", "", "Suzanne Collins", "The Hunger Games.pdf", false},
		{"Dune: House Atreides", "", "Brian Herbert", "Dune.pdf", false},
		{"Mistborn: The Hero of Ages", "", "Brandon Sanderson", "Mistborn.pdf", false},
		{"The Hunger Games: Catching Fire", "", "Suzanne Collins", "The Hunger Games Catching Fire.pdf", true},
		// A bracketed suffix is part of the title.
		{"Berserk (Vol. 1)", "", "Kentaro Miura", "Berserk.pdf", false},
		{"Berserk (Vol. 2)", "", "Kentaro Miura", "Berserk.pdf", false},
		{"Berserk (Vol. 2)", "", "Kentaro Miura", "Berserk Vol. 1.pdf", false},
		{"Berserk (Vol. 1)", "", "Kentaro Miura", "Berserk Vol 1.pdf", true},
		{"The Hunger Games", "", "Suzanne Collins", "The Hunger Games (Book 1).pdf", false},
		// Noise words are never taken out of the title.
		{"By the Sea", "", "Abdulrazak Gurnah", "The Sea.pdf", false},
		{"By the Sea", "", "Abdulrazak Gurnah", "By the Sea.pdf", false},
		{"The Scan", "", "Some Author", "The.pdf", false},
		{"The Scan", "", "Some Author", "The Scan.pdf", false},
		{"Limited Edition", "", "Some Author", "Limited.pdf", false},
		{"Limited Edition", "", "Some Author", "Limited Edition.pdf", false},
		{"PDF", "", "Some Author", "PDF.pdf", false},
		{"", "", "Some Author", "Anything.pdf", false},
		{"", "", "Some Author", "pdf.pdf", false},
		{"", "", "Some Author", "Some Author.pdf", false},
		{"Dune", "", "Frank Herbert", "Frank Herbert.pdf", false},
		{"...", "", "Some Author", "Anything.pdf", false},
		// A title that is only a year is compared with the year kept.
		{"1984", "", "George Orwell", "1984.pdf", true},
		{"1984", "", "George Orwell", "George Orwell - 1984.pdf", true},
		{"1984", "", "George Orwell", "1985.pdf", false},
		{"1984", "", "George Orwell", "George Orwell.pdf", false},
		{"Dune", "", "Frank Herbert", "Dune 1984.pdf", true},
		{"1984 Revisited", "", "Some Author", "Revisited.pdf", false},
		{"1984 Revisited", "", "Some Author", "1984 Revisited.pdf", true},
		{"2001: A Space Odyssey", "", "Arthur C. Clarke", "2001 A Space Odyssey.pdf", true},
		{"2001: A Space Odyssey", "", "Arthur C. Clarke", "A Space Odyssey.pdf", false},
		{"The", "", "Some Author", "A.pdf", false},
		{"The", "", "Some Author", "The.pdf", true},
		// Article normalisation only.
		{"Hunger Games", "", "Suzanne Collins", "The Hunger Games.pdf", true},
		{"The Hunger Games", "", "Suzanne Collins", "Hunger Games.pdf", true},
		{"Die Verwandlung", "", "Franz Kafka", "Die Verwandlung (Kafka).pdf", true},
		// Leading articles of every kind are normalised, on both sides.
		{"A Man", "", "Some Author", "Man.pdf", true},
		{"An Inspector Calls", "", "J.B. Priestley", "Inspector Calls.pdf", true},
		{"Man", "", "Some Author", "An Man.pdf", true},
		{"Man", "", "Some Author", "A Man.pdf", true},
		{"Man", "", "Some Author", "Men.pdf", false},
		// Years: 1400 to 2100 are taken out of a file name, nothing outside.
		{"Dune", "", "Frank Herbert", "Dune 1400.pdf", true},
		{"Dune", "", "Frank Herbert", "Dune 1399.pdf", false},
		{"Dune", "", "Frank Herbert", "Dune 2100.pdf", true},
		{"Dune", "", "Frank Herbert", "Dune 2101.pdf", false},
		// Known limits, pinned so a change is deliberate. Wrong PDFs that import:
		// a bare title collision whatever the author, the bare surname strip that
		// cannot tell two Herberts apart, a year that is dropped, an article that
		// is normalised.
		{"Emma", "", "Jane Austen", "Emma.pdf", true},
		{"Persuasion", "", "Jane Austen", "Persuasion.pdf", true},
		{"Matilda", "", "Roald Dahl", "Matilda 1996.pdf", true},
		{"Dune", "", "Brian Herbert", "Dune - Herbert.pdf", true},
		{"Dune", "", "Frank Herbert", "Dune 2021.pdf", true},
		{"The Stand", "", "Stephen King", "Stand.pdf", true},
		// Right PDFs wrongly blocked: the surname is the title, or a year the
		// title already carries is followed by another.
		{"King", "", "Stephen King", "Stephen King - King.pdf", false},
		{"Lee", "", "Harper Lee", "Harper Lee.pdf", false},
		{"1984", "", "George Orwell", "George Orwell - 1984 (1949).pdf", false},
		// Approximate names stay refused (the accepted tradeoff).
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "Chamber of Secrets.pdf", false},
		{"Harry Potter and the Chamber of Secrets", "", "J.K. Rowling", "Harry Potter Chamber of Secrets.pdf", false},
		{"A Court of Thorns and Roses", "", "Sarah J. Maas", "ACOTAR.pdf", false},
		{"The Hunger Games", "", "Suzanne Collins", "", false},
		{"Café Society", "", "Some Author", "Cafe Society.pdf", true},
		{"The Hunger Games", "", "Suzanne Collins", "Suzanne Collins.pdf", false},
	}
	for _, tc := range cases {
		book := &models.Book{Title: tc.title, OriginalTitle: tc.original}
		if got := unreadFileNamesTheBook(book, []string{tc.author}, tc.file); got != tc.want {
			t.Errorf("%q wanted as %q by %s: got %v, want %v", tc.file, tc.title, tc.author, got, tc.want)
		}
	}
}

// Every noise word is taken out of a file name, one row each.
func TestUnreadFileNamesTheBook_EveryNoiseWordIsIgnored(t *testing.T) {
	book := &models.Book{Title: "Dune"}
	for w := range unreadNoiseWords {
		for _, name := range []string{"Dune " + w + ".pdf", w + " Dune.pdf"} {
			if !unreadFileNamesTheBook(book, []string{"Frank Herbert"}, name) {
				t.Errorf("%q is refused for Dune; noise word %q was not ignored", name, w)
			}
		}
	}
	for _, w := range []string{"pdf", "epub", "ebook", "ebooks", "retail", "scan", "scanned", "ocr", "edition", "ed", "by", "mobi", "azw3", "cbz", "cbr", "fb2", "djvu", "lit"} {
		if !unreadNoiseWords[w] {
			t.Errorf("noise word %q is no longer in the list", w)
		}
	}
}
