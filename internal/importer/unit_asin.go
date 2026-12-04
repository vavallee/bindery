package importer

import (
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// unitASIN returns the ASIN of an audiobook unit, or "". The tags win over the
// name, as they do in the library scan: a tag declares its value to be an
// ASIN, while a name is only read by shape.
func unitASIN(path string) string {
	if asin := unitTagASIN(path); asin != "" {
		return asin
	}
	return nameASIN(path)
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
