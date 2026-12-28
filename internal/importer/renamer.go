package importer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/importer/formatsniff"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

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
	// ebookFallback and audiobookFallback name a book whose own template
	// renders no path for it (#4767). They are the built-in defaults; only
	// tests set anything else.
	ebookFallback     string
	audiobookFallback string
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
	return &Renamer{
		template: ebookTemplate, audiobookTemplate: audiobookTemplate, windowsNames: onWindows,
		ebookFallback: defaultNamingTemplate, audiobookFallback: defaultAudiobookTemplate,
	}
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

// ErrEmptyDestination is returned by DestPath and AudiobookDestDir when the
// destination would be the root folder itself: the naming template gives the
// book no folder or file name of its own, and the built-in default template did
// not either. Returning the root would let the caller's free name search pick
// "<root> (2)", a folder beside the library (#4767).
var ErrEmptyDestination = errors.New("the naming template gives this book no folder or file name of its own: check the naming template")

// destUnderRoot renders template for the book and joins it under rootFolder.
// A template that renders to no path of its own for THIS book ("{Series}" for a
// book in no series, a lone "." or "/", "{Title}/..") would resolve to the root
// itself, so fallback, the built-in default for the media type, is rendered in
// its place and one warning names the template and the book (#4767). It returns
// the destination, the rendered path relative to the root and the template that
// produced them. When even the fallback lands on the root it returns
// ErrEmptyDestination.
//
// A template that renders any path of its own is returned exactly as before,
// including one that escapes the root: ensureContained still refuses that.
func (r *Renamer) destUnderRoot(media, rootFolder, template, fallback string, author *models.Author, book *models.Book, series, seriesNumber, ext string) (dest, rel, used string, err error) {
	root := filepath.Clean(rootFolder)
	rel = r.apply(template, author, book, series, seriesNumber, ext)
	dest = filepath.Join(rootFolder, rel)
	if filepath.Clean(dest) != root {
		return dest, rel, template, nil
	}
	slog.Warn(fmt.Sprintf("%s naming template %q gives book %q no path of its own, using the default template %q for it",
		media, template, book.Title, fallback))
	rel = r.apply(fallback, author, book, series, seriesNumber, ext)
	dest = filepath.Join(rootFolder, rel)
	if filepath.Clean(dest) == root {
		return "", "", "", ErrEmptyDestination
	}
	return dest, rel, fallback, nil
}

// DestPath computes the destination path for an ebook file.
// series and seriesNumber are the book's primary series title and position
// (empty strings for standalone books without a series).
//
// The extension comes from srcPath, or from the file's content when srcPath has
// none. A destination that would end up without an extension is refused with
// ErrEbookNoExtension rather than returned (#3217).
//
// A template that renders no path for this book falls back to the default
// template, and the root folder itself is never returned (#4767).
func (r *Renamer) DestPath(rootFolder string, author *models.Author, book *models.Book, series, seriesNumber, srcPath string) (string, error) {
	ext := ebookExt(srcPath)
	if ext == "" {
		return "", ErrEbookNoExtension
	}
	dest, rel, template, err := r.destUnderRoot("ebook", rootFolder, r.template, r.ebookFallback, author, book, series, seriesNumber, ext)
	if err != nil {
		return "", err
	}
	// The extension is read from the rendered file name, not from the whole
	// path: a dot in the root folder's name ("books.v2") is not an extension
	// of the book (#4767).
	fileExt := filepath.Ext(filepath.Base(filepath.Clean(rel)))
	if len(fileExt) < 2 {
		return "", ErrEbookNoExtension
	}
	if templateHasToken(template, "ext") {
		if !strings.HasSuffix(strings.ToLower(dest), "."+strings.ToLower(ext)) {
			return "", ErrEbookNoExtension
		}
	} else if strings.ContainsAny(fileExt, " \t") {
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
//
// A template that renders no folder for this book falls back to the default
// template, and the root folder itself is never returned (#4767).
func (r *Renamer) AudiobookDestDir(rootFolder string, author *models.Author, book *models.Book, series, seriesNumber string) (string, error) {
	dest, _, _, err := r.destUnderRoot("audiobook", rootFolder, r.audiobookTemplate, r.audiobookFallback, author, book, series, seriesNumber, "")
	if err != nil {
		return "", err
	}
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
		"SortAuthor":   sanitizePath(textutil.SortName(authorName)),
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
