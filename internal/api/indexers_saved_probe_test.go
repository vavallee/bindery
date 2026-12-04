package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/models"
)

// TestIndexerTestCoverageSavedIndexer drives the saved-indexer probe: id and
// existence checks, the outbound URL guard, a passing probe and a failing one
// reported inline with 200.
func TestIndexerTestCoverageSavedIndexer(t *testing.T) {
	defer httpsec.AllowLoopbackForTests()()
	var hits atomic.Int32
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(`<?xml version="1.0"?><caps><categories><category id="7020" name="Ebook"/></categories></caps>`))
	}))
	defer okSrv.Close()
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer badSrv.Close()

	h := indexerFixture(t)
	save := func(url string) string {
		idx := &models.Indexer{Name: "idx " + url, Type: "newznab", URL: url, APIKey: "k", Enabled: true}
		if err := h.indexers.Create(t.Context(), idx); err != nil {
			t.Fatal(err)
		}
		return strconv.FormatInt(idx.ID, 10)
	}
	probe := func(id string) (*httptest.ResponseRecorder, IndexerTestResponse) {
		rec := httptest.NewRecorder()
		h.Test(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/indexer/"+id+"/test", nil), "id", id))
		var out IndexerTestResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out
	}

	if rec, _ := probe("x"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d, want 400", rec.Code)
	}
	if rec, _ := probe("4242"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing indexer: %d, want 404", rec.Code)
	}

	blocked := save("ftp://indexer.invalid/api")
	if rec, _ := probe(blocked); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "scheme must be http or https") {
		t.Fatalf("blocked url: %d %s, want 400", rec.Code, rec.Body.String())
	}

	rec, out := probe(save(okSrv.URL))
	if rec.Code != http.StatusOK || !out.OK || out.Message != "ok" || out.Error != "" {
		t.Fatalf("good indexer: %d %+v", rec.Code, out)
	}
	if hits.Load() == 0 {
		t.Fatal("probe never reached the indexer")
	}

	rec, out = probe(save(badSrv.URL))
	if rec.Code != http.StatusOK || out.OK || out.Error == "" {
		t.Fatalf("failing indexer: %d %+v, want 200 with inline error", rec.Code, out)
	}
}
