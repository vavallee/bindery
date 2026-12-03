package googlebooks

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/metadata/providererr"
)

func answeringClient(key string, status int, body string) *Client {
	return &Client{apiKey: key, http: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
}

// A bad key and an outage used to look the same to a search: both "error".
func TestSearchBooks_ClassifiesARejectedKey(t *testing.T) {
	long := strings.Repeat("Books API has not been used in project 123 before or it is disabled. ", 12)
	for _, tc := range []struct {
		name   string
		key    string
		status int
		body   string
		reason string
	}{
		{"invalid key", "secret-key", 400, `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","errors":[{"reason":"badRequest"}]}}`, metadata.FailureTokenRejected},
		{"expired key", "secret-key", 400, `{"error":{"code":400,"message":"API key expired. Please renew the API key."}}`, metadata.FailureTokenRejected},
		{"restricted key", "secret-key", 403, `{"error":{"code":403,"message":"Requests to this API are blocked.","details":[{"reason":"API_KEY_SERVICE_BLOCKED"}]}}`, metadata.FailureTokenRejected},
		{"API not enabled, reason past the stored message", "secret-key", 403, `{"error":{"code":403,"message":"` + long + `","errors":[{"reason":"accessNotConfigured"}]}}`, metadata.FailureTokenRejected},
		{"bad query", "secret-key", 400, `{"error":{"code":400,"message":"Invalid value for q","errors":[{"reason":"invalid"}]}}`, metadata.FailureError},
		{"forbidden for another reason", "secret-key", 403, `{"error":{"code":403,"message":"Cannot determine user location","errors":[{"reason":"unknownLocation"}]}}`, metadata.FailureError},
		{"no key sent", "", 403, `{"error":{"code":403,"errors":[{"reason":"accessNotConfigured"}]}}`, metadata.FailureError},
		{"server error", "secret-key", 500, `API key not valid`, metadata.FailureError},
		{"daily quota stays a rate limit", "secret-key", 403, `{"error":{"errors":[{"reason":"dailyLimitExceeded"}]}}`, metadata.FailureRateLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := answeringClient(tc.key, tc.status, tc.body).SearchBooks(context.Background(), "dune")
			if err == nil {
				t.Fatal("err = nil, want a failure")
			}
			if got := metadata.FailureReason(err); got != tc.reason {
				t.Errorf("FailureReason(%v) = %q, want %q", err, got, tc.reason)
			}
			if got, want := errors.Is(err, providererr.ErrKeyRejected), tc.reason == metadata.FailureTokenRejected; got != want {
				t.Errorf("errors.Is(ErrKeyRejected) = %v, want %v", got, want)
			}
			if strings.Contains(err.Error(), "secret-key") {
				t.Errorf("error carries the key: %v", err)
			}
		})
	}
}
