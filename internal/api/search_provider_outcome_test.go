package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// searchErrProvider is a stub whose book search always fails with err.
type searchErrProvider struct {
	*stubMetaProvider
	err error
}

func (p *searchErrProvider) SearchBooks(context.Context, string) ([]models.Book, error) {
	return nil, p.err
}

func searchBooksReq(h *SearchHandler, query string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.SearchBooks(rec, httptest.NewRequest(http.MethodGet, "/api/v1/search/book?"+query, nil))
	return rec
}

// Without withOutcome the response stays a bare array (#4212).
func TestSearchBooks_DefaultShapeIsArray(t *testing.T) {
	h := NewSearchHandler(metadata.NewAggregator(&stubProvider{}), nil, nil)
	rec := searchBooksReq(h, "term=howl")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &arr); err != nil {
		t.Fatalf("want a JSON array, got %q: %v", rec.Body.String(), err)
	}
}

// withOutcome=1 returns {results, providers}: who answered, who failed and
// why (as a category, never the error text), and who was skipped for lack of
// credentials (#4212).
func TestSearchBooks_WithOutcomeReportsSkippedAndFailed(t *testing.T) {
	h := NewSearchHandler(metadata.NewAggregator(
		&stubProvider{books: []models.Book{{ForeignID: "OL1W", Title: "Howl"}}},
		&searchErrProvider{&stubMetaProvider{name: "hardcover"}, metadata.ErrProviderNotConfigured},
		&searchErrProvider{&stubMetaProvider{name: "dnb"}, errors.New("boom https://secret.example/?token=x")},
		&searchErrProvider{&stubMetaProvider{name: "nb"}, fmt.Errorf("nb search: %w", context.DeadlineExceeded)},
		&searchErrProvider{&stubMetaProvider{name: "bnf"}, fmt.Errorf("bnf search: %w", metadata.ErrRateLimited)},
	), nil, nil)

	rec := searchBooksReq(h, "term=howl&withOutcome=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var env struct {
		Results   []json.RawMessage `json:"results"`
		Providers struct {
			Answered      []string          `json:"answered"`
			Failed        []string          `json:"failed"`
			FailedReasons map[string]string `json:"failedReasons"`
			Skipped       []string          `json:"skipped"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Results) != 1 {
		t.Errorf("results = %d, want 1", len(env.Results))
	}
	if !reflect.DeepEqual(env.Providers.Answered, []string{"stub"}) {
		t.Errorf("answered = %v, want [stub]", env.Providers.Answered)
	}
	if !reflect.DeepEqual(env.Providers.Skipped, []string{"hardcover"}) {
		t.Errorf("skipped = %v, want [hardcover]", env.Providers.Skipped)
	}
	if !reflect.DeepEqual(env.Providers.Failed, []string{"dnb", "nb", "bnf"}) {
		t.Errorf("failed = %v, want [dnb nb bnf]", env.Providers.Failed)
	}
	wantReasons := map[string]string{"dnb": "error", "nb": "timeout", "bnf": "rate_limited"}
	if !reflect.DeepEqual(env.Providers.FailedReasons, wantReasons) {
		t.Errorf("failedReasons = %v, want %v", env.Providers.FailedReasons, wantReasons)
	}
	if body := rec.Body.String(); strings.Contains(body, "secret.example") || strings.Contains(body, "boom") {
		t.Errorf("response leaks provider error text: %s", body)
	}
}

// Every list is present and an array when nothing failed or was skipped, so
// the web UI can read them without null checks.
func TestSearchBooks_WithOutcomeEmptyListsAreArrays(t *testing.T) {
	h := NewSearchHandler(metadata.NewAggregator(&stubProvider{}), nil, nil)
	rec := searchBooksReq(h, "term=howl&withOutcome=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	for _, want := range []string{`"results":[]`, `"answered":["stub"]`, `"failed":[]`, `"failedReasons":{}`, `"skipped":[]`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body %s lacks %s", rec.Body.String(), want)
		}
	}
}
