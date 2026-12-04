package abs

import (
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// --- metadata conflicts --------------------------------------------------------

func TestConflictFieldLabel(t *testing.T) {
	if got := ConflictFieldLabel("image_url"); got != "Cover" {
		t.Errorf("label = %q", got)
	}
	if got := ConflictFieldLabel("mystery"); got != "mystery" {
		t.Errorf("unknown label = %q, want the field name", got)
	}
}

func TestAuthorConflictValues_RoundTrip(t *testing.T) {
	if SerializeAuthorConflictValue(nil, "description") != "" {
		t.Error("nil author serialised to non-empty")
	}
	if err := ApplyAuthorConflictValue(nil, "description", "x"); err == nil {
		t.Error("nil author apply should fail")
	}
	a := &models.Author{}
	for field, value := range map[string]string{
		"image_url":      "https://img/x.jpg",
		"disambiguation": "the poet",
		"sort_name":      "Doe, Jane",
	} {
		if err := ApplyAuthorConflictValue(a, field, "  "+value+"  "); err != nil {
			t.Fatalf("apply %s: %v", field, err)
		}
		if got := SerializeAuthorConflictValue(a, field); got != value {
			t.Errorf("%s round trip = %q, want %q", field, got, value)
		}
	}
	if err := ApplyAuthorConflictValue(a, "description", "A writer."); err != nil || a.Description == "" {
		t.Errorf("description apply err=%v value=%q", err, a.Description)
	}
	if err := ApplyAuthorConflictValue(a, "bogus", "x"); err == nil {
		t.Error("unsupported field accepted")
	}
	if SerializeAuthorConflictValue(a, "bogus") != "" {
		t.Error("unknown field serialised to non-empty")
	}
}

func TestBookConflictValues_RoundTrip(t *testing.T) {
	if SerializeBookConflictValue(nil, "language") != "" {
		t.Error("nil book serialised to non-empty")
	}
	if err := ApplyBookConflictValue(nil, "language", "en"); err == nil {
		t.Error("nil book apply should fail")
	}
	b := &models.Book{}
	cases := []struct{ field, in, want string }{
		{"image_url", " https://img/c.png ", "https://img/c.png"},
		{"original_title", " Orig ", "Orig"},
		{"release_date", "2021-03-04", "2021-03-04"},
		{"release_date", "2020-01-02T23:30:00-05:00", "2020-01-03"},
		{"language", " ENG ", "eng"},
		// #3086. A conflict recorded before the upgrade still holds the
		// spelling its source used; applying it stores the normalized code.
		{"language", "en", "eng"},
		{"language", "English", "eng"},
		{"average_rating", " 4.25 ", "4.25"},
		{"ratings_count", " 120 ", "120"},
		{"description", "Some <b>text</b>", SerializeBookConflictValue(&models.Book{Description: "Some <b>text</b>"}, "description")},
	}
	for _, tc := range cases {
		if err := ApplyBookConflictValue(b, tc.field, tc.in); err != nil {
			t.Fatalf("apply %s: %v", tc.field, err)
		}
		if got := SerializeBookConflictValue(b, tc.field); got != tc.want {
			t.Errorf("%s(%q) round trip = %q, want %q", tc.field, tc.in, got, tc.want)
		}
	}
	// Unparseable or blank numeric/date values clear the field.
	for _, tc := range []struct{ field, in string }{
		{"release_date", "next spring"},
		{"release_date", "  "},
		{"average_rating", "lots"},
		{"average_rating", ""},
		{"ratings_count", "1.5"},
		{"ratings_count", " "},
	} {
		if err := ApplyBookConflictValue(b, tc.field, tc.in); err != nil {
			t.Fatalf("apply %s: %v", tc.field, err)
		}
		if got := SerializeBookConflictValue(b, tc.field); got != "" {
			t.Errorf("%s(%q) = %q, want cleared", tc.field, tc.in, got)
		}
	}
	if err := ApplyBookConflictValue(b, "bogus", "x"); err == nil {
		t.Error("unsupported field accepted")
	}
	if SerializeBookConflictValue(b, "bogus") != "" {
		t.Error("unknown field serialised to non-empty")
	}
}
