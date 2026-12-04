package importer

import (
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// The ASIN of one bulk import unit (#4200): what Manual Import matches on and
// offers to the online lookup in "Add and use".

// bracketedISBN10Re finds a numeric ASIN written the way Audible exports write
// one, in square brackets. Audible uses the print ISBN-10 as the ASIN of many
// audiobooks ("[177424845X]"). A bare ten digit number in a name is never
// taken: it is as often a date stamp or a release id.
var bracketedISBN10Re = regexp.MustCompile(`\[\s*(\d{9}[\dX])\s*\]`)

// unitASINSamples is how many tracks of a folder unit have their tags read.
// A folder with no ASIN tags costs one read, since the first blank ends it.
const unitASINSamples = 5

// unitID is a unit's ASIN and where it came from.
type unitID struct {
	asin string
	// fromTag: read from the audio tags.
	fromTag bool
	// tagOnly: from the tags with the name not saying the same. Tags can be
	// wrong or left over from a template, so a catalogue match on such a value
	// is checked against the unit's title and author.
	tagOnly bool
}

// unitASIN returns the ASIN of an audiobook unit. The tags win over the name,
// as they do in the library scan, except where nameOutranksTag says otherwise.
func unitASIN(path string) unitID {
	tagged, named := unitTagASIN(path), nameASIN(path)
	if tagged == "" || nameOutranksTag(tagged, named) {
		return unitID{asin: named}
	}
	return unitID{asin: tagged, fromTag: true, tagOnly: tagged != named}
}

// nameOutranksTag reports that a name's "B0" ASIN is kept over a numeric one
// from the tags. A numeric tag value is often the print ISBN, while "B0..." is
// only ever an ASIN.
func nameOutranksTag(tagged, named string) bool {
	return !strings.HasPrefix(tagged, "B") && strings.HasPrefix(named, "B0")
}

// tagASINContradicted reports that the book a tag ASIN points at is not what
// the unit's title and author say it is. Either side of a backwards filename
// ("Author - Title") is accepted.
//
// The titles must be one work's, not merely overlap: titleMatch calls "Dune" a
// match for "Children of Dune", which is the very mix up a wrong tag makes. A
// false alarm only costs a click, since the book is still offered.
func tagASINContradicted(b models.Book, title, author string, authorNames map[int64]string) bool {
	name := authorNames[b.AuthorID]
	if title != "" && author != "" && sameMainTitle(b.Title, author) && confidentAuthorMatch(title, name) {
		return false
	}
	if title != "" && !sameMainTitle(b.Title, title) {
		return true
	}
	return author != "" && !lookupAuthorMatch(author, name)
}

// sameMainTitle reports that two titles name one work: the same significant
// words once the bracketed notes and any subtitle after a colon are set aside.
func sameMainTitle(a, b string) bool {
	ta, tb := mainTitleTokens(a), mainTitleTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return normalizeTitle(a) == normalizeTitle(b)
	}
	slices.Sort(ta)
	slices.Sort(tb)
	return slices.Equal(slices.Compact(ta), slices.Compact(tb))
}

func mainTitleTokens(s string) []string {
	s = withoutAnnotations(s)
	if i := strings.Index(s, ":"); i > 0 {
		s = s[:i]
	}
	return titleSigTokens(s)
}

// libraryTagASINContradicted is tagASINContradicted for the library scan, where
// the evidence is the book folder's title and an author folder the catalogue
// knows. The file's own name is not used: "part1.mp3" says nothing, and the
// tags are the very thing being checked. A disc or volume folder is no title.
func libraryTagASINContradicted(b *models.Book, bookAuthor, layoutTitle, layoutAuthor string, authors map[int64]*models.Author) bool {
	if layoutTitle != "" && !IsDiscFolderName(layoutTitle) && !sameMainTitle(b.Title, layoutTitle) {
		return true
	}
	if layoutAuthor == "" || lookupAuthorMatch(layoutAuthor, bookAuthor) {
		return false
	}
	for _, a := range authors {
		if confidentAuthorMatch(layoutAuthor, a.Name) {
			return true // an author the catalogue knows, and not this book's
		}
	}
	return false
}

// unconfirmed turns res into a choice for the person, offering b first and
// then whatever res had found.
func unconfirmed(res LookupResult, b models.Book) LookupResult {
	candidates := []models.Book{b}
	if res.Book != nil && res.Book.ID != b.ID {
		candidates = append(candidates, *res.Book)
	}
	for _, c := range res.Candidates {
		if c.ID != b.ID {
			candidates = append(candidates, c)
		}
	}
	res.Match, res.Book, res.Candidates, res.byTagOnly = "ambiguous", nil, candidates, false
	return res
}

// demoteSharedTagASINs unticks matches made on a tag ASIN that units with
// different titles also carry: one value cannot be all of those books, and
// importing them together would merge them into one.
func demoteSharedTagASINs(results []LookupResult) {
	first := map[string]string{}
	shared := map[string]bool{}
	for _, r := range results {
		if r.tagASIN == "" {
			continue
		}
		key := strings.ToLower(r.ParsedTitle + "\x00" + r.ParsedAuthor)
		if seen, ok := first[r.tagASIN]; !ok {
			first[r.tagASIN] = key
		} else if seen != key {
			shared[r.tagASIN] = true
		}
	}
	for i, r := range results {
		if r.byTagOnly && r.Book != nil && shared[r.tagASIN] {
			results[i] = unconfirmed(r, *r.Book)
		}
	}
}

// nameASIN reads an ASIN from a unit's file or folder name. It is stricter
// than ParseFilename's asinRe, whose match may be a ten letter word starting
// with B ("BEGINNINGS"): a value sent to an online lookup must hold a digit.
func nameASIN(path string) string {
	name := trimFileExt(path, filepath.Base(path))
	for _, m := range asinRe.FindAllString(name, -1) {
		if strings.ContainsAny(m, "0123456789") {
			return m
		}
	}
	for _, m := range bracketedISBN10Re.FindAllStringSubmatch(name, -1) {
		if isASIN(m[1]) {
			return m[1]
		}
	}
	return ""
}

// unitTagASIN reads the ASIN from a unit's embedded audio tags: the file
// itself, or up to unitASINSamples files spread across a folder. Every file
// read must carry the same one. A folder unit can be several books lying loose
// together, and one track's ASIN must not speak for the others.
func unitTagASIN(path string) string {
	files := unitAudioFiles(path)
	n := min(len(files), unitASINSamples)
	asin := ""
	for i := range n {
		// Evenly spread, first and last included.
		f := files[i*(len(files)-1)/max(n-1, 1)]
		if !IsAudioTagFile(f) {
			return ""
		}
		tags, err := ReadAudioTags(f)
		if err != nil {
			slog.Debug("bulk import: audio tags unreadable; no ASIN from tags", "path", f, "error", err)
			return ""
		}
		if tags.ASIN == "" || (asin != "" && tags.ASIN != asin) {
			return ""
		}
		asin = tags.ASIN
	}
	return asin
}

// unitAudioFiles lists a unit's audio files in name order. Only regular files
// (or links to one) are listed, so opening one cannot block on a pipe. Hidden
// entries are skipped, which covers the "._" files macOS leaves on shares. A
// folder too large to walk in full returns nothing.
func unitAudioFiles(path string) []string {
	const limit = 2000
	count := 0
	var files []string
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		count++
		if count > limit {
			files = nil
			return filepath.SkipAll
		}
		if p != path && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !IsAudioFile(p) {
			return nil
		}
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	return files
}
