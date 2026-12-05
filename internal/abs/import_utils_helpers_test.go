package abs

import (
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func TestCovImpImportUtils(t *testing.T) {
	t.Parallel()
	if got := authorExternalID(NormalizedAuthor{Name: "Andy Weir"}); !strings.HasPrefix(got, "name:") {
		t.Fatalf("authorExternalID without id = %q, want name-derived", got)
	}
	if got := parseABSDate("", "abc"); got != nil {
		t.Fatalf("parseABSDate bad year = %v", got)
	}
	if got := parseABSDate("not a date", "1999"); got == nil || got.Year() != 1999 {
		t.Fatalf("parseABSDate year fallback = %v", got)
	}
	if got := parseABSDate("2020-3-4", ""); got == nil || got.Month() != 3 || got.Day() != 4 {
		t.Fatalf("parseABSDate short layout = %v", got)
	}
	for _, tc := range []struct{ cur, next, want string }{
		{"", models.MediaTypeEbook, models.MediaTypeEbook},
		{models.MediaTypeEbook, models.MediaTypeEbook, models.MediaTypeEbook},
		{models.MediaTypeEbook, models.MediaTypeAudiobook, models.MediaTypeBoth},
		{models.MediaTypeAudiobook, models.MediaTypeBoth, models.MediaTypeBoth},
		{models.MediaTypeEbook, "mystery", models.MediaTypeEbook},
	} {
		if got := mergeMediaType(tc.cur, tc.next); got != tc.want {
			t.Fatalf("mergeMediaType(%q,%q) = %q, want %q", tc.cur, tc.next, got, tc.want)
		}
	}
	if got := deriveEditionFormats(NormalizedLibraryItem{}); len(got) != 1 || got[0] != models.MediaTypeAudiobook {
		t.Fatalf("deriveEditionFormats(empty) = %v, want audiobook fallback", got)
	}
	if got := cleanStrings([]string{" a ", "", "A", "b"}); strings.Join(got, ",") != "a,b" {
		t.Fatalf("cleanStrings = %v", got)
	}
	if primaryAuthorName(NormalizedLibraryItem{}) != "" {
		t.Fatal("primaryAuthorName of authorless item must be empty")
	}
	ids := itemFileIDs(NormalizedLibraryItem{
		AudioFiles: []NormalizedAudioFile{{Path: " /a.m4b "}, {}},
		EbookPath:  "/b.epub",
	})
	if strings.Join(ids, ",") != "audio:/a.m4b,ebook:/b.epub" {
		t.Fatalf("itemFileIDs = %v", ids)
	}
	if firstNonEmpty("", "  ") != "" {
		t.Fatal("firstNonEmpty of blanks must be empty")
	}
}
