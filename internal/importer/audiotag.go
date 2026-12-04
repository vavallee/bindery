package importer

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dhowden/tag"

	"github.com/vavallee/bindery/internal/isbnutil"
)

// audioTagExtensions lists audio formats whose embedded tags we try to read
// during library scans. It is a subset of models.IsAudioPath on purpose: the
// tag library cannot read .aac, so listing it would only pay the open cost for
// nothing. Extensions outside this set are skipped — the scan
// falls back to filename parsing without paying the open/seek cost.
var audioTagExtensions = map[string]bool{
	".mp3": true, ".m4a": true, ".m4b": true,
	".flac": true, ".ogg": true, ".opus": true,
}

// AudioTags is the subset of embedded audio metadata the library scanner
// uses to match audiobook files to book records.
type AudioTags struct {
	Title  string
	Author string
	ASIN   string
	// Album is the album tag, which audiobook rips set to the book's title
	// while the title tag names the track. Library adoption reads it as
	// evidence of the book when the folder names someone else's (#2942).
	Album string
	// Artist, AlbumArtist and Composer are the three author tags as read,
	// before pickAudioAuthor chooses one. A narrator often sits in Artist
	// with the author in AlbumArtist, so whether the files name another
	// author than their folder is decided on all three (#2942).
	Artist      string
	AlbumArtist string
	Composer    string
	// Language holds the language values the file's tags declare, as written
	// ("eng", "es-MX", "Spanish"), joined with "/" (a string, not a slice, so
	// AudioTags stays comparable): an ID3 TLAN frame, a TXXX LANGUAGE frame, an
	// MP4 freeform LANGUAGE atom or a Vorbis/FLAC/Opus LANGUAGE comment. Empty
	// for the many files that declare none. The post-download language check
	// reads it (language_enforcement_audio.go).
	Language string
}

// IsAudioTagFile reports whether path has an extension we attempt to read
// embedded tags from.
func IsAudioTagFile(path string) bool {
	return audioTagExtensions[strings.ToLower(filepath.Ext(path))]
}

// ReadAudioTags extracts title, author, and (if present) Amazon ASIN from
// an audio file's embedded ID3 / iTunes atoms. Callers should fall back to
// filename-based parsing on error.
func ReadAudioTags(path string) (AudioTags, error) {
	f, err := os.Open(path)
	if err != nil {
		return AudioTags{}, err
	}
	defer f.Close()
	return readAudioTagsFrom(f)
}

// errAudioTagReaderPanicked reports a file the tag library panicked on.
var errAudioTagReaderPanicked = errors.New("audio tags: tag reader failed on malformed data")

func readAudioTagsFrom(r io.ReadSeeker) (AudioTags, error) {
	if err := checkAudioTagClaims(r); err != nil {
		return AudioTags{}, err
	}
	m, err := readLibraryTags(r)
	if err != nil {
		return AudioTags{}, err
	}
	return AudioTags{
		Title:  strings.TrimSpace(m.title),
		Author: pickAudioAuthor(m),
		ASIN:   pickAudioASIN(m.raw),
		Album:  strings.TrimSpace(m.album),

		Artist:      strings.TrimSpace(m.artist),
		AlbumArtist: strings.TrimSpace(m.albumArtist),
		Composer:    strings.TrimSpace(m.composer),
		Language:    strings.Join(pickAudioLanguages(m.raw), "/"),
	}, nil
}

// libraryTags is what readAudioTagsFrom needs from the tag library, copied
// out while the library's panics are contained.
type libraryTags struct {
	title, album, artist, albumArtist, composer string
	raw                                         map[string]any
}

func (t libraryTags) Artist() string      { return t.artist }
func (t libraryTags) AlbumArtist() string { return t.albumArtist }
func (t libraryTags) Composer() string    { return t.composer }

// readLibraryTags runs github.com/dhowden/tag and its accessors and nothing
// else. The library can panic on hostile data after parsing it: it stores an
// MP4 atom by the data class the file declares, and accessors such as
// Artist() and Title() then assert a string, so an artist atom typed as a
// number panics. A panic here becomes errAudioTagReaderPanicked, which the
// scan logs at WARN with the path before falling back to the filename, rather
// than ending the whole scan. The stack is dropped, since it only points into
// the library; Bindery's own code runs outside this recover, so a bug there
// still surfaces with its stack.
func readLibraryTags(r io.ReadSeeker) (t libraryTags, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			t, err = libraryTags{}, fmt.Errorf("%w: %v", errAudioTagReaderPanicked, rec)
		}
	}()
	m, err := tag.ReadFrom(r)
	if err != nil {
		return libraryTags{}, err
	}
	return libraryTags{
		title:       m.Title(),
		album:       m.Album(),
		artist:      m.Artist(),
		albumArtist: m.AlbumArtist(),
		composer:    m.Composer(),
		raw:         m.Raw(),
	}, nil
}

// audioAuthorFields is the part of tag.Metadata that pickAudioAuthor reads.
type audioAuthorFields interface {
	Artist() string
	AlbumArtist() string
	Composer() string
}

// narratorCreditRe matches the leading "Read by" / "Narrated by" credit that
// chapter-split audiobook releases frequently store in the Artist tag instead
// of the author. Such a value is a narrator, not a book author, so treating it
// as the author poisons library-scan matching (#1239).
var narratorCreditRe = regexp.MustCompile(`(?i)^(read|narrated|performed|presented|told)\s+by\b`)

// isNarratorCredit reports whether s looks like a narrator credit ("Read by
// Nigel Planer") rather than an author name.
func isNarratorCredit(s string) bool {
	return narratorCreditRe.MatchString(strings.TrimSpace(s))
}

// contributorRoleRe matches the " - <role>" suffix Audible-style contributor
// lists append to a credit that is NOT the author ("Natasha Wimmer -
// translator"). The dash must be PRECEDED by whitespace so hyphenated names
// ("Jean-Paul Sartre") and dash-joined surnames are never split; whitespace
// after the dash is optional, so "Natasha Wimmer -translator" is caught too.
var contributorRoleRe = regexp.MustCompile(`(?i)\s-\s*(translator|translated|narrator|narration|reader|read|editor|edited|illustrator|contributor|foreword|afterword|introduction|preface|adapter|adapted|abridged|producer)\b`)

// authorRoleRe matches the " - author" / " - writer" suffix of a credit that IS
// the author. Audible emits this form ("Terry Pratchett - author, Nigel Planer
// - narrator"); without it the whole literal "Terry Pratchett - author" was
// returned as the author name and matched nobody. Same dash rule as
// contributorRoleRe. The suffix and everything after it is dropped.
var authorRoleRe = regexp.MustCompile(`(?i)\s-\s*(author|writer)\b.*$`)

// contributorCandidates splits a comma-separated contributor list into the
// credited names that could be the book's author, in list order. Segments that
// read as a narrator credit ("Read by …") or carry a non-authorial role suffix
// ("… - translator") are dropped; an authorial role suffix ("… - author") is
// stripped and the name kept.
//
// It returns nil when the value does not look like a contributor list at all,
// which is the case that matters most: a librarian sort-form name also contains
// a comma. Requiring EVERY kept segment to hold at least two name tokens is
// what separates the two — "Enrigue, Álvaro" and "García Márquez, Rodrigo" both
// end on a lone given name, so neither is mistaken for a list of full names
// (#1956). Checking every segment rather than just the first is deliberate: a
// two-token multi-word surname ("García Márquez") passes a first-segment-only
// test and would then match Gabriel García Márquez, because authorMatch only
// requires the parsed tokens to be a subset of the catalogue author's.
//
// Callers use this only as a last resort, after the full tag value has failed
// to match any catalogue author — a contributor list that already matches is
// never rewritten — and they union the candidates that DO match rather than
// trusting the first, because a co-author list gives no evidence about which
// name the book is catalogued under ("Bill Clinton, James Patterson").
func contributorCandidates(s string) []string {
	parts := strings.Split(s, ",")
	if len(parts) < 2 {
		return nil
	}
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || isNarratorCredit(p) {
			continue
		}
		if loc := authorRoleRe.FindStringIndex(p); loc != nil {
			p = strings.TrimSpace(p[:loc[0]])
		} else if contributorRoleRe.MatchString(p) {
			continue
		}
		if len(authorNameTokens(p)) < 2 {
			return nil // sort-form name, not a contributor list
		}
		out = append(out, p)
	}
	return out
}

// pickAudioAuthor prefers the Artist tag (which audiobook tooling
// conventionally uses for the book's author) and falls back to AlbumArtist
// or Composer for files that leave Artist empty. Narrator-credit values
// ("Read by …") are skipped rather than returned as the author (#1239); when
// every candidate is empty or a narrator credit, the caller keeps whatever the
// folder hierarchy resolved instead.
func pickAudioAuthor(m audioAuthorFields) string {
	for _, candidate := range []string{m.Artist(), m.AlbumArtist(), m.Composer()} {
		s := strings.TrimSpace(candidate)
		if s == "" || isNarratorCredit(s) {
			continue
		}
		return s
	}
	return ""
}

// pickAudioASIN searches the raw tag map for an Amazon ASIN. MP4 freeform
// atoms from com.apple.iTunes surface under the sub-atom name directly (e.g.
// "ASIN"); ID3v2 encoders use a TXXX user-defined text frame with
// Description="ASIN". dhowden/tag may suffix duplicate frame names with
// "_0"/"_1"/... when more than one is present, so we match by prefix.
//
// The library returns an MP4 freeform value with the data atom's four locale
// bytes (NULs) still on the front, and joins several data atoms with ";", so
// each part is trimmed of them before it is judged.
func pickAudioASIN(raw map[string]any) string {
	if raw == nil {
		return ""
	}
	for _, k := range []string{"ASIN", "asin", "audible_asin", "AUDIBLE_ASIN"} {
		s, ok := raw[k].(string)
		if !ok {
			continue
		}
		for _, part := range strings.Split(s, ";") {
			if part = strings.TrimSpace(strings.Trim(part, "\x00")); isASIN(part) {
				return part
			}
		}
	}
	for k, v := range raw {
		if !strings.HasPrefix(k, "TXXX") && !strings.HasPrefix(k, "TXX") {
			continue
		}
		c, ok := v.(*tag.Comm)
		if !ok {
			continue
		}
		desc := strings.ToUpper(strings.TrimSpace(c.Description))
		if desc != "ASIN" && desc != "AUDIBLE_ASIN" {
			continue
		}
		if s := strings.TrimSpace(c.Text); isASIN(s) {
			return s
		}
	}
	return ""
}

// isASIN matches Amazon's 10-char ASIN formats: a leading 'B' followed by
// nine uppercase alphanumerics, or a numeric ASIN, which is the book's ISBN-10
// and so must have a valid check digit (#4200). One digit repeated
// ("0000000000") passes that check and is a placeholder, so it is refused.
// Narrower than parser.go's asinRe
// because tag values sometimes contain surrounding whitespace or junk and we
// only want exact matches here.
func isASIN(s string) bool {
	if len(s) != 10 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return s[0] == 'B' || (isbnutil.ValidISBN10(s) && strings.Count(s, s[:1]) != len(s))
}

// pickAudioLanguages returns the language values declared in a raw tag map.
//
// The keys the tag library produces: ID3v2 text frames keep their frame id
// ("TLAN", or "TLA" in v2.2, with a "_0" style suffix for duplicates); a TXXX
// user text frame is a *tag.Comm whose Description names it; an MP4 freeform
// atom surfaces under its sub-atom name (iTunes writes "LANGUAGE"); a Vorbis
// comment key is lower cased ("language"). The MP4 "\xa9lan" atom is not read
// by the library, so a file that carries only that has no language here. A
// value may list several languages, separated by "/", ",", ";", "|" or NUL.
func pickAudioLanguages(raw map[string]any) []string {
	if raw == nil {
		return nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		base := k
		if i := strings.LastIndex(base, "_"); i > 0 {
			if _, err := strconv.Atoi(base[i+1:]); err == nil {
				base = base[:i]
			}
		}
		var val string
		switch {
		case strings.EqualFold(base, "TLAN"), strings.EqualFold(base, "TLA"), strings.EqualFold(base, "LANGUAGE"):
			if s, ok := raw[k].(string); ok {
				val = s
			}
		case strings.EqualFold(base, "TXXX"), strings.EqualFold(base, "TXX"):
			if c, ok := raw[k].(*tag.Comm); ok && strings.EqualFold(strings.TrimSpace(c.Description), "LANGUAGE") {
				val = c.Text
			}
		}
		for _, part := range strings.FieldsFunc(val, func(r rune) bool {
			return r == '/' || r == ',' || r == ';' || r == '|' || r == 0
		}) {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}
