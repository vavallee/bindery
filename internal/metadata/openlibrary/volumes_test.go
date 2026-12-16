package openlibrary

import (
	"context"
	"slices"
	"testing"
)

func TestGetAuthorWorks_VolumeSubtitles(t *testing.T) {
	const bareEditions = "/works/OL1W/editions.json"
	tests := []struct {
		name     string
		works    []authorWorkEntry
		editions []editionEntry
		want     []string
	}{
		{
			name: "volumes of one title, one numbered only on its editions",
			works: []authorWorkEntry{
				{Key: "/works/OL2W", Title: "Super Powereds", Subtitle: "Year 2"},
				{Key: "/works/OL1W", Title: "Super Powereds"},
				{Key: "/works/OL3W", Title: "Super Powereds", Subtitle: "Year 3"},
			},
			editions: []editionEntry{{Title: "Super Powereds"}, {Title: "Super Powereds", Subtitle: "Year 1"}},
			want:     []string{"Super Powereds: Year 2", "Super Powereds: Year 1", "Super Powereds: Year 3"},
		},
		{
			name: "bare record whose editions have no number",
			works: []authorWorkEntry{
				{Key: "/works/OL2W", Title: "Super Powereds", Subtitle: "Year 2"},
				{Key: "/works/OL1W", Title: "Super Powereds"},
			},
			editions: []editionEntry{{Title: "Super Powereds"}},
			want:     []string{"Super Powereds", "Super Powereds"},
		},
		{
			name: "duplicate records with ordinary subtitles",
			works: []authorWorkEntry{
				{Key: "/works/OL2W", Title: "Dune", Subtitle: "A Novel"},
				{Key: "/works/OL3W", Title: "Dune", Subtitle: "Unabridged"},
			},
			want: []string{"Dune", "Dune"},
		},
		{
			name: "duplicate records of the same volume",
			works: []authorWorkEntry{
				{Key: "/works/OL2W", Title: "Saga", Subtitle: "Volume 1"},
				{Key: "/works/OL3W", Title: "Saga", Subtitle: "volume 1"},
			},
			want: []string{"Saga", "Saga"},
		},
		{
			name:  "numbered subtitle on a title no other work has",
			works: []authorWorkEntry{{Key: "/works/OL2W", Title: "Saga", Subtitle: "Volume 1"}},
			want:  []string{"Saga"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newClientWithPaths(t, map[string]interface{}{
				"/authors/OL9A/works.json": jsonStr(authorWorksResponse{Size: len(tt.works), Entries: tt.works}),
				"/search.json":             jsonStr(searchRespForAuthor{}),
				bareEditions:               jsonStr(editionsResponse{Entries: tt.editions}),
			})

			books, err := c.GetAuthorWorks(context.Background(), "OL9A")
			if err != nil {
				t.Fatalf("GetAuthorWorks: %v", err)
			}

			got := make([]string, len(books))
			for i, b := range books {
				got[i] = b.Title
				if b.SortTitle != b.Title {
					t.Errorf("sort title %q does not follow title %q", b.SortTitle, b.Title)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("titles = %q, want %q", got, tt.want)
			}
		})
	}
}
