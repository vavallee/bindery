// Package soulseek turns slskd search responses into release objects for
// interactive search (#1717). It is the search source half of the integration:
// the slskd package talks to the daemon, this package decides what a peer's
// folder of files means as a release.
//
// Everything a peer sends is untrusted. Filenames are used for display, for
// the extension and for author and title parsing only, and are never joined to
// a local path. Nothing here invents metadata: an author or title the parser
// cannot find stays empty.
package soulseek

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/vavallee/bindery/internal/downloader/slskd"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// Protocol is the release protocol of a Soulseek result.
const Protocol = "soulseek"

// GUIDPrefix starts every Soulseek result GUID.
const GUIDPrefix = "slskd:"

const (
	maxReleases = 150
	// maxPerPeer bounds one peer's candidates, so a peer with a huge library
	// cannot push the wanted book out of the capped list.
	maxPerPeer    = 25
	maxTitleRunes = 240
	maxUserRunes  = 64
	// maxFileBytes is the largest single file kept. Peers report sizes and can
	// lie; nothing a book or audiobook folder holds is anywhere near this.
	maxFileBytes = 50 << 30
)

// ebookFormats and audioFormats are the extensions that make a file part of a
// release. Anything else a peer shares (covers, cue sheets, music, text files)
// is dropped.
var (
	ebookFormats = map[string]bool{"epub": true, "azw3": true, "azw": true, "mobi": true, "pdf": true, "djvu": true, "fb2": true}
	audioFormats = map[string]bool{"m4b": true, "m4a": true, "mp3": true, "ogg": true, "opus": true}
)

type group struct {
	resp  slskd.SearchResponse
	dir   string
	ext   string
	files []slskd.SearchFile
	paths []string
	size  int64
	// label names the part of a book this group is, for a disc folder that
	// could not be merged with its siblings (see splitParts).
	label string
}

// Releases groups the files of responses into candidates and returns one
// release per candidate, best placed peers first. A candidate is one book from
// one peer in one format (see candidateGroups). mediaType narrows what is kept:
// "ebook" keeps only ebook formats, "audiobook" only audio, anything else keeps
// both. name labels every result (IndexerName).
func Releases(name string, responses []slskd.SearchResponse, mediaType string) []newznab.SearchResult {
	return ReleasesFor(name, responses, mediaType, Wanted{})
}

// ReleasesFor is Releases for a search that knows the book it is looking for.
// The wanted title and author decide which side of "A - B" in a folder name is
// the author (see parseName).
func ReleasesFor(name string, responses []slskd.SearchResponse, mediaType string, w Wanted) []newznab.SearchResult {
	var entries []entry
	for _, resp := range responses {
		user := cleanText(resp.Username, maxUserRunes)
		if user == "" {
			continue
		}
		seen := map[string]bool{}
		for _, f := range resp.Files {
			if f.Size <= 0 || f.Size > maxFileBytes {
				continue
			}
			// A peer listing one file twice would count it twice in the size
			// and the file count.
			if seen[f.Filename] {
				continue
			}
			seen[f.Filename] = true
			p := strings.ReplaceAll(f.Filename, `\`, "/")
			ext := fileExt(f, p)
			if !wantFormat(ext, mediaType) {
				continue
			}
			dir := ""
			if i := strings.LastIndex(p, "/"); i >= 0 {
				dir = p[:i]
			}
			entries = append(entries, entry{user: user, resp: resp, file: f, path: p, dir: dir, ext: ext})
		}
	}

	var out []newznab.SearchResult
	for _, c := range candidateGroups(entries, w) {
		// A folder past the download caps cannot be grabbed, so it is not
		// offered. A merged multi disc book that cannot be grabbed as one is
		// offered as its discs instead.
		if c.whole != nil {
			if res, ok := c.whole.release(c.user, name, w); ok {
				out = append(out, res)
				continue
			}
		}
		for _, g := range c.parts {
			if res, ok := g.release(c.user, name, w); ok {
				out = append(out, res)
			}
		}
	}
	out = capPerPeer(out, w)
	// Peers who would start now come first, then the shorter queue, then the
	// faster peer. The ranker is stable, so this is the tiebreak among releases
	// it scores alike; free slot and queue length stay out of the score itself.
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Soulseek, out[j].Soulseek
		if a.FreeSlot != b.FreeSlot {
			return a.FreeSlot
		}
		if a.QueueLength != b.QueueLength {
			return a.QueueLength < b.QueueLength
		}
		if a.UploadSpeed != b.UploadSpeed {
			return a.UploadSpeed > b.UploadSpeed
		}
		if out[i].Size != out[j].Size {
			return out[i].Size > out[j].Size
		}
		return out[i].GUID < out[j].GUID
	})
	if len(out) > maxReleases {
		out = out[:maxReleases]
	}
	return out
}

func (g *group) release(user, name string, w Wanted) (newznab.SearchResult, bool) {
	// Title: the file's own name for a single file, the folder's name for a
	// folder of parts, because the ranker and relevance filter read only the
	// title. The format is appended as a token so the format term can see it.
	source, isFile := g.nameSource()
	display := source
	if isFile {
		display = trimKnownExt(source, g.ext)
	}
	parsed := parseName(display, w)
	title := cleanText(display, maxTitleRunes)
	if g.label != "" {
		title += " (" + cleanText(g.label, maxTitleRunes) + ")"
	}
	title = strings.TrimSpace(title + " [" + strings.ToUpper(g.ext) + "]")

	mediaType := models.MediaTypeEbook
	if audioFormats[g.ext] {
		mediaType = models.MediaTypeAudiobook
	}

	sorted := append([]string(nil), g.paths...)
	sort.Strings(sorted)
	h := sha256.New()
	h.Write([]byte(user))
	for _, p := range sorted {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	grab := slskd.Grab{User: user}
	for _, f := range g.files {
		grab.Files = append(grab.Files, slskd.BatchFile{Filename: f.Filename, Size: f.Size})
	}
	// The user name is cleaned for display; the peer's own name goes to slskd.
	grab.User = g.resp.Username
	addr, err := slskd.EncodeGrab(grab)
	if err != nil {
		return newznab.SearchResult{}, false
	}
	return newznab.SearchResult{
		NZBURL:      addr,
		GUID:        GUIDPrefix + hex.EncodeToString(h.Sum(nil))[:32],
		IndexerName: name,
		Title:       title,
		Size:        g.size,
		Author:      cleanText(parsed.author, maxTitleRunes),
		BookTitle:   cleanText(parsed.title, maxTitleRunes),
		Protocol:    Protocol,
		MediaType:   mediaType,
		Soulseek: &newznab.SoulseekInfo{
			Username:    user,
			FreeSlot:    g.resp.HasFreeUploadSlot,
			QueueLength: max(g.resp.QueueLength, 0),
			UploadSpeed: max(g.resp.UploadSpeed, 0),
			FileCount:   len(g.files),
			Format:      g.ext,
		},
	}, true
}

func wantFormat(ext, mediaType string) bool {
	if !models.IsBookFilePath("x." + ext) {
		return false
	}
	switch mediaType {
	case models.MediaTypeEbook:
		return ebookFormats[ext]
	case models.MediaTypeAudiobook:
		return audioFormats[ext]
	}
	return ebookFormats[ext] || audioFormats[ext]
}

// fileExt is the file's extension, lower case without the dot. slskd reports it
// per file, but it is peer supplied, so the filename's own extension is the
// fallback and the two must not disagree about what the file is.
func fileExt(f slskd.SearchFile, p string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(p), "."))
	if ext == "" {
		ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(f.Extension), "."))
	}
	return ext
}

func trimKnownExt(name, ext string) string {
	if strings.EqualFold(strings.TrimPrefix(path.Ext(name), "."), ext) {
		return name[:len(name)-len(path.Ext(name))]
	}
	return name
}

// cleanText drops control and format characters from peer supplied text, folds
// runs of white space and cuts it to limit runes.
func cleanText(s string, limit int) string {
	var b strings.Builder
	n := 0
	space := false
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
		n++
		if n >= limit {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// capPerPeer keeps at most maxPerPeer candidates of each peer: the ones that
// match the wanted book best (see matchOrder), the rest dropped. The survivors
// stay in their listing order. Without a wanted book the larger files win, then
// the name, so which ones stay never depends on the order the peer listed them.
// Known limit: more than 25 copies of the same title from one peer tie on every
// key but size, so the smallest ones are cut, and the right one can be among them.
func capPerPeer(in []newznab.SearchResult, w Wanted) []newznab.SearchResult {
	byPeer := map[string][]int{}
	for i, r := range in {
		byPeer[r.Soulseek.Username] = append(byPeer[r.Soulseek.Username], i)
	}
	keep := make([]bool, len(in))
	for _, idx := range byPeer {
		if len(idx) > maxPerPeer {
			sort.SliceStable(idx, func(a, b int) bool { return matchOrder(in[idx[a]], in[idx[b]], w) })
			idx = idx[:maxPerPeer]
		}
		for _, i := range idx {
			keep[i] = true
		}
	}
	out := make([]newznab.SearchResult, 0, len(in))
	for i, r := range in {
		if keep[i] {
			out = append(out, r)
		}
	}
	return out
}

// matchOrder ranks a before b when it matches the wanted title and author
// better: an exact title over one with extra words, then the author present,
// then fewer words, then the larger file, then the name.
func matchOrder(a, b newznab.SearchResult, w Wanted) bool {
	ta, tb := w.titleScoreOf(a.Title), w.titleScoreOf(b.Title)
	if ta != tb {
		return ta > tb
	}
	aa, ab := w.authorScoreOf(a.Title), w.authorScoreOf(b.Title)
	if aa != ab {
		return aa > ab
	}
	if w.Title != "" {
		if wa, wb := len(tokens(a.Title)), len(tokens(b.Title)); wa != wb {
			return wa < wb
		}
	}
	if a.Size != b.Size {
		return a.Size > b.Size
	}
	return a.Title < b.Title
}

// titleScoreOf scores a result title, without its trailing "[FORMAT]" token.
func (w Wanted) titleScoreOf(title string) int {
	if w.Title == "" {
		return 0
	}
	return titleScore(stripFormatToken(title), w.Title)
}

func (w Wanted) authorScoreOf(title string) int {
	if w.Author == "" {
		return 0
	}
	return authorScore(stripFormatToken(title), w.Author)
}

func stripFormatToken(title string) string {
	if i := strings.LastIndex(title, " ["); i >= 0 && strings.HasSuffix(title, "]") {
		return title[:i]
	}
	return title
}
