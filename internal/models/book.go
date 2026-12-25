package models

import (
	"strings"
	"time"
)

// AudiobookEditionAvailable and AudiobookEditionNone are the only words
// stored in books.audiobook_edition. Empty means unknown: the fetch has not
// produced a list yet, the list was empty, or a rebind cleared it.
const (
	AudiobookEditionAvailable = "available"
	AudiobookEditionNone      = "none"
)

// SeriesRef carries series membership for a book returned by a metadata
// provider. Not persisted in the books table — used during ingestion to
// populate the series and series_books tables.
type SeriesRef struct {
	ForeignID string
	Title     string
	Position  string
	Primary   bool
}

type Book struct {
	ID                int64      `json:"id"`
	ForeignID         string     `json:"foreignBookId"`
	AuthorID          int64      `json:"authorId"`
	Title             string     `json:"title"`
	SortTitle         string     `json:"sortTitle"`
	OriginalTitle     string     `json:"originalTitle"`
	Description       string     `json:"description"`
	ImageURL          string     `json:"imageUrl"`
	ReleaseDate       *time.Time `json:"releaseDate"`
	Genres            []string   `json:"genres"`
	AverageRating     float64    `json:"averageRating"`
	RatingsCount      int        `json:"ratingsCount"`
	EditionCount      int        `json:"-"`
	Monitored         bool       `json:"monitored"`
	Status            string     `json:"status"`
	AnyEditionOK      bool       `json:"anyEditionOk"`
	SelectedEditionID *int64     `json:"selectedEditionId"`
	FilePath          string     `json:"filePath"`
	Language          string     `json:"language"`
	MediaType         string     `json:"mediaType"`
	Narrator          string     `json:"narrator"`
	DurationSeconds   int        `json:"durationSeconds"`
	ASIN              string     `json:"asin"`
	// Narrators and EditionType are read only detail fields (#1358), filled
	// from the audiobook edition on GET /book/{id}. Narrator stays the stored,
	// editable string.
	Narrators   []string `json:"narrators,omitempty"`
	EditionType string   `json:"editionType,omitempty"`
	// CalibreID is the book's id in the Calibre library at
	// calibre.library_path, the library Bindery imports from (#2832). It is
	// not the id in the push target: a delivery records that on its
	// calibre_deliveries row. The delivery worker only fills this when it is
	// NULL, the book did not come from a Calibre import, and the push target
	// is that same library (or no library path is set). It never clears or
	// replaces a value.
	CalibreID        *int64 `json:"calibre_id,omitempty"`
	MetadataProvider string `json:"metadataProvider"`
	// DedupKey is the canonical cross-source title key (#940), computed by
	// indexer.CanonicalDedupKey at every book-create path. It is the only
	// signal used to bind the same work imported from different sources
	// (Calibre, Audiobookshelf, CWA, manual). Nullable for rows created before
	// migration 051 that have not yet been recomputed by the startup backfill.
	DedupKey           string `json:"-"`
	HardcoverForeignID string `json:"-"`
	// IsCompilation marks a book Hardcover classifies as a compilation /
	// omnibus / box set (`books.compilation`). Transient: never persisted, only
	// used to prune "bundle" entries from an author's works list so the same
	// content doesn't appear in many places (the author-refresh fluff). Defaults
	// false for sources that don't report it.
	IsCompilation         bool       `json:"-"`
	LastMetadataRefreshAt *time.Time `json:"lastMetadataRefreshAt"`
	CreatedAt             time.Time  `json:"createdAt"`
	UpdatedAt             time.Time  `json:"updatedAt"`
	// UpdatedAtRaw is books.updated_at exactly as stored. The column holds
	// several historical shapes (CURRENT_TIMESTAMP, the #914 time.String
	// form), so reformatting UpdatedAt cannot reproduce it; guarded writes
	// compare this text instead.
	UpdatedAtRaw string `json:"-"`

	// OwnerUserID is the per-user ownership column added in migration 025.
	// See models.Author for the legacy zero-value semantics. Not surfaced
	// in JSON: callers identify books by id, not owner.
	OwnerUserID int64 `json:"-"`

	// LockedFields lists metadata fields the user has edited by hand
	// (#1237, #1446): see the BookField* constants for the canonical names,
	// which include the audiobook recording fields narrator, durationSeconds
	// and asin. Every refresh/enrichment/merge path must check CanWrite before
	// overwriting one of these. Persisted as a JSON array (migration 062).
	LockedFields []string `json:"lockedFields"`

	Excluded bool `json:"excluded"`

	// AuthorUnmonitored says this book's author is not monitored, so Bindery
	// will not search for it by itself (#2742). Transport only: there is no
	// column, and only the Wanted list computes it, because that is the one
	// page where a book that will never be grabbed automatically otherwise
	// looks identical to one whose grab is merely slow. Omitted when false, so
	// a response that never computed it says nothing rather than claiming
	// every author is monitored.
	AuthorUnmonitored bool `json:"authorUnmonitored,omitempty"`

	// AudiobookEdition is the last successful Hardcover edition-list result:
	// AudiobookEditionAvailable, AudiobookEditionNone, or empty when that
	// result is unknown. Written at fetch time because editions.format keeps
	// one collapsed string and Edition.IsAudiobook is not stored, so the
	// editions table cannot answer this later. A normal book save does not
	// write it, and it is not sent to clients.
	AudiobookEdition string `json:"-"`
	// NoAudiobookEdition is the Wanted-list note: the latest successful
	// edition fetch found editions and no audiobook, and the book still has
	// no audio of its own. Transport only, stamped on Wanted rows. Omitted
	// when false, so a response that never computed it says nothing.
	NoAudiobookEdition bool `json:"noAudiobookEdition,omitempty"`

	// SearchHeldUntil is set on the Wanted list for a book that is Upcoming
	// (#2523): the scheduled search skips it until this date. Transport only,
	// computed from book_search_holds, so it is absent for every other book.
	SearchHeldUntil *time.Time `json:"searchHeldUntil,omitempty"`

	// EbookFilePath and AudiobookFilePath are computed views over the book_files
	// table (first path per format), kept for API backwards compatibility.
	// Do not write to them directly; use BookRepo.AddBookFile instead.
	EbookFilePath     string `json:"ebookFilePath"`
	AudiobookFilePath string `json:"audiobookFilePath"`

	// Joined data
	Author    *Author    `json:"author,omitempty"`
	Editions  []Edition  `json:"editions,omitempty"`
	BookFiles []BookFile `json:"bookFiles,omitempty"`
	// ImportInFlight is set on single-book responses while a download for the
	// book is still on its way into the library, so the book page knows to
	// refresh itself until the file lands (#2423). Not a column.
	ImportInFlight bool `json:"importInFlight,omitempty"`
	// Identifiers is the provider identity map from migration 078 (#1705),
	// populated on the single-book GET so the detail page can show which
	// record it is looking at and every other id the same book is known by
	// (#1707). Omitted from list responses: it is a per-book join.
	Identifiers []BookIdentifier `json:"identifiers,omitempty"`

	// BookOrbitURL is the address of this book in BookOrbit's web UI, set on
	// the single-book responses for an admin when the book came from a
	// BookOrbit import. Never stored, never set for other callers.
	BookOrbitURL string `json:"bookOrbitUrl,omitempty"`

	// SearchRunID is the id of the search a write started, for GET
	// /search/runs/{id} (#3133). Never stored; set only on the response of a
	// call that started a search.
	SearchRunID string `json:"searchRunId,omitempty"`

	// Transport-only: series data from the metadata provider, used during
	// ingestion to populate series/series_books. Never stored in books table.
	SeriesRefs []SeriesRef `json:"-"`

	// AllSeriesRefs includes memberships used for filtering, without linking them.
	AllSeriesRefs []SeriesRef `json:"-"`

	// Transport-only: the ISBNs a metadata provider reported for this work
	// during a search or enrichment call. THERE IS NO isbns COLUMN — nothing in
	// internal/db writes or scans this field, so it is always empty on a book
	// loaded from the database and anything derived from it silently matches
	// nothing (#1893). It exists only so the aggregator can dedup search
	// results across providers before anything is persisted.
	//
	// The stored ISBNs live on editions.isbn_13 / editions.isbn_10 — read them
	// from the book's Editions (indexer.CriteriaISBN is the worked example, from
	// the near-miss in #1724 that prompted the rename from ISBNs).
	ProviderISBNs []string `json:"-"`

	// Transport-only: the provider-owned fields (ProviderOwnedBookFields names)
	// a single-book fetch could not determine, because a secondary call failed
	// or the record never carries the field. A path that adopts the record must
	// not read an empty value of one of these as "the record lacks it" (#3104).
	// Never stored.
	UnknownFields []string `json:"-"`

	// Transport-only: the fields a rebind emptied because the new record had no
	// value for them (#3104). Set on the Rebind response only; never stored.
	Cleared []string `json:"cleared,omitempty"`

	// Transport-only: the provider author keys credited on this work (e.g.
	// OpenLibrary author IDs from the work's authors array). Used by the
	// author sync to tell a legitimate co-author attachment apart from a row
	// mis-parented under a duplicate/stale author record (issue #1405).
	// Never stored in the books table.
	CreditedAuthorForeignIDs []string `json:"-"`
}

// Lockable book metadata fields (#1237, #1446). These are the JSON names the
// API accepts in lockedFields and the names checked by refresh guards.
// Narrator, durationSeconds and asin are lockable so a value set by hand
// survives the Audiobookshelf import, Audnex enrichment and Hardcover
// hydration.
const (
	BookFieldTitle           = "title"
	BookFieldDescription     = "description"
	BookFieldGenres          = "genres"
	BookFieldLanguage        = "language"
	BookFieldReleaseDate     = "releaseDate"
	BookFieldNarrator        = "narrator"
	BookFieldDurationSeconds = "durationSeconds"
	BookFieldASIN            = "asin"
)

// LockableBookFields is the closed set of field names accepted in
// Book.LockedFields, in display order.
var LockableBookFields = []string{
	BookFieldTitle, BookFieldDescription, BookFieldGenres,
	BookFieldLanguage, BookFieldReleaseDate,
	BookFieldNarrator, BookFieldDurationSeconds, BookFieldASIN,
}

// IsFieldLocked reports whether the named field was manually edited and must
// not be overwritten by metadata refresh / enrichment / merge paths.
func (b *Book) IsFieldLocked(field string) bool {
	for _, f := range b.LockedFields {
		if f == field {
			return true
		}
	}
	return false
}

// CanWrite reports whether a refresh, enrichment or merge path is allowed to
// write the named field. It is the single way that question is asked in the
// Hardcover hydration and metadata enrichment paths (#2767), so there is one
// name to grep for rather than a scatter of negated IsFieldLocked calls.
//
// It answers ownership only. Whether the field is empty is a separate test the
// caller still makes for itself, because "fill when empty" and "overwrite
// unconditionally" are different merge rules and a lock has to block both.
// Conflating the two is what produced #2757: a guard that asked whether the
// value was empty read a deliberate clear as a gap to fill.
//
// Nil safe, so a guard can sit in front of a book pointer the caller has not
// yet checked.
func (b *Book) CanWrite(field string) bool {
	if b == nil {
		return true
	}
	return !b.IsFieldLocked(field)
}

// LockField adds the named field to LockedFields if not already present.
func (b *Book) LockField(field string) {
	if !b.IsFieldLocked(field) {
		b.LockedFields = append(b.LockedFields, field)
	}
}

// WantsEbook reports whether the ebook format is monitored for this book.
func (b *Book) WantsEbook() bool {
	return b.MediaType == MediaTypeEbook || b.MediaType == MediaTypeBoth
}

// WantsAudiobook reports whether the audiobook format is monitored for this book.
func (b *Book) WantsAudiobook() bool {
	return b.MediaType == MediaTypeAudiobook || b.MediaType == MediaTypeBoth
}

// ReevaluateStatus recomputes the wanted/imported boundary from the formats
// this book still needs. Call it after anything changes MediaType, because
// status is derived from media_type and the on-disk paths together: widening
// an owned ebook to 'both' creates a real gap, and leaving status at
// 'imported' hides that gap from every consumer that selects by status. The
// wanted page, the scheduled sweep and the author bulk search all read
// books.status and nothing else, so a stale value there means the missing
// format is never searched (#1634).
//
// The book_files write path already does this inside refreshBookStatus. This
// is the same rule for the callers that change media_type without touching
// book_files.
//
// 'skipped' is left alone: it encodes a user decision, not a derived state.
func (b *Book) ReevaluateStatus() {
	if b.Status == BookStatusSkipped {
		return
	}
	if b.NeedsEbook() || b.NeedsAudiobook() {
		b.Status = BookStatusWanted
		return
	}
	if b.EbookFilePath != "" || b.AudiobookFilePath != "" {
		b.Status = BookStatusImported
	}
}

// BecameSearchable reports whether a write left this book in the state that
// earns one immediate indexer search (wanted and monitored) when it was not in
// that state before it. prevStatus and prevMonitored are the values read before
// the write; pass an empty status and false for a row that did not exist yet.
//
// Every path that can move a book into the wanted set decides from this: the
// book handler's PATCH, the bulk monitor action and the Hardcover list sync
// (#2722). Keeping the rule here is the same move ReevaluateStatus made for the
// wanted/imported boundary in #1634 — the callers live in different packages,
// and the rule is the part that must not drift. A book that was already wanted
// and monitored returns false, so a re-sync or a second monitor click does not
// queue a duplicate search; repeat searches belong to the wanted sweep.
func (b *Book) BecameSearchable(prevStatus string, prevMonitored bool) bool {
	if !b.Monitored || b.Status != BookStatusWanted {
		return false
	}
	return prevStatus != BookStatusWanted || !prevMonitored
}

// HasFileForCurrentFormat reports whether the book already holds a file for the
// format it is currently set to, i.e. the user owns it as it stands.
//
// The legacy FilePath column counts, because a book imported before the
// book_files migration and not yet re-imported carries its path there and is
// no less owned for it.
func (b *Book) HasFileForCurrentFormat() bool {
	switch b.MediaType {
	case MediaTypeEbook:
		return b.EbookFilePath != "" || b.FilePath != ""
	case MediaTypeAudiobook:
		return b.AudiobookFilePath != "" || b.FilePath != ""
	case MediaTypeBoth:
		return b.EbookFilePath != "" && b.AudiobookFilePath != ""
	}
	return false
}

// NeedsEbook reports whether the ebook format is monitored but not yet on disk.
func (b *Book) NeedsEbook() bool {
	return b.WantsEbook() && b.EbookFilePath == ""
}

// NeedsAudiobook reports whether the audiobook format is monitored but not yet on disk.
func (b *Book) NeedsAudiobook() bool {
	return b.WantsAudiobook() && b.AudiobookFilePath == ""
}

// Book acquisition statuses. This is the whole set: a book is wanted until
// every monitored format is on disk, then imported, or skipped when the user
// has decided against it. There is deliberately no in-flight status here.
// Download progress lives in the downloads table under its own state machine
// (DownloadState) and is never projected onto books.status, so the Queue page
// is the single place a grab in flight is visible (#2374).
const (
	BookStatusWanted   = "wanted"
	BookStatusImported = "imported"
	BookStatusSkipped  = "skipped"
)

// MediaType distinguishes ebook from audiobook editions so the search,
// grab, and import pipelines can apply the right categories, formats,
// and destination directories.
const (
	MediaTypeEbook     = "ebook"
	MediaTypeAudiobook = "audiobook"
	// MediaTypeBoth requests both an ebook and an audiobook for the same
	// work. The search and import pipelines handle each format independently;
	// the book's aggregate status flips to "imported" only when both are on disk.
	MediaTypeBoth = "both"
)

// BookIdentifier maps one metadata provider's id to a Bindery book row.
//
// books.foreign_id stays the primary identity; this records every other id the
// same book is known by, so a work fetched from a second provider resolves to
// the row that already exists instead of creating a parallel one (#1705).
type BookIdentifier struct {
	BookID    int64     `json:"bookId"`
	Provider  string    `json:"provider"`
	ForeignID string    `json:"foreignBookId"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// BookProviderFromForeignID returns the metadata provider implied by a Bindery
// book foreign ID. IDs without a known prefix are treated as OpenLibrary,
// matching the long-standing books.foreign_id convention and the classification
// migration 078 backfills with.
func BookProviderFromForeignID(foreignID string) string {
	foreignID = strings.TrimSpace(strings.ToLower(foreignID))
	switch {
	case strings.HasPrefix(foreignID, "gb:"):
		return "googlebooks"
	case strings.HasPrefix(foreignID, "hc:"):
		return "hardcover"
	case strings.HasPrefix(foreignID, "dnb:"):
		return "dnb"
	case strings.HasPrefix(foreignID, "nb:"):
		return "nb"
	case strings.HasPrefix(foreignID, "bnf:"):
		return "bnf"
	case strings.HasPrefix(foreignID, "bne:"):
		return "bne"
	case strings.HasPrefix(foreignID, "calibre:"):
		return "calibre"
	case strings.HasPrefix(foreignID, "abs:"):
		return "audiobookshelf"
	case strings.HasPrefix(foreignID, ManualForeignIDPrefix):
		return ManualMetadataProvider
	default:
		return "openlibrary"
	}
}
