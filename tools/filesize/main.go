// Command filesize keeps hand-written Go and TypeScript source files from
// growing without bound.
//
// A tracked, non-test, non-generated .go, .ts or .tsx file may hold up to
// 1,500 lines. Past 1,200 the check warns and still passes; past 1,500 it
// fails. The files that were already over the limit when the check arrived are
// listed in allowlist.txt next to this file, each with the line count it had
// at the time as a ceiling.
//
// The allowlist only ever shrinks:
//
//   - a listed file that grows past its ceiling fails, so being on the list is
//     not a licence to keep growing;
//   - a listed file that is now at or under the limit, or is gone, fails as a
//     stale entry, so the entry has to be deleted in the PR that split the file.
//
// The one edit that is not a deletion is a rename: when a listed file is moved
// or renamed without being split, its line takes the new path and keeps the
// same ceiling.
//
// Run with -update to lower ceilings to the current counts and drop stale
// entries. -update never raises a ceiling and never adds a file: both are
// decisions a person makes by editing allowlist.txt and defending it in review.
//
// It is a Go tool rather than shell in a workflow step so the rules are
// unit-testable, matching tools/licensegen and tools/pingdrift.
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// failLimit is the most lines a file outside the allowlist may hold.
	failLimit = 1500
	// warnLimit is where the check starts saying so, while still passing.
	warnLimit = 1200

	defaultAllowlist = "tools/filesize/allowlist.txt"
)

// sourceExts are the languages in scope. JSON (the i18n catalogues, lockfiles),
// SQL migrations, YAML, Markdown and plain JavaScript config are deliberately
// out: the rule is about code a person has to read and review as one unit.
var sourceExts = map[string]bool{".go": true, ".ts": true, ".tsx": true, ".mts": true, ".cts": true}

// skippedDirs are path segments that never hold hand-written source. The file
// list comes from git, so untracked build output is already absent; these
// cover the tracked cases (testdata) and keep the rule right if one of the
// others is ever committed.
var skippedDirs = map[string]bool{
	"testdata":     true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"coverage":     true,
	"__tests__":    true,
	"__mocks__":    true,
}

// inScope reports whether a slash-separated repo path is a source file the
// limit applies to, judged from the path alone.
func inScope(p string) bool {
	base := path.Base(p)
	if !sourceExts[path.Ext(base)] {
		return false
	}
	if strings.HasSuffix(base, "_test.go") {
		return false
	}
	for _, ext := range []string{".ts", ".tsx", ".mts", ".cts"} {
		if strings.HasSuffix(base, ".d"+ext) || strings.HasSuffix(base, ".test"+ext) || strings.HasSuffix(base, ".spec"+ext) {
			return false
		}
	}
	for _, seg := range strings.Split(path.Dir(p), "/") {
		if skippedDirs[seg] {
			return false
		}
	}
	return true
}

// generatedRe matches the header generators write: Go's standard
// "// Code generated ... DO NOT EDIT." line and the "@generated" marker common
// in TypeScript tooling. It only matches inside a comment.
var generatedRe = regexp.MustCompile(`^\s*(//|/\*|\*)\s*(Code generated .* DO NOT EDIT\.|.*@generated\b)`)

// generatedHeaderLines is how far into a file the marker is looked for. Go
// requires it before the package clause; a licence banner can push it down a
// little, but a marker deep in the body is prose, not a header.
const generatedHeaderLines = 20

// isGenerated reports whether the file content opens with a generated-code
// marker.
func isGenerated(content []byte) bool {
	sc := bufio.NewScanner(bytes.NewReader(content))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for i := 0; i < generatedHeaderLines && sc.Scan(); i++ {
		if generatedRe.Match(sc.Bytes()) {
			return true
		}
	}
	return false
}

// countLines counts lines the way `wc -l` does, plus one for a final line with
// no trailing newline so such a file is not under-counted.
func countLines(content []byte) int {
	n := bytes.Count(content, []byte{'\n'})
	if len(content) > 0 && content[len(content)-1] != '\n' {
		n++
	}
	return n
}

// entry is one allowlist line.
type entry struct {
	path    string
	ceiling int
}

// parseAllowlist reads "<ceiling> <path>" lines. Blank lines and lines
// starting with # are ignored. Anything else that does not parse is an error,
// as is a path listed twice or a ceiling that is not above the limit (such an
// entry could never be satisfied).
func parseAllowlist(r io.Reader) ([]entry, error) {
	var entries []entry
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("line %d: want \"<ceiling> <path>\", got %q", n, line)
		}
		ceiling, err := strconv.Atoi(fields[0])
		if err != nil {
			return nil, fmt.Errorf("line %d: ceiling %q is not a number", n, fields[0])
		}
		if ceiling <= failLimit {
			return nil, fmt.Errorf("line %d: ceiling %d for %s is not above the %d line limit, so the entry is not needed", n, ceiling, fields[1], failLimit)
		}
		if seen[fields[1]] {
			return nil, fmt.Errorf("line %d: %s is listed twice", n, fields[1])
		}
		seen[fields[1]] = true
		entries = append(entries, entry{path: fields[1], ceiling: ceiling})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// finding is one thing the check has to say about one file.
type finding struct {
	path string
	msg  string
}

// report is the outcome of evaluating every in-scope file against the limits
// and the allowlist.
type report struct {
	failures []finding
	warnings []finding
	// slack lists allowlisted files that sit below their ceiling. Not a
	// failure: requiring an exact match would make every PR that deletes a
	// line from a big file also edit the allowlist, and conflict there.
	slack []finding
}

// evaluate applies the rules. counts maps each in-scope file to its line
// count; a file absent from counts does not exist or is out of scope.
func evaluate(counts map[string]int, allow []entry) report {
	var rep report
	listed := map[string]bool{}

	for _, e := range allow {
		listed[e.path] = true
		n, ok := counts[e.path]
		switch {
		case !ok:
			rep.failures = append(rep.failures, finding{e.path, fmt.Sprintf(
				"stale allowlist entry: %s is gone, renamed, or no longer a checked source file. If it was split or deleted, delete its line from %s. If it was only renamed or moved, change the path on its line and keep the ceiling of %d.", e.path, defaultAllowlist, e.ceiling)})
		case n <= failLimit:
			rep.failures = append(rep.failures, finding{e.path, fmt.Sprintf(
				"stale allowlist entry: %s is down to %d lines, at or under the %d limit. Delete its line from %s so it cannot grow back.", e.path, n, failLimit, defaultAllowlist)})
		case n > e.ceiling:
			rep.failures = append(rep.failures, finding{e.path, fmt.Sprintf(
				"%s has %d lines, over its allowlisted ceiling of %d. Files on the allowlist may shrink but not grow: put the new code in another file, or split this one.", e.path, n, e.ceiling)})
		case n < e.ceiling:
			rep.slack = append(rep.slack, finding{e.path, fmt.Sprintf("%s has %d lines, ceiling %d", e.path, n, e.ceiling)})
		}
	}

	paths := make([]string, 0, len(counts))
	for p := range counts {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if listed[p] {
			continue
		}
		n := counts[p]
		switch {
		case n > failLimit:
			rep.failures = append(rep.failures, finding{p, fmt.Sprintf(
				"%s has %d lines, over the %d line limit. Split it; do not add it to the allowlist.", p, n, failLimit)})
		case n > warnLimit:
			rep.warnings = append(rep.warnings, finding{p, fmt.Sprintf(
				"%s has %d lines, over %d and %d short of the %d line limit. Split it before it gets there.", p, n, warnLimit, failLimit-n, failLimit)})
		}
	}
	return rep
}

// lister returns the slash-separated paths of every tracked file under root.
type lister func(root string) ([]string, error)

// gitTracked lists tracked files, so node_modules, web/dist, the embedded
// internal/webui/dist copy and agent worktrees under .claude/ never need an
// ignore rule of their own here: .gitignore already is one.
func gitTracked(root string) ([]string, error) {
	cmd := exec.CommandContext(context.Background(), "git", "-C", root, "ls-files", "-z") //nolint:gosec // fixed binary and argv; root is a flag set by the caller
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// measure returns the line count of every in-scope, non-generated file.
func measure(root string, paths []string) (map[string]int, error) {
	counts := map[string]int{}
	for _, p := range paths {
		if !inScope(p) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p))) //nolint:gosec // path comes from git ls-files under root
		if errors.Is(err, os.ErrNotExist) {
			// Tracked but deleted in the working tree: the commit that
			// removes it is what the check will see in CI.
			continue
		}
		if err != nil {
			return nil, err
		}
		if isGenerated(content) {
			continue
		}
		counts[p] = countLines(content)
	}
	return counts, nil
}

// writeAllowlist rewrites the allowlist with ceilings lowered to the current
// counts and stale entries dropped. Comment lines are kept. It never raises a
// ceiling and never adds a path.
func writeAllowlist(file string, counts map[string]int) error {
	old, err := os.ReadFile(file) //nolint:gosec // path is a flag set by the caller
	if err != nil {
		return err
	}
	var out strings.Builder
	sc := bufio.NewScanner(bytes.NewReader(old))
	for sc.Scan() {
		line := sc.Text()
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.HasPrefix(strings.TrimSpace(line), "#") {
			out.WriteString(line + "\n")
			continue
		}
		ceiling, convErr := strconv.Atoi(fields[0])
		if convErr != nil {
			// Leave a malformed line for parseAllowlist to report.
			out.WriteString(line + "\n")
			continue
		}
		n, ok := counts[fields[1]]
		if !ok || n <= failLimit {
			continue
		}
		if n < ceiling {
			ceiling = n
		}
		fmt.Fprintf(&out, "%d %s\n", ceiling, fields[1])
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(out.String()), 0o644) //nolint:gosec // a checked-in text file
}

// run is main without the process exit, so tests can drive it.
func run(args []string, stdout io.Writer, list lister, annotate bool) int {
	// A failed write to stdout has nowhere better to be reported.
	say := func(format string, a ...any) { _, _ = fmt.Fprintf(stdout, format, a...) }
	fs := flag.NewFlagSet("filesize", flag.ContinueOnError)
	fs.SetOutput(stdout)
	root := fs.String("root", ".", "repository root")
	allowFile := fs.String("allowlist", defaultAllowlist, "allowlist file, relative to -root")
	update := fs.Bool("update", false, "lower ceilings to the current line counts and drop stale entries, then check")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	allowPath := *allowFile
	if !filepath.IsAbs(allowPath) {
		allowPath = filepath.Join(*root, allowPath)
	}

	paths, err := list(*root)
	if err != nil {
		say("filesize: %v\n", err)
		return 2
	}
	counts, err := measure(*root, paths)
	if err != nil {
		say("filesize: %v\n", err)
		return 2
	}
	if *update {
		if err := writeAllowlist(allowPath, counts); err != nil {
			say("filesize: %v\n", err)
			return 2
		}
	}
	raw, err := os.ReadFile(allowPath) //nolint:gosec // path is a flag set by the caller
	if err != nil {
		say("filesize: %v\n", err)
		return 2
	}
	allow, err := parseAllowlist(bytes.NewReader(raw))
	if err != nil {
		say("filesize: %s: %v\n", *allowFile, err)
		return 2
	}

	rep := evaluate(counts, allow)
	for _, w := range rep.warnings {
		if annotate {
			say("::warning file=%s,title=Source file is getting long::%s\n", w.path, w.msg)
		} else {
			say("warning: %s\n", w.msg)
		}
	}
	for _, e := range rep.failures {
		if annotate {
			say("::error file=%s,title=Source file size limit::%s\n", e.path, e.msg)
		} else {
			say("error: %s\n", e.msg)
		}
	}
	if len(rep.slack) > 0 {
		say("%d allowlisted file(s) are below their ceiling; `make filesize-update` lowers the ceilings to match:\n", len(rep.slack))
		for _, s := range rep.slack {
			say("  %s\n", s.msg)
		}
	}
	say("filesize: %d source files checked, %d on the allowlist, %d warning(s), %d failure(s) (warn over %d lines, fail over %d)\n",
		len(counts), len(allow), len(rep.warnings), len(rep.failures), warnLimit, failLimit)
	if len(rep.failures) > 0 {
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, gitTracked, os.Getenv("GITHUB_ACTIONS") == "true"))
}
