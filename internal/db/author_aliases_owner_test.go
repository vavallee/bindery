package db

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/models"
)

func seedOwnedAuthor(t *testing.T, repo *AuthorRepo, owner int64, foreignID, name string) *models.Author {
	t.Helper()
	a := &models.Author{ForeignID: foreignID, Name: name, SortName: name, MetadataProvider: "openlibrary", Monitored: true}
	if err := repo.CreateForUser(context.Background(), a, owner); err != nil {
		t.Fatalf("seed author %q for %d: %v", name, owner, err)
	}
	return a
}

// #4691: author_aliases.name was UNIQUE across the table, so when two users each
// held their own row for one author only the first could keep the Latin alias.
func TestAlias_EachOwnersCopyKeepsItsOwnAlias(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()

	users := NewUserRepo(database)
	alice, err := users.Create(ctx, "alias-alice", "x")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := users.Create(ctx, "alias-bob", "x")
	if err != nil {
		t.Fatal(err)
	}
	authors := NewAuthorRepo(database)
	aliases := NewAuthorAliasRepo(database)

	aliceCopy := seedOwnedAuthor(t, authors, alice.ID, "OL-MURAKAMI", "村上春樹")
	bobCopy := seedOwnedAuthor(t, authors, bob.ID, "OL-MURAKAMI", "村上春樹")

	for _, a := range []*models.Author{aliceCopy, bobCopy} {
		if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: a.ID, Name: "Haruki Murakami"}); err != nil {
			t.Fatalf("alias for author %d (owner %d): %v", a.ID, a.OwnerUserID, err)
		}
		got, err := aliases.ListByAuthor(ctx, a.ID)
		if err != nil || len(got) != 1 || got[0].Name != "Haruki Murakami" {
			t.Fatalf("ListByAuthor(%d) = %+v, %v", a.ID, got, err)
		}
	}

	// Within one owner a name still points at one author.
	other := seedOwnedAuthor(t, authors, alice.ID, "OL-OTHER", "Someone Else")
	if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: other.ID, Name: "Haruki Murakami"}); err == nil {
		t.Error("a second author of the same owner was given an alias that already points at another")
	}
	// Same-spelling repeat on the owner's own author stays idempotent.
	if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: aliceCopy.ID, Name: "Haruki Murakami"}); err != nil {
		t.Errorf("repeating an alias on its own author failed: %v", err)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM author_aliases WHERE name = 'Haruki Murakami'`).Scan(&n); err != nil || n != 2 {
		t.Errorf("alias rows = %d (%v), want one per owner", n, err)
	}
}

// A merge inside one owner still records the merged-away name, and the same
// name under another owner does not block it.
func TestAlias_MergeRecordsNameWhenAnotherOwnerHoldsIt(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()

	users := NewUserRepo(database)
	alice, _ := users.Create(ctx, "merge-alice", "x")
	bob, _ := users.Create(ctx, "merge-bob", "x")
	authors := NewAuthorRepo(database)
	aliases := NewAuthorAliasRepo(database)

	bobHolder := seedOwnedAuthor(t, authors, bob.ID, "OL-B", "Bob's Murakami")
	if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: bobHolder.ID, Name: "R R Haywood"}); err != nil {
		t.Fatal(err)
	}
	target := seedOwnedAuthor(t, authors, alice.ID, "OL-T", "RR Haywood")
	source := seedOwnedAuthor(t, authors, alice.ID, "OL-S", "R R Haywood")

	res, err := aliases.Merge(ctx, source.ID, target.ID, MergeOptions{})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if res.AliasesCreated != 1 {
		t.Errorf("AliasesCreated = %d, want the merged-away name recorded", res.AliasesCreated)
	}
}

// A name two accounts hold is not a reason to pick one of them: a lookup with
// no account behind it refuses to guess, as it does for two authors of one
// account.
func TestAlias_LookupWithoutAnAccountRefusesWhenTwoOwnersHoldTheName(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	users := NewUserRepo(database)
	alice, _ := users.Create(ctx, "lookup-alice", "x")
	bob, _ := users.Create(ctx, "lookup-bob", "x")
	authors := NewAuthorRepo(database)
	aliases := NewAuthorAliasRepo(database)
	a := seedOwnedAuthor(t, authors, alice.ID, "OL-L", "村上春樹")
	b := seedOwnedAuthor(t, authors, bob.ID, "OL-L", "村上春樹")
	for _, x := range []*models.Author{a, b} {
		if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: x.ID, Name: "Haruki Murakami"}); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := aliases.LookupByName(ctx, "Haruki Murakami"); err != nil || got != nil {
		t.Errorf("LookupByName = %v, %v; want nil, nil for a name two accounts hold", got, err)
	}
}

// Deleting an account whose authors go to another account moves their aliases
// with them, and an alias the receiving account already holds is not duplicated.
func TestAlias_UserDeleteReassignMovesAliasOwners(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	users := NewUserRepo(database)
	alice, _ := users.Create(ctx, "reassign-alice", "x")
	bob, _ := users.Create(ctx, "reassign-bob", "x")
	authors := NewAuthorRepo(database)
	aliases := NewAuthorAliasRepo(database)
	a := seedOwnedAuthor(t, authors, alice.ID, "OL-A", "Alice Only")
	b := seedOwnedAuthor(t, authors, bob.ID, "OL-B", "Bob Only")
	for _, c := range []struct {
		author int64
		name   string
	}{{a.ID, "Shared Spelling"}, {a.ID, "Alice Spelling"}, {b.ID, "Shared Spelling"}} {
		if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: c.author, Name: c.name}); err != nil {
			t.Fatal(err)
		}
	}

	to := bob.ID
	if err := users.Delete(ctx, alice.ID, UserDeletePlan{Strategy: ReassignOwnedRows, ReassignTo: &to}); err != nil {
		t.Fatalf("delete alice: %v", err)
	}

	rows, err := database.Query(`SELECT name, owner_user_id FROM author_aliases ORDER BY name, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int{}
	for rows.Next() {
		var name string
		var owner int64
		if err := rows.Scan(&name, &owner); err != nil {
			t.Fatal(err)
		}
		if owner != bob.ID {
			t.Errorf("alias %q has owner %d, want %d", name, owner, bob.ID)
		}
		got[name]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if got["Alice Spelling"] != 1 || got["Shared Spelling"] != 1 {
		t.Errorf("aliases after reassign = %v, want Alice Spelling once and Shared Spelling once", got)
	}
	// The receiving account keeps the alias it already had, not the moved one.
	var holder int64
	if err := database.QueryRow(`SELECT author_id FROM author_aliases WHERE name = 'Shared Spelling'`).Scan(&holder); err != nil || holder != b.ID {
		t.Errorf("Shared Spelling points at author %d (%v), want the receiving account's own, %d", holder, err, b.ID)
	}
}

// With tenancy off there is one library. A UI created author carries the
// session user's id and an imported one has none, and the same alias must not
// sit on both (review of #4835): the lookup would read it as ambiguous and the
// Calibre import would create a duplicate author.
func TestAlias_TenancyOffKeepsOneNamePerInstanceAcrossMixedOwners(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	users := NewUserRepo(database)
	u, _ := users.Create(ctx, "single-user", "x")
	authors := NewAuthorRepo(database)
	aliases := NewAuthorAliasRepo(database)
	owned := seedOwnedAuthor(t, authors, u.ID, "OL-OWNED", "Owned Murakami")
	imported := seedOwnedAuthor(t, authors, 0, "OL-IMPORTED", "Imported Murakami")

	if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: owned.ID, Name: "Haruki Murakami"}); err != nil {
		t.Fatal(err)
	}
	if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: imported.ID, Name: "Haruki Murakami"}); err == nil {
		t.Error("the same alias was accepted on a NULL owner author beside a user owned one with tenancy off")
	}
	if got, err := aliases.LookupByName(ctx, "Haruki Murakami"); err != nil || got == nil || *got != owned.ID {
		t.Errorf("LookupByName = %v, %v; want author %d", got, err, owned.ID)
	}

	// A merge must not record a name another owner's author already holds.
	target := seedOwnedAuthor(t, authors, 0, "OL-T", "Target")
	source := seedOwnedAuthor(t, authors, 0, "OL-S", "Haruki Murakami")
	res, err := aliases.Merge(ctx, source.ID, target.ID, MergeOptions{})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if res.AliasesCreated != 0 || len(res.AliasesSkipped) != 1 {
		t.Errorf("merge created %d aliases and skipped %v, want the held name skipped", res.AliasesCreated, res.AliasesSkipped)
	}
	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM author_aliases WHERE name = 'Haruki Murakami'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("alias rows = %d (%v), want 1", n, err)
	}
}
