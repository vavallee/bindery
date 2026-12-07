package scheduler

import (
	"context"
	"slices"
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// A book whose language the user locked is searched for in that language too,
// the same rule the import check applies (#4383). The lock adds to the allowed
// set and never narrows it, and an unlocked book language adds nothing.
func TestSearchAndGrabFormat_LockedBookLanguage(t *testing.T) {
	const (
		spa = "Il.Libro.SPANISH.epub"
		eng = "Il.Libro.ENGLISH.epub"
		ger = "Il.Libro.GERMAN.epub"
	)
	cases := []struct {
		name      string
		profile   string
		preferred string
		locked    bool
		release   string
		attr      string
		wantGrab  bool
		wantCrit  []string
	}{
		{"locked language grabbed", "eng", "", true, spa, "", true, []string{"eng", "spa"}},
		{"indexer attribute in the locked language", "eng", "", true, "Il.Libro.epub", "Spanish", true, []string{"eng", "spa"}},
		{"profile language still grabbed", "eng", "", true, eng, "", true, []string{"eng", "spa"}},
		{"a third language still dropped", "eng", "", true, ger, "", false, []string{"eng", "spa"}},
		{"unlocked language adds nothing", "eng", "", false, spa, "", false, []string{"eng"}},
		{"any language profile stays open", "any", "", true, ger, "", true, nil},
		{"preferred English plus lock", "any", "en", true, spa, "", true, nil},
		{"preferred English still drops a third", "any", "en", true, ger, "", false, nil},
		{"preferred English without a lock", "any", "en", false, spa, "", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, ss, downloads, book := languageFixture(t, tc.profile, []newznab.SearchResult{
				{GUID: "g", Title: tc.release, Language: tc.attr, NZBURL: "http://127.0.0.1:1/1", Protocol: "usenet"},
			})
			if tc.preferred != "" {
				if err := s.settings.Set(ctx, "search.preferredLanguage", tc.preferred); err != nil {
					t.Fatalf("set preferred language: %v", err)
				}
			}
			book.Language = "spa"
			if tc.locked {
				book.LockField(models.BookFieldLanguage)
			}

			s.searchAndGrabFormat(ctx, book, models.MediaTypeEbook, nil)

			if got := ss.lastCrit.AllowedLanguages; !slices.Equal(got, tc.wantCrit) {
				t.Errorf("criteria languages = %v, want %v", got, tc.wantCrit)
			}
			rows, err := downloads.List(ctx)
			if err != nil {
				t.Fatalf("downloads list: %v", err)
			}
			if got := len(rows) == 1; got != tc.wantGrab {
				t.Errorf("grabbed = %v, want %v", got, tc.wantGrab)
			}
		})
	}
}
