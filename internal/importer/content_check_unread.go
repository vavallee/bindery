package importer

import (
	"path/filepath"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// unreadFileNamesTheBook reports whether the NAME of a file the content check
// cannot open (PDF, comic archive, FB2, DjVu, LIT) plausibly names the wanted
// book. Such a file has no title or author the check can read, so its name is
// the only evidence there is, and without it an unrelated EPUB beside any PDF
// would let that PDF in as the book (#4554). It uses the matching the importer
// already uses to pick the file for a book (fileTitleScore at
// minFileTitleScore, which accepts the title whole inside the name), or the
// author's name plus a word of four letters or more from the title.
//
// A name that says nothing, or names another book, does not count. The cost is
// a right PDF with a wrong name staying refused; Match to book keeps it.
func unreadFileNamesTheBook(book *models.Book, names []string, path string) bool {
	if book == nil {
		return false
	}
	for _, t := range []string{book.Title, book.OriginalTitle} {
		want := normalizeTitle(t)
		if want != "" && fileTitleScore(want, path) >= minFileTitleScore {
			return true
		}
	}
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	have := map[string]bool{}
	for _, tok := range titleTokens(base) {
		have[tok] = true
	}
	authorNamed := false
	for _, n := range names {
		for _, tok := range significantAuthorTokens(n) {
			if have[tok] {
				authorNamed = true
			}
		}
	}
	if !authorNamed {
		return false
	}
	for _, t := range []string{book.Title, book.OriginalTitle} {
		for _, tok := range titleTokens(t) {
			if len(tok) >= 4 && have[tok] {
				return true
			}
		}
	}
	return false
}
