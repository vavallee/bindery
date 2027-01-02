package notifier

import (
	"net"
	"net/url"
	"strings"
	"unicode"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

const (
	bookMetaMaxAuthorRunes      = 200
	bookMetaMaxTitleRunes       = 200
	bookMetaMaxNarratorRunes    = 200
	bookMetaMaxDescriptionRunes = 1000
	bookMetaMaxImageURLBytes    = 2048
)

var nonPublicImageHostSuffixes = []string{
	".localhost",
	".local",
	".internal",
	".lan",
	".home.arpa",
}

// BookMetadataOptions controls event-specific metadata fields applied to a
// webhook payload by ApplyBookMetadata.
type BookMetadataOptions struct {
	// MediaType is the event's concrete format ("ebook" or "audiobook").
	// Empty or "both" is omitted; narrator is included only for "audiobook".
	MediaType string
	// IncludeAuthor adds a SafeText-sanitised "author" field from author or
	// book.Author. Only enable this on events where "author" is a new field
	// (bookImported, upgrade); leaving it false on grabbed events preserves
	// manual-grab message text (no " · author" suffix) and keeps auto-grab's
	// pre-existing raw "author" key untouched.
	IncludeAuthor bool
	// EditionNarrators is the resolved edition's narrator list when an edition
	// is already in memory; combined with book.Narrator via
	// models.EffectiveNarrators.
	EditionNarrators []string
	// IncludeBookTitle adds "bookTitle" from book.Title (used on grabbed
	// events, where "title"/"item" carries the release name instead of the
	// catalogue title).
	IncludeBookTitle bool
}

// ApplyBookMetadata adds optional, strictly additive book and author metadata
// fields to payload using records already loaded in memory. Empty or unknown
// values are omitted so existing keys and templates stay backwards compatible.
func ApplyBookMetadata(payload map[string]interface{}, book *models.Book, author *models.Author, opts BookMetadataOptions) {
	if payload == nil {
		return
	}

	mediaType := ""
	switch opts.MediaType {
	case models.MediaTypeEbook, models.MediaTypeAudiobook:
		mediaType = opts.MediaType
		payload["mediaType"] = mediaType
	}

	var authorID int64
	var authorName string
	if author != nil {
		if author.ID > 0 {
			authorID = author.ID
		}
		authorName = author.Name
	}
	if book != nil {
		if authorID == 0 {
			if book.Author != nil && book.Author.ID > 0 {
				authorID = book.Author.ID
			} else if book.AuthorID > 0 {
				authorID = book.AuthorID
			}
		}
		if strings.TrimSpace(authorName) == "" && book.Author != nil {
			authorName = book.Author.Name
		}
	}

	if authorID > 0 {
		payload["authorId"] = authorID
	}
	if opts.IncludeAuthor {
		if cleanAuthor := SafeText(authorName, bookMetaMaxAuthorRunes); cleanAuthor != "" {
			payload["author"] = cleanAuthor
		}
	}

	if book == nil {
		return
	}

	if book.ID > 0 {
		payload["bookId"] = book.ID
	}
	if opts.IncludeBookTitle {
		if cleanTitle := SafeText(book.Title, bookMetaMaxTitleRunes); cleanTitle != "" {
			payload["bookTitle"] = cleanTitle
		}
	}
	if book.ReleaseDate != nil && !book.ReleaseDate.IsZero() {
		payload["releaseDate"] = book.ReleaseDate.UTC().Format("2006-01-02")
	}
	if cleanDesc := SafeText(textutil.CleanDescription(book.Description), bookMetaMaxDescriptionRunes); cleanDesc != "" {
		payload["description"] = cleanDesc
	}
	if img := PublicImageURL(book.ImageURL); img != "" {
		payload["imageUrl"] = img
	}
	if mediaType == models.MediaTypeAudiobook {
		if narrators := models.EffectiveNarrators(opts.EditionNarrators, book.Narrator); len(narrators) > 0 {
			if cleanNarrator := SafeText(strings.Join(narrators, ", "), bookMetaMaxNarratorRunes); cleanNarrator != "" {
				payload["narrator"] = cleanNarrator
			}
		}
	}
}

// PublicImageURL returns raw trimmed when it is a direct, public HTTPS upstream
// cover URL safe to emit in external webhook payloads, or "" otherwise.
//
// Bindery's own image endpoints (/api/v1/images) require authentication and
// stored covers (bindery-cover:*) only resolve through Bindery, so only direct
// public HTTPS provider URLs are emitted. Validation is purely in memory with
// zero DNS or network calls.
func PublicImageURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > bookMetaMaxImageURLBytes {
		return ""
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\uFFFD' {
			return ""
		}
	}

	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	host := u.Hostname()
	if host == "" || strings.Contains(host, "%") {
		return ""
	}
	lowerHost := strings.TrimSuffix(strings.ToLower(host), ".")
	if lowerHost == "" {
		return ""
	}
	if ip := net.ParseIP(lowerHost); ip != nil {
		if httpsec.ValidateIP(ip, httpsec.PolicyStrict) != nil {
			return ""
		}
		return s
	}

	if !strings.Contains(lowerHost, ".") || strings.HasPrefix(lowerHost, ".") || strings.Contains(lowerHost, "..") {
		return ""
	}
	for _, suffix := range nonPublicImageHostSuffixes {
		if strings.HasSuffix(lowerHost, suffix) {
			return ""
		}
	}
	if lastDot := strings.LastIndexByte(lowerHost, '.'); isAllASCIIDigits(lowerHost[lastDot+1:]) {
		return ""
	}
	return s
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
