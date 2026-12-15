package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func assertNoDashes(t *testing.T, msg string) {
	t.Helper()
	for _, bad := range []string{"\u2012", "\u2013", "\u2014", "\u2015", "\u2212", "--"} {
		if strings.Contains(msg, bad) {
			t.Errorf("message contains %q:\n%s", bad, msg)
		}
	}
}

func dryRun(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(append([]string{"-root", "testdata"}, args...), "", &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestFixedPost(t *testing.T) {
	got := dryRun(t, "-post", "fixed", "-version", "v9.1.0")
	want := "**Fixed in v9.1.0, please try it**\n\n" +
		"- Covers load again, even behind a proxy (#11, #12). Thanks alice\n" +
		"- Pages 3 to 5 import with `force`, see the guide (#13). Thanks bob, carol-d\n" +
		"- Pinging everyone does nothing $(touch pwned) (#14)\n\n" +
		"If you reported one of these, update and give it a go. Still broken? Reply on the issue or post in #bug-reports.\n" +
		"<https://github.com/vavallee/bindery/releases/tag/v9.1.0>\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	assertNoDashes(t, got)
}

func TestFixedPostWithoutFixes(t *testing.T) {
	if got := dryRun(t, "-post", "fixed", "-version", "v9.0.0"); got != "Nothing to post.\n" {
		t.Errorf("got %q", got)
	}
}

func TestPreviewPost(t *testing.T) {
	got := dryRun(t, "-post", "preview")
	for _, want := range []string{
		"not in a release yet",
		"- A passing Test now clears the old error (#100)\n",
		"- Reuse recent searches to make fewer requests (#103)\n",
		"ghcr.io/vavallee/bindery:development",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, not := range []string{"#997", "#101", "#102", "Go 1.99", "dave", "@"} {
		if strings.Contains(got, not) {
			t.Errorf("unexpected %q in:\n%s", not, got)
		}
	}
	assertNoDashes(t, got)
}

func TestPreviewPostNothingUserFacing(t *testing.T) {
	msg := previewMessage([]string{
		"### Docs\n- **A guide** (#1).\n",
		"### Changed\n- **Web dependency updates** (#2).\n",
		"### Security\n- **A fix not yet released** (#3).\n",
	})
	if msg != "" {
		t.Errorf("want no post, got:\n%s", msg)
	}
}

func TestLongPostCutsWholeEntries(t *testing.T) {
	var fragments []string
	for i := range 60 {
		fragments = append(fragments, "### Fixed\n- **"+strings.Repeat("long 📚 ", 10)+"end** (#"+strconv.Itoa(1000+i)+").\n")
	}
	msg := previewMessage(fragments)
	if length(msg) > discordLimit {
		t.Fatalf("length %d over %d", length(msg), discordLimit)
	}
	kept := 0
	for _, line := range strings.Split(msg, "\n") {
		if strings.HasPrefix(line, "- ") {
			kept++
			if !strings.Contains(line, "end (#") {
				t.Errorf("entry cut in the middle: %q", line)
			}
		}
	}
	if want := "And " + strconv.Itoa(60-kept) + " more"; kept == 0 || !strings.Contains(msg, want) {
		t.Errorf("kept %d, missing %q:\n%s", kept, want, msg)
	}
	if !strings.HasSuffix(msg, "/tree/main/changelog.d>") {
		t.Errorf("link missing:\n%s", msg)
	}
}

// The real files must parse: a format change would otherwise only show up
// after a release.
func TestRepositoryFiles(t *testing.T) {
	root := filepath.Join("..", "..")
	changelog, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := fixedMessage(string(changelog), "v1.56.0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "(#4264). Thanks ianepreston") || length(msg) > discordLimit {
		t.Errorf("unexpected post for v1.56.0:\n%s", msg)
	}
	assertNoDashes(t, msg)
	if _, err := build(root, "preview", ""); err != nil {
		t.Fatal(err)
	}
}

func TestSendDisallowsMentions(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	var out bytes.Buffer
	if err := run([]string{"-root", "testdata", "-post", "preview", "-dry-run=false"}, srv.URL, &out); err != nil {
		t.Fatal(err)
	}
	mentions, _ := body["allowed_mentions"].(map[string]any)
	parse, ok := mentions["parse"].([]any)
	if !ok || len(parse) != 0 {
		t.Errorf("allowed_mentions = %v", body["allowed_mentions"])
	}
	if content, _ := body["content"].(string); !strings.Contains(content, "#100") {
		t.Errorf("content = %q", content)
	}
}

func TestDryRunAndMissingWebhookSendNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a request was sent")
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := run([]string{"-root", "testdata", "-post", "preview"}, srv.URL, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-root", "testdata", "-post", "preview", "-dry-run=false"}, "", &out); err != nil {
		t.Fatal(err)
	}
}

func TestSendErrorsNeverCarryTheWebhook(t *testing.T) {
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer refused.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for _, webhook := range []string{refused.URL + "/s3cret", closed.URL + "/s3cret", "http://[bad/s3cret"} {
		err := send(context.Background(), webhook, "hi")
		if err == nil {
			t.Fatalf("no error for %s", webhook)
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("error leaks the webhook: %v", err)
		}
	}
}

func TestBadArguments(t *testing.T) {
	for _, args := range [][]string{
		{"-post", "other"},
		{"-post", "fixed", "-version", "v1; rm"},
		{"-post", "fixed", "-version", "v0.0.1"},
	} {
		if err := run(append([]string{"-root", "testdata"}, args...), "", io.Discard); err == nil {
			t.Errorf("no error for %v", args)
		}
	}
}
