package importer

import (
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// #4640: a download naming both an audio and an ebook container is filed as an
// audiobook when the title marks itself as one, and an ASIN is such a mark. An
// all capitals word starting with B ("BEGINNINGS") was read as an ASIN and
// tipped an ebook release with an audio extra into the audiobook slot. Only a
// real ASIN, which holds a digit, marks the title now.
func TestFormatForRelease_LookalikeASINIsNotAnAudiobookMark(t *testing.T) {
	cases := []struct {
		title string
		want  string
	}{
		{"Stephen King - BEGINNINGS (2024) EPUB + MP3", ""},
		{"Stephen King - Beginnings [B0CW1JX2T5] EPUB + MP3", models.MediaTypeAudiobook},
	}
	for _, tc := range cases {
		if got := formatForRelease(&models.Download{Title: tc.title}); got != tc.want {
			t.Errorf("formatForRelease(%q) = %q, want %q", tc.title, got, tc.want)
		}
	}
}
