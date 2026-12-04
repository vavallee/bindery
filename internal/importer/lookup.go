package importer

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// LookupResult is the outcome of a Lookup call.
type LookupResult struct {
	// Match is "confident" (single match), "ambiguous" (multiple matches), or
	// "none" (no match found in the local catalogue).
	Match          string        `json:"match"`
	Book           *models.Book  `json:"book,omitempty"`
	Candidates     []models.Book `json:"candidates,omitempty"`
	DetectedFormat string        `json:"detectedFormat"`
	ParsedTitle    string        `json:"parsedTitle"`
	ParsedAuthor   string        `json:"parsedAuthor"`
	// ASIN is an audiobook unit's ASIN, from its audio tags or its name.
	// Only the bulk folder import fills it (#4200).
	ASIN string `json:"asin,omitempty"`
	// tagASIN is ASIN when it came from the audio tags, and byTagOnly marks a
	// confident match resting on it alone (demoteSharedTagASINs).
	tagASIN   string
	byTagOnly bool
}

// Lookup parses a file or folder path, searches the local catalogue for a
// matching book, and returns the result. It does not modify any state.
//
// Search order:
//  1. ASIN exact match (if ASIN is present in the filename)
//  2. Title match (titleMatch) filtered by author when one is parsed
//
// Directories are treated as audiobook folders; their format is returned as
// "audiobook" regardless of content.
//
// The match is the filename's alone. The one exception is #2331: a path under
// the library or audiobook root that finds nothing as parsed is tried again
// read the other way round when its title side names the author folder, and
// that reading counts only if the catalogue confirms it (flipByLayout). The
// folder never fills or overrides the author here, because the first folder
// under a library root is as often "ebooks" or "Fiction" as an author.
func (s *Scanner) Lookup(ctx context.Context, path string) (LookupResult, error) {
	return s.lookup(ctx, 0, path, s.libraryDir, s.audiobookDir)
}

// lookup is Lookup with the layout roots made explicit. roots only anchor the
// author folder flipByLayout compares against; with none the filename is the
// only signal, which is what download matching wants. ownerScope limits the
// candidate books as downloadMatchScope describes; 0 is the whole library.
func (s *Scanner) lookup(ctx context.Context, ownerScope int64, path string, roots ...string) (LookupResult, error) {
	parsed := ParseFilename(path)
	base := LookupResult{
		DetectedFormat: lookupDetectFormat(path),
		ParsedTitle:    parsed.Title,
		ParsedAuthor:   parsed.Author,
	}
	books, err := s.books.ListByUser(ctx, ownerScope)
	if err != nil {
		return base, fmt.Errorf("lookup: list books: %w", err)
	}
	authors, err := s.authors.List(ctx)
	if err != nil {
		return base, fmt.Errorf("lookup: list authors: %w", err)
	}
	return lookupWith(path, books, authors, roots...), nil
}

// LookupBatch runs Lookup's filename match over many paths while loading the
// books and authors catalogue exactly ONCE for the whole batch,
// instead of re-querying both full tables per path. Bulk Folder Import points
// this at a folder with hundreds of entries; the old per-item Lookup issued
// hundreds of full-table scans in a single synchronous request and blew past
// the server WriteTimeout (issue #1473). Results are returned aligned with the
// input paths. It returns an error only if the one-time catalogue load fails,
// in which case the caller should fail the whole scan loudly rather than
// swallow it per item.
//
// It takes no layout roots, so unlike Lookup it never tries the folder
// confirmed reading of a backwards filename (#2331). LookupBatchLayout is the
// batch that reads folders.
func (s *Scanner) LookupBatch(ctx context.Context, paths []string) ([]LookupResult, error) {
	books, err := s.books.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("lookup batch: list books: %w", err)
	}
	authors, err := s.authors.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("lookup batch: list authors: %w", err)
	}
	results := make([]LookupResult, len(paths))
	for i, p := range paths {
		results[i] = lookupWith(p, books, authors)
	}
	return results, nil
}

// LookupBatchLayout is the bulk-folder-import match (issues #1434, #1402). Like
// LookupBatch it loads the books+authors catalogue exactly ONCE for the whole
// batch, but each path is matched with these layered signals instead of the
// filename alone:
//
//  1. embedded EPUB metadata (title/author/ISBN) read from the file itself;
//  2. the author derived from the folder LAYOUT under root
//     (<root>/<Author>/…), so an Author/Title.epub library feeds the author
//     from the folder rather than parsing the author's name as a book title;
//  3. the release filename (the original, weakest signal).
//
// An audiobook unit's ASIN, from its audio tags or its name (unitASIN), is
// matched exactly before any title and returned on the result (#4200). A tag
// ASIN that disagrees with a unit's title or author, or that units with
// different titles share, leaves the match ambiguous.
//
// Embedded metadata wins over the filename, mirroring matchBookForDownload's
// tiering. Format is detected from the unit's CONTENTS, so an all-ebook folder
// is no longer blindly labelled "audiobook". A lone loose title match with no
// author corroboration is demoted from "confident" to "ambiguous" so the wizard
// asks instead of mis-importing a box set (the #1402 symptom).
//
// root is the folder the scan was pointed at; it anchors the layout author
// derivation. Results are aligned with the input paths.
//
// Units are matched concurrently (lookupBatchConcurrency). A canceled ctx
// aborts the whole batch with an error rather than returning a slice whose
// tail was never matched.
func (s *Scanner) LookupBatchLayout(ctx context.Context, root string, paths []string) ([]LookupResult, error) {
	books, err := s.books.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("lookup batch: list books: %w", err)
	}
	authors, err := s.authors.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("lookup batch: list authors: %w", err)
	}
	authorNames := make(map[int64]string, len(authors))
	for _, a := range authors {
		authorNames[a.ID] = a.Name
	}
	results := make([]LookupResult, len(paths))
	// lookupUnit is filesystem-bound, not CPU-bound: per unit it stats the
	// path, opens and parses the EPUB container, then stats again to detect
	// the format. Run sequentially that was ~213 ms per unit on a library
	// over a network mount, so a 1000-unit scan took 213 s and the response
	// died against the 120 s server WriteTimeout mid-encode, so the scan
	// never returned anything to the UI at all (#1638).
	//
	// Safe to parallelise because lookupUnit only reads: books and
	// authorNames are loaded once above and never written, results are
	// written by distinct index, and nothing on the path (ParseFilename,
	// authorTitleFromLayout, flipByLayout, matchUnit, narrowByAuthor,
	// firstEpubIn, ReadEpubMetadata, detectUnitFormat, unitASIN) keeps
	// package-level state.
	idx := make([]int, len(paths))
	for i := range paths {
		idx[i] = i
	}
	concurrency.RunBounded(ctx, idx, lookupBatchConcurrency, func(_ context.Context, i int) {
		results[i] = lookupUnit(root, paths[i], books, authorNames)
	})
	// RunBounded stops launching on cancellation, which would leave the tail
	// of results as zero-value LookupResults, a Match of "" that is neither
	// confident, ambiguous nor none and would render as a silently empty row
	// in the wizard. Fail the whole batch instead.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("lookup batch: %w", err)
	}
	demoteSharedTagASINs(results)
	return results, nil
}

// lookupBatchConcurrency bounds LookupBatchLayout's per-unit fan-out.
//
// The work is I/O, so this is not sized from CPU count. 8 recovers most of
// the serial cost on the network and spinning storage where the problem
// actually shows up, without the queue-depth thrash a much larger number
// causes on an SMB or NFS mount, where going wider can be slower than going
// narrow.
const lookupBatchConcurrency = 8

// lookupUnit matches one bulk-import unit against the pre-loaded catalogue using
// the embedded-metadata → folder-layout → filename precedence described on
// LookupBatchLayout. See that method for the full rationale.
func lookupUnit(root, path string, books []models.Book, authorNames map[int64]string) LookupResult {
	parsed := ParseFilename(path)
	layoutAuthor, layoutTitle, _ := authorTitleFromLayout(path, root)
	layoutAuthor, layoutTitle = releaseFolderLayout(layoutAuthor, layoutTitle, isFolderUnit(path))
	var embedded EpubMetadata
	if ep := firstEpubIn(path); ep != "" {
		if meta, err := ReadEbookMetadata(ep); err == nil {
			embedded = meta
		} else {
			slog.Debug("bulk import: ebook metadata unreadable; falling back to layout/filename", "path", ep, "error", err)
		}
	}

	format := detectUnitFormat(path)
	var id unitID
	if format == models.MediaTypeAudiobook {
		id = unitASIN(path)
	}

	// Up to three readings, in this order (#2331):
	//
	//  1. The parse as it is, narrowed by the author it names: main's match.
	//  2. A Readarr named "Author - Title" file parses backwards, and until
	//     #2331 the filename's author outranked the author folder, so it found
	//     nothing. Its flipped reading comes only after the parse as it is has
	//     failed, because a book folder under the root looks exactly the same
	//     (It/It - Stephen King.epub) and that parse is already right.
	//  3. The parse as it is again, now letting the author folder stand in for
	//     an author that rules out every title match (narrowByAuthor).
	//
	// The override is never tried when a flip was offered. The parse as it is
	// then has the author's own name for a title, which titleMatch pairs with
	// any catalogue title carrying the name ("Tom Clancy Enemy Contact",
	// "Agatha Christie: An Autobiography"), and the override would hand the
	// file to that book with confidence.
	result := matchUnit(parsed, embedded, id, layoutAuthor, layoutTitle, "", books, authorNames, lookupAuthorMatch)
	if result.Match == "none" {
		if flipped, ok := flipByLayout(parsed, layoutAuthor); ok {
			if alt := matchUnit(flipped, embedded, id, layoutAuthor, layoutTitle, layoutAuthor, books, authorNames, confidentAuthorMatch); alt.Match != "none" {
				result = alt
			}
		} else if layoutAuthor != "" {
			result = matchUnit(parsed, embedded, id, layoutAuthor, layoutTitle, layoutAuthor, books, authorNames, lookupAuthorMatch)
		}
	}
	result.DetectedFormat = format
	result.ASIN = id.asin
	if id.fromTag {
		result.tagASIN = id.asin
	}
	return result
}

// tagGroupRe finds the bracketed, parenthesised and braced groups in a name.
var tagGroupRe = regexp.MustCompile(`[\[\(\{]([^\]\)\}]*)[\]\)\}]`)

// releaseFolderLayout reads the folder lookupUnit took for the author folder
// again when its name is a release's rather than an author's. A manual import
// scan is often pointed at a download or import source folder, where the first
// folder down is a release ("TEST-bare [epub]", "The War of the Worlds - H. G.
// Wells [m4b]") and taking it whole made the author "TEST-bare [epub]".
//
// Only a folder that carries a format tag AND holds the unit directly as a
// file is read like a release name: its author side, or none, is the author,
// and its title side stands in for the missing book folder title. When a book
// folder sits below it (a title from the layout, or a unit that is itself a
// folder, as in "Brandon Sanderson [M4B]/Mistborn/"), it is an author folder
// that happens to carry a tag, so it stays the author with the tag stripped.
// Every other folder is left as it was.
func releaseFolderLayout(author, title string, unitIsDir bool) (string, string) {
	if !isReleaseFolderName(author) {
		return author, title
	}
	if title != "" || unitIsDir {
		return strings.TrimSpace(multiSp.ReplaceAllString(cleanRe.ReplaceAllString(author, ""), " ")), title
	}
	rel := ParseFilename(author)
	return rel.Author, rel.Title
}

// isFolderUnit reports whether a bulk import unit is a folder. The walk only
// ever hands over book and audio files as file units, so anything else is a
// folder, and this needs no filesystem call.
func isFolderUnit(path string) bool {
	return !IsBookFile(path) && !IsAudioFile(path)
}

// isReleaseFolderName reports whether a folder name carries a bracketed format
// tag ("[epub]", "(m4b)", "{mp3}"), which no author folder does. The format
// words are the indexer's (indexer.ReleaseFormats), so the two cannot drift.
func isReleaseFolderName(name string) bool {
	for _, m := range tagGroupRe.FindAllStringSubmatch(name, -1) {
		if len(indexer.ReleaseFormats(m[1])) > 0 {
			return true
		}
	}
	return false
}

// matchUnit is lookupUnit's catalogue match for one reading of the filename.
// id is the unit's own ASIN (unitASIN), zero for anything but an audiobook.
// authorMatch narrows the title matches by the effective author: the parse as
// it is keeps lookupAuthorMatch, and the flipped reading takes
// confidentAuthorMatch because taking it is an automatic decision.
// overrideAuthor is the author folder narrowByAuthor may put in place of an
// author that rules out every title match, or "" for no override.
func matchUnit(parsed ParsedFile, embedded EpubMetadata, id unitID, layoutAuthor, layoutTitle, overrideAuthor string, books []models.Book, authorNames map[int64]string, authorMatch func(parsed, catalogue string) bool) LookupResult {
	// Effective signals in precedence order: embedded > filename > folder layout.
	effTitle := firstNonEmpty(embedded.Title, parsed.Title, layoutTitle)
	effAuthor := firstNonEmpty(embedded.Author, parsed.Author, layoutAuthor)

	result := LookupResult{
		ParsedTitle:  effTitle,
		ParsedAuthor: effAuthor,
	}

	// Tier 1: ASIN exact match. The unit's ASIN first, then the one parsed
	// from the filename (EPUBs rarely carry an ASIN of their own). A match on
	// the tags alone that the title or author contradicts is only offered.
	for _, asin := range []string{id.asin, parsed.ASIN} {
		if asin == "" {
			continue
		}
		for i := range books {
			if books[i].ASIN != asin {
				continue
			}
			byTagOnly := id.tagOnly && asin == id.asin
			if byTagOnly && tagASINContradicted(books[i], effTitle, effAuthor, authorNames) {
				rest := matchUnit(parsed, embedded, unitID{}, layoutAuthor, layoutTitle, overrideAuthor, books, authorNames, authorMatch)
				return unconfirmed(rest, books[i])
			}
			result.Match = "confident"
			result.Book = &books[i]
			result.byTagOnly = byTagOnly
			return result
		}
	}

	if effTitle == "" {
		result.Match = "none"
		return result
	}

	// Tier 2: title match, narrowed by the effective author when we have one.
	// (Embedded ISBN is read and surfaced but not matched here: catalogue ISBNs
	// live in the editions table, which the batch catalogue load doesn't join,
	// so Book.ProviderISBNs is empty for this comparison — it is never persisted
	// at all (#1893) — and matchByTitleAuthor has the same limitation.
	// Title+author is the reliable signal against the loaded catalogue.)
	var titled []models.Book
	for i := range books {
		if titleMatch(books[i].Title, effTitle) {
			titled = append(titled, books[i])
		}
	}
	matches, effAuthor := narrowByAuthor(titled, effAuthor, authorMatch, overrideAuthor, authorNames)
	result.ParsedAuthor = effAuthor

	switch len(matches) {
	case 0:
		result.Match = "none"
	case 1:
		// A single match is "confident" only when it is corroborated: either the
		// title is an exact (normalised) match, or an author signal narrowed it.
		// A lone loose token-overlap match with no author is the #1402 box-set
		// mismatch — demote it to "ambiguous" so the wizard asks.
		exactTitle := normalizeTitle(matches[0].Title) == normalizeTitle(effTitle)
		authorCorroborated := effAuthor != "" && lookupAuthorMatch(effAuthor, authorNames[matches[0].AuthorID])
		if exactTitle || authorCorroborated {
			result.Match = "confident"
			result.Book = &matches[0]
		} else {
			result.Match = "ambiguous"
			result.Candidates = matches
		}
	default:
		result.Match = "ambiguous"
		result.Candidates = matches
	}
	return result
}

// firstNonEmpty returns the first non-blank string, trimmed, or "".
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// narrowByAuthor filters title matched books to those whose catalogue author
// matches author under match, and returns them with the author that did the
// narrowing. With no author the candidates pass through untouched.
//
// When author rules out every candidate but layoutAuthor keeps some, the folder
// wins: the catalogue has just confirmed it is an author folder. This is the
// library scan's resolveAuthors fallback (#1956) for the bulk import, and it
// covers a wrong author from the filename or from embedded metadata (#2331).
// That override is an automatic decision, so it takes confidentAuthorMatch
// whatever match is. An empty layoutAuthor turns it off.
func narrowByAuthor(candidates []models.Book, author string, match func(parsed, catalogue string) bool, layoutAuthor string, authorNames map[int64]string) ([]models.Book, string) {
	if author == "" {
		return candidates, author
	}
	by := func(name string, match func(parsed, catalogue string) bool) []models.Book {
		var out []models.Book
		for _, b := range candidates {
			if match(name, authorNames[b.AuthorID]) {
				out = append(out, b)
			}
		}
		return out
	}
	if m := by(author, match); len(m) > 0 {
		return m, author
	}
	if layoutAuthor != "" && !strings.EqualFold(layoutAuthor, author) {
		if m := by(layoutAuthor, confidentAuthorMatch); len(m) > 0 {
			return m, layoutAuthor
		}
	}
	return nil, author
}

// firstEpubIn returns an ebook to read embedded metadata from for a unit: the
// path itself when it is an EPUB or a Kindle file (#3016), or the first one
// found within a directory unit (bounded walk). Returns "" when there is
// nothing to read.
func firstEpubIn(path string) string {
	if HasEmbeddedMetadata(path) {
		return path
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return ""
	}
	const limit = 2000
	count := 0
	found := ""
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		count++
		if count > limit {
			return filepath.SkipAll
		}
		if !d.IsDir() && HasEmbeddedMetadata(p) {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// detectUnitFormat classifies a bulk-import unit by its CONTENTS rather than
// assuming any directory is an audiobook (the old lookupDetectFormat behaviour
// that mislabelled an all-ebook folder, #1434). A file is judged by extension; a
// directory is "audiobook" when it holds any audio, else "ebook".
func detectUnitFormat(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return detectDownloadFormat([]string{path})
	}
	if !info.IsDir() {
		return detectDownloadFormat([]string{path})
	}
	const limit = 2000
	count := 0
	format := models.MediaTypeEbook
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		count++
		if count > limit {
			return filepath.SkipAll
		}
		if !d.IsDir() && IsAudioFile(p) {
			format = models.MediaTypeAudiobook
			return filepath.SkipAll
		}
		return nil
	})
	return format
}

// lookupWith performs the catalogue match against PRE-LOADED books and authors
// slices instead of querying the repositories itself. Bulk scans (Scan) load
// the catalogue once and call this per item so a folder of several hundred
// entries no longer triggers a full-table books+authors query per item — the
// N+1 that stalled large scans past the server WriteTimeout (issue #1473). The
// match logic is identical to Lookup's.
//
// roots, when given, anchor the author folder for the #2331 flipped reading,
// which is tried only when the filename as parsed finds nothing and is kept
// only when it finds something (flipByLayout).
func lookupWith(path string, books []models.Book, authors []models.Author, roots ...string) LookupResult {
	parsed := ParseFilename(path)
	authorNames := make(map[int64]string, len(authors))
	for _, a := range authors {
		authorNames[a.ID] = a.Name
	}

	result := lookupParsed(parsed, books, authorNames, lookupAuthorMatch)
	if result.Match == "none" {
		layoutAuthor, _, _ := authorTitleFromLayout(path, roots...)
		if flipped, ok := flipByLayout(parsed, layoutAuthor); ok {
			if alt := lookupParsed(flipped, books, authorNames, confidentAuthorMatch); alt.Match != "none" {
				result = alt
			}
		}
	}
	result.DetectedFormat = lookupDetectFormat(path)
	return result
}

// lookupParsed is lookupWith's catalogue match for one reading of a filename:
// ASIN first, then title narrowed by author under authorMatch.
func lookupParsed(parsed ParsedFile, books []models.Book, authorNames map[int64]string, authorMatch func(parsed, catalogue string) bool) LookupResult {
	result := LookupResult{
		ParsedTitle:  parsed.Title,
		ParsedAuthor: parsed.Author,
	}

	if parsed.Title == "" && parsed.ASIN == "" {
		result.Match = "none"
		return result
	}

	// Tier 1: ASIN exact match.
	if parsed.ASIN != "" {
		for i := range books {
			if books[i].ASIN == parsed.ASIN {
				result.Match = "confident"
				result.Book = &books[i]
				return result
			}
		}
	}

	// Tiers 2+: title match with optional author filter.
	var titled []models.Book
	for _, b := range books {
		if titleMatch(b.Title, parsed.Title) {
			titled = append(titled, b)
		}
	}
	matches, _ := narrowByAuthor(titled, parsed.Author, authorMatch, "", authorNames)

	switch len(matches) {
	case 0:
		result.Match = "none"
	case 1:
		result.Match = "confident"
		result.Book = &matches[0]
	default:
		result.Match = "ambiguous"
		result.Candidates = matches
	}
	return result
}

// matchBookForDownload tries to associate an unmatched download (one grabbed
// without a BookID, e.g. via the free-text Search page) with a catalogue book.
// It prefers embedded EPUB metadata (dc:title/dc:creator) over the release
// filename, since filenames encode author/title/series in inconsistent orders
// and routinely mis-parse (issue #1014), and falls back to the release title
// last. Returns the book and its author only on a single confident match;
// (nil, nil) when the catalogue has no unambiguous match, so the caller still
// surfaces the unmatched failure rather than importing against the wrong book.
//
// releaseTitle is dl.Title, the name the user actually saw and chose on the
// search page. Until #2470 it was never consulted, which made an audiobook
// grabbed from the free-text Search page unmatchable: tier 1 needs an EPUB an
// MP3 does not have, and tier 2 reads the track filenames, which are
// "01 - Chapter One.mp3". The failure then told the user to check the release
// title, which was the one field nothing had looked at.
//
// ownerScope comes from downloadMatchScope. Every tier draws its candidates
// from the same scoped book list, so a download can only bind to a book its
// owner can see; when nothing in scope matches it stays unmatched, as it does
// when nothing in the library matches.
func (s *Scanner) matchBookForDownload(ctx context.Context, ownerScope int64, files []string, releaseTitle string) (*models.Book, *models.Author) {
	// Tier 1: embedded EPUB metadata.
	for _, f := range files {
		if !HasEmbeddedMetadata(f) {
			continue
		}
		meta, err := ReadEbookMetadata(f)
		if err != nil {
			slog.Debug("ebook metadata unreadable; will try filename", "file", f, "error", err)
			continue
		}
		if b, a := s.matchByTitleAuthor(ctx, ownerScope, meta.Title, meta.Author); b != nil {
			slog.Info("matched download via embedded ebook metadata",
				"file", f, "title", meta.Title, "author", meta.Author, "isbn", meta.ISBN, "bookID", b.ID)
			return b, a
		}
	}

	// Tier 2: release filename, via the same catalogue lookup manual import
	// uses, but with no layout roots: the folders above a completed download
	// are the client's and the release's, never an author's.
	//
	// The tracks of a multi-file audiobook are skipped: their names are track
	// names ("01. Track 1.mp3", "11 - Spor 11.mp3"), not titles, and the first
	// of hundreds to loosely resemble a catalogue title won before the
	// release title below was consulted. A lone audio file keeps its say; a
	// single-file audiobook is often named after the book.
	tracks := countAudioFiles(files) > 1
	for _, f := range files {
		if tracks && IsAudioFile(f) {
			continue
		}
		res, err := s.lookup(ctx, ownerScope, f)
		if err != nil {
			slog.Debug("filename lookup failed", "file", f, "error", err)
			continue
		}
		if res.Match == "confident" && res.Book != nil {
			a, err := s.authors.GetByID(ctx, res.Book.AuthorID)
			if err != nil {
				slog.Warn("matched book but failed to load author", "bookID", res.Book.ID, "error", err)
			}
			// Nobody reviews this match, so a lone loose title match is not
			// enough: the title must match exactly or the author must agree,
			// the rule bulk folder import applies (#1402).
			if !filenameMatchCorroborated(f, res, a) {
				slog.Debug("filename lookup match not corroborated; not used",
					"file", f, "title", res.ParsedTitle, "book", res.Book.Title)
				continue
			}
			slog.Info("matched download via filename lookup",
				"file", f, "title", res.ParsedTitle, "author", res.ParsedAuthor, "bookID", res.Book.ID)
			return res.Book, a
		}
	}

	// Tier 3: the release title. Last, so nothing that matches today changes
	// behaviour; it only answers the case the first two cannot see.
	if b, a := s.matchByReleaseTitle(ctx, ownerScope, releaseTitle); b != nil {
		slog.Info("matched download via release title",
			"release", releaseTitle, "bookID", b.ID, "book", b.Title)
		return b, a
	}
	return nil, nil
}

// WithUsers attaches the user repository downloadMatchScope reads a download
// owner's role from.
func (s *Scanner) WithUsers(users *db.UserRepo) *Scanner {
	s.users = users
	return s
}

// downloadMatchScope is the owner a download grabbed without a book may be
// matched for, in the form BookRepo.ListByUser takes: 0 for the whole library,
// otherwise that owner's books plus the unowned ones, which is what the owner
// sees in the API under tenancy.
//
// It is the whole library when tenancy is off and when the owner is an admin.
// A download with no owner recorded is treated as unscoped too, as it was
// before owners were considered here. Anything else, including an owner whose
// user row is missing or unreadable and a scanner with no user repository
// wired, gets the owner's scope: that can only make a match less likely, never
// hand the download someone else's book.
func (s *Scanner) downloadMatchScope(ctx context.Context, dl *models.Download) int64 {
	if dl == nil || dl.OwnerUserID == 0 || !auth.EnforceTenancy() {
		return 0
	}
	if s.users != nil {
		u, err := s.users.GetByID(ctx, dl.OwnerUserID)
		if err != nil {
			slog.Warn("import: could not read download owner; matching against their books only",
				"downloadID", dl.ID, "owner", dl.OwnerUserID, "error", err)
		} else if u != nil && u.IsAdmin() {
			return 0
		}
	}
	return dl.OwnerUserID
}

// matchByReleaseTitle finds the single catalogue book a release name refers to.
//
// Deliberately NOT routed through Lookup, which is the obvious thing to try and
// is wrong: Lookup runs ParseFilename, which treats its argument as a path, so
// the "/" inside a "[ENG / MP3]" tag makes it keep only the last segment.
//
//	ParseFilename("The Kitchen God's Wife by Amy Tan [ENG / MP3]")
//	    -> title "MP3]", author ""
//	ParseFilename("Amy Tan - The Kitchen God's Wife")
//	    -> title "Amy Tan", author "The Kitchen God's Wife"   (inverted)
//
// So the release name is compared whole, by the same token-overlap titleMatch
// the rest of the importer uses.
//
// The author has to corroborate, and that requirement is the difference
// between this being useful and being dangerous. titleMatch is generous by
// design, so a one-word book title matches almost any release containing that
// word:
//
//	titleMatch("The Kitchen God's Wife", release) == true    // the real book
//	titleMatch("Wife",                   release) == true    // any book called "Wife"
//
// The "single confident match only" rule below catches that when both books
// are in the library, since two matches means no match. It does nothing for a
// library holding only the short one. Requiring every significant token of the
// author's name to appear in the release name is what separates the two:
// "Amy Tan" is in the release and the other author is not.
func (s *Scanner) matchByReleaseTitle(ctx context.Context, ownerScope int64, releaseTitle string) (*models.Book, *models.Author) {
	if strings.TrimSpace(releaseTitle) == "" {
		return nil, nil
	}
	books, err := s.books.ListByUser(ctx, ownerScope)
	if err != nil {
		return nil, nil
	}
	authors, err := s.authors.List(ctx)
	if err != nil {
		return nil, nil
	}
	names := make(map[int64]string, len(authors))
	byID := make(map[int64]models.Author, len(authors))
	for _, a := range authors {
		names[a.ID] = a.Name
		byID[a.ID] = a
	}

	releaseTokens := make(map[string]bool)
	for _, w := range titleSigTokens(releaseTitle) {
		releaseTokens[w] = true
	}

	var matches []models.Book
	for _, b := range books {
		if !titleMatch(b.Title, releaseTitle) {
			continue
		}
		if !releaseNamesAuthor(releaseTokens, names[b.AuthorID]) {
			continue
		}
		matches = append(matches, b)
	}
	if len(matches) != 1 {
		return nil, nil
	}
	book := matches[0]
	author := byID[book.AuthorID]
	return &book, &author
}

// releaseNamesAuthor reports whether every significant token of name appears in
// the release name's token set.
//
// Subset rather than equality, because a release names the author however it
// likes: "Amy Tan", "Tan, Amy", "by Amy Tan" and "Amy.Tan" all reduce to the
// same tokens once titleSigTokens has run, and the release carries plenty of
// other words besides. An author whose name reduces to no significant tokens
// (a single short name, a non-Latin script the token floor rejects) cannot
// corroborate anything, so it is answered false rather than true: the caller
// then reports an unmatched download, which is recoverable by hand, instead of
// importing against a book chosen on the title alone.
func releaseNamesAuthor(releaseTokens map[string]bool, name string) bool {
	tokens := titleSigTokens(name)
	if len(tokens) == 0 {
		return false
	}
	for _, w := range tokens {
		if !releaseTokens[w] {
			return false
		}
	}
	return true
}

// matchByTitleAuthor finds the single catalogue book whose title matches and
// (when an author is supplied) whose author matches. Mirrors Lookup's title
// tier but takes explicit title/author (e.g. from embedded metadata) instead of
// parsing a path. Returns (nil, nil) on zero or multiple matches — it never
// guesses between ambiguous candidates.
func (s *Scanner) matchByTitleAuthor(ctx context.Context, ownerScope int64, title, authorName string) (*models.Book, *models.Author) {
	if strings.TrimSpace(title) == "" {
		return nil, nil
	}
	books, err := s.books.ListByUser(ctx, ownerScope)
	if err != nil {
		return nil, nil
	}
	authors, err := s.authors.List(ctx)
	if err != nil {
		return nil, nil
	}
	names := make(map[int64]string, len(authors))
	for _, a := range authors {
		names[a.ID] = a.Name
	}
	var matches []models.Book
	for _, b := range books {
		if !titleMatch(b.Title, title) {
			continue
		}
		if authorName != "" && !lookupAuthorMatch(authorName, names[b.AuthorID]) {
			continue
		}
		matches = append(matches, b)
	}
	if len(matches) != 1 {
		return nil, nil
	}
	matched := matches[0]
	a, err := s.authors.GetByID(ctx, matched.AuthorID)
	if err != nil {
		slog.Warn("matched book but failed to load author", "bookID", matched.ID, "error", err)
	}
	return &matched, a
}

// unmatchedReason builds an actionable failure message for a download that
// matched no catalogue book, surfacing what was read from the file (parsed
// filename + embedded EPUB metadata) so the user can see WHY it didn't match
// rather than a bare "check the release title" (issue #1014 point 5).
func unmatchedReason(files []string) string {
	const base = "could not match this download to any book in your library"
	if len(files) == 0 {
		return base + " — no book files were found."
	}
	f := files[0]
	parsed := ParseFilename(f)
	var b strings.Builder
	fmt.Fprintf(&b, "%s. Parsed from filename: title=%q author=%q", base, parsed.Title, parsed.Author)
	if HasEmbeddedMetadata(f) {
		if meta, err := ReadEbookMetadata(f); err == nil && (meta.Title != "" || meta.Author != "") {
			kind := "EPUB"
			if IsKindleFile(f) {
				kind = "Kindle file"
			}
			fmt.Fprintf(&b, "; embedded %s: title=%q author=%q", kind, meta.Title, meta.Author)
			if meta.ISBN != "" {
				fmt.Fprintf(&b, " isbn=%s", meta.ISBN)
			}
		}
	}
	b.WriteString(". Add the matching book to your library, then retry the import.")
	return b.String()
}

// lookupDetectFormat returns "audiobook" for directory paths (multi-file
// audiobooks) and delegates to detectDownloadFormat for regular files.
func lookupDetectFormat(path string) string {
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		return models.MediaTypeAudiobook
	}
	return detectDownloadFormat([]string{path})
}

// filenameMatchCorroborated reports whether a confident filename lookup is
// strong enough to bind an unmatched download without anyone reviewing it: an
// ASIN match, an exact (normalised) title, or a parsed author that agrees with
// the book's. A loose title overlap with no author is what bound a track file
// named "11. Track 11.mp3" to an unrelated book with an 11 in its title.
func filenameMatchCorroborated(file string, res LookupResult, author *models.Author) bool {
	if res.Book == nil {
		return false
	}
	if asin := ParseFilename(file).ASIN; asin != "" && asin == res.Book.ASIN {
		return true
	}
	if normalizeTitle(res.Book.Title) == normalizeTitle(res.ParsedTitle) {
		return true
	}
	return author != nil && res.ParsedAuthor != "" && lookupAuthorMatch(res.ParsedAuthor, author.Name)
}

// countAudioFiles counts the audio files among files.
func countAudioFiles(files []string) int {
	n := 0
	for _, f := range files {
		if IsAudioFile(f) {
			n++
		}
	}
	return n
}

// lookupAuthorMatch returns true when parsed and catalogue author names refer
// to the same person. It handles comma-inverted forms ("Lane, Nick" vs
// "Nick Lane") and falls back to textutil.MatchAuthorName.
//
// The fallback used to be a bare Jaro-Winkler >= 0.80 on the two raw strings,
// which is far looser than anything else in the tree and loose in the
// direction that hurts: "Jane Doe" against "Jane Smith" scores 0.8250, so a
// download by one author corroborated a catalogue book by another. Any band
// MatchAuthorName is willing to name — including ambiguous — is accepted here,
// because this is corroboration between one file and one candidate book rather
// than a choice between authors, and the title tier has already done the
// choosing. That keeps the parsed-filename shapes binding: "N. Lane" and
// "Nck Lane" both still reach "Nick Lane", and "Tolkien" now reaches
// "J.R.R. Tolkien", which the 0.80 score never did.
func lookupAuthorMatch(parsed, catalogue string) bool {
	return lookupAuthorKind(parsed, catalogue) != textutil.AuthorMatchNone
}

// confidentAuthorMatch is lookupAuthorMatch without the ambiguous band. The
// #2331 flipped reading and the folder override in narrowByAuthor decide on
// their own which author a file belongs to, and textutil.MatchAuthorName's
// contract is that an ambiguous pairing never auto matches.
func confidentAuthorMatch(parsed, catalogue string) bool {
	switch lookupAuthorKind(parsed, catalogue) {
	case textutil.AuthorMatchExact, textutil.AuthorMatchFuzzyAuto:
		return true
	}
	return false
}

// lookupAuthorKind classifies parsed against catalogue for lookupAuthorMatch
// and confidentAuthorMatch. The comma inversions count as exact.
func lookupAuthorKind(parsed, catalogue string) textutil.AuthorMatchKind {
	pNorm := strings.ToLower(strings.TrimSpace(parsed))
	cNorm := strings.ToLower(strings.TrimSpace(catalogue))
	if pNorm == "" || cNorm == "" {
		return textutil.AuthorMatchNone
	}
	if pNorm == cNorm || invertAuthorName(pNorm) == cNorm || invertAuthorName(cNorm) == pNorm {
		return textutil.AuthorMatchExact
	}
	// MatchAuthorName also catches the pairs a raw Jaro-Winkler score is far
	// too low to reach: transliterated diacritics in particular, where
	// "Boell, Heinrich" against "Heinrich Böll" scores 0.441 because every
	// character after the shared prefix differs. See internal/textutil/fold.go.
	return textutil.MatchAuthorName(parsed, catalogue).Kind
}

// invertAuthorName converts "Last, First" to "first last".
func invertAuthorName(name string) string {
	if i := strings.Index(name, ","); i > 0 {
		last := strings.TrimSpace(name[:i])
		first := strings.TrimSpace(name[i+1:])
		if first != "" {
			return first + " " + last
		}
	}
	return name
}
