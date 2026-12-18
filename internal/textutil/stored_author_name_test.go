package textutil

import "testing"

func TestStoredAuthorNameTrusted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"R. Salvatore", "R.A. Salvatore", true},
		{"Ф. Достоевский", "Фёдор Достоевский", true},
		{"RR Haywood", "R.R. Haywood", true},
		{"Richard Bachman", "Stephen King", false},
		{"Richard Bachman", "Joe Hill", false},
	} {
		if got := StoredAuthorNameTrusted(tc.a, tc.b); got != tc.want {
			t.Errorf("StoredAuthorNameTrusted(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestNormalizedAuthorInitialVariantMatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"a weir", "andy weir", true},
		{"andy weir", "a weir", true},
		{"andy weir", "andy weir", false},
		{"andy weir", "bob weir", false},
		{"a b weir", "andy weir", false},
		{"", "", false},
	} {
		if got := normalizedAuthorInitialVariantMatch(tc.a, tc.b); got != tc.want {
			t.Errorf("normalizedAuthorInitialVariantMatch(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
