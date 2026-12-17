package abs

import (
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
)

// mergePlannedCandidates adds the planned (dry run only) books that describe
// the same work as title to the stored candidates, keeping the stored lookup's
// rule that an exact title match shadows a subtitle-divergent one.
func mergePlannedCandidates(stored []models.Book, planned []*plannedBook, title string, incomingSeries []NormalizedSeries) []models.Book {
	// The stored lookup refuses the plain title against a numbered title of a
	// set (indexer.VolumeSets, #4500). Planned books get the same rule, judged
	// on the titles this call can see.
	sets := indexer.NewVolumeSets()
	sets.Add(title)
	for _, b := range stored {
		sets.Add(b.Title)
	}
	for _, p := range planned {
		sets.Add(p.book.Title)
	}
	var exact, near []models.Book
	for _, b := range stored {
		switch indexer.CompareTitles(title, b.Title) {
		case indexer.TitlesSame:
			exact = append(exact, b)
		case indexer.TitlesNeedCorroboration:
			near = append(near, b)
		}
	}
	for _, p := range planned {
		if len(incomingSeries) > 0 && seriesConflictWith(p.seriesTitle, p.seriesSequence, incomingSeries) {
			continue
		}
		switch indexer.CompareTitles(title, p.book.Title) {
		case indexer.TitlesSame:
			exact = append(exact, *p.book)
		case indexer.TitlesNeedCorroboration:
			if sets.Separates(title, p.book.Title) {
				continue
			}
			near = append(near, *p.book)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return near
}
