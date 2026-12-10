package abs

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

const (
	DefaultSourceID             = "default"
	importProgressResultsLimit  = 100
	SettingABSLastImportAt      = "abs.last_import_at"
	settingDefaultRootID        = "library.defaultRootFolderId"
	runEntityMetadataKind       = "abs_run_entity_metadata"
	runEntityMetadataVersion    = 1
	entityTypeAuthor            = "author"
	entityTypeBook              = "book"
	entityTypeSeries            = "series"
	entityTypeEdition           = "edition"
	providerAudiobookshelf      = "audiobookshelf"
	providerHardcover           = "hardcover"
	runStatusRunning            = "running"
	runStatusCompleted          = "completed"
	runStatusFailed             = "failed"
	runStatusRolledBack         = "rolled_back"
	itemOutcomeCreated          = "created"
	itemOutcomeLinked           = "linked"
	itemOutcomeUpdated          = "updated"
	itemOutcomeSkipped          = "skipped"
	itemOutcomeFailed           = "failed"
	reviewReasonUnmatchedAuthor = "unmatched_author"
	reviewReasonAmbiguousAuthor = "ambiguous_author"
	reviewReasonUnmatchedBook   = "unmatched_book"
	reviewReasonAmbiguousBook   = "ambiguous_book"
)

type importClientFactory func(baseURL, apiKey string) (enumerationClient, error)

type enumerateFunc func(ctx context.Context, libraryID string, fn func(context.Context, NormalizedLibraryItem) error) (EnumerationStats, error)

type enhancedHardcoverSeriesEnabledFunc func(context.Context) bool

type ImportConfig struct {
	SourceID   string
	BaseURL    string
	APIKey     string
	LibraryID  string
	LibraryIDs []string
	PathRemap  string
	Label      string
	Enabled    bool
	DryRun     bool
	// Full forces every item through the Hardcover series match again,
	// ignoring recorded outcomes (#2173), and looks up authors and books that
	// already have a provider identity again (#4264).
	Full bool
}

func (c ImportConfig) normalized() ImportConfig {
	c.SourceID = strings.TrimSpace(c.SourceID)
	if c.SourceID == "" {
		c.SourceID = DefaultSourceID
	}
	c.BaseURL = strings.TrimSpace(c.BaseURL)
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.LibraryID = strings.TrimSpace(c.LibraryID)
	c.LibraryIDs = normalizeLibraryIDs(c.LibraryID, c.LibraryIDs)
	if c.LibraryID == "" && len(c.LibraryIDs) > 0 {
		c.LibraryID = c.LibraryIDs[0]
	}
	c.PathRemap = strings.TrimSpace(c.PathRemap)
	c.Label = strings.TrimSpace(c.Label)
	if c.Label == "" {
		c.Label = "Audiobookshelf"
	}
	return c
}

func (c ImportConfig) Validate() error {
	c = c.normalized()
	if !c.Enabled {
		return errors.New("abs source is disabled")
	}
	if c.BaseURL == "" {
		return errors.New("abs base_url is empty")
	}
	if c.APIKey == "" {
		return errors.New("abs api_key is empty")
	}
	if _, err := httpsec.NormalizeAPIKey(c.APIKey); err != nil {
		return err
	}
	if len(c.LibraryIDs) == 0 {
		return errors.New("abs library_ids is empty")
	}
	return nil
}

type ImportStats struct {
	LibrariesScanned     int `json:"librariesScanned"`
	PagesScanned         int `json:"pagesScanned"`
	ItemsSeen            int `json:"itemsSeen"`
	ItemsNormalized      int `json:"itemsNormalized"`
	ItemsDetailFetched   int `json:"itemsDetailFetched"`
	AuthorsCreated       int `json:"authorsCreated"`
	AuthorsLinked        int `json:"authorsLinked"`
	BooksCreated         int `json:"booksCreated"`
	BooksLinked          int `json:"booksLinked"`
	BooksUpdated         int `json:"booksUpdated"`
	SeriesCreated        int `json:"seriesCreated"`
	SeriesLinked         int `json:"seriesLinked"`
	EditionsAdded        int `json:"editionsAdded"`
	OwnedMarked          int `json:"ownedMarked"`
	PendingManual        int `json:"pendingManual"`
	ReviewQueued         int `json:"reviewQueued"`
	MetadataMatched      int `json:"metadataMatched"`
	MetadataRelinked     int `json:"metadataRelinked"`
	MetadataConflicts    int `json:"metadataConflicts"`
	MetadataAutoResolved int `json:"metadataAutoResolved"`
	Skipped              int `json:"skipped"`
	Failed               int `json:"failed"`
	// SeriesLinkFailed counts series links that failed inside items that
	// otherwise imported, such as a series title shared by two local rows
	// (#2173). Those items are not Failed, so without this the run summary
	// read as clean while their series never linked.
	SeriesLinkFailed int `json:"seriesLinkFailed"`
	// ResumeSkipped counts items passed over because an earlier run that did
	// not finish had already imported them unchanged (#4264).
	ResumeSkipped int `json:"resumeSkipped"`

	// progressRestarted is set once a full run has dropped the item progress.
	progressRestarted bool

	dryRunAuthors           map[string]struct{}
	dryRunSeriesExternalIDs map[string]struct{}
	dryRunSeriesTitles      map[string]struct{}
	dryRunSeriesMemberships map[string]struct{}
	dryRunBooks             map[string][]*plannedBook
	// dryRunBookOrigin maps an item that a dry run linked to a planned book
	// to the item that planned it, so both count as one book's membership.
	dryRunBookOrigin map[string]string
	// dryRunAuthorMatcher holds the authors a dry run would create, under
	// synthetic ids, so a later spelling of one is matched the way the real
	// run's matcher matches the row the first spelling created.
	dryRunAuthorMatcher *authorMatcher
}

type ImportSourceSnapshot struct {
	SourceID   string   `json:"sourceId"`
	Label      string   `json:"label"`
	BaseURL    string   `json:"baseUrl"`
	LibraryID  string   `json:"libraryId"`
	LibraryIDs []string `json:"libraryIds,omitempty"`
	PathRemap  string   `json:"pathRemap,omitempty"`
	Enabled    bool     `json:"enabled"`
	DryRun     bool     `json:"dryRun"`
	// Full is kept so a full run that is interrupted resumes as a full run.
	Full bool `json:"full,omitempty"`
}

type ImportSummary struct {
	DryRun                bool              `json:"dryRun"`
	ResumedFromCheckpoint bool              `json:"resumedFromCheckpoint"`
	Checkpoint            *ImportCheckpoint `json:"checkpoint,omitempty"`
	Stats                 ImportStats       `json:"stats"`
	Error                 string            `json:"error,omitempty"`
}

type ImportItemResult struct {
	ItemID      string `json:"itemId"`
	Title       string `json:"title"`
	Outcome     string `json:"outcome"`
	Message     string `json:"message,omitempty"`
	MatchedBy   string `json:"matchedBy,omitempty"`
	AuthorID    int64  `json:"authorId,omitempty"`
	BookID      int64  `json:"bookId,omitempty"`
	SeriesCount int    `json:"seriesCount,omitempty"`
}

type ReviewFileMapping struct {
	Found   bool   `json:"found"`
	Message string `json:"message,omitempty"`
}

type ImportProgress struct {
	Running               bool               `json:"running"`
	RunID                 int64              `json:"runId,omitempty"`
	DryRun                bool               `json:"dryRun"`
	StartedAt             time.Time          `json:"startedAt"`
	FinishedAt            *time.Time         `json:"finishedAt,omitempty"`
	Processed             int                `json:"processed"`
	Message               string             `json:"message,omitempty"`
	Error                 string             `json:"error,omitempty"`
	ResumedFromCheckpoint bool               `json:"resumedFromCheckpoint"`
	Checkpoint            *ImportCheckpoint  `json:"checkpoint,omitempty"`
	Stats                 *ImportStats       `json:"stats,omitempty"`
	Results               []ImportItemResult `json:"results,omitempty"`
}

type PersistedImportRun struct {
	ID          int64                `json:"id"`
	SourceID    string               `json:"sourceId"`
	SourceLabel string               `json:"sourceLabel"`
	BaseURL     string               `json:"baseUrl"`
	LibraryID   string               `json:"libraryId"`
	Status      string               `json:"status"`
	DryRun      bool                 `json:"dryRun"`
	StartedAt   time.Time            `json:"startedAt"`
	FinishedAt  *time.Time           `json:"finishedAt,omitempty"`
	Source      ImportSourceSnapshot `json:"source"`
	Checkpoint  *ImportCheckpoint    `json:"checkpoint,omitempty"`
	Summary     ImportSummary        `json:"summary"`
}

type metadataMergeResult struct {
	Matched      int
	Relinked     int
	Conflicts    int
	AutoResolved int
	Messages     []string
}

type Importer struct {
	authors                *db.AuthorRepo
	aliases                *db.AuthorAliasRepo
	books                  *db.BookRepo
	editions               *db.EditionRepo
	series                 *db.SeriesRepo
	settings               *db.SettingsRepo
	runs                   *db.ABSImportRunRepo
	runEntities            *db.ABSImportRunEntityRepo
	provenance             *db.ABSProvenanceRepo
	reviews                *db.ABSReviewItemRepo
	conflicts              *db.ABSMetadataConflictRepo
	seriesMatchState       *db.ABSSeriesMatchRepo
	seriesMatchClock       func() time.Time
	itemProgress           *db.ImportItemProgressRepo
	meta                   *metadata.Aggregator
	newClient              importClientFactory
	hardcoverSeriesEnabled enhancedHardcoverSeriesEnabledFunc
	userAgent              string
	enumerateFn            enumerateFunc
	gate                   *RunGate
	runSourceID            string
	rootFolders            *db.RootFolderRepo
	libraryDir             string
	audiobookDir           string

	// itemTimeout bounds the work for one ABS item; zero means
	// defaultItemTimeout. A field rather than a constant so tests can use a
	// short one (#2578).
	itemTimeout time.Duration

	// jobs, when set, tracks the detached import goroutine so process
	// shutdown can cancel and drain it before the database closes (#1458).
	// When nil (tests, non-wired callers) Start falls back to an untracked
	// goroutine on the caller's context.
	jobs *jobs.Group

	mu       sync.Mutex
	running  bool
	progress ImportProgress

	// upstreamAuthorCache memoizes upstream author-metadata lookups for the
	// duration of a single Run. Multiple books by the same author would
	// otherwise each re-issue the same provider search — and when that search
	// is slow or unreachable (OpenLibrary author search timing out for
	// romanized-CJK pen names, Hardcover returning 401) every repeat pays the
	// full per-request timeout again. Reset at the start of each Run so results
	// never leak across imports. Guarded by its own mutex, independent of mu.
	upstreamAuthorMu    sync.Mutex
	upstreamAuthorCache map[string]upstreamAuthorLookup
}

// upstreamAuthorLookup is one cached result of lookupUpstreamAuthor: the
// resolved author (nil when none matched), whether the match was ambiguous, and
// any error from the lookup. The error is cached deliberately — a name whose
// search timed out this run should not be retried for every subsequent book by
// that author.
type upstreamAuthorLookup struct {
	author    *models.Author
	ambiguous bool
	err       error
}

// dryRunAuthorAlreadyPlanned reports whether an earlier item of this dry run
// already planned to create the author, and records the name either way.
func (s *ImportStats) dryRunAuthorAlreadyPlanned(name string) bool {
	key := normalizeAuthorName(name)
	if _, ok := s.dryRunAuthors[key]; ok {
		return true
	}
	if s.dryRunAuthors == nil {
		s.dryRunAuthors = make(map[string]struct{})
	}
	s.dryRunAuthors[key] = struct{}{}
	return false
}

// plannedBook is a book a dry run would have created, kept so a later item of
// the same run can match it as it would match the stored row in a real run.
type plannedBook struct {
	book *models.Book
	// itemID is the item that planned the book.
	itemID string
	// seriesTitle and seriesSequence are the book's primary series, which the
	// real run reads back from the database to tell volumes apart.
	seriesTitle    string
	seriesSequence string
}

// dryRunAuthorKey names an author for the planned books. A real author is its
// id; one the dry run would create has none yet, so its name stands in.
func dryRunAuthorKey(author *models.Author) string {
	if author.ID != 0 {
		return "id:" + strconv.FormatInt(author.ID, 10)
	}
	return "new:" + normalizeAuthorName(author.Name)
}

func (s *ImportStats) dryRunBooksFor(author *models.Author) []*plannedBook {
	if s == nil || author == nil {
		return nil
	}
	return s.dryRunBooks[dryRunAuthorKey(author)]
}

func (s *ImportStats) rememberDryRunBook(author *models.Author, book *models.Book, itemID string, series []NormalizedSeries) {
	if s == nil || author == nil || book == nil {
		return
	}
	planned := &plannedBook{book: book, itemID: strings.TrimSpace(itemID)}
	if len(series) > 0 {
		planned.seriesTitle = series[0].Name
		planned.seriesSequence = series[0].Sequence
	}
	if s.dryRunBooks == nil {
		s.dryRunBooks = make(map[string][]*plannedBook)
	}
	key := dryRunAuthorKey(author)
	s.dryRunBooks[key] = append(s.dryRunBooks[key], planned)
}

// linkDryRunItemToPlannedBook records that itemID matched the planned book
// whose foreign id is foreignID.
func (s *ImportStats) linkDryRunItemToPlannedBook(author *models.Author, foreignID, itemID string) {
	if s == nil {
		return
	}
	for _, planned := range s.dryRunBooksFor(author) {
		if planned.book.ForeignID != foreignID || planned.itemID == "" {
			continue
		}
		if s.dryRunBookOrigin == nil {
			s.dryRunBookOrigin = make(map[string]string)
		}
		s.dryRunBookOrigin[strings.TrimSpace(itemID)] = planned.itemID
		return
	}
}

// membershipItemID is the item id a series membership of a book with no id
// yet is counted under: the planning item when this one joined a planned book.
func (s *ImportStats) membershipItemID(bookID int64, itemID string) string {
	if s == nil || bookID != 0 {
		return itemID
	}
	if origin, ok := s.dryRunBookOrigin[strings.TrimSpace(itemID)]; ok {
		return origin
	}
	return itemID
}

// matchDryRunAuthor runs the author matcher over the authors this dry run
// would create. A match comes back with no id, as a planned author has none.
func (s *ImportStats) matchDryRunAuthor(ctx context.Context, name string) (*models.Author, string, bool, error) {
	if s == nil || s.dryRunAuthorMatcher == nil {
		return nil, "", false, nil
	}
	author, matchedBy, ambiguous, err := s.dryRunAuthorMatcher.findAuthorByName(ctx, name)
	if err != nil || author == nil {
		return nil, matchedBy, ambiguous, err
	}
	author.ID = 0
	return author, matchedBy, false, nil
}

// rememberDryRunAuthor adds an author the dry run would create to its
// matcher, under a synthetic negative id the database never sees.
func (s *ImportStats) rememberDryRunAuthor(author *models.Author) {
	if s == nil || author == nil {
		return
	}
	if s.dryRunAuthorMatcher == nil {
		s.dryRunAuthorMatcher = &authorMatcher{
			byID:        make(map[int64]*models.Author),
			aliasLoaded: make(map[authorAliasKey]struct{}),
		}
	}
	planned := *author
	planned.ID = -int64(len(s.dryRunAuthorMatcher.all) + 1)
	s.dryRunAuthorMatcher.addAuthor(&planned)
}

func (s ImportStats) String() string {
	data, _ := json.Marshal(s)
	return string(data)
}
