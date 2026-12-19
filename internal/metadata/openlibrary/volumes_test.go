package openlibrary

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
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
			// The plain title is what reaches the catalogue sync here, which
			// keeps it apart from the numbered ones:
			// TestFetchAuthorBooks_BareRecordBesideNumberedVolumes in internal/api.
			name: "bare record without a number beside two numbered ones",
			works: []authorWorkEntry{
				{Key: "/works/OL2W", Title: "Super Powereds", Subtitle: "Year 2"},
				{Key: "/works/OL1W", Title: "Super Powereds"},
				{Key: "/works/OL3W", Title: "Super Powereds", Subtitle: "Year 3"},
			},
			editions: []editionEntry{{Title: "Super Powereds"}},
			want:     []string{"Super Powereds: Year 2", "Super Powereds", "Super Powereds: Year 3"},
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

// Every record without a subtitle is looked up, not only a lone one.
func TestGetAuthorWorks_VolumeSubtitles_SeveralBareRecords(t *testing.T) {
	works := []authorWorkEntry{
		{Key: "/works/OL1W", Title: "Super Powereds"},
		{Key: "/works/OL2W", Title: "Super Powereds"},
		{Key: "/works/OL3W", Title: "Super Powereds", Subtitle: "Year 3"},
	}
	c := newClientWithPaths(t, map[string]interface{}{
		"/authors/OL9A/works.json":  jsonStr(authorWorksResponse{Size: len(works), Entries: works}),
		"/search.json":              jsonStr(searchRespForAuthor{}),
		"/works/OL1W/editions.json": jsonStr(editionsResponse{Entries: []editionEntry{{Subtitle: "Year 1"}}}),
		"/works/OL2W/editions.json": jsonStr(editionsResponse{Entries: []editionEntry{{Title: "Super Powereds"}, {Subtitle: "Year 2"}}}),
	})

	books, err := c.GetAuthorWorks(context.Background(), "OL9A")
	if err != nil {
		t.Fatalf("GetAuthorWorks: %v", err)
	}
	got := make([]string, len(books))
	for i, b := range books {
		got[i] = b.Title
	}
	want := []string{"Super Powereds: Year 1", "Super Powereds: Year 2", "Super Powereds: Year 3"}
	if !slices.Equal(got, want) {
		t.Errorf("titles = %q, want %q", got, want)
	}
}

// A failed editions read leaves the record on the plain title and says so at
// a level an operator sees.
func TestGetAuthorWorks_VolumeSubtitles_EditionsErrorIsLogged(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	works := []authorWorkEntry{
		{Key: "/works/OL1W", Title: "Super Powereds"},
		{Key: "/works/OL2W", Title: "Super Powereds", Subtitle: "Year 2"},
		{Key: "/works/OL3W", Title: "Super Powereds", Subtitle: "Year 3"},
	}
	c := newClientWithStatus(t, map[string]interface{}{
		"/authors/OL9A/works.json":  jsonStr(authorWorksResponse{Size: len(works), Entries: works}),
		"/search.json":              jsonStr(searchRespForAuthor{}),
		"/works/OL1W/editions.json": "{}",
	}, map[string]int{"/works/OL1W/editions.json": http.StatusInternalServerError})

	books, err := c.GetAuthorWorks(context.Background(), "OL9A")
	if err != nil {
		t.Fatalf("GetAuthorWorks: %v", err)
	}
	got := make([]string, len(books))
	for i, b := range books {
		got[i] = b.Title
	}
	want := []string{"Super Powereds", "Super Powereds: Year 2", "Super Powereds: Year 3"}
	if !slices.Equal(got, want) {
		t.Errorf("titles = %q, want %q", got, want)
	}
	if out := logs.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "work=OL1W") {
		t.Errorf("the failed editions read was not logged at WARN with the work id; log:\n%s", out)
	}
}

// The edition lookups one title can cost are capped, and each asks for a wide
// sample: the number can sit past the first few editions.
func TestGetAuthorWorks_VolumeSubtitles_LookupCapAndSample(t *testing.T) {
	works := []authorWorkEntry{
		{Key: "/works/OL100W", Title: "Super Powereds", Subtitle: "Year 1"},
	}
	var mu sync.Mutex
	var asked []string
	handlers := map[string]interface{}{"/search.json": jsonStr(searchRespForAuthor{})}
	// Seven records without a subtitle; the edition that numbers each one is
	// the 20th of its list.
	for n := 2; n <= 8; n++ {
		id := fmt.Sprintf("OL%dW", 100+n)
		works = append(works, authorWorkEntry{Key: "/works/" + id, Title: "Super Powereds"})
		entries := make([]editionEntry, 19, 20)
		entries = append(entries, editionEntry{Subtitle: fmt.Sprintf("Year %d", n)})
		handlers["/works/"+id+"/editions.json"] = func(r *http.Request) string {
			mu.Lock()
			asked = append(asked, r.URL.Path)
			mu.Unlock()
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			return jsonStr(editionsResponse{Entries: entries[:min(limit, len(entries))]})
		}
	}
	handlers["/authors/OL9A/works.json"] = jsonStr(authorWorksResponse{Size: len(works), Entries: works})
	c := newClientWithPaths(t, handlers)

	books, err := c.GetAuthorWorks(context.Background(), "OL9A")
	if err != nil {
		t.Fatalf("GetAuthorWorks: %v", err)
	}
	got := make([]string, len(books))
	for i, b := range books {
		got[i] = b.Title
	}
	want := []string{
		"Super Powereds: Year 1",
		"Super Powereds: Year 2", "Super Powereds: Year 3", "Super Powereds: Year 4",
		"Super Powereds: Year 5", "Super Powereds: Year 6",
		// Past the cap: not looked up, so they keep the plain title.
		"Super Powereds", "Super Powereds",
	}
	if !slices.Equal(got, want) {
		t.Errorf("titles = %q, want %q", got, want)
	}
	if len(asked) != 5 {
		t.Errorf("edition lookups = %d %q, want 5", len(asked), asked)
	}
}
