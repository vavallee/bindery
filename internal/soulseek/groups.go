package soulseek

import (
	"github.com/vavallee/bindery/internal/downloader/slskd"
	"path"
	"regexp"
	"sort"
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
var partFolderRe = regexp.MustCompile(`(?i)^(cd|disc|disk|part|pt)[\s._-]*(` + markerNumber + `)(\s*(of|-|/)\s*\d+)?$`)

// markerNumber is what can follow a part or disc word: a number, a spelled out
// number to twenty, a letter A to H, or a roman numeral to ten. English only,
// like the words themselves.
const markerNumber = `\d+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|[a-h]|iv|ix|vi{0,3}|i{1,3}|x`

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
// The rule that decides every unsure case is the one Bindery had before disc
// folders were understood: a folder is one candidate. A wrong split hides the
// wanted book, and a lone track named after the whole book could import as it,
// so a folder is split only on clear evidence that it holds several works.
//
//   - An e-book is one file, so every e-book file is its own candidate.
//   - An audiobook folder is one candidate, with the disc and part folders under
//     it counted as that book's own (bookDir). It is split into one candidate
//     per file only when the files are separate books (see splitsIntoBooks).
//   - Discs are listed in disc order and tracks in natural order. Discs that
//     reuse the same leading track numbers would interleave in the one
//     download folder, so they are offered per disc instead.
func candidateGroups(entries []entry, w Wanted) []candidate {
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
		sort.SliceStable(es, func(i, j int) bool {
			if es[i].dir != es[j].dir {
				return naturalLess(es[i].dir, es[j].dir)
			}
			return naturalLess(path.Base(es[i].path), path.Base(es[j].path))
		})
		if len(es) > 1 && splitsIntoBooks(es, k.book, w) {
			for _, e := range es {
				out = append(out, candidate{user: k.user, whole: newGroup(e)})
			}
			continue
		}
		c := candidate{user: k.user, whole: newGroup(es...)}
		if dirs := distinctDirs(es); len(dirs) > 1 {
			c.parts = splitParts(es, k.book, dirs)
			if discsReuseNumbers(es) {
				c.whole = nil
			}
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
	trackWordRe  = regexp.MustCompile(`(?i)\b(cd|disc|disk|part|pt|chapter|ch|track|trk)[\s._-]*(` + markerNumber + `)\b`)
	volumeRe     = regexp.MustCompile(`(?i)\b(vol|volume)[\s._-]*(` + markerNumber + `)\b`)
	leadingNumRe = regexp.MustCompile(`^\s*\d+\s*[-.)_]*\s*`)
	digitsRe     = regexp.MustCompile(`\d+`)
	trackStartRe = regexp.MustCompile(`(?i)^\s*(\d+|(cd|disc|disk|part|pt|chapter|ch|track|trk)[\s._-]*(` + markerNumber + `)\b)`)
)

// stem is the file name without its folder and extension.
func stem(p string) string {
	b := path.Base(p)
	return strings.TrimSuffix(b, path.Ext(b))
}

// trackKey is a stem with its numbering taken out, so "Dune 01", "Dune Part 2"
// and "03 Dune" are all "dune" and "01" and "Track 07" are all empty.
//
// A volume number is not numbering: "Dune Vol 1" and "Dune Vol 2" are two books
// of a series, so the volume words and their numbers stay in the key.
func trackKey(stem string) string {
	s := strings.ToLower(stem)
	volumes := volumeRe.FindAllString(s, -1)
	s = volumeRe.ReplaceAllString(s, " ")
	s = trackWordRe.ReplaceAllString(s, " ")
	s = leadingNumRe.ReplaceAllString(s, "")
	s = digitsRe.ReplaceAllString(s, " ")
	key := strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '.' || r == '(' || r == ')'
	}), " ")
	for _, v := range volumes {
		key += "|" + strings.Join(strings.Fields(v), "")
	}
	return key
}

// trackLike reports whether a stem names a track and nothing else.
func trackLike(stem string) bool { return trackKey(stem) == "" }

// splitsIntoBooks reports whether several audio files in one book folder are
// separate books. That is only so when there is clear evidence:
//
//   - m4b and m4a files, which usually hold a whole book each, are separate
//     books unless their names differ only in numbering ("Dune 1", "Dune 2");
//   - other audio files are separate books only when the folder is named for the
//     wanted author and not for the wanted title (Frank Herbert\Dune.mp3 beside
//     Frank Herbert\Dune Messiah.mp3), and the names are not numbered tracks.
//
// Everything else is one book: chapters with their own titles ("The Boy Who
// Lived"), spelled out numbers ("Chapter One") and descriptive track names stay
// one candidate named for the folder. Known limit: a numbered list of different
// books ("01 - Dune.mp3", "02 - Dune Messiah.mp3") still reads as the tracks of
// one book, and is named for its folder.
func splitsIntoBooks(es []entry, bookFolder string, w Wanted) bool {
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
		return false
	}
	if isContainerFormat(es[0].ext) {
		return true
	}
	if allNumbered || w.Author == "" || bookFolder == "" {
		return false
	}
	folder := path.Base(bookFolder)
	return authorMatch(folder, w.Author) && (w.Title == "" || !titleMatch(folder, w.Title))
}

// isContainerFormat is a format that usually holds a whole book in one file.
func isContainerFormat(ext string) bool { return ext == "m4b" || ext == "m4a" }

var leadingNumber = regexp.MustCompile(`^\s*(\d+)`)

// discsReuseNumbers reports whether two disc folders both hold a file with the
// same leading track number. slskd writes the files flat, so "01 Intro" from
// disc 1 and "01 Sandworm" from disc 2 would sort into each other.
func discsReuseNumbers(es []entry) bool {
	seen := map[string]string{}
	for _, e := range es {
		m := leadingNumber.FindStringSubmatch(stem(e.path))
		if m == nil {
			continue
		}
		n := strings.TrimLeft(m[1], "0")
		if d, ok := seen[n]; ok && d != e.dir {
			return true
		}
		seen[n] = e.dir
	}
	return false
}

// naturalLess orders names with their digit runs as numbers: "2" before "10".
func naturalLess(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	for a != "" && b != "" {
		if isDigit(a[0]) && isDigit(b[0]) {
			na, ra := digitRun(a)
			nb, rb := digitRun(b)
			if na != nb {
				return len(na) < len(nb) || (len(na) == len(nb) && na < nb)
			}
			a, b = ra, rb
			continue
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		a, b = a[1:], b[1:]
	}
	return len(a) < len(b)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// digitRun splits a leading digit run, without its leading zeros, from s.
func digitRun(s string) (digits, rest string) {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	d := strings.TrimLeft(s[:i], "0")
	return d, s[i:]
}

// nameSource is the name a candidate is titled and parsed from: the file's own
// name for a single file, the book folder's name for several, and the folder's
// name for a lone m4b or m4a that is only a track number.
func (g *group) nameSource() (name string, isFile bool) {
	fileName := path.Base(g.paths[0])
	folder := path.Base(g.dir)
	hasFolder := g.dir != "" && folder != "." && folder != "/"
	if len(g.paths) == 1 {
		// A lone m4b or m4a that is only a track number is a whole book in a
		// folder named for it. Any other single file keeps its own name, so
		// one track of several is never titled as the whole book.
		if hasFolder && isContainerFormat(g.ext) && trackLike(stem(g.paths[0])) {
			return folder, false
		}
		return fileName, true
	}
	if hasFolder {
		return folder, false
	}
	return fileName, true
}
