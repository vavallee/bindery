// Command discordposts builds, and with -dry-run=false sends, the two Discord
// posts that ask users to try changes:
//
//	go run ./tools/discordposts -post fixed -version v1.2.3
//	go run ./tools/discordposts -post preview
//
// "fixed" lists what a release fixed, from its CHANGELOG.md section.
// "preview" lists what is merged and unreleased, from changelog.d/.
// The webhook URL is read from DISCORD_WEBHOOK and never printed.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var versionRe = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)

func main() {
	if err := run(os.Args[1:], os.Getenv("DISCORD_WEBHOOK"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "discordposts:", err)
		os.Exit(1)
	}
}

func run(args []string, webhook string, out io.Writer) error {
	fs := flag.NewFlagSet("discordposts", flag.ContinueOnError)
	post := fs.String("post", "", "which post to build: fixed or preview")
	version := fs.String("version", "", "release tag for -post fixed, e.g. v1.2.3")
	root := fs.String("root", ".", "repository root")
	sinceDays := fs.Int("since-days", 7, "for -post preview, only list fragments first committed to main this many days ago or less (0: all)")
	dryRun := fs.Bool("dry-run", true, "print the message and send nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}

	msg, err := build(*root, *post, *version, *sinceDays)
	if err != nil {
		return err
	}
	if msg == "" {
		_, _ = fmt.Fprintln(out, "Nothing to post.")
		return nil
	}
	if *dryRun {
		_, _ = fmt.Fprintln(out, msg)
		return nil
	}
	if webhook == "" {
		_, _ = fmt.Fprintln(out, "DISCORD_WEBHOOK is not set; nothing sent.")
		return nil
	}
	if err := send(context.Background(), webhook, msg); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "Posted.")
	return nil
}

func build(root, post, version string, sinceDays int) (string, error) {
	switch post {
	case "fixed":
		if !versionRe.MatchString(version) {
			return "", fmt.Errorf("-version must look like v1.2.3, got %q", version)
		}
		changelog, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
		if err != nil {
			return "", err
		}
		return fixedMessage(string(changelog), version)
	case "preview":
		fragments, err := readFragments(root, sinceDays, time.Now())
		if err != nil {
			return "", err
		}
		return previewMessage(fragments), nil
	}
	return "", fmt.Errorf("-post must be fixed or preview, got %q", post)
}

// addedAt tells when a file was first committed. A variable so tests can
// replace git.
var addedAt = gitAddedAt

// gitAddedAt returns the commit time of the commit that added path to the
// checked out history, and false when there is none.
func gitAddedAt(root, path string) (time.Time, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	//nolint:gosec // G204: root is the -root flag and path a file name read from changelog.d
	out, err := exec.CommandContext(ctx, "git", "-C", root, "log", "--diff-filter=A", "--format=%ct", "--", path).Output()
	if err != nil {
		return time.Time{}, false, fmt.Errorf("git log for %s: %w", path, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return time.Time{}, false, nil
	}
	secs, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
	if err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(secs, 0), true, nil
}

// readFragments returns the contents of the fragments, in file name order.
// With sinceDays above zero it keeps only fragments first committed within
// that many days of now, so a fragment waiting for a release is listed once
// and not every week. It needs full history; a lookup that fails is an error,
// not a reason to list everything.
func readFragments(root string, sinceDays int, now time.Time) ([]string, error) {
	dir := filepath.Join(root, "changelog.d")
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		if f.IsDir() || f.Name() == "README.md" || !strings.HasSuffix(f.Name(), ".md") {
			continue
		}
		if sinceDays > 0 {
			t, ok, err := addedAt(root, filepath.ToSlash(filepath.Join("changelog.d", f.Name())))
			if err != nil {
				return nil, err
			}
			if !ok || t.Before(now.AddDate(0, 0, -sinceDays)) {
				continue
			}
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, string(b))
	}
	return out, nil
}

// suppressEmbeds is Discord's SUPPRESS_EMBEDS message flag: no link previews.
const suppressEmbeds = 4

// payload builds the webhook body. An empty parse list means nothing in the
// text can ping a user, a role or everyone.
func payload(msg string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"content":          msg,
		"allowed_mentions": map[string]any{"parse": []string{}},
		"flags":            suppressEmbeds,
	})
}

// send posts to the webhook. The URL is a secret, so no error may carry it:
// net/http and net/url errors do by default.
func send(ctx context.Context, webhook, msg string) error {
	body, err := payload(msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	//nolint:gosec // G704: the URL is the repository's own webhook secret
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook, bytes.NewReader(body))
	if err != nil {
		return errors.New("DISCORD_WEBHOOK is not a valid URL")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // G704: as above
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("posting to the webhook: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
