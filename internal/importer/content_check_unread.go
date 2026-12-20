package importer

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// unreadNoiseWords are words a release puts in a file name that say nothing
// about which book it is: the format, where it came from, which edition.
var unreadNoiseWords = map[string]bool{
	"pdf": true, "epub": true, "ebook": true, "ebooks": true, "retail": true, "scan": true,
	"scanned": true, "ocr": true, "edition": true, "ed": true, "by": true, "mobi": true,
	"azw3": true, "cbz": true, "cbr": true, "fb2": true, "djvu": true, "lit": true,
}

// unreadFileNamesTheBook reports whether the NAME of a file the content check
// cannot open (PDF, comic archive, FB2, DjVu, LIT) says it is the wanted book.
// Such a file has no title or author the check can read, so its name is all
// there is, and a wrong rule imports the wrong book (#4554). The rule is
// strict on purpose. On the file name side the author's name (any order,
// "Last, First", a bare surname at either end), noise words (`pdf`, `retail`,
// `edition`) and a year are taken out. What is left must EQUAL the book's FULL
// title or its FULL original title, compared after case, accent, punctuation
// and a leading English article only. Nothing is taken out of the title: no
// subtitle or colon shortcut, no bracket stripping, no noise words. So `Dune
// Messiah.pdf` is not `Dune`, `Dune.pdf` is not `Dune: House Atreides`, and
// `Berserk.pdf` is not `Berserk (Vol. 1)`.
//
// A title with a noise word in it, or one that is only noise, never matches,
// because the file name side drops that word and the title side does not. A
// title with a year in it (`1984`, `2001: A Space Odyssey`) is compared with
// the years kept in the file name.
//
// The cost is a right PDF whose name is not exactly the title staying
// refused (`Mistborn.pdf` for `Mistborn: The Final Empire`); Match to book or
// Warn mode imports it.
func unreadFileNamesTheBook(book *models.Book, names []string, path string) bool {
	if book == nil {
		return false
	}
	raw := titleTokens(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	for _, t := range []string{book.Title, book.OriginalTitle} {
		want := titleTokens(t)
		if len(want) == 0 {
			continue
		}
		stem := dropNoise(raw, !hasYear(want))
		variants := [][]string{stem}
		variants = append(variants, stripAuthor(stem, names))
		want = dropLeadingEnglishArticle(want)
		for _, v := range variants {
			if slices.Equal(dropLeadingEnglishArticle(v), want) {
				return true
			}
		}
	}
	return false
}

func isYear(t string) bool {
	n, err := strconv.Atoi(t)
	return err == nil && len(t) == 4 && n >= 1400 && n <= 2100
}

func hasYear(toks []string) bool {
	for _, t := range toks {
		if isYear(t) {
			return true
		}
	}
	return false
}

// dropNoise removes noise words, and four digit years when dropYears is set.
func dropNoise(toks []string, dropYears bool) []string {
	var out []string
	for _, t := range toks {
		if unreadNoiseWords[t] || dropYears && isYear(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// dropLeadingEnglishArticle removes a leading English article, so `Hunger
// Games` and `The Hunger Games` are one title.
func dropLeadingEnglishArticle(toks []string) []string {
	if len(toks) > 1 && (toks[0] == "the" || toks[0] == "a" || toks[0] == "an") {
		return toks[1:]
	}
	return toks
}

// stripAuthor removes the author's name from a file name's tokens: the full
// name in either order, "Last, First", and a bare surname at the start or end.
func stripAuthor(stem []string, names []string) []string {
	out := slices.Clone(stem)
	for _, n := range names {
		nt := titleTokens(n)
		if len(nt) == 0 {
			continue
		}
		forms := [][]string{nt}
		forms = append(forms, append([]string{nt[len(nt)-1]}, nt[:len(nt)-1]...))
		for _, f := range forms {
			out = removeRun(out, f)
		}
		if len(out) > 0 && out[0] == nt[len(nt)-1] {
			out = out[1:]
		} else if len(out) > 0 && out[len(out)-1] == nt[len(nt)-1] {
			out = out[:len(out)-1]
		}
	}
	return out
}

// removeRun deletes the first run of consecutive tokens equal to run.
func removeRun(toks, run []string) []string {
	for i := 0; i+len(run) <= len(toks); i++ {
		if slices.Equal(toks[i:i+len(run)], run) {
			return append(slices.Clone(toks[:i]), toks[i+len(run):]...)
		}
	}
	return toks
}
