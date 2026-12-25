package metadata

import (
	"slices"

	"github.com/vavallee/bindery/internal/models"
)

// snapshotPrimarySubjects records each primary work's own genres (for
// OpenLibrary, its subjects) by foreign id, before a Hardcover supplement
// replaces them in mergeAuthorWorkMetadata.
func snapshotPrimarySubjects(primary []models.Book) map[string][]string {
	subjects := make(map[string][]string, len(primary))
	for _, b := range primary {
		if b.ForeignID != "" {
			subjects[b.ForeignID] = slices.Clone(b.Genres)
		}
	}
	return subjects
}

// pruneAuthorWorksOnPrimarySubjects runs the subject based prunes
// (pruneAuthorWorkSubjectOutliers, pruneAuthorWorkSelfReference) against the
// primary provider's own subjects rather than the merged genres.
//
// Both prunes read OpenLibrary's subject vocabulary: "fiction" style catalogue
// signals, networking textbook subjects, and the author's Library of Congress
// name authority string. A Hardcover supplement replaces those subjects with
// its own genres on every matched work (#1130), and "Mystery" or "Christian"
// carry no fiction signal while no Hardcover genre is a LoC name, so judging
// the merged list let same name collisions and companion guides back in once
// Hardcover genres reached author refreshes (#4652). Works only a supplement
// listed are judged with no subjects, which is what they had before Hardcover
// genres arrived, so they are never pruned here.
//
// The prunes decide on a throwaway view and the real rows keep their merged
// genres.
func pruneAuthorWorksOnPrimarySubjects(books []models.Book, primarySubjects map[string][]string, author models.Author) []models.Book {
	view := make([]models.Book, len(books))
	for i, b := range books {
		view[i] = models.Book{ID: int64(i), ForeignID: b.ForeignID, Title: b.Title, Genres: primarySubjects[b.ForeignID]}
	}
	view = pruneAuthorWorkSubjectOutliers(view)
	view = pruneAuthorWorkSelfReference(view, author)
	if len(view) == len(books) {
		return books
	}
	kept := make([]models.Book, 0, len(view))
	for _, v := range view {
		kept = append(kept, books[v.ID])
	}
	return kept
}
