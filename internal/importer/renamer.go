package importer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/dirperm"
	"github.com/vavallee/bindery/internal/importer/formatsniff"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// downloadArtifactExts are download-client receipt and repair files that ride
// along in a completed job folder but have no business in the library: the
// queued .nzb itself, PAR2 repair volumes, and scene checksum/description
// sidecars (#1542). Directory placements (hardlink, copy, move) skip them so
// a usenet job's receipts never land next to the imported media. Deliberately
// NOT included: .nfo, cover art, .cue, booklets — files some users want kept.
var downloadArtifactExts = map[string]bool{
	".nzb": true, ".par2": true, ".sfv": true, ".srr": true, ".srs": true, ".diz": true,
	// Left in a usenet job folder once its ZIP files were extracted (#4131).
	zipExtractedMarker: true,
}

// isDownloadArtifact reports whether name has a download-artifact extension
// (case-insensitive). PAR2 volumes like "x.vol01+02.par2" resolve to ".par2"
// via filepath.Ext, so they are covered without special-casing.
func isDownloadArtifact(name string) bool {
	return isReceiptOrRepairFile(name) || isArchivePart(name)
}

// archiveVolumeRe matches the volumes of a RAR set: "x.rar", which covers the
// RAR 5 "x.part1.rar" naming, and the RAR 4 overflow volumes "x.r00" to
// "x.r99", then "x.s00" onwards. It also matches a ZIP ("x.zip") and a 7z
// ("x.7z", and the split "x.7z.001") archive (#4131). ".cbz" and ".epub" are
// book files and do not match.
var archiveVolumeRe = regexp.MustCompile(`(?i)\.(rar|[rs][0-9]{2}|zip|7z(\.[0-9]{3})?)$`)

// archiveKind names the archive format of a volume's file name: "ZIP", "7z" or
// "RAR".
func archiveKind(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return "ZIP"
	case strings.HasSuffix(lower, ".7z") || strings.Contains(lower, ".7z."):
		return "7z"
	}
	return "RAR"
}

// archiveWaitMessage is what a download that holds only an archive says it is
// waiting for. A RAR or 7z set needs an unpacker; a ZIP is extracted by Bindery
// itself when it may, so note says why it still is one (extraction is off, the
// download is not a usenet one, and so on) and what the extraction did.
func archiveWaitMessage(archive, dir, note string) string {
	base := filepath.Base(archive)
	var msg string
	switch archiveKind(base) {
	case "ZIP":
		msg = fmt.Sprintf("waiting for %s to be extracted: this download holds only an archive (ZIP).", base)
	case "7z":
		msg = fmt.Sprintf("waiting for %s to be extracted: this download holds only an archive (7z), and Bindery does not unpack archives.", base)
	default:
		msg = fmt.Sprintf("waiting for %s to be extracted: this download holds only an archive, and Bindery does not unpack archives.", base)
	}
	if note != "" {
		msg += " " + note
	}
	return msg + fmt.Sprintf(" An unpacker such as unpackerr has to extract it into %q; the import runs once the files are there.", dir)
}

// isArchivePart reports whether name is a volume of a RAR set, or a ZIP or 7z
// archive. Bindery does not unpack RAR or 7z (#3203, #4131): a release packed as one
// waits for an unpacker
// such as unpackerr to extract it into the download's folder, and once it has,
// the volumes are kept out of the library by copy and hardlink placements, like
// the other download artifacts, and stay with the client. A move of a whole
// folder carries them along instead (a moved torrent cannot seed anyway), and a
// per-file move leaves them in the download folder. The name is all it looks
// at; no archive is opened.
func isArchivePart(name string) bool {
	return archiveVolumeRe.MatchString(name)
}

// archiveAwaitingExtraction reports the first volume of the RAR set under dir
// when dir holds one and no book file yet: a release packed as an archive
// that nothing has extracted. Empty when dir holds a book file, no archive,
// or cannot be read. It stops at the first book file it finds.
//
// An ebook file under MinPlausibleEbookBytes does not count as a book file: a
// notes or link .txt shipped beside the volumes would otherwise end the wait,
// and the import would be blocked as tiny before an unpacker ran (#3232). The
// size comes from the walk's own directory entry, so no path is statted again.
//
// The first volume is the one an unpacker opens: "x.rar" in the RAR 4 naming,
// "x.part1.rar" in RAR 5. Both are the first ".rar" in walk order (".part1."
// sorts before ".part10."); ".r00" sorts before ".rar", so a ".rar" volume
// wins over an earlier ".rNN" one.
func archiveAwaitingExtraction(dir string) string {
	archive, firstRar := "", ""
	errBookFound := errors.New("book file found")
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if IsBookFile(path) {
			// An entry whose size cannot be read counts as a book, as before.
			if info, infoErr := d.Info(); infoErr != nil || !TooSmallToBeABook(path, info.Size()) {
				return errBookFound
			}
			return nil
		}
		if isArchivePart(d.Name()) {
			if archive == "" {
				archive = path
			}
			if firstRar == "" && strings.EqualFold(filepath.Ext(d.Name()), ".rar") {
				firstRar = path
			}
		}
		return nil
	})
	if errors.Is(err, errBookFound) {
		return ""
	}
	if firstRar != "" {
		return firstRar
	}
	return archive
}

// isReceiptOrRepairFile reports whether name has one of the receipt or repair
// extensions in downloadArtifactExts. Unlike isDownloadArtifact it does not
// count archive volumes: copy and hardlink placements keep those out of the
// library, but a move takes the folder whole, so a sweep of it must never
// delete them.
func isReceiptOrRepairFile(name string) bool {
	return downloadArtifactExts[strings.ToLower(filepath.Ext(name))]
}

// removeDownloadArtifacts deletes receipt and repair files (not archive
// volumes, see isReceiptOrRepairFile) anywhere under dir. Used after MoveDirCtx's
// same-filesystem rename fast path, which moves the job folder wholesale (a
// rename cannot filter); the copy-based paths skip the receipt and repair files
// at placement time instead. Archive volumes are never removed. Best-effort: a receipt that cannot be removed is not worth
// failing an otherwise-successful import over.
func removeDownloadArtifacts(dir string) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() && isReceiptOrRepairFile(d.Name()) {
			if rmErr := os.Remove(path); rmErr != nil {
				slog.Warn("could not remove download artifact from imported folder", "path", path, "error", rmErr)
			}
		}
		return nil
	})
}

// templateGroupRe matches one "{...}" group. The content is parsed by
// renderGroup: either the classic simple form — a bare "{Token}", optionally
// with a default after a colon ("{Genre:Unsorted}") or a zero-pad width
// ("{SeriesNumber:2}") — or a conditional group (#1127) where literal text
// sits alongside the token(s) inside the braces ("{Title}{ - Series}") and
// the whole group collapses to "" when every token in it is empty.
var templateGroupRe = regexp.MustCompile(`\{([^{}]*)\}`)

// simpleGroupRe matches the classic single-token group content: a keyword
// with an optional ":modifier" (default text or zero-pad width).
var simpleGroupRe = regexp.MustCompile(`^(\w+)(?::([^{}]*))?$`)

// widthThenLiteralRe recognises a modifier that is a zero-pad width followed
// by literal text — "3 - " in "{SeriesNumber:3 - }" (#1690). simpleGroupRe's
// modifier capture is greedy, so such a group used to parse as one token with
// the whole "3 - " as its modifier: parseWidth rejected it for length, and
// because the value was non-empty the default-text branch never ran either, so
// BOTH the padding and the trailing literal were silently dropped. With an
// empty value it was worse — the modifier text itself was substituted as the
// default, putting a literal "3 -" in the filename of every non-series book.
//
// Groups matching this are handed to the conditional branch instead, where
// groupWordRe's ":\d{1,2}" capture is already bounded correctly and the
// trailing text is treated as conditional literal text. That also makes the
// single-token form agree with the multi-token one, which always took the
// conditional path and therefore always worked ("{Series SeriesNumber:3 - }").
//
// The trailing \D is what keeps "{Year:2024}" out: a modifier of all digits
// stays default text, per parseWidth's 1-2 digit rule.
var widthThenLiteralRe = regexp.MustCompile(`^\d{1,2}\D`)

// groupWordRe finds keyword candidates inside a conditional group: a word
// run with an optional ":N" width. Non-keyword word runs stay literal.
var groupWordRe = regexp.MustCompile(`(\w+)(:\d{1,2})?`)

const defaultNamingTemplate = "{Author}/{Title} ({Year})/{Title} - {Author}.{ext}"
const defaultAudiobookTemplate = "{Author}/{Title} ({Year})"

// defaultAudiobookFileTemplate is the per-file audiobook name used when
// audiobook file renaming is enabled but no explicit template is set (#1126).
// {Part} is the 1-based playback-order index; ":3" zero-pads it so an
// alphabetic sort keeps "Part 002" before "Part 010".
const defaultAudiobookFileTemplate = "{Title} - Part {Part:3}.{ext}"

// Renamer moves and renames imported book files according to a naming template.
// Separate templates for ebook (per-file) and audiobook (per-folder) outputs.
type Renamer struct {
	template          string
	audiobookTemplate string
	// windowsNames drops the trailing dots and spaces Windows would strip from
	// a rendered file or folder name (#3468). Off elsewhere, so POSIX paths
	// are rendered exactly as before.
	windowsNames bool
}

// WithWindowsNames sets whether rendered path components are made safe for
// Windows, which silently drops a trailing dot or space from a name. It
// defaults to the host OS; tests use it to cover both flavours anywhere.
func (r *Renamer) WithWindowsNames(on bool) *Renamer {
	r.windowsNames = on
	return r
}

// NewRenamerWithAudiobook creates a renamer with separate ebook and audiobook
// templates. Empty strings fall back to the defaults.
func NewRenamerWithAudiobook(ebookTemplate, audiobookTemplate string) *Renamer {
	if ebookTemplate == "" {
		ebookTemplate = defaultNamingTemplate
	}
	if audiobookTemplate == "" {
		audiobookTemplate = defaultAudiobookTemplate
	}
	return &Renamer{template: ebookTemplate, audiobookTemplate: audiobookTemplate, windowsNames: onWindows}
}

// ResolveNamingTemplates reads the operator's ebook and audiobook destination
// templates from settings. The keys mirror what the Settings UI writes:
// naming.bookTemplate (with the legacy naming_template fallback, #1356) and
// naming_template_audiobook. An empty return means "use the built-in default"
// (NewRenamerWithAudiobook fills it in). It is the single source of truth for
// this resolution, used both to seed the boot-time renamer and to re-read the
// templates live per import/reorganize so a saved template takes effect without
// a restart.
func ResolveNamingTemplates(ctx context.Context, settings *db.SettingsRepo) (ebook, audiobook string) {
	if settings == nil {
		return "", ""
	}
	get := func(key string) string {
		if s, _ := settings.Get(ctx, key); s != nil {
			return s.Value
		}
		return ""
	}
	ebook = get("naming.bookTemplate")
	if ebook == "" {
		ebook = get("naming_template")
	}
	return ebook, get("naming_template_audiobook")
}

// ErrEbookNoExtension is returned by DestPath when the destination it would
// propose carries no file extension: the source has none that can be recovered,
// or the template does not put a "." in front of {ext}. Writing that name would
// strand the file where Audiobookshelf and e-readers, which dispatch on the
// extension, stop treating it as a book (#3217).
var ErrEbookNoExtension = errors.New("the destination would have no file extension: check that the ebook naming template has a dot before {ext}, as in {Title}.{ext}")

// ebookExtensionFormats are the formatsniff tokens an ebook extension may be
// recovered as from the file's content. Audio tokens are excluded so a stray
// audio signature never renames an ebook to .mp3.
var ebookExtensionFormats = map[string]bool{
	"azw":                  true,
	formatsniff.FormatEPUB: true, formatsniff.FormatMOBI: true, formatsniff.FormatPDF: true,
	formatsniff.FormatDJVU: true, formatsniff.FormatCBZ: true, formatsniff.FormatCBR: true,
	formatsniff.FormatAZW3: true, formatsniff.FormatFB2: true, formatsniff.FormatTXT: true,
	formatsniff.FormatRTF: true,
}

// sniffTimeout bounds how long a content sniff may take. formatsniff opens the
// path to read its first bytes, and opening a FIFO blocks until a writer shows
// up, so a tracked path that is a FIFO would otherwise hang a Reorganize preview
// (#3217). A file that does not answer in time is treated as unreadable, which
// leaves it without a recovered extension. The abandoned open stays parked on
// its own goroutine until the FIFO gets a writer, a cost paid only by a tracked
// book file that is a FIFO.
const sniffTimeout = time.Second

// sniffContent is formatsniff.DetectContent with a deadline.
func sniffContent(path string) string {
	done := make(chan string, 1)
	go func() { done <- formatsniff.DetectContent(path) }()
	select {
	case format := <-done:
		return format
	case <-time.After(sniffTimeout):
		return ""
	}
}

// ebookExt returns the extension (no dot) DestPath will use for srcPath: the
// path's own extension, or, when it has none, the format read from the file's
// content. Empty when neither answers.
func ebookExt(srcPath string) string {
	if ext := strings.TrimPrefix(filepath.Ext(srcPath), "."); ext != "" {
		return ext
	}
	if format := sniffContent(srcPath); ebookExtensionFormats[format] {
		return format
	}
	return ""
}

// DestPath computes the destination path for an ebook file.
// series and seriesNumber are the book's primary series title and position
// (empty strings for standalone books without a series).
//
// The extension comes from srcPath, or from the file's content when srcPath has
// none. A destination that would end up without an extension is refused with
// ErrEbookNoExtension rather than returned (#3217).
func (r *Renamer) DestPath(rootFolder string, author *models.Author, book *models.Book, series, seriesNumber, srcPath string) (string, error) {
	ext := ebookExt(srcPath)
	dest := filepath.Join(rootFolder, r.apply(r.template, author, book, series, seriesNumber, ext))
	if ext == "" || len(filepath.Ext(dest)) < 2 {
		return "", ErrEbookNoExtension
	}
	if templateHasToken(r.template, "ext") {
		if !strings.HasSuffix(strings.ToLower(dest), "."+strings.ToLower(ext)) {
			return "", ErrEbookNoExtension
		}
	} else if strings.ContainsAny(filepath.Ext(dest), " \t") {
		// A template with no {ext} must still end in a real extension. A space in
		// what filepath.Ext found means a dot inside the title ("Dr. Book"), not
		// an extension.
		return "", ErrEbookNoExtension
	}
	return ensureContained(dest, rootFolder)
}

// AudiobookFileName renders the per-file audiobook naming template for one
// track at 1-based playback position `part`. The result is a single sanitized
// filename (no path separators) to place directly inside the audiobook
// destination directory (#1126). An empty template falls back to the default.
// ext is the source extension WITHOUT a leading dot (the template supplies the
// dot before {ext}, matching the ebook template convention).
func (r *Renamer) AudiobookFileName(template string, author *models.Author, book *models.Book, series, seriesNumber, ext string, part int) string {
	return r.audiobookFileName(template, author, book, series, seriesNumber, ext, strconv.Itoa(part))
}

// AudiobookSingleFileName renders the per-file audiobook naming template for
// an audiobook that is one audio file (#2900): a lone .m4b, or a folder holding
// a single track. It is the same render AudiobookFileName does for a track of a
// multi-file book, so the two differ only in the part.
//
// {Part} renders empty when every {Part} in the template sits in a conditional
// group with its own text, so the #1127 collapse drops the whole group:
// "{Title}{ - Pt. Part:3}.{ext}" gives "Title.m4b" here and "Title - Pt. 001.m4b"
// for each track of a multi-file book. A bare "{Part}" or "{Part:3}" has its
// glue outside the braces, and an empty value there leaves it dangling
// ("Title - Part .m4b" from the default template), so such a template numbers
// the lone file as part 1, exactly as it would the first of several.
func (r *Renamer) AudiobookSingleFileName(template string, author *models.Author, book *models.Book, series, seriesNumber, ext string) string {
	if template == "" {
		template = defaultAudiobookFileTemplate
	}
	part := ""
	if !audiobookPartIsConditional(template) {
		part = "1"
	}
	return r.audiobookFileName(template, author, book, series, seriesNumber, ext, part)
}

func (r *Renamer) audiobookFileName(template string, author *models.Author, book *models.Book, series, seriesNumber, ext, part string) string {
	if template == "" {
		template = defaultAudiobookFileTemplate
	}
	name := r.applyWithExtra(template, author, book, series, seriesNumber, ext, map[string]string{
		"Part": part,
	})
	// Defensive: collapse any separator a hand-edited template might introduce
	// so a track can never escape the destination directory.
	return filepath.Base(name)
}

// audiobookPartIsConditional reports whether every {Part} in template is in a
// conditional group, one renderGroup collapses to "" when the part is empty.
// It is the negation of renderGroup's simple-form test: a group whose content
// is "Part" with an optional default or width modifier renders the bare value,
// so an empty part there cannot take its surrounding text with it. A template
// with no {Part} at all is trivially conditional.
func audiobookPartIsConditional(template string) bool {
	for _, g := range templateGroupRe.FindAllStringSubmatch(template, -1) {
		if m := simpleGroupRe.FindStringSubmatch(g[1]); m != nil && !widthThenLiteralRe.MatchString(m[2]) && m[1] == "Part" {
			return false
		}
	}
	return true
}

// AudiobookTemplateHasPart reports whether template carries a {Part} token the
// renderer substitutes, either as a group of its own ("{Part:3}") or inside a
// conditional group with literal text ("{ - Pt. Part:3}"). The settings
// validator uses it so the conditional form a single-file audiobook collapses
// (#2900) can be saved; a plain substring test for "{Part" rejected it.
func AudiobookTemplateHasPart(template string) bool {
	return templateHasToken(template, "Part")
}

// templateHasToken reports whether any {...} group of template references the
// named token, as a group of its own or inside a conditional group.
func templateHasToken(template, name string) bool {
	for _, g := range templateGroupRe.FindAllStringSubmatch(template, -1) {
		if m := simpleGroupRe.FindStringSubmatch(g[1]); m != nil && !widthThenLiteralRe.MatchString(m[2]) {
			if m[1] == name {
				return true
			}
			continue
		}
		for _, w := range groupWordRe.FindAllStringSubmatch(g[1], -1) {
			if w[1] == name {
				return true
			}
		}
	}
	return false
}

// AudiobookTemplateUsesExt reports whether an audiobook folder template carries
// an {ext} token. Audiobook folders render {ext} empty, so "{Title}.{ext}"
// makes a folder named "Title." (#3217).
func AudiobookTemplateUsesExt(template string) bool {
	return templateHasToken(template, "ext")
}

// EbookTemplateExtNeedsDot reports whether an ebook template has a bare {ext}
// group with no "." directly before it, as in "{Title}{ext}". That renders
// "Titleepub", a file with no extension (#3217).
func EbookTemplateExtNeedsDot(template string) bool {
	for _, seg := range strings.Split(template, "/") {
		for _, loc := range templateGroupRe.FindAllStringSubmatchIndex(seg, -1) {
			if seg[loc[2]:loc[3]] == "ext" && !strings.HasSuffix(seg[:loc[0]], ".") {
				return true
			}
		}
	}
	return false
}

// AudiobookDestDir computes the destination directory into which an audiobook
// download folder should be moved. The download's internal file structure is
// preserved inside (multi-part m4b/mp3 + cover + cue sheet stay together).
// series and seriesNumber are the book's primary series title and position.
func (r *Renamer) AudiobookDestDir(rootFolder string, author *models.Author, book *models.Book, series, seriesNumber string) (string, error) {
	dest := filepath.Join(rootFolder, r.apply(r.audiobookTemplate, author, book, series, seriesNumber, ""))
	return ensureContained(dest, rootFolder)
}

// DropEbookName returns the flat leaf filename for an ebook placed directly in
// a drop folder (import.drop_layout=flat): "{Title} - {Author}.{ext}" with each
// component sanitized. The result is a bare filename with no path separators,
// safe to filepath.Join under the drop folder. filepath.Base is defensive
// insurance against a sanitizer change ever letting a separator through.
func (r *Renamer) DropEbookName(author *models.Author, book *models.Book, srcPath string) string {
	ext := ebookExt(srcPath)
	return filepath.Base(r.apply("{Title} - {Author}.{ext}", author, book, "", "", ext))
}

// DropAudiobookName returns the flat leaf directory name for an audiobook
// placed in a drop folder (import.drop_layout=flat): "{Title} - {Author}".
func (r *Renamer) DropAudiobookName(author *models.Author, book *models.Book) string {
	return filepath.Base(r.apply("{Title} - {Author}", author, book, "", "", ""))
}

// ensureContained returns dest unchanged when it resolves inside baseDir; otherwise
// it returns an error. This prevents book-derived path components (e.g. author or
// title strings seeded from remote metadata) from escaping the configured library.
func ensureContained(dest, baseDir string) (string, error) {
	cleanDest := filepath.Clean(dest)
	cleanBase := filepath.Clean(baseDir)
	if !strings.HasPrefix(cleanDest, cleanBase+string(filepath.Separator)) && cleanDest != cleanBase {
		return "", fmt.Errorf("destination path escapes base directory")
	}
	return cleanDest, nil
}

func (r *Renamer) apply(template string, author *models.Author, book *models.Book, series, seriesNumber, ext string) string {
	return r.applyWithExtra(template, author, book, series, seriesNumber, ext, nil)
}

// applyWithExtra is apply with an extra token map merged over the standard
// book/author tokens. Used by the per-file audiobook namer to inject {Part}
// (the playback-order index), which has no meaning at the book level.
func (r *Renamer) applyWithExtra(template string, author *models.Author, book *models.Book, series, seriesNumber, ext string, extra map[string]string) string {
	year := ""
	if book.ReleaseDate != nil {
		year = fmt.Sprintf("%d", book.ReleaseDate.Year())
	}
	authorName := "Unknown Author"
	if author != nil {
		authorName = author.Name
	}
	values := map[string]string{
		"Author":       sanitizePath(authorName),
		"SortAuthor":   sanitizePath(authorSortName(authorName)),
		"Title":        sanitizePath(book.Title),
		"Year":         year,
		"ASIN":         sanitizePath(book.ASIN),
		"Series":       sanitizePath(series),
		"SeriesNumber": sanitizePath(seriesNumber),
		"Genre":        sanitizePath(firstGenre(book.Genres)),
		"Lang":         sanitizePath(book.Language),
		"Narrator":     sanitizePath(book.Narrator),
		"ext":          ext,
	}
	for k, v := range extra {
		values[k] = v
	}

	// Render per path segment. A segment that renders empty (e.g. an empty
	// "{Series}" component) is dropped so the path doesn't gain an empty
	// directory level.
	segments := strings.Split(template, "/")
	kept := segments[:0]
	for _, seg := range segments {
		rendered := renderSegment(seg, values)
		if r.windowsNames {
			if trimmed := trimWindowsName(rendered); trimmed != "" || rendered == "" {
				rendered = trimmed
			} else {
				// Only dots or spaces ("..."): Windows would drop the whole
				// name, folding the folder level away. Keep a stand in so the
				// path stays valid and distinct from its parent.
				rendered = "_"
			}
		}
		if rendered != "" {
			kept = append(kept, rendered)
		}
	}
	return strings.Join(kept, "/")
}

// renderSegment substitutes "{...}" groups in a single path segment.
// When the leading group(s) of a segment resolve to empty, the separator glue
// that would dangle in front of the first real value is dropped, so a template
// like "{SeriesNumber} - {Title}" with no series number yields "Title" rather
// than " - Title" (issue: Discord report, Jonathan Stroud "The Hollow Boy").
//
// Only leading glue is collapsed. Interior and trailing glue is left intact so
// the established behaviour of "{Title} ({Year})" → "Title ()" and
// "{Title}.{ext}" → "Title." (audiobook folders) is preserved — those are
// pinned by the preview drift guard and mirrored client-side.
//
// Groups that reference no known token are left verbatim (e.g. a "{Titel}"
// typo stays "{Titel}"), matching the previous literal-passthrough behaviour.
func renderSegment(seg string, values map[string]string) string {
	locs := templateGroupRe.FindAllStringSubmatchIndex(seg, -1)
	if len(locs) == 0 {
		return strings.TrimSpace(truncateUTF8(strings.TrimSpace(seg), maxSegmentBytes))
	}

	// Split the segment into literals (len n+1) interleaved with group values
	// (len n): lits[0] vals[0] lits[1] vals[1] ... vals[n-1] lits[n].
	lits := make([]string, 0, len(locs)+1)
	vals := make([]string, 0, len(locs))
	shrinkable := make([]bool, 0, len(locs))
	prev := 0
	for _, m := range locs {
		start, end := m[0], m[1]
		content := seg[m[2]:m[3]]
		lits = append(lits, seg[prev:start])
		v, known := renderGroup(content, values)
		if !known {
			v = seg[start:end] // no known token in the group: keep it verbatim
		}
		vals = append(vals, v)
		shrinkable = append(shrinkable, known)
		prev = end
	}
	lits = append(lits, seg[prev:])

	// Walk the leading run of empty tokens, dropping the separator that follows
	// each. Stop at the first non-empty value, or at a leading literal that is
	// real text rather than just glue (so "Vol {SeriesNumber}" keeps "Vol ").
	for i := range vals {
		if vals[i] != "" {
			break
		}
		if strings.TrimSpace(lits[i]) != "" {
			break
		}
		lits[i+1] = ""
	}

	return strings.TrimSpace(composeCapped(lits, vals, shrinkable))
}

// composeCapped joins interleaved literals and group values into one path
// segment, shrinking the values — never the literals — until the result fits
// maxSegmentBytes.
//
// The invariant it exists to keep is that the LITERALS are structural. In the
// default template "{Title} - {Author}.{ext}" the "." before the extension is
// a literal and the " - " between the names is a literal; truncating the
// composed string from the right would take the extension with it and leave a
// file every downstream format check is blind to. Values carry the variable
// text, so values are what gives.
//
// Shrinking is water-filling: find the largest per-value byte cap under which
// the whole segment fits, then apply it. That takes the longest value down
// first and leaves short ones alone, which is why {ext}, {Year} and {Part} —
// substituted raw, outside sanitizePath's per-value cap — survive intact
// without being special-cased by name.
//
// A group that referenced no known token is kept verbatim by the caller and
// is marked not-shrinkable here: it is literal passthrough wearing braces.
func composeCapped(lits, vals []string, shrinkable []bool) string {
	join := func(vs []string) string {
		var b strings.Builder
		for i, v := range vs {
			b.WriteString(lits[i])
			b.WriteString(v)
		}
		b.WriteString(lits[len(lits)-1])
		return b.String()
	}

	full := join(vals)
	if len(full) <= maxSegmentBytes {
		return full
	}

	// Largest cap that fits, by bisection on the byte budget. lo always fits
	// (every shrinkable value emptied); hi is the first known-too-long cap.
	fits := func(budget int) (string, bool) {
		capped := make([]string, len(vals))
		for i, v := range vals {
			if shrinkable[i] && len(v) > budget {
				v = strings.TrimRight(truncateUTF8(v, budget), " ")
			}
			capped[i] = v
		}
		s := join(capped)
		return s, len(s) <= maxSegmentBytes
	}

	best, ok := fits(0)
	if !ok {
		// The fixed parts alone overflow: a hand-edited template with a
		// literal longer than the budget, or unknown-token passthrough. There
		// is no structure left to protect, so a plain rune-safe cut is the
		// only thing that still beats ENAMETOOLONG.
		return truncateUTF8(best, maxSegmentBytes)
	}
	lo, hi := 0, maxSegmentBytes+1
	for lo+1 < hi {
		mid := (lo + hi) / 2
		if s, ok := fits(mid); ok {
			lo, best = mid, s
		} else {
			hi = mid
		}
	}
	return best
}

// renderGroup renders the content of one "{...}" group. known=false means
// the group references no known token and the caller keeps it verbatim.
//
// Two forms (#1127):
//
//   - Simple: "Token", "Token:default", "Token:N". A ":modifier" of 1–2
//     digits is a zero-pad width applied to an all-digit value
//     ("{SeriesNumber:2}" → "02"); anything else is the classic default text
//     substituted when the token is empty ("{Genre:Unsorted}").
//   - Conditional: literal text alongside the token(s) inside the braces
//     ("{ - Series}", "{Vol SeriesNumber}"). Literals render only when at
//     least one token in the group has a value; when every token is empty
//     the whole group collapses to "". Widths are allowed after a token
//     (":N"); text defaults are not supported in conditional groups.
//
// A single token carrying BOTH a width and a trailing literal
// ("{SeriesNumber:3 - }") is conditional, not simple — see widthThenLiteralRe
// for why the simple form cannot express it (#1690).
func renderGroup(content string, values map[string]string) (rendered string, known bool) {
	if m := simpleGroupRe.FindStringSubmatch(content); m != nil && !widthThenLiteralRe.MatchString(m[2]) {
		v, ok := values[m[1]]
		if !ok {
			return "", false
		}
		if mod := m[2]; mod != "" {
			if w, isWidth := parseWidth(mod); isWidth {
				v = zeroPad(v, w)
			} else if v == "" {
				v = sanitizePath(mod)
			}
		}
		return v, true
	}

	anyKnown, anyValue := false, false
	var b strings.Builder
	prev := 0
	for _, m := range groupWordRe.FindAllStringSubmatchIndex(content, -1) {
		word := content[m[2]:m[3]]
		v, ok := values[word]
		if !ok {
			continue // non-keyword word run: stays part of the literal text
		}
		anyKnown = true
		b.WriteString(sanitizeInline(content[prev:m[0]]))
		if m[4] >= 0 { // ":N" width attached to this token
			if w, isWidth := parseWidth(content[m[4]+1 : m[5]]); isWidth {
				v = zeroPad(v, w)
			}
		}
		if v != "" {
			anyValue = true
		}
		b.WriteString(v)
		prev = m[1]
	}
	if !anyKnown {
		return "", false
	}
	if !anyValue {
		return "", true
	}
	b.WriteString(sanitizeInline(content[prev:]))
	return b.String(), true
}

// parseWidth reports whether a ":modifier" is a zero-pad width: 1–2 digits
// (1–99). Longer all-digit strings (e.g. "{Year:2024}") keep their historical
// meaning as default text.
func parseWidth(mod string) (int, bool) {
	if len(mod) == 0 || len(mod) > 2 {
		return 0, false
	}
	w := 0
	for i := 0; i < len(mod); i++ {
		if mod[i] < '0' || mod[i] > '9' {
			return 0, false
		}
		w = w*10 + int(mod[i]-'0')
	}
	return w, w > 0
}

// zeroPad left-pads an all-digit value with zeros to the given width so
// alphabetic filename sorts order "02" before "10". Non-numeric and empty
// values are returned unchanged — padding "Demo Series" would be nonsense.
func zeroPad(v string, width int) string {
	if v == "" || len(v) >= width {
		return v
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return v
		}
	}
	return strings.Repeat("0", width-len(v)) + v
}

// firstGenre returns the primary genre for the {Genre} token: the first entry
// of the book's genre list, or "" when there are none. The list is populated
// from Hardcover's curated taxonomy when available (see aggregator enrichment);
// the choice of index 0 is deterministic for a given fetch, but note that
// upstream re-categorisation can change it and Bindery does not relocate
// already-imported files when it does.
func firstGenre(genres []string) string {
	if len(genres) == 0 {
		return ""
	}
	return genres[0]
}

// ErrDestInsideSource marks a directory placement whose destination sits inside
// the source directory. Callers can test for it with errors.Is; the wrapped
// message names both paths.
var ErrDestInsideSource = errors.New("destination is inside the source directory")

// dirContains reports whether p is lexically nested strictly inside dir. Purely
// path-based (the destination normally does not exist yet), matching how the
// rest of the importer reasons about containment. The reorganize preview and
// the inner copy walk use this cheap form; the entry-point guards below use
// checkDestNotInsideSource, which additionally resolves symlinks.
func dirContains(dir, p string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(p))
	if err != nil || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// checkDestNotInsideSource rejects a directory move/copy/hardlink whose
// destination lands inside the source tree (#1809).
//
// The kernel refuses a rename into a subdirectory of the source, so such a
// placement always falls through to the recursive copy path — and that walk
// reads the source while the destination it is creating grows inside it, so it
// descends into its own output and never terminates, filling the disk with
// nested directories until the process is killed. A reorganize that moves
// /library/Author/Title into /library/Author/Title/Title (a series folder named
// after the book), or a placement of the flat folder /library/Author into
// /library/Author/Book, hits exactly this shape.
//
// Both paths are resolved to absolute, symlink-free form before comparing, and
// the comparison runs on path component boundaries, so /library/Author/Book is
// not treated as containing /library/Author/BookTwo.
//
// src == dst is deliberately NOT rejected here: it is a distinct case (nothing
// to move), and the callers' pre-existing "destination already exists" check
// already reports it, which is also how the reorganize layer classifies a
// same-path move (ReorgStatusNoop) before it ever reaches these primitives.
func checkDestNotInsideSource(op, src, dst string) error {
	rsrc, rdst := resolveForContainment(src), resolveForContainment(dst)
	if nested(rsrc, rdst) || nested(strings.ToLower(rsrc), strings.ToLower(rdst)) {
		return fmt.Errorf("cannot %s %q into %q: %w; choose a destination that is not nested under the source folder", op, src, dst, ErrDestInsideSource)
	}
	return nil
}

// nested reports whether dst lies strictly inside src, comparing on path
// component boundaries.
//
// Called twice by checkDestNotInsideSource: once on the resolved paths and once
// lowercased. The filesystem decides what "same directory" means and this code
// cannot see which one it is standing on — on APFS or a Windows bind mount
// /library/Author and /library/author are one directory, so a template that
// differs from the source only in case produces exactly the nesting the guard
// exists to refuse, and the exact comparison walks straight past it.
//
// EvalSymlinks does not normalise case, so resolving does not cover this.
//
// On a case-sensitive filesystem the extra pass costs one thing: a move between
// two genuinely distinct directories whose paths differ only in case is
// refused. That is a pathological library layout, and refusing it is the safe
// direction — the alternative is filling the disk.
func nested(src, dst string) bool {
	if src == dst {
		// Not nesting. A same-path move is a distinct case with nothing to do,
		// reported by the callers' existing "destination already exists" check
		// and by the reorganize layer as a noop.
		return false
	}
	rel, err := filepath.Rel(src, dst)
	if err != nil {
		return false // different volumes: cannot be nested
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveForContainment returns p in absolute, symlink-resolved form for the
// containment comparison. p need not exist: the deepest existing ancestor is
// resolved and the remaining (not yet created) components are re-joined, so a
// destination that has not been created yet still compares correctly against a
// source reached through a symlinked library root.
func resolveForContainment(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	cur, tail := abs, ""
	for {
		if resolved, rerr := filepath.EvalSymlinks(cur); rerr == nil {
			return filepath.Join(resolved, tail)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}

// moveDirCtx is the implementation behind MoveDirCtx. On the slow
// (cross-filesystem) path the recursive copy honours ctx; if ctx is cancelled
// the partial destination is removed but the source is left intact — never
// remove the still-seeding source after a cancelled or failed copy.
func moveDirCtx(ctx context.Context, src, dst string) error {
	return moveDir(ctx, src, dst, true)
}

// moveDir is moveDirCtx with the rename fast path optional. allowRename=false
// always takes the copy-then-remove route, which places regular files only.
func moveDir(ctx context.Context, src, dst string, allowRename bool) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("move", src, dst); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("destination already exists: %s", dst)
	}

	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}

	// Fast path: same filesystem. Rename moves the folder wholesale, so any
	// download artifacts (.nzb receipts, .par2 volumes) ride along, so sweep
	// them out of the destination afterwards to match the filtering the
	// copy-based paths do at placement time. Archive volumes are not swept:
	// the folder has left the client, so they are all that is left of them.
	if allowRename {
		if err := os.Rename(src, dst); err == nil {
			removeDownloadArtifacts(dst)
			return nil
		}
	}

	// Slow path: recursive copy, then verify, then remove.
	if err := copyDirFiltered(ctx, src, dst, isReceiptOrRepairFile); err != nil {
		_ = os.RemoveAll(dst)
		return fmt.Errorf("copy dir: %w", err)
	}
	// The copy completed without error (and without cancellation — copyDirContext
	// returns ctx.Err() on cancel). Only now is it safe to remove the source.
	// A failure here leaves dst complete, so it must not look like a failed
	// copy: callers that own dst decide whether leftovers matter (#3897).
	if err := os.RemoveAll(src); err != nil {
		return sourceNotRemoved(err)
	}
	return nil
}

// ErrSourceNotRemoved marks a move whose copy finished but whose source could
// not be deleted afterwards (a download folder the client left unwritable to
// Bindery's user). The destination is complete and verified at that point, so
// the error is distinguishable from a failed copy. Import paths absorb it with
// a warning; library-internal moves still report it (#3897).
var ErrSourceNotRemoved = errors.New("source could not be removed after the copy")

func sourceNotRemoved(err error) error {
	return fmt.Errorf("%w: %w", ErrSourceNotRemoved, err)
}

// MoveDownloadDirMergeCtx is MoveDirMergeCtx for a download folder: a source
// that cannot be deleted once everything was placed is a warning, not a
// failure, so the import is not retried into a duplicate folder (#3897).
func MoveDownloadDirMergeCtx(ctx context.Context, src, dst string) ([]string, error) {
	skipped, err := MoveDirMergeCtx(ctx, src, dst)
	if errors.Is(err, ErrSourceNotRemoved) {
		slog.Warn("download folder copied into the library but could not be removed; leaving it for the operator",
			"src", src, "dst", dst, "error", err)
		return skipped, nil
	}
	return skipped, err
}

// MoveDownloadFileCtx is MoveFileCtx for a file that came from a download,
// with the same leftover-source tolerance as MoveDownloadDirCtx (#3897).
func MoveDownloadFileCtx(ctx context.Context, src, dst string) error {
	err := MoveFileCtx(ctx, src, dst)
	if errors.Is(err, ErrSourceNotRemoved) {
		slog.Warn("download file copied into the library but could not be removed; leaving it for the operator",
			"src", src, "dst", dst, "error", err)
		return nil
	}
	return err
}

// MoveDirMergeCtx is moveDirCtx's merge-aware sibling — see CopyDirMergeCtx
// for the shared rationale. The os.Rename fast path is not attempted at all:
// renaming a directory onto an existing non-empty one fails on essentially
// every filesystem rather than merging, so a merge always takes the
// recursive-copy-then-remove route.
//
// Unlike MoveDirCtx, src is only removed when nothing was skipped. If any
// file was skipped (a same-named file already existed at the destination),
// that file's only copy still lives in src — deleting src wholesale would
// destroy it. src is left in place for a human to reconcile manually, and
// the skipped list is returned so the caller can surface it rather than
// leaving it silent.
func MoveDirMergeCtx(ctx context.Context, src, dst string) (skipped []string, err error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("move", src, dst); err != nil {
		return nil, err
	}
	skipped, err = mergeCopyDirFiltered(ctx, src, dst, isReceiptOrRepairFile)
	if err != nil {
		return skipped, fmt.Errorf("copy dir: %w", err)
	}
	if len(skipped) > 0 {
		return skipped, nil
	}
	if err := os.RemoveAll(src); err != nil {
		return skipped, sourceNotRemoved(err)
	}
	return skipped, nil
}

// HardlinkFile creates a hard link at dst pointing to the same inode as src.
// When the two paths turn out to be on different mounts (EXDEV — common with
// separate Docker bind mounts or Unraid /mnt/user shares that share a device id
// but not a mount), it falls back to a COPY. A copy is seeding-safe: src is
// left in place, so the download client keeps seeding — unlike a move fallback,
// which would break seeding. The cost is extra disk for the imported copy.
// Non-EXDEV errors (permissions, missing source) are returned as-is.
func HardlinkFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}
	if err := osLink(src, dst); err != nil {
		if crossDeviceErr(err) {
			return copyFile(src, dst)
		}
		return linkError(src, dst, err)
	}
	return nil
}

// linkError wraps an os.Link failure with guidance that matches its cause.
//
// Every non-EXDEV link failure used to be reported as "download dir and
// library must be on the same filesystem", which is only ever a guess and was
// actively wrong for the case that reported it (#2275): a destination
// collision on a single ZFS dataset, where the advice sent the user to check
// mounts that had nothing to do with it.
//
// The mount hint survives as the default arm rather than being dropped
// outright, because crossDeviceErr only recognises syscall.EXDEV — on Windows
// (and in the non-Unix build, where it always returns false) a genuine
// cross-volume link failure arrives here unlabelled, and there the hint is the
// right guess. The three causes below are the ones that are knowable, so they
// no longer get the guess.
func linkError(src, dst string, err error) error {
	switch {
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("hardlink %q → %q: %w (a file is already at the destination)", src, dst, err)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("hardlink %q → %q: %w (the source file is missing)", src, dst, err)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("hardlink %q → %q: %w (check the permissions on the download dir and the library)", src, dst, err)
	default:
		return fmt.Errorf("hardlink %q → %q: %w (download dir and library must be on the same filesystem)", src, dst, err)
	}
}

// copyDirPublicCtx is the implementation behind CopyDirCtx. On
// cancellation the partial destination is removed; the source is never
// touched (copy mode preserves seeding).
func copyDirPublicCtx(ctx context.Context, src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("copy", src, dst); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("destination already exists: %s", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}
	if err := copyDirContext(ctx, src, dst); err != nil {
		_ = os.RemoveAll(dst)
		return fmt.Errorf("copy dir: %w", err)
	}
	return nil
}

// CopyDirMergeCtx is CopyDirCtx's merge-aware sibling: instead of refusing
// when dst already exists, it merges src's contents into it, skipping (never
// overwriting) any file that already exists at the corresponding destination
// path, and returns the relative paths of any skipped files.
//
// Only call this when the caller has already verified dst is legitimately
// this same book's own folder via its other format (the shared-folder
// layout, #1959) — not for the general "destination already exists" case,
// which stays a hard refusal via CopyDirCtx everywhere else. A skip is a
// silent-by-filesystem-standards event, so the caller is expected to surface
// the returned list (History/notifications) rather than let it disappear.
//
// NOTE for future edits: unlike CopyDirCtx/HardlinkDir/moveDirCtx, none of
// the *Merge functions roll back by removing dst on error, and they must
// not be "tidied up" to match their siblings. Those siblings own the
// destination they created, so wiping it is safe; a merge destination is
// pre-existing and holds the book's other format, so an os.RemoveAll(dst)
// here would delete a file the user already had. The cost is that a failed
// or cancelled merge can leave partially-placed files in dst — accepted
// deliberately, and self-correcting: a retry re-runs the merge and skips
// whatever already landed.
func CopyDirMergeCtx(ctx context.Context, src, dst string) (skipped []string, err error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("copy", src, dst); err != nil {
		return nil, err
	}
	return mergeCopyDirContext(ctx, src, dst)
}

// mergeCopyDirContext is copyDirContext's merge-aware sibling — see
// CopyDirMergeCtx. dst is created if absent and reused as-is if present.
func mergeCopyDirContext(ctx context.Context, srcDir, dstDir string) (skipped []string, err error) {
	return mergeCopyDirFiltered(ctx, srcDir, dstDir, isDownloadArtifact)
}

// mergeCopyDirFiltered is mergeCopyDirContext with the left-behind set chosen
// by the caller, as copyDirFiltered is for copyDirContext.
func mergeCopyDirFiltered(ctx context.Context, srcDir, dstDir string, skip func(string) bool) (skipped []string, err error) {
	if dirContains(srcDir, dstDir) {
		return nil, fmt.Errorf("%w: %s is inside %s", ErrDestInsideSource, dstDir, srcDir)
	}
	if err := os.MkdirAll(dstDir, dirperm.Library()); err != nil {
		return nil, err
	}
	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		return nil, fmt.Errorf("open source root: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return nil, fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = dstRoot.Close() }()

	acc := &mergeSkipTracker{}
	if err := mergeCopyDirRooted(ctx, srcRoot, dstRoot, ".", acc, skip); err != nil {
		return acc.skipped, err
	}
	return acc.skipped, nil
}

// mergeSkipTracker accumulates the relative paths of files a merge walk
// declined to overwrite because a same-named file already existed at the
// destination (e.g. both an ebook and audiobook folder independently
// carrying their own cover.jpg).
type mergeSkipTracker struct {
	skipped []string
}

func mergeCopyDirRooted(ctx context.Context, srcRoot, dstRoot *os.Root, rel string, acc *mergeSkipTracker, skip func(string) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		child := filepath.Join(rel, e.Name())
		if !e.Type().IsRegular() && !e.IsDir() {
			continue // skip symlinks and other non-regular entries
		}
		if e.Type().IsRegular() && skip(e.Name()) {
			continue // receipts/repair files never enter the library (#1542)
		}
		if e.IsDir() {
			if err := dstRoot.Mkdir(child, dirperm.Library()); err != nil && !os.IsExist(err) {
				return err
			}
			if err := mergeCopyDirRooted(ctx, srcRoot, dstRoot, child, acc, skip); err != nil {
				return err
			}
			continue
		}
		if _, statErr := dstRoot.Stat(child); statErr == nil {
			acc.skipped = append(acc.skipped, child)
			continue
		}
		if err := copyFileRooted(srcRoot, dstRoot, child); err != nil {
			return err
		}
	}
	return nil
}

// HardlinkDir mirrors a directory tree from src into dst by hard-linking every
// regular file. Directory entries are created normally. Both trees must be on
// the same filesystem — no fallback is attempted on cross-filesystem failure.
//
// Uses os.Root to scope traversal, preventing symlink-based TOCTOU (gosec G122).
func HardlinkDir(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("hardlink", src, dst); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("destination already exists: %s", dst)
	}
	if err := os.MkdirAll(dst, dirperm.Library()); err != nil {
		return fmt.Errorf("create dest dir: %w", err)
	}

	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		return fmt.Errorf("open source root: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		return fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = dstRoot.Close() }()

	if err := hardlinkDirRooted(srcRoot, dstRoot, "."); err != nil {
		_ = os.RemoveAll(dst)
		return err
	}
	return nil
}

// HardlinkDirMerge is HardlinkDir's merge-aware sibling — see
// CopyDirMergeCtx for the shared rationale and the same "only when the
// caller has already verified dst is this book's own folder" caveat. dst is
// created if absent and reused as-is if present; a same-named file already
// at the destination is skipped (not overwritten, not re-linked), and its
// relative path is returned.
func HardlinkDirMerge(src, dst string) (skipped []string, err error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("hardlink", src, dst); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dst, dirperm.Library()); err != nil {
		return nil, fmt.Errorf("create dest dir: %w", err)
	}

	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		return nil, fmt.Errorf("open source root: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		return nil, fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = dstRoot.Close() }()

	acc := &mergeSkipTracker{}
	if err := mergeHardlinkDirRooted(srcRoot, dstRoot, ".", acc); err != nil {
		return acc.skipped, err
	}
	return acc.skipped, nil
}

func mergeHardlinkDirRooted(srcRoot, dstRoot *os.Root, rel string, acc *mergeSkipTracker) error {
	f, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(rel, e.Name())
		if !e.Type().IsRegular() && !e.IsDir() {
			continue // skip symlinks
		}
		if e.Type().IsRegular() && isDownloadArtifact(e.Name()) {
			continue // receipts/repair files never enter the library (#1542)
		}
		if e.IsDir() {
			if err := dstRoot.Mkdir(child, dirperm.Library()); err != nil && !os.IsExist(err) {
				return err
			}
			if err := mergeHardlinkDirRooted(srcRoot, dstRoot, child, acc); err != nil {
				return err
			}
			continue
		}
		if _, statErr := dstRoot.Stat(child); statErr == nil {
			acc.skipped = append(acc.skipped, child)
			continue
		}
		srcPath := filepath.Join(srcRoot.Name(), child)
		dstPath := filepath.Join(dstRoot.Name(), child)
		if err := osLink(srcPath, dstPath); err != nil {
			if crossDeviceErr(err) {
				if cerr := copyFileRooted(srcRoot, dstRoot, child); cerr != nil {
					return fmt.Errorf("hardlink cross-device copy fallback %q → %q: %w", srcPath, dstPath, cerr)
				}
				continue
			}
			return linkError(srcPath, dstPath, err)
		}
	}
	return nil
}

func hardlinkDirRooted(srcRoot, dstRoot *os.Root, rel string) error {
	f, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(rel, e.Name())
		if !e.Type().IsRegular() && !e.IsDir() {
			continue // skip symlinks
		}
		if e.Type().IsRegular() && isDownloadArtifact(e.Name()) {
			continue // receipts/repair files never enter the library (#1542)
		}
		if e.IsDir() {
			if err := dstRoot.Mkdir(child, dirperm.Library()); err != nil && !os.IsExist(err) {
				return err
			}
			if err := hardlinkDirRooted(srcRoot, dstRoot, child); err != nil {
				return err
			}
			continue
		}
		srcPath := filepath.Join(srcRoot.Name(), child)
		dstPath := filepath.Join(dstRoot.Name(), child)
		if err := osLink(srcPath, dstPath); err != nil {
			// Cross-mount (EXDEV): fall back to a seeding-safe rooted copy for
			// this entry instead of failing the whole audiobook folder. See
			// HardlinkFile for the copy-vs-move rationale.
			if crossDeviceErr(err) {
				if cerr := copyFileRooted(srcRoot, dstRoot, child); cerr != nil {
					return fmt.Errorf("hardlink cross-device copy fallback %q → %q: %w", srcPath, dstPath, cerr)
				}
				continue
			}
			return linkError(srcPath, dstPath, err)
		}
	}
	return nil
}

// copyDirContext recursively copies srcDir contents into dstDir, preserving the
// internal layout. dstDir will be created (including parents).
//
// Uses os.Root to scope all filesystem operations, preventing symlink-based
// TOCTOU traversal (gosec G122). A symlink inside the source tree that
// points outside the root is rejected by the kernel, not by user-space
// checks that can race.
//
// ctx is checked before every directory entry and before every file copy, so a
// cancelled import (30-min cap or shutdown) stops the copy promptly and returns
// ctx.Err() instead of running to completion in a detached goroutine. This is
// what lets callers safely skip os.RemoveAll(src) on cancellation — the copy
// never finishes, so the seeding source is never deleted.
func copyDirContext(ctx context.Context, srcDir, dstDir string) error {
	return copyDirFiltered(ctx, srcDir, dstDir, isDownloadArtifact)
}

// copyDirFiltered is copyDirContext with the set of files left behind chosen
// by the caller. Copy mode passes isDownloadArtifact, which keeps archive
// volumes out of the library. A move passes isReceiptOrRepairFile: the move
// deletes the source afterwards, so leaving a volume behind would destroy it.
func copyDirFiltered(ctx context.Context, srcDir, dstDir string, skip func(string) bool) error {
	// A destination nested inside the source is unwalkable: the recursion below
	// would descend into the directory tree it is creating and copy forever
	// (#1809). Refuse before anything is created.
	if dirContains(srcDir, dstDir) {
		return fmt.Errorf("%w: %s is inside %s", ErrDestInsideSource, dstDir, srcDir)
	}
	if err := os.MkdirAll(dstDir, dirperm.Library()); err != nil {
		return err
	}
	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		return fmt.Errorf("open source root: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = dstRoot.Close() }()

	return copyDirRooted(ctx, srcRoot, dstRoot, ".", skip)
}

func copyDirRooted(ctx context.Context, srcRoot, dstRoot *os.Root, rel string, skip func(string) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		child := filepath.Join(rel, e.Name())
		if !e.Type().IsRegular() && !e.IsDir() {
			continue // skip symlinks and other non-regular entries
		}
		if e.Type().IsRegular() && skip(e.Name()) {
			continue // receipts/repair files never enter the library (#1542)
		}
		if e.IsDir() {
			if err := dstRoot.Mkdir(child, dirperm.Library()); err != nil && !os.IsExist(err) {
				return err
			}
			if err := copyDirRooted(ctx, srcRoot, dstRoot, child, skip); err != nil {
				return err
			}
			continue
		}
		if err := copyFileRooted(srcRoot, dstRoot, child); err != nil {
			return err
		}
	}
	return nil
}

func copyFileRooted(srcRoot, dstRoot *os.Root, rel string) error {
	in, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()

	// 0o666 is a request, not the result: the umask (or a parent default ACL)
	// decides, like copyToNewFileCtx. An explicit 0o644 collapses a default ACL
	// mask to r-- (#4213).
	out, err := dstRoot.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o666) // #nosec G302 -- same as os.Create, left to the umask
	if err != nil {
		return err
	}
	// closeOnce: explicit Close in the happy path surfaces deferred write
	// errors; the defer runs as a no-op safety net on early returns. Without
	// this, NFS write errors that the kernel does not surface until Close
	// would be swallowed and the importer would record a corrupt file as
	// successfully copied (Wave 4 / finding 24).
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	closed = true
	if err := out.Close(); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

// copyFileCtx copies src to dst, returning ctx.Err() if the context is
// cancelled before the copy completes. Closing the file descriptors on
// cancellation encourages the blocking io.Copy goroutine to unblock on
// Linux (including NFS); if it does not, the goroutine exits when the
// process eventually closes those fds. Any partial dst is removed.
//
// out.Close() is invoked explicitly after Sync (Wave 4 / finding 24) so
// deferred write errors are surfaced. The kernel page cache can hold dirty
// pages from a successful Write call until close on NFS, where the actual
// server-side write happens; a swallowed Close error would record a
// successful copy of a corrupt file. The deferred Close runs only on the
// cancellation path, where the caller is already returning ctx.Err() and
// the Close error is meaningless.
func copyFileCtx(ctx context.Context, src, dst string) error {
	return copyFileModeCtx(ctx, src, dst, false)
}

// copyFileExclusiveCtx is copyFileCtx that never replaces anything: when dst
// already exists it fails with an error matching fs.ErrExist and dst is left
// as it was. The partial-file cleanup only ever removes a dst this call
// created.
func copyFileExclusiveCtx(ctx context.Context, src, dst string) error {
	return copyFileModeCtx(ctx, src, dst, true)
}

// copyFileModeCtx opens src for copyFileCtx and copyFileExclusiveCtx, then
// creates dst: truncating whatever is there, or with O_EXCL when exclusive.
//
// The source is opened without following a symlink at its last component and
// must be a regular file on the open handle. Callers that take a path from a
// download also confine it to the download root (sourceWithinRoot), which this
// function cannot know.
func copyFileModeCtx(ctx context.Context, src, dst string, exclusive bool) error {
	if err := refuseLinkSource(src); err != nil {
		return err
	}
	in, err := os.OpenFile(src, os.O_RDONLY|noFollowFlag, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := requireRegularFile(in, src); err != nil {
		return err
	}

	if exclusive {
		return copyToNewFileCtx(ctx, in, dst)
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	return copyOpenedCtx(ctx, in, out, dst)
}

// copyToNewFileCtx copies in to dst, which it creates exclusively, so an
// existing dst fails with an error matching fs.ErrExist and is left alone.
func copyToNewFileCtx(ctx context.Context, in *os.File, dst string) error {
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666) // #nosec G302 -- the mode os.Create uses, left to the umask like every library file
	if err != nil {
		return err
	}
	return copyOpenedCtx(ctx, in, out, dst)
}

// copyOpenedCtx is the body of copyFileCtx and copyFileExclusiveCtx once both
// files are open: it copies in to out (a file just created at dst), syncs and
// closes out, and removes dst on failure or cancellation. It owns out.
func copyOpenedCtx(ctx context.Context, in, out *os.File, dst string) error {
	// closeOnce flag so the cancellation defer and the happy-path Close do
	// not double-close the same fd.
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()

	type result struct{ err error }
	ch := make(chan result, 1)
	go func() {
		_, copyErr := io.Copy(out, in)
		if copyErr == nil {
			copyErr = out.Sync()
		}
		ch <- result{copyErr}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			_ = os.Remove(dst)
			return r.err
		}
		// Close explicitly so NFS / FUSE filesystems that defer write
		// errors until Close surface them as a copy failure, not as a
		// silent partial file (finding 24). If Close fails, treat the
		// dst as corrupt and remove it so a retry sees a clean slate.
		closed = true
		if err := out.Close(); err != nil {
			_ = os.Remove(dst)
			return fmt.Errorf("close: %w", err)
		}
		return nil
	case <-ctx.Done():
		_ = in.Close()
		_ = out.Close()
		closed = true
		_ = os.Remove(dst)
		return ctx.Err()
	}
}

func copyFile(src, dst string) error {
	return copyFileCtx(context.Background(), src, dst)
}

// moveFileRename and moveFileCopy are indirection seams over os.Rename and
// copyFileCtx so tests can exercise MoveFileCtx's cross-filesystem fallback
// without an actual second filesystem (and inject a short copy to verify the
// size-mismatch data-safety branch). Production always uses the real
// functions; tests override these in-process and restore them.
var (
	moveFileRename = os.Rename
	moveFileCopy   = copyFileCtx
)

// osLink is an indirection seam over os.Link so tests can simulate a
// cross-device (EXDEV) link failure and exercise the seeding-safe copy
// fallback without a second real filesystem. Production always uses os.Link.
var osLink = os.Link

// commitStagedRename is the rename StagedImport's commit uses to promote a
// staged file onto its destination. It is a seam so tests can make one file's
// promotion fail (a plain I/O failure, not an ownership conflict) without
// planting an obstacle at the destination, which the ebook collision suffix
// (#3560) now steers around. Production always uses os.Rename.
var commitStagedRename = os.Rename

// MoveFileCtx moves src to dst, creating dst's parent directory. It tries a
// rename first (same filesystem, instant); otherwise it copies, verifies the
// size, then removes the source. It returns ctx.Err() if the context is
// cancelled during the cross-filesystem copy phase.
func MoveFileCtx(ctx context.Context, src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}

	if err := moveFileRename(src, dst); err == nil {
		return nil
	}

	if err := moveFileCopy(ctx, src, dst); err != nil {
		return fmt.Errorf("copy file: %w", err)
	}

	srcInfo, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat source: %w", err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil {
		return fmt.Errorf("stat destination: %w", err)
	}
	if srcInfo.Size() != dstInfo.Size() {
		_ = os.Remove(dst)
		return fmt.Errorf("size mismatch: src=%d dst=%d", srcInfo.Size(), dstInfo.Size())
	}

	if err := os.Remove(src); err != nil {
		return sourceNotRemoved(err)
	}
	return nil
}

// CopyFileCtx copies src to dst without removing the source (the "copy"
// import mode), so torrent clients keep seeding from the download location.
// It returns ctx.Err() if the context is cancelled during the copy.
func CopyFileCtx(ctx context.Context, src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}
	return copyFileCtx(ctx, src, dst)
}

// StagedImport places src at a sibling of dst (the "staging" path) so the
// caller can write a book_files row pointing at dst before any user-visible
// file appears at dst, then atomically promote it via the returned commit
// function. This is the importer-atomicity primitive used by Wave 4 finding
// 23 to close the move-then-DB-update gap: previously the importer landed
// the file at its final destination first and wrote the DB row second, which
// meant a transient SQLite error left the file orphaned on disk with no
// book_files row — the user saw "not imported" in the queue and re-grabbed,
// silently duplicating the file under " (2)".
//
// The contract:
//
//   - On success Stage produces a file at a path inside filepath.Dir(dst)
//     whose name is dst's basename plus a per-call random suffix. The caller
//     can now perform any DB work that should be reversible without leaving
//     a half-imported file in the library.
//   - commit performs an os.Rename(staged, dst). On POSIX same-filesystem
//     this is atomic; both sides of StagedImport require the staged path to
//     be on the same filesystem as dst (which it is by construction since
//     they share a directory).
//   - rollback removes the staged file and returns. It is safe to call
//     after a successful commit (it becomes a no-op because the staged path
//     no longer exists).
//
// Hardlink mode is supported: a hard link is created at the staging path,
// then renamed onto dst. The inode count of the source ends up at 2 (source
// + dst), matching the non-staged hardlink mode exactly.
//
// Copy mode invokes the existing copyFileCtx, which (Wave 4 / finding 24)
// surfaces NFS-deferred write errors via an explicit Close.
//
// Move mode tries os.Rename(src, staging) first (same-filesystem fast path)
// and falls back to copy + Remove(src) on cross-filesystem. The source is
// only removed after the staged copy has been Sync+Close'd successfully, so
// a failure in the slow-path copy never destroys the still-seeding source.
//
// The mode strings match those used by scanner.go: "hardlink", "copy",
// and the default (anything else) is move.
func StagedImport(ctx context.Context, mode, src, dst string) (stagedPath string, commit func() error, rollback func(), err error) {
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return "", nil, nil, fmt.Errorf("create dir: %w", err)
	}
	staged := stagingPath(dst)

	// movedSrcViaRename and movedSrcInPlace control rollback / post-commit
	// cleanup for move mode:
	//
	//   - movedSrcViaRename: the same-fs fast path used os.Rename(src,
	//     staged). On rollback we reverse it (atomic) so the still-seeding
	//     source survives a commit failure (Wave 4 / finding 23 regression
	//     guard against issue #705 finding 1).
	//
	//   - movedSrcInPlace: the cross-fs slow path COPIED src to staged and
	//     left src intact. The source is only removed AFTER commit succeeds;
	//     this preserves the "never destroy still-seeding source after a
	//     failed import" invariant in the slow path too.
	movedSrcViaRename := false
	movedSrcInPlace := false

	switch mode {
	case "hardlink":
		if err := osLink(src, staged); err != nil {
			// Non-EXDEV errors (permissions, missing source) fail loudly.
			if !crossDeviceErr(err) {
				return "", nil, nil, fmt.Errorf("stage hardlink: %w", err)
			}
			// src and staged turned out to be on different mounts despite
			// hardlink mode being selected (e.g. two bind mounts sharing a
			// device id, or an operator forcing import.mode=hardlink). Fall
			// back to COPY: unlike a move it preserves seeding (src is left in
			// place), at the cost of extra disk.
			if cerr := copyFileCtx(ctx, src, staged); cerr != nil {
				return "", nil, nil, fmt.Errorf("stage hardlink cross-device copy fallback: %w", cerr)
			}
		}
	case "copy":
		if err := copyFileCtx(ctx, src, staged); err != nil {
			return "", nil, nil, fmt.Errorf("stage copy: %w", err)
		}
	default: // move
		moved, err := stageMove(ctx, src, staged)
		if err != nil {
			return "", nil, nil, err
		}
		movedSrcViaRename = moved
		movedSrcInPlace = !moved
	}

	committed := false
	commit = func() error {
		if err := commitStagedRename(staged, dst); err != nil {
			return fmt.Errorf("commit staged file: %w", err)
		}
		committed = true
		// Slow-path move: src was copied + left in place; the post-commit
		// removal happens here so a commit failure never destroys the
		// source. A failure to remove src after a successful commit is
		// non-fatal (move-mode cleanup elsewhere prunes leftover sources);
		// log + ignore so the imported file is still recorded as success.
		if movedSrcInPlace {
			if err := os.Remove(src); err != nil {
				// Returning nil because the import has succeeded; the
				// orphan source is a cosmetic leak, not a failure.
				return nil
			}
		}
		return nil
	}
	rollback = func() {
		if committed {
			return
		}
		if movedSrcViaRename {
			// Same-fs path: put the source back. Both endpoints are on
			// the same filesystem (we used os.Rename in stageMove), so
			// this is atomic on POSIX. If it fails, fall through and
			// remove the staged file anyway — losing the source is
			// preferable to leaving an orphan stage that re-runs of the
			// importer keep tripping over.
			if err := os.Rename(staged, src); err == nil {
				return
			}
		}
		// Cross-fs path: src is still in place; just delete the staged
		// copy. The src survives untouched and a retry can re-import it.
		_ = os.Remove(staged)
	}
	return staged, commit, rollback, nil
}

// stagingPath returns a sibling of dst with a random suffix appended. The
// staged file lives in the same directory as dst so the final os.Rename is
// guaranteed to be on the same filesystem (atomic on POSIX). The "{dst}"
// basename prefix means a directory listing makes the staged file obviously
// related to the final import, which helps an operator debugging a crashed
// import (Wave 4 / finding 23). The ".bindery-stage-" infix is recognisable
// enough to write a manual cleanup script against if needed.
func stagingPath(dst string) string {
	base := filepath.Base(dst)
	// time.Now().UnixNano() is sufficient uniqueness for a serial importer;
	// the importer holds a per-download lock so two stage calls for the same
	// dst cannot race.
	return filepath.Join(filepath.Dir(dst), fmt.Sprintf(".bindery-stage-%d-%s", time.Now().UnixNano(), base))
}

// stageMove relocates src to staged. It tries os.Rename first (same-fs fast
// path: O(1) and src disappears in the same syscall); on cross-fs it falls
// back to a Sync+Close'd copy and leaves src intact. The caller's commit
// closure is responsible for removing src after the staged file has been
// promoted to dst — keeping src around until commit means a failed import
// can always restore "src still on disk, nothing in library".
//
// The returned bool is true when the fast path was used. The caller's
// rollback logic uses it to decide whether to restore src by reversing the
// rename (fast path) or to do nothing about src because it was never
// touched (slow path).
func stageMove(ctx context.Context, src, staged string) (movedViaRename bool, err error) {
	if err := os.Rename(src, staged); err == nil {
		return true, nil
	}
	if err := copyFileCtx(ctx, src, staged); err != nil {
		return false, fmt.Errorf("stage move (slow path): %w", err)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return false, fmt.Errorf("stat source: %w", err)
	}
	stagedInfo, err := os.Stat(staged)
	if err != nil {
		return false, fmt.Errorf("stat staged: %w", err)
	}
	if srcInfo.Size() != stagedInfo.Size() {
		_ = os.Remove(staged)
		return false, fmt.Errorf("size mismatch: src=%d staged=%d", srcInfo.Size(), stagedInfo.Size())
	}
	return false, nil
}

// MoveDirCtx moves a directory (with all its contents) to dst, which must
// not already exist. It tries a rename first, else a recursive copy followed
// by removal of the source. It returns ctx.Err() if the context is
// cancelled. Unlike the previous detached-goroutine implementation, the copy
// is performed inline with per-entry cancellation checks: when ctx fires the
// copy stops promptly and the source is NOT removed. A cancelled or shut-down
// import therefore can never delete the still-seeding source after the fact.
func MoveDirCtx(ctx context.Context, src, dst string) error {
	return moveDirCtx(ctx, src, dst)
}

// ErrDownloadDirIsSymlink is returned by MoveDownloadDirCtx when the download
// folder itself is a symlink. Moving it would put the link, not a folder, into
// the library, and copying through it would import whatever it points at.
var ErrDownloadDirIsSymlink = errors.New("download folder is a symlink")

// ErrLinkLeftInLibrary is returned by MoveDownloadDirCtx when, after a move,
// the placed folder still holds a symlink or special file that could not be
// removed. The import fails loudly rather than succeeding with the link in
// place, where a media server reading the library would follow it.
var ErrLinkLeftInLibrary = errors.New("imported folder still holds a symlink or special file")

// refuseSymlinkedDownloadDir returns ErrDownloadDirIsSymlink when src is
// itself a symlink (Lstat). Every download placement mode calls it, not only
// move: copying or hardlinking through the link would import whatever it
// names. An Lstat error returns nil and is left to the caller's own stat,
// which already reports a missing source. Library internal moves
// (reorganize) never call it.
func refuseSymlinkedDownloadDir(src string) error {
	if li, err := os.Lstat(src); err == nil && li.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrDownloadDirIsSymlink, src)
	}
	return nil
}

// maxReportedEntries caps how many non-regular entries a log line names.
const maxReportedEntries = 10

// MoveDownloadDirCtx is MoveDirCtx for a folder that came from a download
// client. A download is untrusted input: whoever built the release decides
// what is in it, symlinks included ("cover.jpg -> /config/bindery.db"). The
// rename fast path moves a folder wholesale and cannot filter, so:
//
//   - a source that is itself a symlink is refused (ErrDownloadDirIsSymlink);
//   - a source tree holding any symlink, device, fifo or socket skips the
//     rename and takes the copy-then-remove path, which places regular files
//     only, so the link never lands in the library at all;
//   - a clean tree keeps the cheap rename, and the placed folder is checked
//     again afterwards. Anything non-regular found then is removed, and if
//     that fails the import fails with ErrLinkLeftInLibrary.
//
// Library-internal moves (reorganize) use MoveDirCtx, which keeps an
// operator's own links exactly as they were.
func MoveDownloadDirCtx(ctx context.Context, src, dst string) error {
	li, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat source dir: %w", err)
	}
	if li.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrDownloadDirIsSymlink, src)
	}
	found, scanErr := nonRegularEntries(src)
	if scanErr != nil || len(found) > 0 {
		// A tree that cannot be fully read cannot be shown clean, so it takes
		// the filtering copy as well.
		slog.Warn("download folder holds symlinks or special files, copying its regular files instead of moving the folder",
			"src", src, "entries", capEntries(found), "count", len(found), "scanError", scanErr)
		return absorbSourceNotRemoved(moveDir(ctx, src, dst, false), src, dst)
	}
	if err := moveDir(ctx, src, dst, true); err != nil {
		if !errors.Is(err, ErrSourceNotRemoved) {
			return err
		}
		slog.Warn("download folder copied into the library but could not be removed; leaving it for the operator",
			"src", src, "dst", dst, "error", err)
	}
	return ensureNoNonRegularEntries(dst)
}

// nonRegularEntries lists every entry under root that is neither a regular
// file nor a directory. WalkDir reads entries without following links, so a
// link to a directory is listed, not entered.
func nonRegularEntries(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			out = append(out, path)
		}
		return nil
	})
	return out, err
}

// ensureNoNonRegularEntries removes any non-regular entry under dir and
// returns ErrLinkLeftInLibrary if one could not be removed or the tree could
// not be checked. Only reached after a rename of a tree that was clean a
// moment earlier, so finding anything here means it changed in between.
func ensureNoNonRegularEntries(dir string) error {
	found, err := nonRegularEntries(dir)
	if err != nil {
		return fmt.Errorf("%w: could not check %s: %w", ErrLinkLeftInLibrary, dir, err)
	}
	var left []string
	for _, p := range found {
		if rmErr := os.Remove(p); rmErr != nil {
			slog.Error("could not remove a symlink or special file from an imported folder", "path", p, "error", rmErr)
			left = append(left, p)
			continue
		}
		slog.Warn("removed a symlink or special file from an imported folder", "path", p)
	}
	if len(left) > 0 {
		return fmt.Errorf("%w: %v", ErrLinkLeftInLibrary, capEntries(left))
	}
	return nil
}

func capEntries(entries []string) []string {
	if len(entries) > maxReportedEntries {
		return entries[:maxReportedEntries]
	}
	return entries
}

// CopyDirCtx copies a directory tree from src to dst without removing the
// source ("copy" import mode, so the download client keeps seeding). It
// returns ctx.Err() if the context is cancelled. The copy honours ctx per-entry; on cancellation the partial
// destination is removed and the source is left untouched.
func CopyDirCtx(ctx context.Context, src, dst string) error {
	return copyDirPublicCtx(ctx, src, dst)
}

// maxPathComponentBytes caps each sanitized path segment. NAME_MAX is measured
// in BYTES, not characters — 255 on ext4, XFS, btrfs and APFS — so a rune-based
// cap let a non-ASCII title through at up to 4x the budget and the import died
// with ENAMETOOLONG (#1982).
//
// The budget is 200 rather than 255 because sanitizePath does not sanitise a
// finished filename: it sanitises one template *value* ({Title}, {Author}, …)
// that is then substituted into a user-configurable naming template alongside
// literal glue, before an extension and any " (2)" uniqueness suffix are
// appended. A value capped at exactly NAME_MAX overflows the moment it becomes
// part of a real name. 200 also keeps ASCII byte-for-byte identical to the old
// 200-rune cap, so no existing library's paths change.
const maxPathComponentBytes = 200

// maxSegmentBytes caps a COMPOSED path segment — one rendered template
// segment, glue and extension included — where maxPathComponentBytes above
// caps a single template VALUE substituted into it.
//
// The value cap alone is not enough, and the shipped default template proves
// it with pure ASCII: "{Title} - {Author}.{ext}" with a title and an author
// each at the 200-byte value cap renders 200 + 3 + 200 + 5 = 408 bytes, and
// the create fails with ENAMETOOLONG well inside NAME_MAX's 255.
//
// Two things are appended to a segment after it is rendered, so the budget
// reserves for both rather than assuming the rendered name is the final one:
//
//   - stagingPath prepends ".bindery-stage-<UnixNano>-" to the leaf, which is
//     15 + 19 + 1 bytes (UnixNano stays 19 digits until the year 2262). Without
//     this reservation a destination that is legal at 230 bytes fails during
//     STAGING instead of at the final write, which is a confusing place to
//     read ENAMETOOLONG.
//   - UniqueDir appends " (2)".." (999)" on a collision, worst case 6 bytes.
//     Without this reservation a name that just fits imports once and fails
//     the second time the same title arrives.
const (
	nameMaxBytes       = 255 // ext4, XFS, btrfs, APFS — bytes, not runes
	stagingPrefixBytes = len(".bindery-stage-") + 19 + 1
	uniqueSuffixBytes  = len(" (999)")
	maxSegmentBytes    = nameMaxBytes - stagingPrefixBytes - uniqueSuffixBytes
)

// truncateUTF8 returns s limited to at most maxBytes bytes, cut on a rune
// boundary so a multi-byte character is never split mid-encoding (which would
// leave invalid UTF-8 in a filename and in the book_files path row).
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// pathCharReplacer neutralises characters that are problematic in file
// paths. Shared by sanitizePath (full field sanitisation) and sanitizeInline
// (conditional-group literals, #1127).
var pathCharReplacer = strings.NewReplacer(
	"/", "-", "\\", "-", ":", "-", "*", "", "?", "",
	"\"", "", "<", "", ">", "", "|", "",
)

// sanitizeInline neutralises path separators and control characters in a
// conditional-group literal without trimming or segment-splitting — the
// literal's surrounding whitespace is meaningful glue ("{ - Series}").
// Replacing the separators is what keeps a group literal from injecting an
// extra path level or a traversal segment after the template has been split
// on "/".
func sanitizeInline(s string) string {
	cleaned := pathCharReplacer.Replace(s)
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, cleaned)
}

func sanitizePath(s string) string {
	// A colon that sits on a "Title: Subtitle" boundary is meaningful
	// punctuation, not a path hazard: normalize it to " - " first so the
	// rendered name reads "Title - Subtitle" instead of the char replacer's
	// collided "Title- Subtitle". " : " (OpenLibrary style) must run before
	// ": ", else "Title : Subtitle" would become "Title  - Subtitle" (double
	// space). A colon with no adjacent space ("A:B") is untouched here and
	// falls through to the replacer's "-" as before.
	s = strings.ReplaceAll(s, " : ", " - ")
	s = strings.ReplaceAll(s, ": ", " - ")
	// Remove characters that are problematic in file paths
	replacer := pathCharReplacer
	cleaned := strings.TrimSpace(replacer.Replace(s))
	// Drop control characters, including the NUL byte: a NUL makes the os.*
	// calls fail with EINVAL (a hard import failure driven by attacker-
	// controlled metadata), and other control bytes are never valid in a name.
	cleaned = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, cleaned)
	// Strip traversal components (".", "..", empties) so a single field can't
	// contribute a segment that walks out of the library root even after
	// character replacement.
	parts := strings.Split(cleaned, string(filepath.Separator))
	kept := parts[:0]
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == ".." {
			continue
		}
		// Cap each component by BYTES (rune-safe) so an overlong metadata field
		// can't produce an ENAMETOOLONG that fails the whole import.
		if len(p) > maxPathComponentBytes {
			p = strings.TrimSpace(truncateUTF8(p, maxPathComponentBytes))
		}
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, string(filepath.Separator))
}

// authorSortName backs the {SortAuthor} naming token, so its output becomes a
// folder name on disk. It delegates to textutil.SortName: a private copy here
// would mean the library layout and the author pages disagree about the same
// person, which is what #2363 closed.
//
// That helper has since learned about particles, which is the rename #2363
// anticipated. The decision taken was that new imports use the corrected form
// and existing folders move only when the user runs a reorganize, the same way
// every other file move here works. Nothing renames automatically on upgrade.
// TestRenamerSortAuthorFolder carries the reasoning.
func authorSortName(name string) string {
	return textutil.SortName(name)
}

// DefaultNamingTemplate returns the default naming template for reference.
func DefaultNamingTemplate() string {
	return defaultNamingTemplate
}

// UniqueDir returns dst if nothing exists there; otherwise appends
// " (2)", " (3)", ... until a free path is found. MoveDirCtx refuses an
// existing destination, so callers that import the same title twice
// (duplicate grab, reprocessed history, second edition) resolve the
// collision here before the move rather than failing silently.
func UniqueDir(dst string) string {
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		return dst
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s (%d)", dst, i)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	return dst
}

// NowYear returns the current year as a string, used as fallback.
func NowYear() string {
	return fmt.Sprintf("%d", time.Now().Year())
}

// absorbSourceNotRemoved turns ErrSourceNotRemoved into a warning and nil.
func absorbSourceNotRemoved(err error, src, dst string) error {
	if errors.Is(err, ErrSourceNotRemoved) {
		slog.Warn("download folder copied into the library but could not be removed; leaving it for the operator",
			"src", src, "dst", dst, "error", err)
		return nil
	}
	return err
}
