package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
)

type probeHealthFixture struct {
	h        *IndexerHandler
	repo     *db.IndexerRepo
	searcher *indexer.Searcher
	id       int64
	url      string
	// searchErr is the <error> document the indexer answers searches with;
	// "" means it answers normally. Caps always works.
	searchErr atomic.Value
}

func newProbeHealthFixture(t *testing.T) *probeHealthFixture {
	t.Helper()
	t.Cleanup(httpsec.AllowLoopbackForTests())
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	f := &probeHealthFixture{repo: db.NewIndexerRepo(database)}
	f.searchErr.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Get("t") == "caps" {
			_, _ = w.Write([]byte(`<caps><categories><category id="7020" name="Ebook"/></categories></caps>`))
			return
		}
		if doc := f.searchErr.Load().(string); doc != "" {
			_, _ = w.Write([]byte(doc))
			return
		}
		_, _ = w.Write([]byte(`<rss><channel></channel></rss>`))
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL

	idx := &models.Indexer{Name: "X", Type: "newznab", URL: srv.URL, APIKey: "k", Categories: []int{7020}, Enabled: true}
	if err := f.repo.Create(context.Background(), idx); err != nil {
		t.Fatal(err)
	}
	f.id = idx.ID
	f.searcher = indexer.NewSearcher().WithHealth(f.repo)
	f.h = NewIndexerHandler(f.repo, db.NewBookRepo(database), db.NewAuthorRepo(database),
		db.NewMetadataProfileRepo(database), f.searcher, db.NewSettingsRepo(database), db.NewBlocklistRepo(database))
	return f
}

func (f *probeHealthFixture) stored(t *testing.T) models.Indexer {
	t.Helper()
	idx, err := f.repo.GetByID(context.Background(), f.id)
	if err != nil || idx == nil {
		t.Fatalf("get indexer: %v", err)
	}
	return *idx
}

// failSearch runs a real search the indexer refuses with doc, then lets it
// answer normally again.
func (f *probeHealthFixture) failSearch(t *testing.T, doc, query string) {
	t.Helper()
	f.searchErr.Store(doc)
	f.searcher.SearchQuery(context.Background(), []models.Indexer{f.stored(t)}, query)
	f.searchErr.Store("")
	if f.stored(t).LastError == nil {
		t.Fatal("search did not record a failure")
	}
}

func (f *probeHealthFixture) test(t *testing.T) {
	t.Helper()
	rec := httptest.NewRecorder()
	id := strconv.FormatInt(f.id, 10)
	f.h.Test(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/indexer/"+id+"/test", nil), "id", id))
	if rec.Code != http.StatusOK {
		t.Fatalf("test: %d: %s", rec.Code, rec.Body.String())
	}
}

const (
	probeGenericError = `<error code="900" description="Temporary failure"/>`
	probeRateLimit    = `<error code="500" description="Request limit reached"/>`
)

func TestIndexerTest_PassClearsStoredFailure(t *testing.T) {
	f := newProbeHealthFixture(t)
	f.failSearch(t, probeGenericError, "one")
	f.test(t)

	got := f.stored(t)
	if got.LastError != nil || got.LastErrorCode != nil || got.LastFailureAt != nil {
		t.Fatalf("passing test left the failure: %v %v %v", got.LastError, got.LastErrorCode, got.LastFailureAt)
	}
	if got.LastSuccessAt == nil {
		t.Error("lastSuccessAt not stamped")
	}

	// The in memory snapshot follows the row, so the same failure inside the
	// refresh interval is written again.
	f.failSearch(t, probeGenericError, "two")
}

func TestIndexerTest_PassKeepsCooldown(t *testing.T) {
	f := newProbeHealthFixture(t)
	f.failSearch(t, probeRateLimit, "one")
	f.test(t)

	if got := f.stored(t); got.LastError != nil {
		t.Errorf("stored failure not cleared: %s", *got.LastError)
	}
	if _, _, held := f.searcher.Cooldown(f.stored(t)); !held {
		t.Error("a passing test must not lift the rate limit cooldown")
	}
}

func TestIndexerTest_SearchStillFailingKeepsStoredFailure(t *testing.T) {
	f := newProbeHealthFixture(t)
	f.failSearch(t, probeRateLimit, "one")
	// Caps answers, the search is still refused.
	f.searchErr.Store(probeRateLimit)
	f.test(t)

	if f.stored(t).LastError == nil {
		t.Error("cleared although the probe's search was refused")
	}
}

func TestIndexerTestConfig_KeepsSavedIndexerFailure(t *testing.T) {
	f := newProbeHealthFixture(t)
	f.failSearch(t, probeGenericError, "one")

	rec := httptest.NewRecorder()
	body := `{"name":"X","type":"newznab","url":"` + f.url + `","apiKey":"edited"}`
	f.h.TestConfig(rec, httptest.NewRequest(http.MethodPost, "/indexer/test", bytes.NewBufferString(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("test config: %d: %s", rec.Code, rec.Body.String())
	}
	if f.stored(t).LastError == nil {
		t.Error("a test of unsaved values cleared the saved indexer's failure")
	}
}
