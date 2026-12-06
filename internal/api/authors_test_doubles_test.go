package api

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// searcherSpy records every SearchAndGrabBook call so tests can assert on it.
type searcherSpy struct {
	mu    sync.Mutex
	calls []string // book titles in call order
}

func (s *searcherSpy) SearchAndGrabBook(_ context.Context, book models.Book) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, book.Title)
}

func (s *searcherSpy) titles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.calls))
	copy(out, s.calls)
	return out
}

type concurrentSearcherSpy struct {
	mu     sync.Mutex
	calls  int
	active int
	max    int
}

func (s *concurrentSearcherSpy) SearchAndGrabBook(_ context.Context, _ models.Book) {
	s.mu.Lock()
	s.calls++
	s.active++
	if s.active > s.max {
		s.max = s.active
	}
	s.mu.Unlock()

	time.Sleep(20 * time.Millisecond)

	s.mu.Lock()
	s.active--
	s.mu.Unlock()
}

func (s *concurrentSearcherSpy) stats() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.max
}

// stubMetaProvider is a fake metadata.Provider whose GetAuthorWorks returns
// a caller-supplied book list, allowing FetchAuthorBooks to run without
// hitting the real OpenLibrary API.
type stubMetaProvider struct {
	works []models.Book
	// getBookByID lets a test return a specific Book for a foreign ID.
	// Used to exercise the AddBook direct-insert path for DNB-prefixed
	// foreign IDs (issue #667).
	getBookByID map[string]*models.Book
	// getBookErrByID lets a test fail GetBook for a specific foreign ID,
	// exercising the AddBook direct-fetch error path (#1612).
	getBookErrByID map[string]error
	// getBookEntered (non-blocking send) and getBookGate (blocking receive)
	// let a test deterministically interleave work with an in-flight GetBook
	// call: the stub signals getBookEntered on entry, then blocks until
	// getBookGate is closed. Used to reproduce the direct-insert vs.
	// concurrent-sync UNIQUE race (#1612) without sleeps.
	getBookEntered chan struct{}
	getBookGate    chan struct{}
	// name overrides the provider's reported name. When non-empty it's
	// returned by Name() — required when a test exercises a code path
	// that routes by prefix via the aggregator (e.g. "dnb" for DNB IDs).
	name string
	// editionsByBook lets tests exercise metadata edition hydration.
	editionsByBook map[string][]models.Edition
	// editionCallsMu guards editionCalls: fetchAuthorBooks's MinPages/
	// SkipMissingISBN edition prefetch calls GetEditions concurrently
	// (bounded via concurrency.RunBounded), unlike every other caller of
	// this stub method, which is serial. Same shape as #1924 (guard mock
	// call recorders against concurrent fan-out) for a different stub.
	editionCallsMu sync.Mutex
	editionCalls   []string
	// authorWorksByName lets tests act as an author-scoped supplemental
	// provider such as Hardcover.
	authorWorksByName []models.Book
	// author, when non-nil, is returned by GetAuthor so tests can exercise
	// the author-profile refresh path (Discussion #1226).
	author *models.Author
	// getAuthorBypass, when non-nil, receives whether each GetAuthor call
	// carried metadata.WithCacheBypass, so a test can tell a refresh that
	// reached the provider from one the aggregator cache answered (#2601).
	// Buffered by the test; a full channel drops the report, never blocks.
	getAuthorBypass chan bool
	// getAuthorGate, when non-nil, blocks every GetAuthor call until it is
	// closed, after the getAuthorBypass signal. Holds a catalogue sync open.
	getAuthorGate chan struct{}
}

type languageEvidenceMetaProvider struct {
	stubMetaProvider
	evidence map[string]metadata.AuthorWorkLanguageEvidence
	err      error
	calls    int
}

func (p *languageEvidenceMetaProvider) GetAuthorWorkLanguageEvidence(_ context.Context, _ []models.Book, _ []string) (map[string]metadata.AuthorWorkLanguageEvidence, error) {
	p.calls++
	return p.evidence, p.err
}

type languageEvidenceFillerMetaProvider struct {
	languageEvidenceMetaProvider
	fillLanguage string
	fillCalls    int
}

func (p *languageEvidenceFillerMetaProvider) FillMissingWorkLanguages(_ context.Context, books []models.Book) int {
	p.fillCalls++
	filled := 0
	for i := range books {
		if books[i].Language == "" {
			books[i].Language = p.fillLanguage
			filled++
		}
	}
	return filled
}

func (p *stubMetaProvider) Name() string {
	if p.name != "" {
		return p.name
	}
	return "stub"
}
func (p *stubMetaProvider) SearchAuthors(_ context.Context, _ string) ([]models.Author, error) {
	return nil, nil
}
func (p *stubMetaProvider) SearchBooks(_ context.Context, _ string) ([]models.Book, error) {
	return nil, nil
}
func (p *stubMetaProvider) GetAuthor(ctx context.Context, _ string) (*models.Author, error) {
	if p.getAuthorBypass != nil {
		select {
		case p.getAuthorBypass <- metadata.CacheBypassed(ctx):
		default:
		}
	}
	if p.getAuthorGate != nil {
		<-p.getAuthorGate
	}
	return p.author, nil
}
func (p *stubMetaProvider) GetBook(_ context.Context, fid string) (*models.Book, error) {
	if p.getBookEntered != nil {
		select {
		case p.getBookEntered <- struct{}{}:
		default:
		}
	}
	if p.getBookGate != nil {
		<-p.getBookGate
	}
	if p.getBookErrByID != nil {
		if err, ok := p.getBookErrByID[fid]; ok {
			return nil, err
		}
	}
	if p.getBookByID != nil {
		if b, ok := p.getBookByID[fid]; ok {
			return b, nil
		}
	}
	return nil, nil
}
func (p *stubMetaProvider) GetEditions(_ context.Context, fid string) ([]models.Edition, error) {
	p.editionCallsMu.Lock()
	p.editionCalls = append(p.editionCalls, fid)
	p.editionCallsMu.Unlock()
	if p.editionsByBook != nil {
		return p.editionsByBook[fid], nil
	}
	return nil, nil
}
func (p *stubMetaProvider) GetBookByISBN(_ context.Context, _ string) (*models.Book, error) {
	return nil, nil
}

// GetAuthorWorks satisfies the worksProvider sub-interface used by Aggregator.
func (p *stubMetaProvider) GetAuthorWorks(_ context.Context, _ string) ([]models.Book, error) {
	return p.works, nil
}

func (p *stubMetaProvider) GetAuthorWorksByName(_ context.Context, _ string) ([]models.Book, error) {
	return p.authorWorksByName, nil
}

func enableHardcoverFeatureForTest(t *testing.T, ctx context.Context, settings *db.SettingsRepo) {
	t.Helper()
	if err := settings.Set(ctx, SettingHardcoverAPIToken, "hc-test-token"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(ctx, SettingHardcoverEnhancedSeriesEnabled, "true"); err != nil {
		t.Fatal(err)
	}
}

// fixedAuthorProvider is a minimal metadata provider whose GetAuthor always
// returns a pre-set author, regardless of the foreignID argument. Used to
// simulate the race-condition path in TestCreateAuthor_DuplicateConstraint.
type fixedAuthorProvider struct {
	stubMetaProvider
	result *models.Author
}

func (p *fixedAuthorProvider) GetAuthor(_ context.Context, _ string) (*models.Author, error) {
	return p.result, nil
}

type searchableAuthorProvider struct {
	stubMetaProvider
	searchAuthorsByQuery map[string][]models.Author
	authors              map[string]*models.Author
	searchAuthorsErr     error
	searchAuthorQueries  []string
	getAuthorErr         error
	getAuthorCalls       int
}

func (p *searchableAuthorProvider) SearchAuthors(_ context.Context, query string) ([]models.Author, error) {
	p.searchAuthorQueries = append(p.searchAuthorQueries, query)
	if p.searchAuthorsErr != nil {
		return nil, p.searchAuthorsErr
	}
	return p.searchAuthorsByQuery[query], nil
}

func (p *searchableAuthorProvider) GetAuthor(_ context.Context, foreignID string) (*models.Author, error) {
	p.getAuthorCalls++
	if p.getAuthorErr != nil {
		return nil, p.getAuthorErr
	}
	if p.authors == nil {
		return nil, nil
	}
	if author := p.authors[foreignID]; author != nil {
		copy := *author
		return &copy, nil
	}
	return nil, nil
}

func bookTitles(books []models.Book) []string {
	titles := make([]string, 0, len(books))
	for _, b := range books {
		titles = append(titles, b.Title)
	}
	return titles
}

// ── #1559: author deleted while the catalogue sync goroutine is running ─────

// captureSlog redirects the default slog logger into a buffer for the test's
// duration so assertions can pin which log lines a code path emits.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// intPtr is strPtr's counterpart (queue_test.go) for the *int fields on
// models.Edition.
func intPtr(v int) *int { return &v }
