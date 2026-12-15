package main

import (
	"fmt"
	"regexp"
	"strings"
)

// entry is one top level bullet of a changelog section or fragment.
type entry struct {
	section string   // the "### " heading it sits under, e.g. "Fixed"
	title   string   // the bold lead in, or the first sentence
	refs    []string // issue and pull request numbers, "#123"
	thanks  []string // GitHub handles thanked in the entry, without "@"
}

var (
	boldTitleRe = regexp.MustCompile(`^\*\*(.+?)\*\*`)
	refGroupRe  = regexp.MustCompile(`\([^()]*#\d+[^()]*\)`)
	refRe       = regexp.MustCompile(`#\d+`)
	sentenceRe  = regexp.MustCompile(`^.*?[.!?](\s|$)`)
	codeSpanRe  = regexp.MustCompile("`[^`]*`")
	thanksRe    = regexp.MustCompile(`(?i)\bthank(s| you)\b[^.!?)]*`)
	handleRe    = regexp.MustCompile(`(^|[^\w@/.])@([A-Za-z0-9](?:[A-Za-z0-9-]{0,38}))`)
)

// releaseSection returns the body of the "## [version]" section.
func releaseSection(changelog, version string) (string, error) {
	var body []string
	found := false
	for _, line := range lines(changelog) {
		if strings.HasPrefix(line, "## ") {
			if found {
				break
			}
			found = strings.HasPrefix(line, "## ["+version+"]")
			continue
		}
		if found {
			body = append(body, line)
		}
	}
	if !found {
		return "", fmt.Errorf("no section for %s in the changelog", version)
	}
	return strings.Join(body, "\n"), nil
}

func lines(s string) []string {
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// parseEntries reads the top level bullets under each "### " heading. Wrapped
// and indented lines belong to the bullet above them.
func parseEntries(markdown string) []entry {
	var (
		out     []entry
		section string
		current []string
	)
	flush := func() {
		if len(current) > 0 {
			out = append(out, newEntry(section, strings.Join(current, " ")))
		}
		current = nil
	}
	for _, line := range lines(markdown) {
		switch {
		case strings.HasPrefix(line, "### "):
			flush()
			section = strings.TrimSpace(strings.TrimPrefix(line, "### "))
		case strings.HasPrefix(line, "- "):
			flush()
			current = []string{strings.TrimSpace(line[2:])}
		case strings.TrimSpace(line) == "":
			// A blank line does not end a bullet: an indented paragraph
			// may follow.
		case len(current) > 0 && (line[0] == ' ' || line[0] == '\t'):
			current = append(current, strings.TrimSpace(line))
		default:
			flush()
		}
	}
	flush()
	return out
}

func newEntry(section, text string) entry {
	e := entry{section: section}
	rest := text
	if m := boldTitleRe.FindStringSubmatch(text); m != nil {
		e.title, rest = m[1], text[len(m[0]):]
	} else if s := sentenceRe.FindString(text); s != "" {
		e.title = s
	} else {
		e.title = text
	}
	// The group right after the title names the entry's own issues. Later
	// mentions ("so #12 stays open") are not fixes, so only the first group
	// with a number is read. A title may carry that group itself.
	group := refGroupRe.FindString(rest)
	if own := refGroupRe.FindString(e.title); own != "" {
		group = own
		e.title = strings.Replace(e.title, own, "", 1)
	}
	e.refs = refRe.FindAllString(group, -1)
	e.title = strings.TrimRight(strings.TrimSpace(e.title), " .:")

	prose := codeSpanRe.ReplaceAllString(text, "")
	seen := map[string]bool{}
	for _, clause := range thanksRe.FindAllString(prose, -1) {
		for _, m := range handleRe.FindAllStringSubmatch(clause, -1) {
			if key := strings.ToLower(m[2]); !seen[key] {
				seen[key] = true
				e.thanks = append(e.thanks, m[2])
			}
		}
	}
	return e
}

// userSections are the headings whose entries change what a user sees. Docs,
// CI, Dependencies and the like are left out.
var userSections = map[string]bool{
	"Added": true, "Changed": true, "Deprecated": true,
	"Removed": true, "Fixed": true,
}

// noiseTitleRe matches the titles this project uses for dependency bumps and
// for work on the project itself.
var noiseTitleRe = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`\bdependenc(y|ies)\b`,
	`\bbuilt with go \d`,
	`\bgo toolchain\b`,
	`\bbase image`,
	`\b(library|libraries|driver) updated\b`,
	`^updated? .*\b(library|libraries|driver)\b`,
	"^updated? `",
	`^internal tidying`,
	`^project checks`,
	`^release policy`,
	`^ci\b`,
	`\bmaintainer side\b`,
	`\bno change to the application\b`,
	`\btests?\b.*\b(no longer|flaky)\b|\bflaky\b.*\btests?\b`,
}, "|"))

func userFacing(e entry) bool {
	return userSections[e.section] && !noiseTitleRe.MatchString(e.title)
}

// embargoRe matches text about security work. Such an entry is not advertised
// before its release, whatever heading it sits under.
var embargoRe = regexp.MustCompile(`(?i)security|vulnerab|\bCVE\b|CVE-\d|GHSA|advisor(y|ies)|exploit|\bXSS\b|injection`)

// dedupe drops an entry whose issue numbers have all been listed already, so
// an issue fixed in two parts is posted once. Entries with no number stay.
func dedupe(entries []entry) []entry {
	seen := map[string]bool{}
	var out []entry
	for _, e := range entries {
		fresh := len(e.refs) == 0
		for _, r := range e.refs {
			if !seen[r] {
				fresh = true
			}
			seen[r] = true
		}
		if fresh {
			out = append(out, e)
		}
	}
	return out
}
