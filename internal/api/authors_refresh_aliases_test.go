package api

import (
	"context"
	"sort"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// aliasNames returns the author's alias names, sorted.
func aliasNames(t *testing.T, aliases *db.AuthorAliasRepo, authorID int64) []string {
	t.Helper()
	got, err := aliases.ListByAuthor(context.Background(), authorID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(got))
	for _, a := range got {
		out = append(out, a.Name)
	}
	sort.Strings(out)
	return out
}

func searchAuthorIDs(t *testing.T, authors *db.AuthorRepo, userID int64, q string) []int64 {
	t.Helper()
	got, _, err := authors.ListPageFiltered(context.Background(), db.AuthorListFilter{UserID: userID, Search: q}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(got))
	for _, a := range got {
		ids = append(ids, a.ID)
	}
	return ids
}

func seedMurakami(t *testing.T, authors *db.AuthorRepo, owner int64) *models.Author {
	t.Helper()
	a := &models.Author{
		ForeignID: "OL1452A", Name: "村上春樹", SortName: "村上春樹",
		MetadataProvider: "openlibrary", Monitored: true, MonitorMode: models.AuthorMonitorModeAll,
	}
	var err error
	if owner == 0 {
		err = authors.Create(context.Background(), a)
	} else {
		err = authors.CreateForUser(context.Background(), a, owner)
	}
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// #4658: a refresh saves the provider's Latin alternate names as aliases, so an
// author stored as 村上春樹 that came in without them (a library import, an
// older version) is found by a library search for "Murakami" after the next
// refresh. Before the fix only the add flow saved them.
func TestRefreshAuthorProfile_SavesLatinAlternateNames(t *testing.T) {
	provider := &stubMetaProvider{author: &models.Author{
		ForeignID: "OL1452A", Name: "村上春樹",
		AlternateNames: []string{"Haruki Murakami", "Murakami Haruki", "むらかみはるき"},
	}}
	f := newCoreFixture(t, provider)
	aliases := db.NewAuthorAliasRepo(f.database)
	f.h.aliases = aliases
	author := seedMurakami(t, f.authors, 0)
	if ids := searchAuthorIDs(t, f.authors, 0, "Murakami"); len(ids) != 0 {
		t.Fatalf("precondition: search found %v before any alias exists", ids)
	}

	f.h.refreshAuthorProfile(context.Background(), author, false)

	got := aliasNames(t, aliases, author.ID)
	if len(got) != 2 || got[0] != "Haruki Murakami" || got[1] != "Murakami Haruki" {
		t.Fatalf("aliases after refresh = %v, want [Haruki Murakami Murakami Haruki] (the kana name is not Latin)", got)
	}
	if ids := searchAuthorIDs(t, f.authors, 0, "Murakami"); len(ids) != 1 || ids[0] != author.ID {
		t.Fatalf("library search for Murakami after refresh = %v, want [%d]", ids, author.ID)
	}
}

// The #2268 guard holds on refresh too: a Latin author's alternate names are
// other people (the writers behind a pen name, co authors) and must never be
// filed under it, however often it is refreshed.
func TestRefreshAuthorProfile_RefusesOtherPeoplesNames(t *testing.T) {
	provider := &stubMetaProvider{author: &models.Author{
		ForeignID: "OL39307A", Name: "H. G. Wells",
		AlternateNames: []string{"Kevin J. Anderson", "Rebecca Moesta"},
	}}
	f := newCoreFixture(t, provider)
	aliases := db.NewAuthorAliasRepo(f.database)
	f.h.aliases = aliases
	author := seedWells(t, f.authors)

	f.h.refreshAuthorProfile(context.Background(), author, false)

	if got := aliasNames(t, aliases, author.ID); len(got) != 0 {
		t.Fatalf("Latin author got aliases %v from a refresh, want none", got)
	}
}

// A refresh fills a gap, it does not undo a user's choice. When the author
// already holds a Latin alias, a name the user deleted from Edit Author is not
// written back by the next refresh.
func TestRefreshAuthorProfile_KeepsAliasesTheUserCurated(t *testing.T) {
	provider := &stubMetaProvider{author: &models.Author{
		ForeignID: "OL1452A", Name: "村上春樹",
		AlternateNames: []string{"Haruki Murakami", "H. Murakami"},
	}}
	f := newCoreFixture(t, provider)
	aliases := db.NewAuthorAliasRepo(f.database)
	f.h.aliases = aliases
	author := seedMurakami(t, f.authors, 0)
	// The user kept "Haruki Murakami" and deleted "H. Murakami".
	if err := aliases.Create(context.Background(), &models.AuthorAlias{AuthorID: author.ID, Name: "Haruki Murakami"}); err != nil {
		t.Fatal(err)
	}

	f.h.refreshAuthorProfile(context.Background(), author, false)

	if got := aliasNames(t, aliases, author.ID); len(got) != 1 || got[0] != "Haruki Murakami" {
		t.Fatalf("aliases after refresh = %v, want only the one the user kept", got)
	}
}

// Multi user: the alias a refresh saves belongs to the refreshed author row and
// so to its owner. Another account's search for "Murakami" does not reach
// alice's author through it.
func TestRefreshAuthorProfile_AliasFollowsTheAuthorsOwner(t *testing.T) {
	provider := &stubMetaProvider{author: &models.Author{
		ForeignID: "OL1452A", Name: "村上春樹",
		AlternateNames: []string{"Haruki Murakami"},
	}}
	f := newCoreFixture(t, provider)
	aliases := db.NewAuthorAliasRepo(f.database)
	f.h.aliases = aliases
	users := db.NewUserRepo(f.database)
	ctx := context.Background()
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := users.Create(ctx, "bob", "h2")
	if err != nil {
		t.Fatal(err)
	}
	author := seedMurakami(t, f.authors, alice.ID)

	f.h.refreshAuthorProfile(ctx, author, false)

	if ids := searchAuthorIDs(t, f.authors, alice.ID, "Murakami"); len(ids) != 1 || ids[0] != author.ID {
		t.Fatalf("alice's search for Murakami = %v, want her author %d", ids, author.ID)
	}
	if ids := searchAuthorIDs(t, f.authors, bob.ID, "Murakami"); len(ids) != 0 {
		t.Fatalf("bob's search for Murakami reached %v, want nothing", ids)
	}
}
