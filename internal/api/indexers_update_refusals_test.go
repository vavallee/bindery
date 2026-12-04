package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// TestIndexerUpdateCoverageRefusals covers the refusals on indexer update; a
// refused update must not change the stored row or its key.
func TestIndexerUpdateCoverageRefusals(t *testing.T) {
	h := indexerFixture(t)
	idx := &models.Indexer{Name: "Keep", Type: "newznab", URL: "http://10.0.0.9/api", APIKey: "secret-key", Enabled: true}
	if err := h.indexers.Create(t.Context(), idx); err != nil {
		t.Fatal(err)
	}
	idStr := strconv.FormatInt(idx.ID, 10)
	for _, c := range []struct {
		name, id, body string
		want           int
		wantErr        string
	}{
		{"bad id", "x", `{}`, http.StatusBadRequest, ""},
		{"missing", "9999", `{}`, http.StatusNotFound, "indexer not found"},
		{"bad body", idStr, `{"name":`, http.StatusBadRequest, "invalid request body"},
		{"key and clear", idStr, `{"apiKey":"k2","clearApiKey":true}`, http.StatusBadRequest, "apiKey and clearApiKey cannot both be set"},
		{"bad url", idStr, `{"url":"gopher://10.0.0.9/"}`, http.StatusBadRequest, "scheme must be http or https"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.Update(rec, withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/indexer/"+c.id, bytes.NewBufferString(c.body)), "id", c.id))
			if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.wantErr) {
				t.Fatalf("%d %s, want %d %q", rec.Code, rec.Body.String(), c.want, c.wantErr)
			}
			got, _ := h.indexers.GetByID(t.Context(), idx.ID)
			if got.Name != "Keep" || got.APIKey != "secret-key" || got.URL != "http://10.0.0.9/api" {
				t.Fatalf("a refused update changed the indexer: %+v", got)
			}
		})
	}
}
