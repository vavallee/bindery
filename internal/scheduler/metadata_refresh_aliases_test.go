package scheduler

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// altNamesProvider answers GetAuthor with fixed alternate names, the shape
// OpenLibrary's author record has.
type altNamesProvider struct {
	scriptedAuthorProvider
	names []string
}

func (p *altNamesProvider) GetAuthor(ctx context.Context, foreignID string) (*models.Author, error) {
	a, err := p.scriptedAuthorProvider.GetAuthor(ctx, foreignID)
	if a != nil {
		a.AlternateNames = p.names
	}
	return a, err
}

// refreshWithAltNames runs one background refresh pass over a single author
// stored under name, with the provider listing names as its alternate names,
// and returns the aliases the author holds afterwards.
func refreshWithAltNames(t *testing.T, name string, names []string) []models.AuthorAlias {
	t.Helper()
	f := newRefreshFixture(t, 1)
	ctx := context.Background()
	f.s.meta = metadata.NewAggregator(&altNamesProvider{names: names})
	aliases := db.NewAuthorAliasRepo(f.database)
	f.s.WithAliases(aliases)

	author, err := f.authors.GetByID(ctx, f.ids["OL000A"])
	if err != nil || author == nil {
		t.Fatalf("load author: %v", err)
	}
	author.Name = name
	if err := f.authors.Update(ctx, author); err != nil {
		t.Fatal(err)
	}

	f.s.refreshMetadata()

	got, err := aliases.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// #4658: the staggered background refresh saves Latin alternate names too, so
// an author nobody refreshes by hand still becomes searchable by its Latin
// name.
func TestRefreshMetadata_SavesLatinAlternateNames(t *testing.T) {
	got := refreshWithAltNames(t, "村上春樹", []string{"Haruki Murakami", "むらかみはるき"})
	if len(got) != 1 || got[0].Name != "Haruki Murakami" {
		t.Fatalf("non Latin author aliases after the background refresh = %+v, want [Haruki Murakami]", got)
	}
}

// The #2268 guard holds on the background refresh: a Latin author's alternate
// names are other people and never become its aliases.
func TestRefreshMetadata_RefusesOtherPeoplesNames(t *testing.T) {
	if got := refreshWithAltNames(t, "Kem Antilles", []string{"Kevin J. Anderson", "Rebecca Moesta"}); len(got) != 0 {
		t.Fatalf("Latin author got aliases %+v from the background refresh, want none", got)
	}
}
