package importer

import (
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dhowden/tag"

	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/models"
)

// The ASIN of one bulk import unit (#4200): what Manual Import offers as a
// candidate and sends to the online lookup in "Add and use". It never makes a
// match confident, and nothing here is used by the library scan, which reads
// tags through ReadAudioTags as it did before.

// bracketedISBN10Re finds a numeric ASIN written the way Audible exports write
// one, in square brackets. Audible uses the print ISBN-10 as the ASIN of many
// audiobooks ("[177424845X]"). A bare ten digit number in a name is never
// taken: it is as often a date stamp or a release id.
var bracketedISBN10Re = regexp.MustCompile(`\[\s*(\d{9}[\dX])\s*\]`)

// unitASINSamples is how many tracks of a folder unit have their tags read.
// A folder with no ASIN tags costs one read, since the first blank ends it.
const unitASINSamples = 5

// isUnitASIN is isASIN widened to the numeric form: an ISBN-10 with a valid
// check digit. One digit repeated ("0000000000") passes that check and is a
// placeholder, so it is refused.
func isUnitASIN(s string) bool {
	if isASIN(s) {
		return true
	}
	return len(s) == 10 && s == strings.ToUpper(s) && !strings.ContainsAny(s, "- ") &&
		isbnutil.ValidISBN10(s) && strings.Count(s, s[:1]) != len(s)
}

// unitASIN returns the ASIN of an audiobook unit, from its audio tags or else
// its name. A name's "B0" ASIN is kept over a numeric tag, which is often the
// print ISBN.
func unitASIN(path string) string {
	tagged, named := unitTagASIN(path), nameASIN(path)
	if tagged == "" || (!strings.HasPrefix(tagged, "B") && strings.HasPrefix(named, "B0")) {
		return named
	}
	return tagged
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
		if isUnitASIN(m[1]) {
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
		got, err := fileTagASIN(f)
		if err != nil {
			slog.Debug("bulk import: audio tags unreadable; no ASIN from tags", "path", f, "error", err)
			return ""
		}
		if got == "" || (asin != "" && got != asin) {
			return ""
		}
		asin = got
	}
	return asin
}

// fileTagASIN reads one file's tag ASIN with the same guards ReadAudioTags
// applies to hostile data, and pickUnitASIN's wider reading of the value.
func fileTagASIN(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := checkAudioTagClaims(f); err != nil {
		return "", err
	}
	m, err := readLibraryTags(f)
	if err != nil {
		return "", err
	}
	return pickUnitASIN(m.raw), nil
}

// pickUnitASIN is pickAudioASIN for Manual Import. It accepts numeric ASINs,
// and it reads MP4 freeform values, which the library returns with the data
// atom's four locale bytes (NULs) still on the front, several data atoms
// joined with ";".
func pickUnitASIN(raw map[string]any) string {
	pick := func(s string) string {
		for _, part := range strings.Split(s, ";") {
			if part = strings.TrimSpace(strings.Trim(part, "\x00")); isUnitASIN(part) {
				return part
			}
		}
		return ""
	}
	for _, k := range []string{"ASIN", "asin", "audible_asin", "AUDIBLE_ASIN"} {
		if s, ok := raw[k].(string); ok {
			if asin := pick(s); asin != "" {
				return asin
			}
		}
	}
	for k, v := range raw {
		c, ok := v.(*tag.Comm)
		if !ok || !strings.HasPrefix(k, "TX") {
			continue
		}
		desc := strings.ToUpper(strings.TrimSpace(c.Description))
		if desc != "ASIN" && desc != "AUDIBLE_ASIN" {
			continue
		}
		if asin := pick(c.Text); asin != "" {
			return asin
		}
	}
	return ""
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

// offerASINBook adds the library book carrying the unit's ASIN to a result
// that is not confident, as the first candidate for the person to pick. A
// confident result stands as it is: an ASIN written in the name already
// matched in matchUnit, and a tag can be wrong or left over from a template, so
// it never decides a match.
func offerASINBook(res LookupResult, asin string, books []models.Book) LookupResult {
	if asin == "" || res.Match == "confident" {
		return res
	}
	for i := range books {
		if books[i].ASIN != asin {
			continue
		}
		candidates := []models.Book{books[i]}
		for _, c := range res.Candidates {
			if c.ID != books[i].ID {
				candidates = append(candidates, c)
			}
		}
		res.Match, res.Candidates = "ambiguous", candidates
		break
	}
	return res
}
