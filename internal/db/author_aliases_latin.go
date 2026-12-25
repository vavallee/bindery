package db

import (
	"context"
	"log/slog"

	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// SaveLatinAlternateNames files a provider's alternate names as aliases of the
// author, keeping only the ones textutil.LatinAliasBinds accepts against the
// author's stored name: a Latin romanisation of a name written in another
// script ("Haruki Murakami" on "村上春樹"), or the same name spelled without
// its accents ("Jo Nesbo" on "Jo Nesbø"). Every other alternate name is
// refused, because providers list co authors and the real people behind a pen
// name there too, and an alias makes the library treat that name as this
// author (#2268, #2419). It returns how many aliases were written.
//
// The alias row is keyed by author.ID, so it is scoped to whichever account
// owns that author row, exactly like an alias saved when the author was added.
// A name another author already holds is skipped and logged; Create refuses to
// point one alias at two authors.
func (r *AuthorAliasRepo) SaveLatinAlternateNames(ctx context.Context, author *models.Author, names []string) int {
	if author == nil || author.ID == 0 {
		return 0
	}
	saved := 0
	for _, name := range names {
		if !textutil.LatinAliasBinds(author.Name, name) {
			continue
		}
		alias := &models.AuthorAlias{AuthorID: author.ID, Name: name}
		if err := r.Create(ctx, alias); err != nil {
			slog.Debug("could not save alternate name as alias", "name", name, "authorId", author.ID, "error", err)
			continue
		}
		saved++
	}
	return saved
}

// BackfillLatinAlternateNames is SaveLatinAlternateNames for a metadata
// refresh (#4658). Adding an author has always saved these aliases, but an
// author that arrived another way (a library import, a provider that sent no
// alternate names at the time, an older version) never got one, so a library
// search for "Murakami" could not find "村上春樹".
//
// It writes nothing when the author already holds an alias that the same rule
// accepts. A refresh runs again and again, and a user who deleted a wrong
// alternate name while keeping a right one must not see the wrong one return
// on the next refresh. The limit: a user who deleted every such alias gets
// them back on the next refresh, since nothing records the deletion.
func (r *AuthorAliasRepo) BackfillLatinAlternateNames(ctx context.Context, author *models.Author, names []string) int {
	if author == nil || author.ID == 0 || len(names) == 0 {
		return 0
	}
	if !anyLatinAliasBinds(author.Name, names) {
		return 0
	}
	list := r.ListByAuthor
	if r.listForBackfill != nil {
		list = r.listForBackfill
	}
	existing, err := list(ctx, author.ID)
	if err != nil {
		slog.Debug("could not list aliases before saving alternate names", "authorId", author.ID, "error", err)
		return 0
	}
	for _, a := range existing {
		if textutil.LatinAliasBinds(author.Name, a.Name) {
			return 0
		}
	}
	return r.SaveLatinAlternateNames(ctx, author, names)
}

// anyLatinAliasBinds reports whether at least one name would be saved, so a
// refresh of the common author (Latin name, no transliteration upstream) skips
// the alias read entirely.
func anyLatinAliasBinds(canonical string, names []string) bool {
	for _, name := range names {
		if textutil.LatinAliasBinds(canonical, name) {
			return true
		}
	}
	return false
}
