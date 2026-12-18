package db

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func reviewChoiceAuthors(t *testing.T) (database *sql.DB, king, hill *models.Author) {
	t.Helper()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	king = &models.Author{ForeignID: "OL-KING", Name: "Stephen King", SortName: "King, Stephen", MetadataProvider: "openlibrary"}
	hill = &models.Author{ForeignID: "OL-HILL", Name: "Joe Hill", SortName: "Hill, Joe", MetadataProvider: "openlibrary"}
	for _, author := range []*models.Author{king, hill} {
		if err := NewAuthorRepo(database).Create(context.Background(), author); err != nil {
			t.Fatal(err)
		}
	}
	return database, king, hill
}

// What a review choice does with each kind of alias already stored for the
// name. "Richard Bachman" is chosen for Stephen King every time, except where
// the case names another chosen name.
func TestSaveReviewChoice(t *testing.T) {
	t.Parallel()
	const review = models.AuthorAliasSourceReview
	type row struct{ author, name, source string }
	for _, tc := range []struct {
		name string
		// holder is the author the stored alias points at, stored is its name
		// ("Richard Bachman" when empty) and source its source.
		holder, stored, source string
		// chosen is the name picked for Stephen King.
		chosen       string
		wantConflict bool
		wantReplaced int
		want         []row
	}{
		{name: "marks the author's unmarked alias", holder: "Stephen King",
			want: []row{{"Stephen King", "Richard Bachman", review}}},
		{name: "marks the author's abs alias", holder: "Stephen King", source: "abs",
			want: []row{{"Stephen King", "Richard Bachman", review}}},
		{name: "keeps the author's provider id", holder: "Stephen King", source: "OL-OLD",
			want: []row{{"Stephen King", "Richard Bachman", "OL-OLD"}}},
		{name: "marks the author's unmarked alias in another spelling", holder: "Stephen King", stored: "richard bachman",
			want: []row{{"Stephen King", "richard bachman", review}, {"Stephen King", "Richard Bachman", review}}},
		{name: "replaces an earlier choice", holder: "Joe Hill", source: review, wantReplaced: 1,
			want: []row{{"Stephen King", "Richard Bachman", review}}},
		// The cases #4463 was left with: the alias that sent the item to
		// review is the one that used to block the choice.
		{name: "replaces another author's unmarked alias for an unrelated name", holder: "Joe Hill", wantReplaced: 1,
			want: []row{{"Stephen King", "Richard Bachman", review}}},
		{name: "replaces another author's abs alias for an unrelated name", holder: "Joe Hill", source: "abs", wantReplaced: 1,
			want: []row{{"Stephen King", "Richard Bachman", review}}},
		{name: "replaces another author's unmarked alias in another spelling", holder: "Joe Hill", stored: "richard bachman", wantReplaced: 1,
			want: []row{{"Stephen King", "richard bachman", review}, {"Stephen King", "Richard Bachman", review}}},
		// Aliases some reader still honours for their holder stay.
		{name: "leaves another author's provider alias", holder: "Joe Hill", source: "OL-OLD", wantConflict: true,
			want: []row{{"Joe Hill", "Richard Bachman", "OL-OLD"}}},
		{name: "leaves another author's unmarked alias that resembles its holder", holder: "Joe Hill", stored: "J. Hill", chosen: "J. Hill", wantConflict: true,
			want: []row{{"Joe Hill", "J. Hill", ""}}},
		{name: "leaves another author's abs alias that resembles its holder", holder: "Joe Hill", stored: "J. Hill", source: "abs", chosen: "J. Hill", wantConflict: true,
			want: []row{{"Joe Hill", "J. Hill", "abs"}}},
		{name: "leaves a latin alias of an author in another script", holder: "村上春樹", stored: "Haruki Murakami", chosen: "Haruki Murakami", wantConflict: true,
			want: []row{{"村上春樹", "Haruki Murakami", ""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			database, king, hill := reviewChoiceAuthors(t)
			murakami := &models.Author{ForeignID: "OL-MURAKAMI", Name: "村上春樹", SortName: "村上春樹", MetadataProvider: "openlibrary"}
			if err := NewAuthorRepo(database).Create(ctx, murakami); err != nil {
				t.Fatal(err)
			}
			names := map[int64]string{king.ID: king.Name, hill.ID: hill.Name, murakami.ID: murakami.Name}
			ids := map[string]int64{king.Name: king.ID, hill.Name: hill.ID, murakami.Name: murakami.ID}
			repo := NewAuthorAliasRepo(database)
			stored, chosen := tc.stored, tc.chosen
			if stored == "" {
				stored = "Richard Bachman"
			}
			if chosen == "" {
				chosen = "Richard Bachman"
			}
			if err := repo.Create(ctx, &models.AuthorAlias{AuthorID: ids[tc.holder], Name: stored, SourceOLID: tc.source}); err != nil {
				t.Fatal(err)
			}

			got, err := repo.SaveReviewChoice(ctx, king.ID, chosen)
			if err != nil {
				t.Fatal(err)
			}
			if got.Saved == tc.wantConflict || (got.Conflict != nil) != tc.wantConflict || len(got.Replaced) != tc.wantReplaced {
				t.Fatalf("SaveReviewChoice = %+v; want conflict %v and %d replaced", got, tc.wantConflict, tc.wantReplaced)
			}
			if tc.wantConflict && (got.Conflict.AuthorID != ids[tc.holder] || got.Conflict.Name != stored || got.ConflictAuthorName != tc.holder) {
				t.Errorf("conflict = %+v held by %q; want %q held by %s", got.Conflict, got.ConflictAuthorName, stored, tc.holder)
			}
			if tc.wantReplaced == 1 && (got.Replaced[0].AuthorID != ids[tc.holder] || got.Replaced[0].SourceOLID != tc.source) {
				t.Errorf("replaced = %+v; want the alias as %s held it", got.Replaced, tc.holder)
			}

			aliases, err := repo.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var have []row
			for i := len(aliases) - 1; i >= 0; i-- {
				have = append(have, row{names[aliases[i].AuthorID], aliases[i].Name, aliases[i].SourceOLID})
			}
			if !slices.Equal(have, tc.want) {
				t.Errorf("aliases = %v, want %v", have, tc.want)
			}
		})
	}
}

// After a choice took the name from another author, a lookup by that name
// gives the chosen author, not nothing (two rows pointing two ways would make
// it ambiguous).
func TestSaveReviewChoiceLeavesTheNameUnambiguous(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, king, hill := reviewChoiceAuthors(t)
	repo := NewAuthorAliasRepo(database)
	if err := repo.Create(ctx, &models.AuthorAlias{AuthorID: hill.ID, Name: "richard bachman"}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SaveReviewChoice(ctx, king.ID, "Richard Bachman"); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetByName(ctx, "RICHARD BACHMAN")
	if err != nil || got == nil || got.AuthorID != king.ID || got.SourceOLID != models.AuthorAliasSourceReview {
		t.Fatalf("GetByName = %+v, %v; want the chosen author's review choice", got, err)
	}
}

// The resolve-author path writes the review mark itself, without waiting for
// the importer to do it at approval, and reports an alias it could not take.
func TestResolveAuthorForPrimaryStoresReviewChoice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// holder and source describe an alias for the name stored beforehand.
		holder, source string
		wantConflict   bool
		wantHolder     string
		wantSource     string
	}{
		{name: "no alias yet", wantHolder: "Stephen King", wantSource: models.AuthorAliasSourceReview},
		{name: "the author's unmarked alias", holder: "Stephen King", wantHolder: "Stephen King", wantSource: models.AuthorAliasSourceReview},
		{name: "another author's unmarked alias", holder: "Joe Hill", wantHolder: "Stephen King", wantSource: models.AuthorAliasSourceReview},
		{name: "another author's provider alias", holder: "Joe Hill", source: "OL-OLD", wantConflict: true, wantHolder: "Joe Hill", wantSource: "OL-OLD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			database, king, hill := reviewChoiceAuthors(t)
			names := map[int64]string{king.ID: king.Name, hill.ID: hill.Name}
			ids := map[string]int64{king.Name: king.ID, hill.Name: hill.ID}
			aliases := NewAuthorAliasRepo(database)
			reviews := NewABSReviewItemRepo(database)
			if tc.holder != "" {
				if err := aliases.Create(ctx, &models.AuthorAlias{AuthorID: ids[tc.holder], Name: "Richard Bachman", SourceOLID: tc.source}); err != nil {
					t.Fatal(err)
				}
			}
			if err := reviews.UpsertPending(ctx, &models.ABSReviewItem{
				SourceID: "default", LibraryID: "lib", ItemID: "li-1", Title: "Thinner", PrimaryAuthor: "Richard Bachman", ReviewReason: "ambiguous_author", PayloadJSON: "{}",
			}); err != nil {
				t.Fatal(err)
			}

			res, err := reviews.ResolveAuthorForPrimary(ctx, "default", "lib", "Richard Bachman", king.ForeignID, king.Name)
			if err != nil {
				t.Fatal(err)
			}
			// The review row takes the author either way.
			if res.Updated != 1 || (res.AliasConflict != nil) != tc.wantConflict {
				t.Fatalf("ResolveAuthorForPrimary = %+v; want 1 row and conflict %v", res, tc.wantConflict)
			}
			if tc.wantConflict && (res.AliasConflict.AuthorID != hill.ID || res.AliasConflictAuthorName != hill.Name) {
				t.Errorf("conflict = %+v held by %q; want Joe Hill's alias", res.AliasConflict, res.AliasConflictAuthorName)
			}
			stored, err := aliases.List(ctx)
			if err != nil || len(stored) != 1 || names[stored[0].AuthorID] != tc.wantHolder || stored[0].SourceOLID != tc.wantSource {
				t.Fatalf("aliases = %+v, %v; want one for %s with source %q", stored, err, tc.wantHolder, tc.wantSource)
			}
		})
	}
}

// Migration 148 marks only the unmarked aliases that match a choice still in
// the review queue.
func TestMigrate148MarksReviewChoices(t *testing.T) {
	ctx := context.Background()
	database, king, hill := reviewChoiceAuthors(t)
	repo := NewAuthorAliasRepo(database)
	reviews := NewABSReviewItemRepo(database)
	for _, name := range []string{"Richard Bachman", "John Swithen"} {
		if err := repo.Create(ctx, &models.AuthorAlias{AuthorID: king.ID, Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.Create(ctx, &models.AuthorAlias{AuthorID: hill.ID, Name: "J. Hillstrom"}); err != nil {
		t.Fatal(err)
	}
	// J. Hillstrom was resolved to King, so Hill's alias is not that choice.
	for _, name := range []string{"Richard Bachman", "J. Hillstrom"} {
		if err := reviews.UpsertPending(ctx, &models.ABSReviewItem{
			SourceID: "default", LibraryID: "lib", ItemID: name, Title: "A Book", PrimaryAuthor: name, ReviewReason: "ambiguous_author", PayloadJSON: "{}",
		}); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(t, database, "UPDATE abs_review_queue SET status = 'approved', resolved_author_foreign_id = 'OL-KING', resolved_author_name = 'Stephen King'")

	mustExec(t, database, "DELETE FROM schema_migrations WHERE version = ?", migrationVersionForTest(t, "148_author_alias_review_choices.sql"))
	if err := migrate(database); err != nil {
		t.Fatalf("migrate 148: %v", err)
	}

	aliases, err := repo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range aliases {
		want := ""
		if alias.Name == "Richard Bachman" {
			want = models.AuthorAliasSourceReview
		}
		if alias.SourceOLID != want {
			t.Errorf("%s: source = %q, want %q", alias.Name, alias.SourceOLID, want)
		}
	}
}
