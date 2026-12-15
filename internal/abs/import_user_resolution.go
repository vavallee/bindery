package abs

import (
	"context"

	"github.com/vavallee/bindery/internal/models"
)

// linkStillHolds reports whether a stored link from this ABS author to author
// can still be followed: the names agree, or the user chose the pair.
func (i *Importer) linkStillHolds(ctx context.Context, cfg ImportConfig, libraryID, name string, author *models.Author, matcher *authorMatcher) (bool, error) {
	matches, err := matcher.authorMatchesABSName(ctx, author, name)
	if err != nil || matches {
		return matches, err
	}
	return i.userResolvedAuthor(ctx, cfg, libraryID, name, author)
}

// userResolvedAuthor reports whether the user picked author for this ABS name
// in the review queue. Such a choice holds whatever the two names look like: a
// pen name, or an initial the name matcher will not settle on its own. The
// evidence is the resolved review row, not an alias, because an alias with no
// source does not say who wrote it.
func (i *Importer) userResolvedAuthor(ctx context.Context, cfg ImportConfig, libraryID, name string, author *models.Author) (bool, error) {
	if i.reviews == nil || author == nil {
		return false, nil
	}
	picked, err := i.reviews.ResolvedAuthorForeignIDs(ctx, cfg.SourceID, libraryID, name)
	if err != nil {
		return false, err
	}
	for _, foreignID := range picked {
		// The lookup resolveManualAuthor used when it applied the choice.
		chosen, err := i.authors.GetByAnyForeignID(ctx, foreignID)
		if err != nil {
			return false, err
		}
		if chosen != nil && chosen.ID == author.ID {
			return true, nil
		}
	}
	return false, nil
}
