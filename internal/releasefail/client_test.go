package releasefail

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

type clientFixture struct {
	t         *testing.T
	database  *sql.DB
	history   *db.HistoryRepo
	downloads *db.DownloadRepo
	now       time.Time
	dl        *models.Download
}

// newClientFixture has a release with two counted failures, the first 30 hours
// ago, and a client that completed another ebook an hour ago.
func newClientFixture(t *testing.T) *clientFixture {
	t.Helper()
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	f := &clientFixture{t: t, database: database, history: db.NewHistoryRepo(database), downloads: db.NewDownloadRepo(database), now: time.Now().UTC()}

	author := &models.Author{Name: "A", ForeignID: "a", SortName: "A"}
	if err := db.NewAuthorRepo(database).Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{AuthorID: author.ID, Title: "B", ForeignID: "b", Status: "wanted", MediaType: models.MediaTypeEbook}
	if err := db.NewBookRepo(database).Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	client := &models.DownloadClient{Name: "sab", Type: "sabnzbd", Host: "h", Port: 1, Enabled: true}
	if err := db.NewDownloadClientRepo(database).Create(ctx, client); err != nil {
		t.Fatal(err)
	}
	other := &models.Download{GUID: "other", Title: "O", Status: models.StateDownloading, Protocol: "usenet", DownloadClientID: &client.ID}
	if err := f.downloads.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`UPDATE downloads SET media_type = 'ebook', completed_at = ?`, f.now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.dl = &models.Download{GUID: "g", Title: "T", BookID: &book.ID, DownloadClientID: &client.ID, MediaType: models.MediaTypeEbook}
	f.add(30*time.Hour, `{"guid":"g","class":"clientProcess","clientId":"1"}`)
	f.add(15*time.Hour, `{"guid":"g","class":"clientProcess","clientId":"1"}`)
	return f
}

func (f *clientFixture) add(ago time.Duration, data string) {
	f.t.Helper()
	e := &models.HistoryEvent{BookID: f.dl.BookID, EventType: models.HistoryEventDownloadFailed, SourceTitle: "T", Data: data}
	if err := f.history.Create(context.Background(), e); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.database.Exec(`UPDATE history SET created_at = ? WHERE id = ?`, f.now.Add(-ago), e.ID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *clientFixture) assess(class Class) Verdict {
	return AssessClient(context.Background(), f.history, f.downloads, f.dl, class, f.now)
}

func TestAssessClient(t *testing.T) {
	blocked := `{"guid":"old","autoBlocked":"usenet","mediaType":"ebook"}`
	cases := []struct {
		name  string
		setup func(*clientFixture)
		class Class
		want  Class
		block bool
	}{
		{"third failure blocks", func(*clientFixture) {}, ClassClientProcess, ClassClientProcess, true},
		{"other classes pass through", func(*clientFixture) {}, ClassClientError, ClassClientError, false},
		{"no client", func(f *clientFixture) { f.dl.DownloadClientID = nil }, ClassClientProcess, ClassClientWide, false},
		{"no book", func(f *clientFixture) { f.dl.BookID = nil }, ClassClientProcess, ClassClientProcess, false},
		{"other media type", func(f *clientFixture) { f.dl.MediaType = models.MediaTypeAudiobook }, ClassClientProcess, ClassClientWide, false},
		{"another release failing", func(f *clientFixture) {
			f.add(time.Hour, `{"guid":"x","class":"clientError","clientId":"1"}`)
		}, ClassClientProcess, ClassClientWide, false},
		{"already blocked for the book", func(f *clientFixture) { f.add(48*time.Hour, blocked) }, ClassClientProcess, ClassClientProcess, false},
		{"imported since the block", func(f *clientFixture) {
			f.add(48*time.Hour, blocked)
			if _, err := f.database.Exec(`UPDATE downloads SET book_id = ?, imported_at = ?`, *f.dl.BookID, f.now.Add(-time.Hour)); err != nil {
				f.t.Fatal(err)
			}
		}, ClassClientProcess, ClassClientProcess, true},
		{"database gone", func(f *clientFixture) { f.database.Close() }, ClassClientProcess, ClassClientWide, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newClientFixture(t)
			tc.setup(f)
			if got := f.assess(tc.class); got.Class != tc.want || got.Block != tc.block {
				t.Fatalf("verdict = %+v, want class %q block %v", got, tc.want, tc.block)
			}
		})
	}
}

// A cap that cannot be read counts as spent.
func TestClientBlockSpent_LookupError(t *testing.T) {
	f := newClientFixture(t)
	f.database.Close()
	if !clientBlockSpent(context.Background(), f.history, f.downloads, 1, "ebook") {
		t.Fatal("a lookup error must not allow a block")
	}
}
