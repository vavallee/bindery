// Command seed writes the library the browser tests in tests/ux run against.
//
// It is given a scenario, a database path, a library directory and a clock, and
// it writes the database, the files that make a book "on disk" and a manifest
// of the ids the specs navigate by. Nothing is random and nothing reads the
// system clock: every date is the -now argument plus a fixed offset, so a spec
// that checks "released three days ago" is true on any day it runs.
//
// Scenarios:
//
//	populated     the whole catalogue, no download client and no indexer.
//	with-clients  populated, plus a Torznab indexer and a qBittorrent client
//	              pointed at the mocks in tests/ux/mocks.
//
// The empty scenario has no seeder: the harness boots a binary on a database
// that does not exist yet.
//
// Names are fictional or public domain on purpose, and covers and photos are
// never fetched (the specs answer the image proxy themselves).
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

const (
	ScenarioPopulated   = "populated"
	ScenarioWithClients = "with-clients"
)

// Options is everything a seed run needs.
type Options struct {
	Scenario    string
	Now         time.Time
	LibraryDir  string
	AdminUser   string
	AdminPass   string
	RequesterPW string
	// IndexerURL and QBitPort are only read by with-clients.
	IndexerURL string
	QBitPort   int
	// FastHash skips argon2 and stores a placeholder hash. Only the Go test
	// uses it; the specs sign in, so the harness leaves it off.
	FastHash bool
}

// Manifest tells a spec which id belongs to which fixture.
type Manifest struct {
	Scenario  string           `json:"scenario"`
	Now       time.Time        `json:"now"`
	Admin     Credentials      `json:"admin"`
	Requester Credentials      `json:"requester"`
	Authors   map[string]int64 `json:"authors"`
	Books     map[string]int64 `json:"books"`
	Series    map[string]int64 `json:"series"`
	// Files maps a book title to the paths that exist on disk for it.
	Files map[string][]string `json:"files"`
}

type Credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// kind is how a book sits in the catalogue.
type kind int

const (
	wanted      kind = iota // monitored, nothing on disk
	downloading             // wanted, with a download in flight
	imported                // every monitored format on disk
	skipped                 // the user decided against it
	excluded                // hidden from the catalogue
	partial                 // some formats on disk, still wanted
)

type book struct {
	title       string
	olid        string
	year        int
	kind        kind
	unmonitored bool
	media       string // models.MediaType*, default ebook
	ebook       bool   // an ebook file exists
	audio       bool   // an audiobook folder exists
	// release overrides the year with a day offset from now. Only wanted books
	// use it, so the calendar has entries in the past, today and the future.
	release *int
	series  string
	pos     string
	rating  float64
	count   int
}

type author struct {
	name, sortName, olid string
	bio                  bool
	photo                bool
	unmonitored          bool
	disambiguation       string
	books                []book
}

func day(n int) *int { return &n }

// The longest title is long enough to wrap on a 360px screen several times and
// still be a plausible release name.
const longTitle = "The Extraordinarily, Unreasonably and Almost Impossibly Long Title of a Book Whose Subtitle Keeps Going: A Complete and Annotated Account of Everything"

var library = []author{
	{name: "Brandon Sanderson", sortName: "Sanderson, Brandon", olid: "OL1394865A", bio: true, photo: true, books: []book{
		{title: "The Way of Kings", olid: "OL15358691W", year: 2010, kind: imported, ebook: true, series: "The Stormlight Archive", pos: "1", rating: 4.5, count: 166},
		{title: "Words of Radiance", olid: "OL16813053W", year: 2014, kind: imported, ebook: true, series: "The Stormlight Archive", pos: "2", rating: 4.7, count: 96},
		{title: "Oathbringer", olid: "OL17834026W", year: 2017, kind: imported, media: models.MediaTypeBoth, ebook: true, audio: true, series: "The Stormlight Archive", pos: "3", rating: 4.5, count: 90},
		{title: "Wind and Truth", olid: "OL37577930W", year: 2024, kind: downloading, series: "The Stormlight Archive", pos: "5", rating: 4.4, count: 5},
		{title: "Mistborn: The Final Empire", olid: "OL15358692W", year: 2006, kind: wanted, release: day(2), rating: 4.4, count: 301},
	}},
	{name: "Terry Pratchett", sortName: "Pratchett, Terry", olid: "OL25712A", bio: true, books: []book{
		{title: "The Colour of Magic", olid: "OL453657W", year: 1983, kind: imported, ebook: true, series: "Discworld", pos: "1", rating: 3.9, count: 160},
		{title: "Mort", olid: "OL453658W", year: 1987, kind: imported, media: models.MediaTypeAudiobook, audio: true, series: "Discworld", pos: "4", rating: 4.2, count: 132},
		{title: "Guards! Guards!", olid: "OL453735W", year: 1989, kind: partial, media: models.MediaTypeBoth, ebook: true, series: "Discworld", pos: "8", rating: 4.3, count: 121},
		{title: "Going Postal", olid: "OL453733W", year: 2004, kind: wanted, release: day(-12), series: "Discworld", pos: "33", rating: 4.5, count: 64},
	}},
	{name: "Ursula K. Le Guin", sortName: "Le Guin, Ursula K.", olid: "OL31353A", bio: true, photo: true, unmonitored: true, books: []book{
		{title: "A Wizard of Earthsea", olid: "OL59798W", year: 1968, kind: imported, ebook: true, rating: 3.9, count: 121},
		{title: "The Left Hand of Darkness", olid: "OL59800W", year: 1969, kind: skipped, unmonitored: true, rating: 4.2, count: 56},
		{title: "The Dispossessed", olid: "OL59863W", year: 1974, kind: wanted, unmonitored: true, release: day(-3), rating: 4.4, count: 37},
	}},
	{name: "Becky Chambers", sortName: "Chambers, Becky", olid: "OL7387940A", books: []book{
		{title: "The Long Way to a Small, Angry Planet", olid: "OL17716925W", year: 2014, kind: imported, media: models.MediaTypeBoth, ebook: true, audio: true, rating: 4.0, count: 85},
		{title: "A Closed and Common Orbit", olid: "OL17897265W", year: 2016, kind: partial, media: models.MediaTypeBoth, audio: true, rating: 4.2, count: 48},
		{title: "Record of a Spaceborn Few", olid: "OL17933495W", year: 2018, kind: wanted, release: day(0), rating: 4.2, count: 26},
	}},
	{name: "N. K. Jemisin", sortName: "Jemisin, N. K.", olid: "OL6575473A", bio: true, books: []book{
		{title: "The Fifth Season", olid: "OL17363125W", year: 2015, kind: imported, ebook: true, rating: 4.2, count: 22},
		{title: "The Obelisk Gate", olid: "OL17842279W", year: 2016, kind: excluded, rating: 4.3, count: 15},
		{title: "The Stone Sky", olid: "OL17881901W", year: 2017, kind: wanted, release: day(9), rating: 4.3, count: 14},
	}},
	// Romanized and non ASCII names, the cases a sort or a search tends to lose.
	{name: "Haruki Murakami", sortName: "Murakami, Haruki", olid: "OL39307A", bio: true, photo: true, disambiguation: "村上春樹", books: []book{
		{title: "Norwegian Wood", olid: "OL3385398W", year: 1987, kind: imported, ebook: true, rating: 4.0, count: 210},
		{title: "Kafka on the Shore", olid: "OL3385399W", year: 2002, kind: wanted, release: day(21), rating: 4.1, count: 180},
	}},
	{name: "Фёдор Достоевский", sortName: "Достоевский, Фёдор", olid: "OL24979A", bio: true, books: []book{
		{title: "Преступление и наказание", olid: "OL2625282W", year: 1866, kind: imported, ebook: true, rating: 4.3, count: 400},
		{title: "Crime and Punishment", olid: "OL2625283W", year: 1866, kind: wanted, release: day(35), rating: 4.3, count: 400},
	}},
	{name: "Gabriel García Márquez", sortName: "García Márquez, Gabriel", olid: "OL26234A", photo: true, books: []book{
		{title: "Cien años de soledad", olid: "OL4112441W", year: 1967, kind: imported, ebook: true, rating: 4.4, count: 300},
		{title: "El amor en los tiempos del cólera", olid: "OL4112442W", year: 1985, kind: wanted, rating: 4.1, count: 150},
	}},
	{name: "Jane Austen", sortName: "Austen, Jane", olid: "OL21594A", bio: true, photo: true, books: []book{
		{title: "Pride and Prejudice", olid: "OL66554W", year: 1813, kind: imported, media: models.MediaTypeBoth, ebook: true, audio: true, rating: 4.3, count: 900},
		{title: "Sense and Sensibility", olid: "OL66555W", year: 1811, kind: imported, ebook: true, rating: 4.0, count: 500},
		{title: "Emma", olid: "OL66556W", year: 1815, kind: wanted, rating: 4.0, count: 480},
	}},
	{name: "Johannes Chrysostomus Wolfgangus Theophilus Mozart-Featherstonehaugh", sortName: "Mozart-Featherstonehaugh, Johannes Chrysostomus Wolfgangus Theophilus", olid: "OL90001A", books: []book{
		{title: longTitle, olid: "OL90001W", year: 2020, kind: imported, ebook: true, rating: 3.2, count: 3},
		{title: "Short", olid: "OL90002W", year: 2021, kind: wanted, release: day(-1), rating: 3.0, count: 1},
	}},
	{name: "Octavia E. Butler", sortName: "Butler, Octavia E.", olid: "OL32030A", bio: true, unmonitored: true, books: []book{
		{title: "Kindred", olid: "OL3140822W", year: 1979, kind: imported, ebook: true, rating: 4.3, count: 350},
		{title: "Parable of the Sower", olid: "OL3140823W", year: 1993, kind: imported, media: models.MediaTypeAudiobook, audio: true, rating: 4.3, count: 320},
	}},
}

// downloadsFor is the queue: which book, its state, protocol and age.
var queue = []struct {
	title    string
	state    models.DownloadState
	protocol string
	size     int64
	age      time.Duration
	errMsg   string
}{
	{"Wind and Truth", models.StateDownloading, "torrent", 1_180_000_000, 29 * time.Minute, ""},
	{"The Stone Sky", models.StateGrabbed, "usenet", 540_000_000, 46 * time.Minute, ""},
	{"Going Postal", models.StateDownloading, "usenet", 612_000_000, 62 * time.Minute, ""},
	{"The Dispossessed", models.StateFailed, "torrent", 739_000_000, 3 * time.Hour, "tracker returned 404"},
	{longTitle, models.StateImportBlocked, "torrent", 498_000_000, 5 * time.Hour, "no matching book"},
}

type history struct {
	title string
	event string
	ago   time.Duration
	data  string
}

var historyRows = []history{
	{"Oathbringer", models.HistoryEventGrabbed, 26 * time.Hour, `{"indexer":"Mock Torznab"}`},
	{"Oathbringer", models.HistoryEventBookImported, 25 * time.Hour, `{}`},
	{"Pride and Prejudice", models.HistoryEventBookImported, 49 * time.Hour, `{}`},
	{"The Dispossessed", models.HistoryEventDownloadFailed, 3 * time.Hour, `{"message":"tracker returned 404"}`},
	{"Mort", models.HistoryEventImportFailed, 72 * time.Hour, `{"message":"no audio files found"}`},
	{"Wind and Truth", models.HistoryEventGrabbed, 29 * time.Minute, `{"indexer":"Mock Torznab"}`},
	{"Kindred", models.HistoryEventBookImported, 96 * time.Hour, `{}`},
}

// Seed writes the scenario into database and the files under opts.LibraryDir.
func Seed(ctx context.Context, database *sql.DB, opts Options) (*Manifest, error) {
	if opts.Scenario != ScenarioPopulated && opts.Scenario != ScenarioWithClients {
		return nil, fmt.Errorf("unknown scenario %q", opts.Scenario)
	}
	m := &Manifest{
		Scenario: opts.Scenario, Now: opts.Now,
		Admin:     Credentials{opts.AdminUser, opts.AdminPass},
		Requester: Credentials{"requester", opts.RequesterPW},
		Authors:   map[string]int64{}, Books: map[string]int64{}, Series: map[string]int64{}, Files: map[string][]string{},
	}
	if err := seedUsers(ctx, database, opts, m); err != nil {
		return nil, err
	}
	if err := seedCatalogue(ctx, database, opts, m); err != nil {
		return nil, err
	}
	if err := seedActivity(ctx, database, opts, m); err != nil {
		return nil, err
	}
	if opts.Scenario == ScenarioWithClients {
		if err := seedClients(ctx, database, opts); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func hash(opts Options, pw string) (string, error) {
	if opts.FastHash {
		return "test-only-placeholder", nil
	}
	return auth.HashPassword(pw)
}

func seedUsers(ctx context.Context, database *sql.DB, opts Options, m *Manifest) error {
	users := db.NewUserRepo(database)
	h, err := hash(opts, opts.AdminPass)
	if err != nil {
		return err
	}
	if _, err := users.CreateFirstAdmin(ctx, opts.AdminUser, h); err != nil {
		return fmt.Errorf("admin: %w", err)
	}
	h, err = hash(opts, opts.RequesterPW)
	if err != nil {
		return err
	}
	u, err := users.Create(ctx, m.Requester.Username, h)
	if err != nil {
		return fmt.Errorf("requester: %w", err)
	}
	if err := users.SetRoleUnguarded(ctx, u.ID, auth.RoleRequester); err != nil {
		return fmt.Errorf("requester role: %w", err)
	}
	// A pending request, so the admin Requests page and the requester's own
	// page both have a row.
	reqs := db.NewRequestRepo(database)
	return reqs.Create(ctx, &models.LibraryRequest{
		OwnerUserID: u.ID, Kind: models.RequestKindBook, ForeignID: "OL9000001W",
		MediaType: models.MediaTypeEbook, Title: "The Requested Book", AuthorName: "Requested Author",
		PayloadJSON: "{}",
	}, 0)
}

func safe(name string) string {
	return strings.NewReplacer(":", " -", "/", "-", "?", "", "!", "", `"`, "").Replace(name)
}

// writeFiles creates the real files behind a book that is on disk.
func writeFiles(opts Options, a author, b book) (ebook, audio string, err error) {
	dir := filepath.Join(opts.LibraryDir, safe(a.name), safe(b.title))
	if len(dir) > 240 {
		dir = filepath.Join(opts.LibraryDir, safe(a.name[:20]), safe(b.title[:60]))
	}
	if b.ebook {
		ebook = filepath.Join(dir, "book.epub")
		if err = os.MkdirAll(dir, 0o755); err != nil {
			return
		}
		if err = os.WriteFile(ebook, []byte("PK bindery ux fixture "+b.title), 0o644); err != nil {
			return
		}
	}
	if b.audio {
		audio = filepath.Join(dir, "audio")
		if err = os.MkdirAll(audio, 0o755); err != nil {
			return
		}
		for _, f := range []string{"01.mp3", "02.mp3"} {
			if err = os.WriteFile(filepath.Join(audio, f), []byte("ID3 bindery ux fixture"), 0o644); err != nil {
				return
			}
		}
	}
	return
}

func seedCatalogue(ctx context.Context, database *sql.DB, opts Options, m *Manifest) error {
	authors, books, seriesRepo := db.NewAuthorRepo(database), db.NewBookRepo(database), db.NewSeriesRepo(database)
	for _, da := range library {
		a := models.Author{
			ForeignID: da.olid, Name: da.name, SortName: da.sortName, Disambiguation: da.disambiguation,
			Monitored: !da.unmonitored, MonitorMode: "all", MonitorNewItems: "none", MetadataProvider: "openlibrary",
			AverageRating: 4.1, RatingsCount: 100,
		}
		if da.bio {
			a.Description = "A short biography written for the test library. It runs to two sentences so the page has something to wrap."
		}
		if da.photo {
			a.ImageURL = "https://placeholder.invalid/avatar?title=" + strings.ReplaceAll(da.name, " ", "+")
		}
		if err := authors.Create(ctx, &a); err != nil {
			return fmt.Errorf("author %s: %w", da.name, err)
		}
		m.Authors[da.name] = a.ID
		for _, bk := range da.books {
			release := time.Date(bk.year, time.June, 1, 12, 0, 0, 0, time.UTC)
			if bk.release != nil {
				release = opts.Now.AddDate(0, 0, *bk.release)
			}
			media := bk.media
			if media == "" {
				media = models.MediaTypeEbook
				if bk.audio && !bk.ebook {
					media = models.MediaTypeAudiobook
				}
			}
			status := models.BookStatusWanted
			switch bk.kind {
			case imported:
				status = models.BookStatusImported
			case skipped:
				status = models.BookStatusSkipped
			}
			ebookPath, audioPath, err := writeFiles(opts, da, bk)
			if err != nil {
				return fmt.Errorf("files for %s: %w", bk.title, err)
			}
			b := models.Book{
				ForeignID: bk.olid, AuthorID: a.ID, Title: bk.title, SortTitle: bk.title, ReleaseDate: &release,
				Description:   "A description for the test library.",
				ImageURL:      "https://placeholder.invalid/cover?title=" + strings.ReplaceAll(bk.title, " ", "+") + "&by=" + strings.ReplaceAll(da.name, " ", "+"),
				AverageRating: bk.rating, RatingsCount: bk.count, Monitored: !bk.unmonitored, Status: status,
				Language: "eng", MediaType: media, MetadataProvider: "openlibrary",
			}
			if err := books.Create(ctx, &b); err != nil {
				return fmt.Errorf("book %s: %w", bk.title, err)
			}
			m.Books[bk.title] = b.ID
			if ebookPath != "" {
				if err := books.AddBookFile(ctx, b.ID, "ebook", ebookPath); err != nil {
					return fmt.Errorf("ebook file %s: %w", bk.title, err)
				}
				m.Files[bk.title] = append(m.Files[bk.title], ebookPath)
			}
			if audioPath != "" {
				if err := books.AddBookFile(ctx, b.ID, "audiobook", audioPath); err != nil {
					return fmt.Errorf("audiobook file %s: %w", bk.title, err)
				}
				m.Files[bk.title] = append(m.Files[bk.title], audioPath)
			}
			if bk.kind == excluded {
				if err := books.SetExcluded(ctx, b.ID, true); err != nil {
					return fmt.Errorf("exclude %s: %w", bk.title, err)
				}
			}
			if bk.series != "" {
				s, ok := m.Series[bk.series]
				if !ok {
					sr := models.Series{ForeignID: "UXS-" + strings.ReplaceAll(bk.series, " ", "-"), Title: bk.series, Monitored: true}
					if err := seriesRepo.Create(ctx, &sr); err != nil {
						return fmt.Errorf("series %s: %w", bk.series, err)
					}
					s = sr.ID
					m.Series[bk.series] = s
				}
				if err := seriesRepo.LinkBook(ctx, s, b.ID, bk.pos, true); err != nil {
					return fmt.Errorf("link %s: %w", bk.title, err)
				}
			}
		}
	}
	return nil
}

func seedActivity(ctx context.Context, database *sql.DB, opts Options, m *Manifest) error {
	downloads, hist := db.NewDownloadRepo(database), db.NewHistoryRepo(database)
	for _, q := range queue {
		id, ok := m.Books[q.title]
		if !ok {
			return fmt.Errorf("queue: no book %q", q.title)
		}
		bookID := id
		d := models.Download{
			GUID: "ux-" + q.title, BookID: &bookID, Title: releaseName(q.title), Size: q.size,
			Status: q.state, Protocol: q.protocol, Quality: "epub", ErrorMessage: q.errMsg,
		}
		if err := downloads.Create(ctx, &d); err != nil {
			return fmt.Errorf("download %s: %w", q.title, err)
		}
		if err := downloads.SetGrabbedAt(ctx, d.ID, opts.Now.Add(-q.age)); err != nil {
			return fmt.Errorf("download %s: %w", q.title, err)
		}
	}
	for _, h := range historyRows {
		id, ok := m.Books[h.title]
		if !ok {
			return fmt.Errorf("history: no book %q", h.title)
		}
		bookID := id
		e := models.HistoryEvent{BookID: &bookID, EventType: h.event, SourceTitle: releaseName(h.title), Data: h.data, CreatedAt: opts.Now.Add(-h.ago)}
		if err := hist.Create(ctx, &e); err != nil {
			return fmt.Errorf("history %s: %w", h.title, err)
		}
	}
	return nil
}

func seedClients(ctx context.Context, database *sql.DB, opts Options) error {
	if opts.IndexerURL == "" || opts.QBitPort == 0 {
		return errors.New("with-clients needs -indexer-url and -qbit-port")
	}
	idx := models.Indexer{ //nolint:gosec // a fixture credential for a mock on loopback
		Name: "Mock Torznab", Type: "torznab", URL: opts.IndexerURL, APIKey: "ux-indexer-key",
		Categories: []int{7000, 7020, 3030}, Priority: 25, Enabled: true, SupportsSearch: true,
	}
	if err := db.NewIndexerRepo(database).Create(ctx, &idx); err != nil {
		return fmt.Errorf("indexer: %w", err)
	}
	c := models.DownloadClient{ //nolint:gosec // a fixture credential for a mock on loopback
		Name: "Mock qBittorrent", Type: "qbittorrent", Host: "127.0.0.1", Port: opts.QBitPort,
		Username: "ux", Password: "ux-password", Category: "bindery", Priority: 1,
		Enabled: true, EnabledForBooks: true, EnabledForAudiobooks: true,
	}
	if err := db.NewDownloadClientRepo(database).Create(ctx, &c); err != nil {
		return fmt.Errorf("download client: %w", err)
	}
	return nil
}

func releaseName(title string) string {
	name := []rune(title)
	for i, r := range name {
		if r == ' ' {
			name[i] = '.'
		}
	}
	return string(name) + ".RETAIL.EPUB-UX"
}

func run(args []string) error {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	var (
		scenario = fs.String("scenario", ScenarioPopulated, "populated or with-clients")
		dbPath   = fs.String("db", "", "database path (created)")
		library  = fs.String("library", "", "directory for the book files")
		manifest = fs.String("manifest", "", "where to write the manifest JSON")
		now      = fs.String("now", "", "the clock, RFC 3339 (default: the current time)")
		admin    = fs.String("admin-user", "admin", "")
		adminPW  = fs.String("admin-pass", "", "")
		reqPW    = fs.String("requester-pass", "", "")
		indexer  = fs.String("indexer-url", "", "Torznab mock URL (with-clients)")
		qbit     = fs.Int("qbit-port", 0, "qBittorrent mock port (with-clients)")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dbPath == "" || *library == "" || *adminPW == "" || *reqPW == "" {
		return errors.New("usage: seed -db PATH -library DIR -admin-pass PW -requester-pass PW [-scenario S] [-now T] [-manifest PATH]")
	}
	clock := time.Now().UTC()
	if *now != "" {
		var err error
		if clock, err = time.Parse(time.RFC3339, *now); err != nil {
			return fmt.Errorf("-now: %w", err)
		}
	}
	database, err := db.Open(*dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = database.Close() }()
	m, err := Seed(context.Background(), database, Options{
		Scenario: *scenario, Now: clock, LibraryDir: *library, AdminUser: *admin, AdminPass: *adminPW,
		RequesterPW: *reqPW, IndexerURL: *indexer, QBitPort: *qbit,
	})
	if err != nil {
		return err
	}
	if *manifest == "" {
		return nil
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(*manifest, out, 0o644)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
