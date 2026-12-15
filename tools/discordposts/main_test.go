package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func assertNoDashes(t *testing.T, msg string) {
	t.Helper()
	prose := regexp.MustCompile("`[^`]*`").ReplaceAllString(msg, "")
	for _, bad := range []string{"\u2012", "\u2013", "\u2014", "\u2015", "--"} {
		if strings.Contains(prose, bad) {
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
		"- Pages 3 to 5 import with `--force`, see the guide (#13). Thanks bob, carol-d\n" +
		"- Pinging everyone does nothing $(touch pwned) (#14)\n" +
		"- Covers load again, second part (#11). Thanks zed\n" +
		"- Unspaced a, b and a-b and x minus 5 (#20). Thanks erin\n\n" +
		"If you reported one of these, update and give it a go. Still broken? Reply on the issue or post in the bug reports forum.\n" +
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
	got := dryRun(t, "-post", "preview", "-all")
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
	for _, not := range []string{"#997", "#101", "#102", "#104", "#105", "#106", "#107", "#108", "Go 1.99", "dave", "@"} {
		if strings.Contains(got, not) {
			t.Errorf("unexpected %q in:\n%s", not, got)
		}
	}
	assertNoDashes(t, got)
}

func TestPreviewPostNothingUserFacing(t *testing.T) {
	m := previewMarker + "\n"
	msg := previewMessage([]string{
		m + "### Docs\n- **A guide** (#1).\n",
		m + "### Changed\n- **Web dependency updates** (#2).\n",
		m + "### Security\n- **A fix not yet released** (#3).\n",
	}, nil)
	if msg != "" {
		t.Errorf("want no post, got:\n%s", msg)
	}
}

func TestLongPostCutsWholeEntries(t *testing.T) {
	var fragments []string
	for i := range 60 {
		fragments = append(fragments, previewMarker+"\n### Fixed\n- **"+strings.Repeat("long 📚 ", 10)+"end** (#"+strconv.Itoa(1000+i)+").\n")
	}
	msg := previewMessage(fragments, nil)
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
	if _, err := build(root, "preview", "", true, true); err != nil {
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
	if err := run([]string{"-root", "testdata", "-post", "preview", "-all", "-dry-run=false"}, srv.URL, &out); err != nil {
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
	if err := run([]string{"-root", "testdata", "-post", "preview", "-all"}, srv.URL, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-root", "testdata", "-post", "preview", "-all", "-dry-run=false"}, "", &out); err != nil {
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
		{"-post", "fixed", "-version", "not a version"},
	} {
		if err := run(append([]string{"-root", "testdata"}, args...), "", io.Discard); err == nil {
			t.Errorf("no error for %v", args)
		}
	}
}

func TestPayloadSuppressesEmbedsAndMentions(t *testing.T) {
	b, err := payload("hi")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["flags"] != float64(4) {
		t.Errorf("flags = %v, want 4 (SUPPRESS_EMBEDS)", got["flags"])
	}
}

func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"a\u2014b":                        "a, b", // unspaced em dash
		"a \u2014 b":                      "a, b",
		"a--b":                            "a-b",
		"use `--x` here":                  "use `--x` here",
		"use `a--b` and --c":              "use `a--b` and c",
		"`a\u2014b`":                      "`a-b`",
		"x \u22125":                       "x minus 5",
		"[a](http://x/(y)) b":             "a b",
		"[a](http://x) and [b](http://y)": "a and b",
		"hi @everyone and a@b.c":          "hi everyone and a@b.c",
		"pages 3\u20135":                  "pages 3 to 5",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEntryParsing(t *testing.T) {
	e := newEntry("Fixed", "**T** (#1, #2). Later (see #3) text. Thanks to @a for `@x/y` and @b.")
	if strings.Join(e.refs, " ") != "#1 #2" {
		t.Errorf("refs = %v", e.refs)
	}
	if strings.Join(e.thanks, " ") != "a b" {
		t.Errorf("thanks = %v", e.thanks)
	}
}

func TestPreviewIsOptIn(t *testing.T) {
	body := "### Fixed\n- **Path traversal in the zip extractor is closed** (#1).\n"
	for _, text := range []string{
		body, "### Fixed\n- **SSRF through image proxy** (#2).\n", "### Changed\n- **Plain title** (#3).\n",
		"<!--discord-preview-->\n" + body, "text <!-- discord-preview --> text\n" + body,
	} {
		if msg := previewMessage([]string{text}, nil); msg != "" {
			t.Errorf("no marker line, yet posted:\n%s", msg)
		}
	}
	got := previewMessage([]string{"intro\n  " + previewMarker + "  \n### Changed\n- **Plain title** (#3).\n"}, nil)
	if !strings.Contains(got, "- Plain title (#3)\n") {
		t.Errorf("a marked fragment was left out:\n%s", got)
	}
}

func TestPreviewSkipsWhatShipped(t *testing.T) {
	frag := previewMarker + "\n### Fixed\n- **Already out** (#5, #6).\n"
	if previewMessage([]string{frag}, map[string]bool{"#5": true, "#6": true}) != "" {
		t.Error("a fragment whose numbers are all in CHANGELOG.md was posted")
	}
	if previewMessage([]string{frag}, map[string]bool{"#5": true}) == "" {
		t.Error("a fragment with a number not yet released was dropped")
	}
	if previewMessage([]string{previewMarker + "\n### Fixed\n- **No number**.\n"}, map[string]bool{"#5": true}) == "" {
		t.Error("a fragment without numbers was dropped")
	}
	r := releasedRefs("## [v1] x\n- (#7, #8) and #9\n")
	if !r["#7"] || !r["#9"] || r["#1"] {
		t.Errorf("releasedRefs = %v", r)
	}
}

func TestDedupe(t *testing.T) {
	mk := func(title, text string, refs ...string) entry { return entry{title: title, text: text, refs: refs} }
	got := dedupe([]entry{
		mk("Part one", "**Part one** (#7001). Thanks @a.", "#7001"),
		mk("Part two", "**Part two** (#7001).", "#7001"),                 // other change, same number: kept, number still shown
		mk("Part one", "**Part one** (#7001). Different text.", "#7001"), // same title, number already listed: dropped
		mk("Part three", "**Part three** (#7001, #7002).", "#7001", "#7002"),
		mk("Part one", "**Part one** (#7001). Thanks @a.", "#7099"), // same text: dropped
		mk("No number", "**No number**."),
		mk("Part one", "**Part one** (#8000).", "#8000"), // same title, new number: kept
	})
	var titles []string
	for _, e := range got {
		titles = append(titles, e.title+" "+strings.Join(e.refs, ","))
	}
	want := "Part one #7001|Part two #7001|Part three #7002|No number |Part one #8000"
	if strings.Join(titles, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(titles, "|"), want)
	}
}

func TestNoiseTitles(t *testing.T) {
	for _, title := range []string{
		"Maintainer side fixes",
		"Cleanup with no change to the application",
		"Requests page tests no longer time out on a busy CI runner",
		"A flaky Audiobookshelf import test",
		"Web dependency updates", "Dependency updates", "Dependency security update", "Built with Go 1.26.12",
		"Bindery is built with Go 1.26.12", "Go toolchain updated to 1.26.6", "Base image digests bumped",
		"SQLite driver updated", "JOSE library updated", "Updated `glob` and `minimatch`",
		"Updated the translation libraries to i18next 27", "CI egress allowlist gaps",
		"Internal tidying with no change in behaviour", "Requests page tests no longer time out on a busy runner",
	} {
		if userFacing(entry{section: "Fixed", title: title}) {
			t.Errorf("%q counted as user facing", title)
		}
	}
	for _, title := range []string{
		"Update check no longer reports the wrong library",
		"Dependency tree view loads",
		"Base image picker for covers works",
		"The Test button no longer sends twice",
		"Flaky Calibre connections no longer drop imports",
		"Tests no longer time out on slow disks in import preview",
		"No change to the application name is needed after a rename",
	} {
		if !userFacing(entry{section: "Fixed", title: title}) {
			t.Errorf("%q was dropped as noise", title)
		}
	}
}

func TestVersionRe(t *testing.T) {
	for _, v := range []string{"v1.2.3", "v10.20.30", "v1.2.3-rc.1"} {
		if !versionRe.MatchString(v) {
			t.Errorf("%q refused", v)
		}
	}
	for _, v := range []string{
		"", "1.2.3", "v1.2", "v1.2.3\n", " v1.2.3", "v1.2.3 ", "xv1.2.3", "v1.2.3; rm -rf", "v1.2.3\nv9.9.9",
		"v1.2.3-", "v1.2.3-a b", "`v1.2.3`",
	} {
		if versionRe.MatchString(v) {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestWeekWindow(t *testing.T) {
	at := func(day, h, m int) time.Time { return time.Date(2030, 1, day, h, m, 0, 0, time.UTC) }
	dec26 := time.Date(2029, 12, 26, 15, 23, 0, 0, time.UTC)
	// 2030-01-09 is a Wednesday.
	for name, c := range map[string]struct{ now, since, until time.Time }{
		"on the slot":          {at(9, 15, 23), at(2, 15, 23), at(9, 15, 23)},
		"late run":             {at(9, 19, 0), at(2, 15, 23), at(9, 15, 23)},
		"early run, same day":  {at(9, 10, 0), dec26, at(2, 15, 23)}, // the latest slot is last week's
		"just before the slot": {at(9, 15, 22), dec26, at(2, 15, 23)},
		"a Friday":             {at(11, 8, 0), at(2, 15, 23), at(9, 15, 23)},
		"next Tuesday":         {at(15, 23, 59), at(2, 15, 23), at(9, 15, 23)},
	} {
		w := weekWindow(c.now)
		if !w.since.Equal(c.since) || !w.until.Equal(c.until) {
			t.Errorf("%s: weekWindow(%v) = %v to %v, want %v to %v", name, c.now, w.since, w.until, c.since, c.until)
		}
	}

	in := func(w window, t time.Time) bool { return t.After(w.since) && !t.After(w.until) }
	// Whatever the start delay of each run, a fragment is in exactly one
	// window: the one of the first slot at or after its merge.
	for _, merged := range []time.Time{at(9, 15, 24), at(9, 15, 23), at(5, 8, 0), at(16, 15, 23), at(16, 15, 22)} {
		count := 0
		for _, delay := range []time.Duration{0, 3 * time.Hour, 20 * time.Hour} {
			for _, slot := range []time.Time{at(2, 15, 23), at(9, 15, 23), at(16, 15, 23), at(23, 15, 23)} {
				if in(weekWindow(slot.Add(delay)), merged) {
					count++
				}
			}
		}
		if count != 3 { // once per delay scenario
			t.Errorf("fragment merged %v is in %d windows, want 3 (one per delay)", merged, count)
		}
	}
	// A fragment merged a minute after a slot waits for the next one, even
	// when a late run for the first slot starts after the merge.
	merged := at(9, 15, 24)
	if in(weekWindow(at(9, 18, 30)), merged) {
		t.Error("a late run listed a fragment merged after its slot")
	}
	if !in(weekWindow(at(16, 18, 30)), merged) {
		t.Error("the next run lost the fragment")
	}
	// A run started by hand has no upper bound.
	if w := sinceSlot(at(9, 18, 30)); !w.until.IsZero() || !w.since.Equal(at(2, 15, 23)) {
		t.Errorf("sinceSlot = %+v", w)
	}
}

func TestWorkflowCronMatchesSlot(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "discord-posts.yml"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`cron: "%d %d * * %d"`, slotMinute, slotHour, int(slotWeekday))
	if !strings.Contains(string(b), want) {
		t.Errorf("discord-posts.yml does not schedule %s", want)
	}
	// Only a scheduled run is bounded at its slot.
	for _, line := range []string{`BOUNDED: ${{ github.event_name == 'schedule' }}`, `-bounded="$BOUNDED"`} {
		if !strings.Contains(string(b), line) {
			t.Errorf("discord-posts.yml lacks %q", line)
		}
	}
}

// gitDate is the author and committer date of the next commit.
var gitDate = "2030-01-05T12:00:00Z"

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_COMMITTER_DATE="+gitDate, "GIT_AUTHOR_DATE="+gitDate)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestGitAddedAt(t *testing.T) {
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q")
	write := func(name, text string) {
		if err := os.MkdirAll(filepath.Join(repo, "changelog.d"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "changelog.d", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("old.md", "### Fixed\n- **Old one** (#1).\n")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "one")
	gitDate = "2030-01-06T12:00:00Z"
	defer func() { gitDate = "2030-01-05T12:00:00Z" }()
	gitRun(t, repo, "mv", "changelog.d/old.md", "changelog.d/renamed.md")
	gitRun(t, repo, "commit", "-q", "-m", "rename")
	write("other.md", "### Fixed\n- **Other** (#2).\n")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "two")

	if at, ok, err := gitAddedAt(repo, "changelog.d/renamed.md"); err != nil || !ok || at.Year() != 2030 {
		t.Errorf("renamed file: %v %v %v", at, ok, err)
	}
	// With --follow, a rename does not make the file look new.
	if at, _, _ := gitAddedAt(repo, "changelog.d/renamed.md"); !at.Equal(time.Date(2030, 1, 5, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("date = %v", at)
	}
	// A glob in the name is not expanded.
	if _, ok, err := gitAddedAt(repo, "changelog.d/*.md"); err != nil || ok {
		t.Errorf("a glob matched: ok=%v err=%v", ok, err)
	}

	shallow := filepath.Join(t.TempDir(), "shallow")
	gitRun(t, repo, "clone", "-q", "--depth", "1", "file://"+repo, shallow)
	if _, _, err := gitAddedAt(shallow, "changelog.d/other.md"); err == nil || !strings.Contains(err.Error(), "shallow") {
		t.Errorf("a shallow clone was accepted: %v", err)
	}
}

func TestPreviewListsEachFragmentOnce(t *testing.T) {
	now := time.Date(2030, 1, 15, 12, 0, 0, 0, time.UTC)
	added := map[string]time.Time{
		"changelog.d/100-wrapped.md": now.AddDate(0, 0, -8),
		"changelog.d/103-plain.md":   time.Date(2029, 12, 28, 9, 0, 0, 0, time.UTC), // listed the week before
		"changelog.d/104-xss.md":     now.AddDate(0, 0, -3),                         // merged after the latest slot
		"changelog.d/105-cve.md":     time.Date(2030, 1, 9, 15, 23, 0, 0, time.UTC), // on the slot
	}
	old := addedAt
	defer func() { addedAt = old }()
	addedAt = func(_, path string) (time.Time, bool, error) {
		at, ok := added[path]
		return at, ok, nil
	}
	got, err := readFragments("testdata", weekWindow(now))
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(got, "\n")
	if !strings.Contains(all, "A passing Test") || strings.Contains(all, "Reuse recent") {
		t.Errorf("wrong fragments:\n%s", all)
	}
	if strings.Contains(all, "XSS hole") || !strings.Contains(all, "CVE-2030-1") {
		t.Errorf("the window is not bounded at the latest slot:\n%s", all)
	}
	if strings.Contains(all, "A new guide") {
		t.Errorf("a fragment git does not know was listed:\n%s", all)
	}
}

func TestGitAddedAtIsLiteral(t *testing.T) {
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q")
	commit := func(name, date string) {
		gitDate = date
		defer func() { gitDate = "2030-01-05T12:00:00Z" }()
		if err := os.MkdirAll(filepath.Join(repo, "changelog.d"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "changelog.d", name), []byte("### Fixed\n- **"+name+"** is a fragment of its own, with words no other file shares: "+strings.Repeat(name+" ", 20)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitRun(t, repo, "add", "--", "changelog.d/"+name)
		gitRun(t, repo, "commit", "-q", "-m", name)
	}
	commit("1-old.md", "2030-01-01T12:00:00Z")
	commit("*-old.md", "2030-01-20T12:00:00Z") // a glob that also matches the older file
	at, ok, err := gitAddedAt(repo, "changelog.d/*-old.md")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if want := time.Date(2030, 1, 20, 12, 0, 0, 0, time.UTC); !at.Equal(want) {
		t.Errorf("date = %v, want %v: the name was read as a glob", at, want)
	}
}

// The weekly window reaches build: a scheduled run stops at the latest slot,
// a manual one does not.
func TestBuildBoundsTheWindow(t *testing.T) {
	old := addedAt
	defer func() { addedAt = old }()
	addedAt = func(_, path string) (time.Time, bool, error) {
		if path != "changelog.d/103-plain.md" {
			return time.Time{}, false, nil
		}
		return weekWindow(time.Now()).until.Add(time.Nanosecond), true, nil // merged just after the latest slot
	}
	bounded, err := build("testdata", "preview", "", false, true)
	if err != nil {
		t.Fatal(err)
	}
	manual, err := build("testdata", "preview", "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if bounded != "" {
		t.Errorf("a bounded run listed a fragment merged after the slot:\n%s", bounded)
	}
	if !strings.Contains(manual, "#103") {
		t.Errorf("an unbounded run missed it:\n%s", manual)
	}
}
