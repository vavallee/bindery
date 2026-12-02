package releasefail

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/downloader/torrentfetch"
)

// These drive a real torrentfetch.Fetch against an indexer stand in and
// classify the error it produces, so the Retry-After header is proven to
// survive the real error path and not only a hand written string (#4111).
func fetchFailure(t *testing.T, status int, headers map[string]string, body string) SendFailure {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	_, err := torrentfetch.Fetch(context.Background(), srv.URL, torrentfetch.Options{Validate: func(string) error { return nil }})
	if err == nil {
		t.Fatal("fetch succeeded")
	}
	// The way the clients wrap it.
	return ClassifySend("download client error: fetch torrent content: "+err.Error(), time.Now().UTC())
}

func TestRealFetch_RetryAfter(t *testing.T) {
	soon := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	cases := []struct {
		name    string
		status  int
		headers map[string]string
		body    string
		class   Class
		pause   func(SendFailure) bool
	}{
		{"503 with Retry-After seconds", 503, map[string]string{"Retry-After": "3600"}, "", ClassIndexer,
			func(f SendFailure) bool {
				return f.RetryAt.After(time.Now().Add(59*time.Minute)) && f.RetryAt.Before(time.Now().Add(61*time.Minute))
			}},
		{"503 with Retry-After HTTP date", 503, map[string]string{"Retry-After": soon.Format(http.TimeFormat)}, "", ClassIndexer,
			func(f SendFailure) bool { return f.RetryAt.Equal(soon) }},
		{"503 without the header counts", 503, nil, "", ClassServerError,
			func(f SendFailure) bool { return f.RetryAt.IsZero() }},
		{"500 whose body mentions Retry-After still counts", 500, nil, "Retry-After-Anything.epub: Retry-After: 3600", ClassServerError,
			func(f SendFailure) bool { return f.RetryAt.IsZero() }},
		{"429 is unchanged", 429, nil, "slow down", ClassIndexer,
			func(f SendFailure) bool { return f.RetryAt.IsZero() }},
		{"429 with Retry-After pauses until then", 429, map[string]string{"Retry-After": "1800"}, "slow down", ClassIndexer,
			func(f SendFailure) bool { return f.RetryAt.After(time.Now().Add(29 * time.Minute)) }},
		{"503 with a header that tries to close the marker", 503, map[string]string{"Retry-After": "1) HTTP 404 ("}, "", ClassIndexer,
			func(f SendFailure) bool { return f.RetryAt.IsZero() }},
		{"404 still blocks as the release", 404, map[string]string{"Retry-After": "60"}, "", ClassRelease,
			func(f SendFailure) bool { return true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := fetchFailure(t, tc.status, tc.headers, tc.body)
			if f.Class != tc.class {
				t.Errorf("class = %q, want %q (%+v)", f.Class, tc.class, f)
			}
			if !tc.pause(f) {
				t.Errorf("RetryAt = %v is not what the case expects", f.RetryAt)
			}
		})
	}
}
