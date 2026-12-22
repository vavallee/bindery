package abs

import (
	"context"

	"github.com/vavallee/bindery/internal/models"
)

// relinkBlocker says why book cannot take full's upstream id as its own, or
// returns "" when it can. Another local book already holding the id blocks it.
// So does a tombstone: a relink writes foreign_id directly, not through
// BookRepo.Create, so a book merged away by hand (#1358) is asked here, or the
// merged book would come back as a second row.
func (i *Importer) relinkBlocker(ctx context.Context, book, full *models.Book) (string, error) {
	existing, err := i.books.GetByForeignID(ctx, full.ForeignID)
	if err != nil {
		return "", err
	}
	if existing != nil && existing.ID != book.ID {
		return "book relink skipped: upstream book already exists locally", nil
	}
	merged, err := i.books.IsMergedAway(ctx, book.OwnerUserID, full.ForeignID, full.HardcoverForeignID)
	if err != nil {
		return "", err
	}
	if merged {
		return "book relink skipped: upstream book was merged into another book", nil
	}
	return "", nil
}
