package metadata

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// delayedSearchProvider answers a search after delay, or gives up when its
// context ends, and reports how long it was left running.
type delayedSearchProvider struct {
	mockProvider
	delay time.Duration
	ran   chan time.Duration
}

func newDelayedSearchProvider(name string, delay time.Duration) *delayedSearchProvider {
	return &delayedSearchProvider{mockProvider: mockProvider{name: name}, delay: delay, ran: make(chan time.Duration, 1)}
}

func (p *delayedSearchProvider) wait(ctx context.Context) error {
	start := time.Now()
	defer func() { p.ran <- time.Since(start) }()
	select {
	case <-time.After(p.delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *delayedSearchProvider) SearchBooks(ctx context.Context, _ string) ([]models.Book, error) {
	if err := p.wait(ctx); err != nil {
		return nil, err
	}
	return []models.Book{{Title: "Candide", ForeignID: p.name + ":1"}}, nil
}

func (p *delayedSearchProvider) SearchAuthors(ctx context.Context, _ string) ([]models.Author, error) {
	if err := p.wait(ctx); err != nil {
		return nil, err
	}
	return []models.Author{{Name: "Voltaire", ForeignID: p.name + ":author:1"}}, nil
}

func shortenSearchDeadlines(t *testing.T, fallback, primary time.Duration) {
	t.Helper()
	prevFallback, prevPrimary := searchProviderTimeout, primarySearchTimeout
	searchProviderTimeout, primarySearchTimeout = fallback, primary
	t.Cleanup(func() { searchProviderTimeout, primarySearchTimeout = prevFallback, prevPrimary })
}

func TestSearchDeadlineDefaults(t *testing.T) {
	if got := searchDeadline(true); got != 20*time.Second {
		t.Errorf("primary deadline = %v, want 20s", got)
	}
	if got := searchDeadline(false); got != 8*time.Second {
		t.Errorf("fallback deadline = %v, want 8s", got)
	}
}

// A primary slower than the fallback budget keeps its results, while a
// fallback that hangs is still cut at that budget (#4441).
func TestMergedSearchGivesOnlyThePrimaryLonger(t *testing.T) {
	const fallback, slow = 50 * time.Millisecond, 500 * time.Millisecond
	searches := map[string]func(*Aggregator) (int, SearchOutcome, error){
		"books": func(a *Aggregator) (int, SearchOutcome, error) {
			books, outcome, err := a.SearchBooksWithOutcome(context.Background(), "candide")
			return len(books), outcome, err
		},
		"authors": func(a *Aggregator) (int, SearchOutcome, error) {
			authors, outcome, err := a.SearchAuthorsWithOutcome(context.Background(), "voltaire")
			return len(authors), outcome, err
		},
	}
	for name, search := range searches {
		t.Run(name, func(t *testing.T) {
			shortenSearchDeadlines(t, fallback, time.Minute)
			primary := newDelayedSearchProvider("bnf", slow)
			hung := newDelayedSearchProvider("googlebooks", time.Minute)

			n, outcome, err := search(NewAggregator(primary, hung))
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			if n != 1 || outcome.PrimaryFailed {
				t.Fatalf("results = %d, primary failed = %v; want the slow primary's result", n, outcome.PrimaryFailed)
			}
			if !slices.Equal(outcome.FailedProviders, []string{"googlebooks"}) || outcome.FailureReasons["googlebooks"] != FailureTimeout {
				t.Fatalf("failed = %v (%v), want googlebooks timed out", outcome.FailedProviders, outcome.FailureReasons)
			}
			if ran := <-hung.ran; ran >= slow {
				t.Errorf("fallback ran %v, want it cut at %v", ran, fallback)
			}
		})
	}
}
