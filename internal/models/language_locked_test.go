package models

import (
	"slices"
	"testing"
)

func TestBookWithLockedLanguage(t *testing.T) {
	locked := []string{BookFieldLanguage}
	cases := []struct {
		name    string
		book    Book
		allowed []string
		want    []string
	}{
		{"adds the lock", Book{Language: "es", LockedFields: locked}, []string{"eng"}, []string{"eng", "spa"}},
		{"already allowed", Book{Language: "eng", LockedFields: locked}, []string{"en"}, []string{"en"}},
		{"unlocked", Book{Language: "spa"}, []string{"eng"}, []string{"eng"}},
		{"locked empty", Book{LockedFields: locked}, []string{"eng"}, []string{"eng"}},
		{"any stays open", Book{Language: "spa", LockedFields: locked}, nil, nil},
		{"locked any adds nothing", Book{Language: "any", LockedFields: locked}, []string{"eng"}, []string{"eng"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := slices.Clone(tc.allowed)
			if got := tc.book.WithLockedLanguage(tc.allowed); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
			if !slices.Equal(tc.allowed, before) {
				t.Errorf("input modified: %v", tc.allowed)
			}
		})
	}
}
