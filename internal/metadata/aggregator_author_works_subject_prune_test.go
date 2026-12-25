package metadata

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// The same name outlier prune reads OpenLibrary subjects. Hardcover genres
// replace those subjects on matched works during the merge, and "Christian" or
// "Adventure" carry none of the fiction signals the prune counts, so pruning
// on the merged list let a networking textbook from another Chuck Black back
// in. The prune must judge the primary provider's own subjects (#4652).
func TestAuthorWorksSubjectOutlierPruneUsesPrimarySubjectsNotHardcoverGenres(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL1W", Title: "Kingdom's Dawn", MetadataProvider: "openlibrary", Genres: []string{"Juvenile Fiction", "Christian life, fiction"}},
			{ForeignID: "OL2W", Title: "Kingdom's Hope", MetadataProvider: "openlibrary", Genres: []string{"Fiction, fantasy, general"}},
			{ForeignID: "OL3W", Title: "Rise of the Fallen", MetadataProvider: "openlibrary", Genres: []string{"Adventure and adventurers, fiction", "Christian life, fiction"}},
			{ForeignID: "OL4W", Title: "Software Defined Networks", MetadataProvider: "openlibrary", Genres: []string{
				"Computer networks",
				"Software-defined networking (Computer network technology)",
				"Telecommunications",
			}},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider: mockProvider{name: "hardcover"},
		authorWorksByName: []models.Book{
			{ForeignID: "hc:kingdoms-dawn", Title: "Kingdom's Dawn", MetadataProvider: "hardcover", Genres: []string{"Christian", "Allegory"}},
			{ForeignID: "hc:kingdoms-hope", Title: "Kingdom's Hope", MetadataProvider: "hardcover", Genres: []string{"Christian", "Adventure"}},
			{ForeignID: "hc:rise-of-the-fallen", Title: "Rise of the Fallen", MetadataProvider: "hardcover", Genres: []string{"Adventure"}},
		},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{ForeignID: "OL1480449A", Name: "Chuck Black"})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	byTitle := map[string]models.Book{}
	for _, b := range got {
		byTitle[b.Title] = b
	}
	if _, ok := byTitle["Software Defined Networks"]; ok {
		t.Fatalf("technical same name collision must still be pruned after Hardcover genres replace the subjects, got %v", workTitles(got))
	}
	// The replace itself (#1130) stays: matched works carry Hardcover's genres.
	if g := byTitle["Kingdom's Dawn"].Genres; !slices.Equal(g, []string{"Christian", "Allegory"}) {
		t.Fatalf("Kingdom's Dawn genres = %v, want Hardcover's", g)
	}
}

// The self reference prune keys on the author's own Library of Congress name
// subject, which only OpenLibrary carries; a Hardcover match for the same
// companion guide must not wash that subject out and keep the guide.
func TestAuthorWorksSelfReferencePruneUsesPrimarySubjectsNotHardcoverGenres(t *testing.T) {
	primary := &mockWorksProvider{
		mockProvider: mockProvider{name: "ol", authorWorks: []models.Book{
			{ForeignID: "OL26329568W", Title: "J. R. R. Tolkien Companion and Guide : Volume 2", MetadataProvider: "openlibrary",
				Genres: []string{"Tolkien, j, r. r. (john ronald ruel), 1892-1973", "Authors, english"}},
			{ForeignID: "OL26320AW2", Title: "The Hobbit", MetadataProvider: "openlibrary",
				Genres: []string{"Fiction, fantasy, general"}},
		}},
	}
	hardcover := &mockAuthorWorksByNameProvider{
		mockProvider: mockProvider{name: "hardcover"},
		authorWorksByName: []models.Book{
			{ForeignID: "hc:tolkien-companion-2", Title: "J. R. R. Tolkien Companion and Guide : Volume 2", MetadataProvider: "hardcover", Genres: []string{"Fantasy", "Reference"}},
			{ForeignID: "hc:the-hobbit", Title: "The Hobbit", MetadataProvider: "hardcover", Genres: []string{"Fantasy", "Classics"}},
		},
	}
	agg := &aggregatorCore{requests: &requestCache{},
		primary:   primary,
		enrichers: []Provider{hardcover},
		cache:     newTTLCache(time.Minute),
	}

	got, err := agg.GetAuthorWorksForAuthor(context.Background(), models.Author{
		ForeignID: "OL26320A", Name: "J.R.R. Tolkien", SortName: "Tolkien, J.R.R.",
	})
	if err != nil {
		t.Fatalf("GetAuthorWorksForAuthor: %v", err)
	}
	if len(got) != 1 || got[0].Title != "The Hobbit" {
		t.Fatalf("want only The Hobbit after the self reference prune, got %v", workTitles(got))
	}
	if !slices.Equal(got[0].Genres, []string{"Fantasy", "Classics"}) {
		t.Fatalf("The Hobbit genres = %v, want Hardcover's", got[0].Genres)
	}
}
