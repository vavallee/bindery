package metadata

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"testing"
	"time"
)

// A provider without credentials is reported as Skipped: neither failed nor
// answered (#4212).
func TestSearchBooksWithOutcome_RecordsSkippedProvider(t *testing.T) {
	a := NewAggregator(&mockProvider{name: "openlibrary"}, &mockProvider{name: "hardcover", searchBookErr: ErrProviderNotConfigured})
	books, outcome, err := a.SearchBooksWithOutcome(context.Background(), "howl")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 0 {
		t.Errorf("books = %v, want none", books)
	}
	if !reflect.DeepEqual(outcome.Skipped, []string{"hardcover"}) {
		t.Errorf("Skipped = %v, want [hardcover]", outcome.Skipped)
	}
	if len(outcome.FailedProviders) != 0 || outcome.FailureReasons != nil {
		t.Errorf("FailedProviders = %v, FailureReasons = %v, want none", outcome.FailedProviders, outcome.FailureReasons)
	}
	if !reflect.DeepEqual(outcome.Answered, []string{"openlibrary"}) {
		t.Errorf("Answered = %v, want [openlibrary]", outcome.Answered)
	}
}

// The author fan-out shares the report, so it records skipped providers and
// failure reasons the same way.
func TestSearchAuthorsWithOutcome_RecordsSkippedAndReason(t *testing.T) {
	a := NewAggregator(
		&mockProvider{name: "openlibrary"},
		&mockProvider{name: "hardcover", searchAuthErr: ErrProviderNotConfigured},
		&mockProvider{name: "dnb", searchAuthErr: fmt.Errorf("dnb: %w", context.DeadlineExceeded)},
	)
	_, outcome, err := a.SearchAuthorsWithOutcome(context.Background(), "weir")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(outcome.Skipped, []string{"hardcover"}) {
		t.Errorf("Skipped = %v, want [hardcover]", outcome.Skipped)
	}
	if !reflect.DeepEqual(outcome.FailureReasons, map[string]string{"dnb": FailureTimeout}) {
		t.Errorf("FailureReasons = %v, want dnb timeout", outcome.FailureReasons)
	}
}

// opaqueTimeoutErr times out but says so only through net.Error, so a match
// on the error text would miss it.
type opaqueTimeoutErr struct{}

func (opaqueTimeoutErr) Error() string   { return "x" }
func (opaqueTimeoutErr) Timeout() bool   { return true }
func (opaqueTimeoutErr) Temporary() bool { return false }

// errorWithText wraps cause behind text of its own, so only the error chain
// links the two.
type errorWithText struct {
	text  string
	cause error
}

func (e *errorWithText) Error() string { return e.text }
func (e *errorWithText) Unwrap() error { return e.cause }

type timeoutNetErr struct{}

func (timeoutNetErr) Error() string   { return "i/o timeout" }
func (timeoutNetErr) Timeout() bool   { return true }
func (timeoutNetErr) Temporary() bool { return true }

func TestFailureReason(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"deadline", fmt.Errorf("search: %w", context.DeadlineExceeded), FailureTimeout},
		{"client timeout", &url.Error{Op: "Get", URL: "https://x.example/?token=t", Err: timeoutNetErr{}}, FailureTimeout},
		{"rate limited", fmt.Errorf("search: %w", ErrRateLimited), FailureRateLimited},
		{"daily quota", fmt.Errorf("search: %w", &DailyQuotaError{ResetAt: time.Now()}), FailureRateLimited},
		{"token rejected", fmt.Errorf("search: %w", &TokenRejectedError{Provider: "Hardcover", Cause: errors.New("401")}), FailureTokenRejected},
		{"other", errors.New("boom"), FailureError},
		// None of these texts say deadline, timeout or rate limited, so each
		// one passes only through errors.Is or errors.As.
		{"opaque net timeout", &errorWithText{"x", opaqueTimeoutErr{}}, FailureTimeout},
		{"opaque deadline", &errorWithText{"x", context.DeadlineExceeded}, FailureTimeout},
		{"opaque rate limit", &errorWithText{"x", ErrRateLimited}, FailureRateLimited},
		{"opaque daily quota", &errorWithText{"x", &DailyQuotaError{}}, FailureRateLimited},
		{"opaque token rejected", &errorWithText{"x", &TokenRejectedError{}}, FailureTokenRejected},
		// And the words alone, with no matching error in the chain, decide
		// nothing.
		{"words only", errors.New("deadline exceeded: timeout, rate limited, token rejected"), FailureError},
	}
	for _, tc := range cases {
		if got := FailureReason(tc.err); got != tc.want {
			t.Errorf("%s: FailureReason = %q, want %q", tc.name, got, tc.want)
		}
	}
}
