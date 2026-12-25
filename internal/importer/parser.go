package importer

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vavallee/bindery/internal/models"
)

// ParsedFile contains metadata extracted from a filename.
type ParsedFile struct {
	Title        string
	Author       string
	Series       string
	SeriesNumber string
	ISBN         string
	ASIN         string
	Year         string
	Format       string // epub, mobi, pdf, etc.
	FilePath     string
}

var (
	// ISBN-13 pattern (with or without hyphens)
	isbnRe = regexp.MustCompile(`(?:978|979)[-\s]?\d[-\s]?\d[-\s]?\d[-\s]?\d[-\s]?\d[-\s]?\d[-\s]?\d[-\s]?\d[-\s]?\d[-\s]?\d`)
	// ISBN-10 pattern
	isbn10Re = regexp.MustCompile(`\b\d{9}[\dXx]\b`)
	// ASIN candidate: 10-char uppercase alphanumeric starting with B. A
	// candidate is an ASIN only if it also holds a digit; use findASIN and
	// stripASIN, never this pattern alone (#4623).
	asinRe = regexp.MustCompile(`\bB[0-9A-Z]{9}\b`)
	// Year pattern
	yearRe = regexp.MustCompile(`\b(19|20)\d{2}\b`)
	// Common separator patterns: "Title - Author" (spaces required around dash), "Title by Author"
	titleAuthorRe = regexp.MustCompile(`(?i)^(.+?)\s+[-–]\s+(.+?)$`)
	byAuthorRe    = regexp.MustCompile(`(?i)^(.+?)\s+by\s+(.+?)$`)
	// "Author - [Series #N] - Title (tags)" — the de-facto Calibre/release naming
	// convention where the AUTHOR leads and the title trails the series tag.
	// The generic Title-Author splitter below gets this exactly backwards (it
	// would call the author the title), so detect it first (issue #1014).
	// Groups: 1=author, 2=series, 3=number, 4=title remainder.
	authorSeriesTitleRe = regexp.MustCompile(`(?i)^(.+?)\s+[-–]\s+\[([A-Za-z][^\]]*?),?\s*(?:book|vol(?:ume)?|part)?\.?\s*#?(\d+(?:\.\d+)?)\]\s+[-–]\s+(.+)$`)
	// Collapse runs of " - " separators left behind when an inline tag (e.g. a
	// stripped series bracket) sat between two dashes: "A -  - B" -> "A - B".
	dashCollapseRe = regexp.MustCompile(`(?:\s+[-–]\s+){2,}`)
	// Dot/underscore word-separator pattern (common in release filenames)
	dotSepRe = regexp.MustCompile(`[._]+`)
	// Clean up patterns
	cleanRe = regexp.MustCompile(`[\[\(\{].*?[\]\)\}]`) // remove [brackets], (parens) and {braces}
	multiSp = regexp.MustCompile(`\s{2,}`)

	// Series patterns extracted before bracket/paren stripping.
	// Series name must start with a letter to avoid matching ISBNs like [978-...] or years like (2012).
	// Matches: [Series Name #N], [Series Name, Book N], [Series Name Vol. N]
	seriesBracketRe = regexp.MustCompile(`(?i)\[([A-Za-z][^\]]*?),?\s*(?:book|vol(?:ume)?|part)?\.?\s*#?(\d+(?:\.\d+)?)\]`)
	// Matches: (Series Name #N), (Series Name, Book N)
	seriesParenRe = regexp.MustCompile(`(?i)\(([A-Za-z][^)]*?),?\s*(?:book|vol(?:ume)?|part)?\.?\s*#?(\d+(?:\.\d+)?)\)`)
	// Leading position number at start of base name: "01 - Title" or "1. Title"
	leadingNumRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*[-–.]\s+`)
	// trackCounterPrefixRe matches a leading "track of total" counter and the
	// separator after it: "001-190 - ", "07 of 12 - ", "3/10 - ". Both numbers
	// are required, so a real title that merely starts with a number ("1984 -
	// George Orwell", "11-22-63 - Stephen King" has three) is left alone.
	trackCounterPrefixRe = regexp.MustCompile(`^\d{1,4}\s*(?:-|/|of)\s*\d{1,4}\s+-\s+`)
	// "Series Book N - Title" or "Series Book N: Title" inline pattern (after dot/underscore expansion).
	// Captures: series name, book number, title (and optional author after another " - ").
	seriesBookInlineRe = regexp.MustCompile(`(?i)^(.+?)\s+(?:book|vol(?:ume)?|part)\.?\s*(\d+(?:\.\d+)?)\s*[-–:]\s*(.+)$`)
	// Readarr-style "{Series} #{N} - {Title}" book folder, e.g.
	// "Discworld #8 - Guards! Guards!" (issue #1234). The hash + number + " - "
	// separator distinguishes it from an ordinary "Title - Author" name, so the
	// series prefix can be stripped to recover the real title (and surface the
	// series + position). Groups: 1=series, 2=number, 3=title.
	seriesHashTitleRe = regexp.MustCompile(`^(.+?)\s+#(\d+(?:\.\d+)?)\s+[-–]\s+(.+)$`)
)

// parseSeriesFolder splits a Readarr-style "{Series} #{N} - {Title}" folder or
// file base name (e.g. "Discworld #8 - Guards! Guards!") into its series,
// number, and title parts. ok is false when the name does not carry the
// "#N - " series marker. Unicode dash variants are normalized first so an
// em-dash separator parses the same as a hyphen (reuses dashNormalizer, #1291).
func parseSeriesFolder(name string) (series, number, title string, ok bool) {
	name = dashNormalizer.Replace(name)
	if m := seriesHashTitleRe.FindStringSubmatch(name); len(m) == 4 {
		return strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), strings.TrimSpace(m[3]), true
	}
	return "", "", "", false
}

// dashNormalizer rewrites the Unicode dash variants a library or OS might use
// (Unicode/non-breaking hyphen, figure dash, en dash, em dash, horizontal bar,
// minus sign) to a plain ASCII hyphen, so the "Title - Author" and series
// separators above match regardless of which dash the path uses. Without it an
// em-dash folder ("Title — Author", common from macOS/auto-formatting) never
// splits and the whole name falls through as the title, matching nothing.
var dashNormalizer = strings.NewReplacer(
	"‐", "-", // ‐ hyphen
	"‑", "-", // ‑ non-breaking hyphen
	"‒", "-", // ‒ figure dash
	"–", "-", // – en dash
	"—", "-", // — em dash
	"―", "-", // ― horizontal bar
	"−", "-", // − minus sign
)

// ParseFilename extracts book metadata from a filename or directory name.
func ParseFilename(path string) ParsedFile {
	p := ParsedFile{FilePath: path}

	if models.IsBookFilePath(path) {
		p.Format = strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	}

	// Work with the base name without extension
	name := trimFileExt(path, filepath.Base(path))

	// Normalize Unicode dash variants to a plain hyphen up front so every
	// dash-based separator below (Title - Author, Author - [Series] - Title,
	// leading position number, ...) matches an em dash the same as a hyphen.
	name = dashNormalizer.Replace(name)

	// Numbered audiobook rips prefix every track with "NNN-TOTAL - " (or
	// "NNN of TOTAL - "), then repeat the book title: "001-190 - The Girl with
	// All the Gifts". The Title - Author split below would otherwise take the
	// track counter as the title and the real title as the author, so every
	// file in the folder parsed as a different non-title and none matched
	// (#2547). A counter pair followed by the separator is never a title.
	name = trackCounterPrefixRe.ReplaceAllString(name, "")

	// Extract ASIN if present and strip it so it doesn't pollute the title
	if asin := findASIN(name); asin != "" {
		p.ASIN = asin
		name = strings.TrimSpace(stripASINs(name))
	}

	// "Author - [Series #N] - Title" convention (issue #1014): the author leads
	// and the title trails the series tag. Handle this before the generic
	// Title-Author split, which would otherwise invert them and glue the stray
	// post-bracket dash onto the author.
	if m := authorSeriesTitleRe.FindStringSubmatch(name); len(m) == 5 {
		p.Author = strings.TrimSpace(m[1])
		p.Series = strings.TrimSpace(m[2])
		p.SeriesNumber = strings.TrimSpace(m[3])
		titlePart := m[4]
		// Pull ISBN / year out of the title remainder, then strip tag groups.
		if isbn := isbnRe.FindString(titlePart); isbn != "" {
			p.ISBN = strings.ReplaceAll(strings.ReplaceAll(isbn, "-", ""), " ", "")
		} else if isbn := isbn10Re.FindString(titlePart); isbn != "" {
			p.ISBN = isbn
		}
		if y := yearRe.FindString(titlePart); y != "" {
			p.Year = y
		}
		titlePart = splitDotWords(titlePart)
		titlePart = cleanRe.ReplaceAllString(titlePart, "")
		titlePart = multiSp.ReplaceAllString(titlePart, " ")
		p.Title = strings.TrimSpace(titlePart)
		return p
	}

	// Extract series info from bracket/paren notation before cleanRe strips them.
	// Try the filename first, then the parent directory name (ABS-style layout).
	if m := seriesBracketRe.FindStringSubmatch(name); len(m) == 3 {
		p.Series = strings.TrimSpace(m[1])
		p.SeriesNumber = strings.TrimSpace(m[2])
		name = strings.TrimSpace(seriesBracketRe.ReplaceAllString(name, " "))
	} else if m := seriesParenRe.FindStringSubmatch(name); len(m) == 3 {
		p.Series = strings.TrimSpace(m[1])
		p.SeriesNumber = strings.TrimSpace(m[2])
		name = strings.TrimSpace(seriesParenRe.ReplaceAllString(name, " "))
	}
	if p.Series == "" {
		// Fall back to parent directory: covers ABS layout Author/Series Name, Book N/title.m4b
		dir := filepath.Base(filepath.Dir(path))
		if m := seriesBracketRe.FindStringSubmatch(dir); len(m) == 3 {
			p.Series = strings.TrimSpace(m[1])
			p.SeriesNumber = strings.TrimSpace(m[2])
		} else if m := seriesParenRe.FindStringSubmatch(dir); len(m) == 3 {
			p.Series = strings.TrimSpace(m[1])
			p.SeriesNumber = strings.TrimSpace(m[2])
		} else if s, n, _, ok := parseSeriesFolder(dir); ok {
			// Readarr layout: the book folder is "{Series} #{N} - {Title}", e.g.
			// "Discworld #8 - Guards! Guards!" (issue #1234). Surface the series
			// and position so the series-position reconciliation fallback can
			// match books whose title differs from the series opener.
			p.Series = s
			p.SeriesNumber = n
		}
	}
	// If we have a series but no number yet, check if the base name leads with one:
	// e.g. ABS "01 - Dune.m4b" inside a "Dune Chronicles" folder.
	if p.Series != "" && p.SeriesNumber == "" {
		if m := leadingNumRe.FindStringSubmatch(name); len(m) == 2 {
			p.SeriesNumber = m[1]
			name = strings.TrimSpace(leadingNumRe.ReplaceAllString(name, ""))
		}
	}

	// Extract ISBN if present
	if isbn := isbnRe.FindString(name); isbn != "" {
		p.ISBN = strings.ReplaceAll(strings.ReplaceAll(isbn, "-", ""), " ", "")
	} else if isbn := isbn10Re.FindString(name); isbn != "" {
		p.ISBN = isbn
	}

	// Extract year
	if y := yearRe.FindString(name); y != "" {
		p.Year = y
	}

	// Replace dots and underscores with spaces (common release filename
	// separators), keeping the dots of initials in a spaced name.
	name = splitDotWords(name)

	// Clean brackets/parens content
	cleaned := cleanRe.ReplaceAllString(name, "")
	cleaned = multiSp.ReplaceAllString(cleaned, " ")
	// Collapse the empty "A -  - B" gap a stripped inline tag can leave behind.
	cleaned = dashCollapseRe.ReplaceAllString(cleaned, " - ")
	cleaned = strings.TrimSpace(cleaned)

	// Try "Series Book N - Title" or "Series Book N - Title - Author" inline pattern.
	// Must run before titleAuthorRe so "Book 2 -" isn't mis-split as title/author.
	if m := seriesBookInlineRe.FindStringSubmatch(cleaned); len(m) == 4 {
		if p.Series == "" {
			p.Series = strings.TrimSpace(m[1])
		}
		if p.SeriesNumber == "" {
			p.SeriesNumber = strings.TrimSpace(m[2])
		}
		rest := strings.TrimSpace(m[3])
		// The rest may itself be "Title - Author"
		if m2 := titleAuthorRe.FindStringSubmatch(rest); len(m2) == 3 {
			p.Title = strings.TrimSpace(m2[1])
			p.Author = strings.TrimSpace(m2[2])
		} else {
			p.Title = rest
		}
		return p
	}

	// Try "Title - Author" pattern
	if m := titleAuthorRe.FindStringSubmatch(cleaned); len(m) == 3 {
		p.Title = strings.TrimSpace(m[1])
		p.Author = strings.TrimSpace(m[2])
		return p
	}

	// Try "Title by Author" pattern
	if m := byAuthorRe.FindStringSubmatch(cleaned); len(m) == 3 {
		p.Title = strings.TrimSpace(m[1])
		p.Author = strings.TrimSpace(m[2])
		return p
	}

	// Fallback: entire cleaned name is the title
	p.Title = cleaned
	return p
}

// trimFileExt drops name's file extension when it is a book or audio one. A
// manual import scan hands ParseFilename folders as well as files, and a
// folder has no extension: filepath.Ext only finds the last dot, so "The War
// of the Worlds - H. G. Wells [m4b]" lost ". Wells [m4b]" and parsed as the
// author "H G". Every file the importer parses is a book or audio file, so the
// known list is the whole test; a shape match let ".WELLS" pass as one.
func trimFileExt(path, name string) string {
	if models.IsBookFilePath(path) || IsAudioFile(path) {
		return strings.TrimSuffix(name, filepath.Ext(name))
	}
	return name
}

// splitDotWords turns the dots and underscores a release name puts between
// words into spaces. A name with no spaces in it ("The.Martian.-.Andy.Weir")
// uses them for every word break, so they all go, as they always have. In a
// name that already has spaces a dot is punctuation unless it is glued between
// two words: the dots of initials ("H. G. Wells", "J.R.R. Tolkien") and
// abbreviations ("Dr. Sleep") stay, so the author reaches the metadata search
// the way the providers spell it, while "Dune.Messiah" still splits.
func splitDotWords(s string) string {
	if !strings.ContainsRune(s, ' ') {
		return dotSepRe.ReplaceAllString(s, " ")
	}
	// Work on bytes, not runes: a []rune round trip turns every invalid UTF-8
	// byte (a Latin-1 file name is legal on Linux) into the 3 byte U+FFFD, so
	// the title would no longer be a substring of the name it came from.
	s = strings.ReplaceAll(s, "_", " ")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '.' {
			b.WriteByte(s[i])
			continue
		}
		end := i
		for end < len(s) && s[end] == '.' {
			end++
		}
		// The word in front of the dot run, back to the last non letter.
		word := 0
		for k := i; k > 0; {
			r, size := utf8.DecodeLastRuneInString(s[:k])
			if !unicode.IsLetter(r) {
				break
			}
			word++
			k -= size
		}
		atBreak := end == len(s)
		if !atBreak {
			r, _ := utf8.DecodeRuneInString(s[end:])
			atBreak = unicode.IsSpace(r)
		}
		initial := end-i == 1 && word == 1
		if atBreak || initial {
			b.WriteString(s[i:end])
		} else {
			b.WriteByte(' ')
		}
		i = end - 1
	}
	return b.String()
}

// IsBookFile returns true if the path has a recognized book extension. The
// allowlist lives in models.IsBookFilePath so the Calibre import, which this
// package cannot be imported by, reads the same set (#3630).
func IsBookFile(path string) bool {
	return models.IsBookFilePath(path)
}

// findASIN returns the first ASIN written in a file or folder name, or "".
// A word is an ASIN only if it holds a digit: "BARCHESTER" and "BEGINNINGS"
// match the letter pattern and are ordinary title words (#4623). Any digit
// qualifies, not only the "B0" prefix, because real ASINs such as the
// "B1..." and "B2..." ranges exist and a ten letter word has no digit at all.
// Matching is case sensitive, so a lowercase word never counts.
func findASIN(name string) string {
	for _, m := range asinRe.FindAllString(name, -1) {
		if strings.ContainsAny(m, "0123456789") {
			return m
		}
	}
	return ""
}

// stripASINs replaces every ASIN in a name with a space and leaves the words
// that only look like one, so a title word is not removed with it.
func stripASINs(name string) string {
	return asinRe.ReplaceAllStringFunc(name, func(m string) string {
		if strings.ContainsAny(m, "0123456789") {
			return " "
		}
		return m
	})
}
