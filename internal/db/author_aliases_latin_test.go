package db

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sort"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func latinAliasFixture(t *testing.T) (*sql.DB, *AuthorRepo, *AuthorAliasRepo) {
	t.Helper()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database, NewAuthorRepo(database), NewAuthorAliasRepo(database)
}

func sortedAliasNames(t *testing.T, repo *AuthorAliasRepo, authorID int64) []string {
	t.Helper()
	got, err := repo.ListByAuthor(context.Background(), authorID)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(got))
	for _, a := range got {
		names = append(names, a.Name)
	}
	sort.Strings(names)
	return names
}

// SaveLatinAlternateNames keeps only the names textutil.LatinAliasBinds
// accepts against the stored name, counts what it wrote, and skips a name
// another author already holds instead of moving it.
func TestSaveLatinAlternateNames(t *testing.T) {
	ctx := context.Background()
	_, authors, aliases := latinAliasFixture(t)
	murakami := seedAuthor(t, authors, "OL1452A", "村上春樹")
	other := seedAuthor(t, authors, "OL9A", "Ryu Murakami")
	if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: other.ID, Name: "Murakami"}); err != nil {
		t.Fatal(err)
	}

	n := aliases.SaveLatinAlternateNames(ctx, murakami, []string{"Haruki Murakami", "むらかみはるき", "Murakami"})
	if n != 1 {
		t.Errorf("saved %d, want 1 (kana refused, Murakami held by another author)", n)
	}
	if got := sortedAliasNames(t, aliases, murakami.ID); !slices.Equal(got, []string{"Haruki Murakami"}) {
		t.Errorf("aliases = %v, want [Haruki Murakami]", got)
	}
	if got := sortedAliasNames(t, aliases, other.ID); !slices.Equal(got, []string{"Murakami"}) {
		t.Errorf("the other author's alias moved: %v", got)
	}

	if n := aliases.SaveLatinAlternateNames(ctx, nil, []string{"x"}); n != 0 {
		t.Errorf("nil author saved %d", n)
	}
	if n := aliases.SaveLatinAlternateNames(ctx, &models.Author{Name: "村上春樹"}, []string{"Haruki Murakami"}); n != 0 {
		t.Errorf("unsaved author (id 0) saved %d", n)
	}
}

// BackfillLatinAlternateNames fills only an empty slot: nothing when the
// author already holds a Latin alias, nothing for a Latin author, and the
// same as SaveLatinAlternateNames otherwise.
func TestBackfillLatinAlternateNames(t *testing.T) {
	ctx := context.Background()
	_, authors, aliases := latinAliasFixture(t)

	empty := seedAuthor(t, authors, "OL1A", "村上春樹")
	if n := aliases.BackfillLatinAlternateNames(ctx, empty, []string{"Haruki Murakami", "Murakami Haruki"}); n != 2 {
		t.Errorf("backfill on an author with no alias saved %d, want 2", n)
	}

	held := seedAuthor(t, authors, "OL2A", "東野圭吾")
	if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: held.ID, Name: "Keigo Higashino"}); err != nil {
		t.Fatal(err)
	}
	if n := aliases.BackfillLatinAlternateNames(ctx, held, []string{"Keigo Higashino", "K. Higashino"}); n != 0 {
		t.Errorf("backfill on an author that holds a Latin alias saved %d, want 0", n)
	}

	// A non Latin alias (a merge left the kana spelling) is not a Latin
	// alias, so it does not block the backfill.
	kana := seedAuthor(t, authors, "OL3A", "宮部みゆき")
	if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: kana.ID, Name: "みやべみゆき"}); err != nil {
		t.Fatal(err)
	}
	if n := aliases.BackfillLatinAlternateNames(ctx, kana, []string{"Miyuki Miyabe"}); n != 1 {
		t.Errorf("backfill beside a non Latin alias saved %d, want 1", n)
	}

	latin := seedAuthor(t, authors, "OL4A", "Kem Antilles")
	if n := aliases.BackfillLatinAlternateNames(ctx, latin, []string{"Kevin J. Anderson"}); n != 0 {
		t.Errorf("Latin author backfilled %d, want 0", n)
	}
	if n := aliases.BackfillLatinAlternateNames(ctx, empty, nil); n != 0 {
		t.Errorf("no names saved %d", n)
	}
	if n := aliases.BackfillLatinAlternateNames(ctx, nil, []string{"x"}); n != 0 {
		t.Errorf("nil author saved %d", n)
	}
}

// A failed alias read writes nothing rather than guessing the slot is empty.
// Only the read fails: the database stays open, so an insert that fell through
// after the error would succeed and show up in the alias list.
func TestBackfillLatinAlternateNames_ListFailureWritesNothing(t *testing.T) {
	ctx := context.Background()
	_, authors, aliases := latinAliasFixture(t)
	a := seedAuthor(t, authors, "OL1A", "村上春樹")
	aliases.listForBackfill = func(context.Context, int64) ([]models.AuthorAlias, error) {
		return nil, errors.New("injected list failure")
	}
	if n := aliases.BackfillLatinAlternateNames(ctx, a, []string{"Haruki Murakami"}); n != 0 {
		t.Errorf("saved %d after the alias read failed", n)
	}
	aliases.listForBackfill = nil
	if got := sortedAliasNames(t, aliases, a.ID); len(got) != 0 {
		t.Errorf("aliases written after the alias read failed: %v", got)
	}
}
