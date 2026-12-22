package soulseek

import (
	"github.com/vavallee/bindery/internal/downloader/slskd"
	"path"
	"regexp"
	"strings"
)

// entry is one file a peer listed, already filtered to a format Bindery takes.
type entry struct {
	user string
	resp slskd.SearchResponse
	file slskd.SearchFile
	path string // forward slashes
	dir  string
	ext  string
}

// candidate is what one (peer, format, book) becomes. whole is the book as one
// download. parts are the per disc downloads to offer when whole cannot be
// grabbed (see splitParts); they are empty for a book in one folder.
type candidate struct {
	user  string
	whole *group
	parts []*group
}

// partFolderRe matches the folder a multi disc audiobook keeps one disc in. A
// volume folder is deliberately not here: "Vol 2" is usually the next book of
// a series, not the second half of this one.
var partFolderRe = regexp.MustCompile(`(?i)^(cd|disc|disk|part|pt)[\s._-]*\d+(\s*(of|-|/)\s*\d+)?$`)

// bookDir is dir without its trailing disc and part folders, so
// "Book - Author/CD1" and "Book - Author/CD2" are both "Book - Author".
func bookDir(dir string) string {
	for dir != "" {
		base := path.Base(dir)
		if !partFolderRe.MatchString(strings.TrimSpace(base)) {
			break
		}
		if i := strings.LastIndex(dir, "/"); i >= 0 {
			dir = dir[:i]
		} else {
			dir = ""
		}
	}
	return dir
}

// candidateGroups turns a peer's files into candidates.
//
//   - An e-book is one file, so every e-book file is its own candidate. A folder
//     named for an author that holds three books is three candidates, never one
//     candidate titled with the author's name.
//   - An audiobook is the tracks of one book folder, with the disc and part
//     folders under it counted as that book's own (bookDir). The tracks of a
//     folder that are not parts of one book (see partsOfOneBook) are one
//     candidate each.
func candidateGroups(entries []entry) []candidate {
	type key struct{ user, ext, book string }
	buckets := map[key][]entry{}
	var order []key
	for _, e := range entries {
		k := key{e.user, e.ext, bookDir(e.dir)}
		if ebookFormats[e.ext] {
			k.book = e.path // one candidate per e-book file
		}
		if _, ok := buckets[k]; !ok {
			order = append(order, k)
		}
		buckets[k] = append(buckets[k], e)
	}
	var out []candidate
	for _, k := range order {
		es := buckets[k]
		if len(es) > 1 && !partsOfOneBook(es) {
			for _, e := range es {
				out = append(out, candidate{user: k.user, whole: newGroup(e)})
			}
			continue
		}
		c := candidate{user: k.user, whole: newGroup(es...)}
		if dirs := distinctDirs(es); len(dirs) > 1 {
			c.parts = splitParts(es, k.book, dirs)
		}
		out = append(out, c)
	}
	return out
}

func newGroup(es ...entry) *group {
	g := &group{resp: es[0].resp, dir: es[0].dir, ext: es[0].ext}
	for _, e := range es {
		g.files = append(g.files, e.file)
		g.paths = append(g.paths, e.path)
		g.size += e.file.Size
	}
	g.dir = bookDir(es[0].dir)
	return g
}

func distinctDirs(es []entry) []string {
	var dirs []string
	seen := map[string]bool{}
	for _, e := range es {
		if !seen[e.dir] {
			seen[e.dir] = true
			dirs = append(dirs, e.dir)
		}
	}
	return dirs
}

// splitParts is the fallback for a multi disc book that cannot be one
// download: two discs that both hold "01.mp3" would write to the same file in
// the one destination folder, and a book over the file or size cap is refused.
// Each disc is then offered by itself, named for its book and its disc so
// nobody mistakes half a book for the whole.
func splitParts(es []entry, book string, dirs []string) []*group {
	var parts []*group
	for _, d := range dirs {
		var sub []entry
		for _, e := range es {
			if e.dir == d {
				sub = append(sub, e)
			}
		}
		g := newGroup(sub...)
		g.dir = book
		g.label = path.Base(d)
		parts = append(parts, g)
	}
	return parts
}

var (
	trackWordRe  = regexp.MustCompile(`(?i)\b(cd|disc|disk|part|pt|chapter|ch|track|trk)[\s._-]*\d+\b`)
	leadingNumRe = regexp.MustCompile(`^\s*\d+\s*[-.)_]*\s*`)
	digitsRe     = regexp.MustCompile(`\d+`)
	trackStartRe = regexp.MustCompile(`(?i)^\s*(\d+|(cd|disc|disk|part|pt|chapter|ch|track|trk)[\s._-]*\d+)`)
)

// stem is the file name without its folder and extension.
func stem(p string) string {
	b := path.Base(p)
	return strings.TrimSuffix(b, path.Ext(b))
}

// trackKey is a stem with its numbering taken out, so "Dune 01", "Dune Part 2"
// and "03 Dune" are all "dune" and "01" and "Track 07" are all empty.
func trackKey(stem string) string {
	s := strings.ToLower(stem)
	s = trackWordRe.ReplaceAllString(s, " ")
	s = leadingNumRe.ReplaceAllString(s, "")
	s = digitsRe.ReplaceAllString(s, " ")
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '.' || r == '(' || r == ')'
	}), " ")
}

// trackLike reports whether a stem names a track and nothing else.
func trackLike(stem string) bool { return trackKey(stem) == "" }

// partsOfOneBook reports whether several audio files are the parts of one book
// rather than several books side by side. They are when their names differ only
// in numbering ("Dune 01", "Dune 02", "01", "Track 02"), or, for a format that
// splits a book into tracks (not m4b or m4a, which usually hold a whole book in
// one file), when every name starts with a track number or a disc, part or
// chapter word. Anything else, such as Dune.mp3 beside Dune Messiah.mp3, is
// separate books. A numbered list of different books ("01 - Dune", "02 - Dune
// Messiah") still reads as tracks of one book; the candidate is then named for
// its folder, not for any of them.
func partsOfOneBook(es []entry) bool {
	keys := map[string]bool{}
	allNumbered := true
	for _, e := range es {
		st := stem(e.path)
		keys[trackKey(st)] = true
		if !trackStartRe.MatchString(st) {
			allNumbered = false
		}
	}
	if len(keys) == 1 {
		return true
	}
	ext := es[0].ext
	return allNumbered && ext != "m4b" && ext != "m4a"
}

// nameSource is the name a candidate is titled and parsed from: the file's own
// name for a single file, the book folder's name for several, and the folder's
// name for a single file that is only a track number.
func (g *group) nameSource() (name string, isFile bool) {
	fileName := path.Base(g.paths[0])
	folder := path.Base(g.dir)
	hasFolder := g.dir != "" && folder != "." && folder != "/"
	if len(g.paths) == 1 {
		// A file inside a disc or part folder, or one that is only a track
		// number, is named for its book folder.
		inPart := path.Dir(g.paths[0]) != g.dir && path.Dir(g.paths[0]) != "."
		if hasFolder && (inPart || trackLike(stem(g.paths[0]))) {
			return folder, false
		}
		return fileName, true
	}
	if hasFolder {
		return folder, false
	}
	return fileName, true
}
