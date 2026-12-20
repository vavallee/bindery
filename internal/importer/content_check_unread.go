package importer

import (
	"path/filepath"
	"regexp"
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

var parentheticalRe = regexp.MustCompile(`[(\[][^)\]]*[)\]]`)

// unreadFileNamesTheBook reports whether the NAME of a file the content check
// cannot open (PDF, comic archive, FB2, DjVu, LIT) says it is the wanted book.
// Such a file has no title or author the check can read, so its name is all
// there is, and a wrong rule imports the wrong book (#4554). The rule is
// strict on purpose: after the author's name (any order, "Last, First"), the
// format and noise words, years and punctuation are taken out, what is left
// must EQUAL the book's title or original title, or the title without its
// subtitle or bracketed series suffix. Any leftover word fails it, so `Dune
// Messiah.pdf` is not `Dune` and `Hunger Games Trilogy.pdf` is not `The Hunger
// Games`. There is no fuzzy matching and no author plus one word shortcut.
//
// The cost is a right PDF whose name only approximately fits staying refused;
// Match to book or Warn mode imports it.
func unreadFileNamesTheBook(book *models.Book, names []string, path string) bool {
	if book == nil {
		return false
	}
	stem := titleTokens(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	stem = dropNoise(stem)
	variants := [][]string{stem}
	if stripped := stripAuthor(stem, names); len(stripped) > 0 {
		variants = append(variants, stripped)
	}
	for _, t := range []string{book.Title, book.OriginalTitle} {
		for _, cand := range titleCandidates(t) {
			for _, v := range variants {
				if slices.Equal(v, cand) {
					return true
				}
			}
		}
	}
	return false
}

// dropNoise removes noise words and four digit years from a token list.
func dropNoise(toks []string) []string {
	var out []string
	for _, t := range toks {
		if unreadNoiseWords[t] {
			continue
		}
		if n, err := strconv.Atoi(t); err == nil && len(t) == 4 && n >= 1400 && n <= 2100 {
			continue
		}
		out = append(out, t)
	}
	return out
}

// dropLeadingEnglishArticle removes a leading English article, so `Hunger Games` and
// `The Hunger Games` are one title.
func dropLeadingEnglishArticle(toks []string) []string {
	if len(toks) > 1 && (toks[0] == "the" || toks[0] == "a" || toks[0] == "an") {
		return toks[1:]
	}
	return toks
}

// titleCandidates are the token lists a file name may equal for a title: the
// whole title, the title without a bracketed suffix, and the part before a
// colon, each with and without its leading article.
func titleCandidates(title string) [][]string {
	var out [][]string
	add := func(s string) {
		toks := dropNoise(titleTokens(s))
		if len(toks) == 0 {
			return
		}
		out = append(out, toks, dropLeadingEnglishArticle(toks))
	}
	add(title)
	bare := strings.TrimSpace(parentheticalRe.ReplaceAllString(title, " "))
	add(bare)
	if i := strings.Index(bare, ":"); i > 0 {
		add(bare[:i])
	}
	return out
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
