package newznab

import "testing"

// Prowlarr and Jackett repeat the language attribute, once per language (#4273).
func TestJoinLanguage(t *testing.T) {
	got := ""
	for _, v := range []string{" German ", "", "english", "German", "English"} {
		got = joinLanguage(got, v)
	}
	if got != "German, english" {
		t.Errorf("joinLanguage = %q, want %q", got, "German, english")
	}
}
