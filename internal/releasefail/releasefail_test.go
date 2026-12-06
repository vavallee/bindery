package releasefail

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func TestClassifySend(t *testing.T) {
	tests := []struct {
		name  string
		msg   string
		class Class
	}{
		{"429", "download client error: fetch torrent content: fetch torrent: indexer returned HTTP 429: slow down", ClassIndexer},
		{"500", "fetch torrent content: fetch torrent: indexer returned HTTP 500: Download failed", ClassServerError},
		{"503", "fetch torrent content: fetch torrent: indexer returned HTTP 503", ClassServerError},
		{"503 with a ban notice", "fetch torrent: indexer returned HTTP 503: Indexer is disabled till 11/21/2026 02:16:12 due to recent failures.", ClassIndexer},
		{"disabled till", "fetch torrent content: fetch torrent: indexer returned HTTP 429: Indexer is disabled till 11/21/2026 02:16:12 due to recent failures.", ClassIndexer},
		{"502", "fetch torrent: indexer returned HTTP 502", ClassServerError},
		{"504", "fetch torrent: indexer returned HTTP 504", ClassServerError},
		{"522 origin timeout", "fetch torrent: indexer returned HTTP 522", ClassServerError},
		{"527", "fetch torrent: indexer returned HTTP 527", ClassServerError},
		{"501 is not the release", "fetch torrent: indexer returned HTTP 501", ClassIndexer},
		{"505 is not the release", "fetch torrent: indexer returned HTTP 505", ClassIndexer},
		{"511 is not the release", "fetch torrent: indexer returned HTTP 511", ClassIndexer},
		{"528 is not an origin failure", "fetch torrent: indexer returned HTTP 528", ClassIndexer},
		{"503 with Retry-After seconds", "fetch torrent: indexer returned HTTP 503 (Retry-After: 3600): ", ClassIndexer},
		{"503 with Retry-After date", "fetch torrent: indexer returned HTTP 503 (Retry-After: Wed, 21 Oct 2037 07:28:00 GMT): ", ClassIndexer},
		{"503 with a past Retry-After date", "fetch torrent: indexer returned HTTP 503 (Retry-After: Wed, 21 Oct 2015 07:28:00 GMT): ", ClassIndexer},
		{"500 with Retry-After 0", "fetch torrent: indexer returned HTTP 500 (Retry-After: 0): ", ClassIndexer},
		{"404", "fetch torrent content: fetch torrent: indexer returned HTTP 404: not found", ClassRelease},
		{"410", "fetch torrent content: fetch torrent: indexer returned HTTP 410", ClassRelease},
		{"401 is a credential, not the release", "fetch torrent: indexer returned HTTP 401", ClassLocal},
		{"qBittorrent own 500", "add torrent HTTP 500: boom", ClassLocal},
		{"qBittorrent own 429", "add torrent HTTP 429: boom", ClassLocal},
		{"unreachable", "add torrent: dial tcp 10.0.0.5:8080: connect: connection refused", ClassLocal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifySend(tt.msg, now).Class; got != tt.class {
				t.Errorf("class = %q, want %q", got, tt.class)
			}
		})
	}
}

// The detail is built from the class and the status, never from the error,
// which can carry an API key or the client's address.
func TestClassifySend_DetailHoldsNothingFromTheError(t *testing.T) {
	msg := "fetch torrent: indexer returned HTTP 429: https://idx.example/dl?apikey=SECRET123 at 10.0.0.5:8080"
	d := ClassifySend(msg, now).Detail
	if d != "indexer HTTP 429" {
		t.Errorf("detail = %q", d)
	}
	d = ClassifySend(strings.Replace(msg, "429", "502", 1), now).Detail
	if d != "indexer HTTP 502 fetching the release" {
		t.Errorf("detail = %q", d)
	}
}

func TestIndexerBackoffUntil(t *testing.T) {
	future := now.Add(3 * time.Hour)
	disabled := fmt.Sprintf("indexer returned HTTP 429: Indexer is disabled till %s due to recent failures", future.Format("1/2/2006 15:04:05"))
	if got := IndexerBackoffUntil(ClassifySend(disabled, now), now); !got.Equal(future) {
		t.Errorf("disabled till: backoff until %v, want the indexer's own %v", got, future)
	}

	past := fmt.Sprintf("indexer returned HTTP 429: disabled till %s", now.Add(-time.Hour).Format("1/2/2006 15:04:05"))
	if got := IndexerBackoffUntil(ClassifySend(past, now), now); !got.Equal(now.Add(DefaultIndexerBackoff)) {
		t.Errorf("a ban already over: backoff until %v, want the default", got)
	}

	if got := IndexerBackoffUntil(ClassifySend("indexer returned HTTP 500", now), now); !got.Equal(now.Add(DefaultIndexerBackoff)) {
		t.Errorf("a bare 500: backoff until %v, want the default", got)
	}
	if got := IndexerBackoffUntil(ClassifySend("indexer returned HTTP 503 (Retry-After: 600): ", now), now); !got.Equal(now.Add(10 * time.Minute)) {
		t.Errorf("a 503 with Retry-After: backoff until %v, want +10m", got)
	}

	far := fmt.Sprintf("indexer returned HTTP 429: disabled till %s", now.Add(400*time.Hour).Format("1/2/2006 15:04:05"))
	if got := IndexerBackoffUntil(ClassifySend(far, now), now); !got.Equal(now.Add(MaxIndexerBackoff)) {
		t.Errorf("an absurd ban: backoff until %v, want the cap", got)
	}

	ra := "indexer returned HTTP 429 (Retry-After: 1800): "
	if got := IndexerBackoffUntil(ClassifySend(ra, now), now); !got.Equal(now.Add(30 * time.Minute)) {
		t.Errorf("Retry-After: backoff until %v, want +30m", got)
	}

	if got := IndexerBackoffUntil(ClassifySend("add torrent: connection refused", now), now); !got.IsZero() {
		t.Errorf("a local failure backs no indexer off, got %v", got)
	}
	if got := IndexerBackoffUntil(ClassifySend("indexer returned HTTP 404", now), now); !got.IsZero() {
		t.Errorf("a dead link is the release's, not the indexer's: got %v", got)
	}
}

func TestParseRetryAtGarbage(t *testing.T) {
	for _, msg := range []string{
		"indexer returned HTTP 429: disabled till 99/99/2026 99:99:99",
		"indexer returned HTTP 429: disabled till",
		"indexer returned HTTP 429 (Retry-After: soon): x",
		"indexer returned HTTP 429 (Retry-After: 0): x",
		"indexer returned HTTP 429 (Retry-After: -5): x",
		"indexer returned HTTP 429: Retry-After: 3600 in the body",
	} {
		if got := ClassifySend(msg, now).RetryAt; !got.IsZero() {
			t.Errorf("%q parsed to %v, want none", msg, got)
		}
	}
}

// A 5xx with a Retry-After pauses the indexer until then (seconds or HTTP
// date form) and never counts.
func TestClassifySend_ServerErrorRetryAfter(t *testing.T) {
	f := ClassifySend("fetch torrent: indexer returned HTTP 503 (Retry-After: 3600): ", now)
	if f.Class.Counts() || !f.RetryAt.Equal(now.Add(time.Hour)) {
		t.Errorf("seconds form = %+v, want an uncounted pause of an hour", f)
	}
	f = ClassifySend("fetch torrent: indexer returned HTTP 503 (Retry-After: Wed, 21 Oct 2037 07:28:00 GMT): ", now)
	want := time.Date(2037, 10, 21, 7, 28, 0, 0, time.UTC)
	if f.Class.Counts() || !f.RetryAt.Equal(want) {
		t.Errorf("date form = %+v, want an uncounted pause until %v", f, want)
	}
	if until := IndexerBackoffUntil(f, now); until.IsZero() {
		t.Error("a 5xx with Retry-After did not pause the indexer")
	}
	if g := ClassifySend("fetch torrent: indexer returned HTTP 503", now); !g.Class.Counts() {
		t.Errorf("a bare 503 = %+v, want it to count", g)
	}
}

// Retry-After text in the body, after the prefix, is never read: a tracker
// echoing a release title like "Retry-After-Anything.epub" must not exempt a
// genuinely bad release, and a body cannot fake a pause.
func TestClassifySend_RetryAfterInTheBodyIsIgnored(t *testing.T) {
	for _, msg := range []string{
		"fetch torrent: indexer returned HTTP 500: Retry-After-Anything.epub not found",
		"fetch torrent: indexer returned HTTP 503: Retry-After: 3600",
		"fetch torrent: indexer returned HTTP 500: indexer returned HTTP 503 (Retry-After: 3600): x",
	} {
		f := ClassifySend(msg, now)
		if f.Class != ClassServerError || !f.RetryAt.IsZero() {
			t.Errorf("%q = %+v, want a counted server error with no pause time", msg, f)
		}
	}
}
