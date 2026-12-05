package newznab

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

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

// The parser keeps every repeat: keeping only the last would read a German and
// English release as English alone.
func TestSearch_KeepsRepeatedLanguageAttributes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel><item>
<title>Writer - Title</title><guid>g</guid><link>http://example.invalid/g</link>
<newznab:attr name="language" value="German"/><newznab:attr name="language" value="English"/>
</item></channel></rss>`))
	}))
	defer srv.Close()

	got, err := testNew(srv.URL, "k").Search(context.Background(), "title", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Language != "German, English" {
		t.Fatalf("results = %+v, want one with both languages", got)
	}
}
