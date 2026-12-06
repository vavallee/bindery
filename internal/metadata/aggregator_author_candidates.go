package metadata

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// SearchAuthorCandidates searches every configured metadata provider for an
// author name. It is intentionally broader than SearchAuthors, which preserves
// the primary-provider-only behavior used by normal add/search flows.
func (a *aggregatorCore) SearchAuthorCandidates(ctx context.Context, query string) ([]models.Author, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}

	var (
		out  []models.Author
		errs []error
		seen = make(map[string]struct{})
	)
	for _, provider := range a.providers() {
		if provider == nil {
			continue
		}
		authors, err := a.searchProviderAuthors(ctx, provider, query)
		if err != nil {
			if errors.Is(err, ErrProviderNotConfigured) {
				continue
			}
			errs = append(errs, err)
			slog.Warn("author candidate provider search failed", "provider", provider.Name(), "query", query, "error", err)
			continue
		}
		for _, author := range authors {
			author.ForeignID = strings.TrimSpace(author.ForeignID)
			author.Name = strings.TrimSpace(author.Name)
			if author.ForeignID == "" || author.Name == "" {
				continue
			}
			if strings.TrimSpace(author.MetadataProvider) == "" {
				author.MetadataProvider = normalizedProviderName(provider.Name())
			}
			key := strings.ToLower(author.ForeignID)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, author)
		}
	}
	if len(out) > 0 {
		// Rank before returning. Provider order is not relevance order, and
		// OpenLibrary in particular emits a composite author record per
		// anthology ("Dan Abnett, David Annandale, John French, ...", one
		// work each) that otherwise outranks the real record carrying the
		// author's whole catalogue (#1754). rerankAuthorsByRelevance scores
		// the name against the query and tie-breaks on book count then
		// ratings count, which is precisely the signal separating the two.
		//
		// Ranking only — the records are still NOT merged. Collapsing
		// same-person records is what SearchAuthors does, and doing it here
		// would defeat the modal's purpose of picking one specific provider
		// record. "Don't merge" and "don't sort" were independent; only the
		// first was intended.
		rerankAuthorsByRelevance(out, query)
		return out, nil
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return nil, nil
}

// SearchAuthorCandidatesFromProvider searches one named provider for an author
// and returns its records unmerged. A bulk move to that provider (#4231) asks
// nobody else, so it spends no other provider's rate limit, and it sees every
// same name record instead of a list already collapsed to one. Unlike
// SearchAuthorCandidates the provider's error is returned, so the caller can
// stop on a rate limit; ErrProviderNotConfigured means it is not set up.
func (a *aggregatorCore) SearchAuthorCandidatesFromProvider(ctx context.Context, providerName, query string) ([]models.Author, error) {
	for _, provider := range a.providers() {
		if provider != nil && normalizedProviderName(provider.Name()) == normalizedProviderName(providerName) {
			return a.searchProviderAuthors(ctx, provider, strings.TrimSpace(query))
		}
	}
	return nil, ErrProviderNotConfigured
}
