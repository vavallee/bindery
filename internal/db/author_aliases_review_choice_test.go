package db

import (
	"context"
	"database/sql"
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

func TestSaveReviewChoice(t *testing.T) {
	t.Parallel()
	const name = "Richard Bachman"
	for _, tc := range []struct {
		name         string
		heldByTarget bool
		source       string
		wantSaved    bool
		wantSource   string
	}{
		{name: "marks the author's unmarked alias", heldByTarget: true, wantSaved: true, wantSource: models.AuthorAliasSourceReview},
		{name: "keeps the author's provider id", heldByTarget: true, source: "OL-OLD", wantSaved: true, wantSource: "OL-OLD"},
		{name: "replaces an earlier choice", source: models.AuthorAliasSourceReview, wantSaved: true, wantSource: models.AuthorAliasSourceReview},
		{name: "leaves another author's alias", source: "OL-OLD", wantSource: "OL-OLD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			database, king, hill := reviewChoiceAuthors(t)
			repo := NewAuthorAliasRepo(database)
			holder := hill.ID
			if tc.heldByTarget {
				holder = king.ID
			}
			if err := repo.Create(ctx, &models.AuthorAlias{AuthorID: holder, Name: name, SourceOLID: tc.source}); err != nil {
				t.Fatal(err)
			}

			saved, err := repo.SaveReviewChoice(ctx, king.ID, name)
			if err != nil || saved != tc.wantSaved {
				t.Fatalf("SaveReviewChoice = %v, %v; want %v", saved, err, tc.wantSaved)
			}

			wantAuthor := holder
			if tc.wantSaved {
				wantAuthor = king.ID
			}
			aliases, err := repo.List(ctx)
			if err != nil || len(aliases) != 1 || aliases[0].AuthorID != wantAuthor || aliases[0].SourceOLID != tc.wantSource {
				t.Fatalf("aliases = %+v, %v; want one for author %d with source %q", aliases, err, wantAuthor, tc.wantSource)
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
