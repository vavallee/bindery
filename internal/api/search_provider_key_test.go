package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/metadata/hardcover"
	"github.com/vavallee/bindery/internal/metadata/providererr"
)

// A refused key reaches the response as the token_rejected category only: the
// provider's words and the request URL stay out of it.
func TestSearchBooks_OutcomeRejectedKeyIsACategoryOnly(t *testing.T) {
	err := fmt.Errorf("GET https://example.invalid/volumes?key=secret-key: API key not valid: %w", providererr.ErrKeyRejected)
	h := NewSearchHandler(metadata.NewAggregator(
		&stubMetaProvider{name: "openlibrary"},
		&searchErrProvider{&stubMetaProvider{name: "googlebooks"}, err},
	), nil, nil)
	rec := httptest.NewRecorder()
	h.SearchBooks(rec, httptest.NewRequest(http.MethodGet, "/api/v1/search/book?term=zxqv&withOutcome=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"failedReasons":{"googlebooks":"token_rejected"}`) {
		t.Errorf("body = %s, want googlebooks token_rejected", body)
	}
	for _, leak := range []string{"secret-key", "API key not valid", "example.invalid"} {
		if strings.Contains(body, leak) {
			t.Errorf("body leaks %q: %s", leak, body)
		}
	}
}

// The real Hardcover client with no token is reported as skipped, which is
// what the dialog's "no API token is set" line hangs off.
func TestSearchBooks_OutcomeHardcoverWithoutTokenIsSkipped(t *testing.T) {
	h := NewSearchHandler(metadata.NewAggregator(&stubMetaProvider{name: "openlibrary"}, hardcover.New()), nil, nil)
	rec := httptest.NewRecorder()
	h.SearchBooks(rec, httptest.NewRequest(http.MethodGet, "/api/v1/search/book?term=zxqv&withOutcome=1", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `"skipped":["hardcover"]`) || !strings.Contains(body, `"failed":[]`) {
		t.Errorf("body = %s, want hardcover skipped and nothing failed", body)
	}
}
