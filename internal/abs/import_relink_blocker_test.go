package abs

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// relinkBlocker decides whether an ABS book may take an upstream id as its own
// (#1358). The three reasons it can refuse are pinned one by one, each with a
// control that is allowed through, so a guard cannot be dropped unnoticed.
func TestRelinkBlocker(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if _, err := database.Exec(`INSERT INTO users (id, username, password_hash) VALUES (7, 'alice', 'x'), (8, 'bob', 'x')`); err != nil {
		t.Fatal(err)
	}
	authors, books := db.NewAuthorRepo(database), db.NewBookRepo(database)
	author := &models.Author{ForeignID: "OL-RB-A", Name: "Jane Austen", SortName: "Austen, Jane", Monitored: true, MetadataProvider: "openlibrary"}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	mk := func(fid string, owner int64) *models.Book {
		b := &models.Book{ForeignID: fid, AuthorID: author.ID, Title: fid, SortTitle: fid, Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "openlibrary", MediaType: models.MediaTypeEbook, Monitored: true, OwnerUserID: owner}
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	merge := func(winner, loser *models.Book) {
		if _, err := books.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	i := &Importer{books: books}
	blocker := func(book *models.Book, upstream string, hardcover string) string {
		t.Helper()
		msg, err := i.relinkBlocker(ctx, book, &models.Book{ForeignID: upstream, HardcoverForeignID: hardcover})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	n := 0
	placeholder := func(owner int64) *models.Book {
		n++
		return mk(fmt.Sprintf("abs:book:rb:%d", n), owner)
	}

	t.Run("another local book already holds the id", func(t *testing.T) {
		mk("OL-HELD", 0)
		if msg := blocker(placeholder(0), "OL-HELD", ""); !strings.Contains(msg, "already exists locally") {
			t.Errorf("message = %q, want the existing holder reported", msg)
		}
		if msg := blocker(placeholder(0), "OL-FREE", ""); msg != "" {
			t.Errorf("a free id was blocked: %q", msg)
		}
	})

	t.Run("a Hardcover id that was merged away", func(t *testing.T) {
		winner, loser := mk("OL-HC-W", 0), mk("hc:9", 0)
		merge(winner, loser)
		// The upstream id is free and untombstoned, only the Hardcover id is.
		if msg := blocker(placeholder(0), "OL-HC-NEW", "hc:9"); !strings.Contains(msg, "merged") {
			t.Errorf("message = %q, want the merged Hardcover id to block the relink", msg)
		}
		if msg := blocker(placeholder(0), "OL-HC-NEW", "hc:10"); msg != "" {
			t.Errorf("an unrelated Hardcover id was blocked: %q", msg)
		}
	})

	t.Run("tombstone scope follows the book's owner", func(t *testing.T) {
		merge(mk("OL-U7-W", 7), mk("OL-U7-L", 7))
		if msg := blocker(placeholder(7), "OL-U7-L", ""); !strings.Contains(msg, "merged") {
			t.Errorf("owner 7: message = %q, want blocked by their own tombstone", msg)
		}
		if msg := blocker(placeholder(8), "OL-U7-L", ""); msg != "" {
			t.Errorf("owner 8 was blocked by another user's tombstone: %q", msg)
		}
		merge(mk("OL-SH-W", 0), mk("OL-SH-L", 0))
		for _, owner := range []int64{0, 7, 8} {
			if msg := blocker(placeholder(owner), "OL-SH-L", ""); !strings.Contains(msg, "merged") {
				t.Errorf("owner %d: message = %q, want blocked by the shared tombstone", owner, msg)
			}
		}
	})
}
