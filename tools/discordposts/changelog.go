package main

import (
	"fmt"
	"regexp"
	"strings"
)

// entry is one top level bullet of a changelog section or fragment.
type entry struct {
	section string   // the "### " heading it sits under, e.g. "Fixed"
	text    string   // the whole bullet, wrapped lines joined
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
	e := entry{section: section, text: text}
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
// for work on the project itself. Each pattern is anchored to how those titles
// start, so a user facing title that merely contains "update", "dependency" or
// "base image" is kept.
var noiseTitleRe = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`^(web |go |frontend |npm )?dependenc(y|ies)( security)? (updates?|bumps?|updated)\b`,
	`^(bindery is )?built (with|on) go \d`,
	`^go toolchain (updated|bumped)\b`,
	`^base image digests? (bumped|updated)\b`,
	`^[a-z0-9 ]+ (library|driver) updated\b`,
	"^updated? `",
	`^updated the .*\blibrar(y|ies)\b`,
	`^ci (tooling|egress)\b`,
	`^internal tidying\b`,
	`^project checks\b`,
	`^release policy\b`,
	`^maintainer side\b`,
	`\bwith no change to the application$`,
	`\bflaky\b.*\btests?\b`,
	`\btests no longer time out on a busy (ci )?runner\b`,
}, "|"))

func userFacing(e entry) bool {
	return userSections[e.section] && !noiseTitleRe.MatchString(e.title)
}

// previewMarker opts a fragment into the weekly preview post. A word list can
// not tell a security fix from any other, so a fragment is previewed only when
// its author put this line in it. Security fixes must never carry it.
const previewMarker = "<!-- discord-preview -->"

func hasPreviewMarker(fragment string) bool {
	for _, line := range lines(fragment) {
		if strings.TrimSpace(line) == previewMarker {
			return true
		}
	}
	return false
}

func norm(s string) string { return strings.ToLower(clean(s)) }

// dedupe drops an entry that repeats an earlier one: the same text once
// cleaned, or issue numbers that were all listed already under the same title.
// An entry that only shares a number with an earlier one under another title
// is a different change and stays. A kept entry shows just its new numbers;
// when it has none, it keeps all of them so it still links somewhere.
func dedupe(entries []entry) []entry {
	seenText := map[string]bool{}
	seenTitle := map[string]bool{}
	seenRef := map[string]bool{}
	var out []entry
	for _, e := range entries {
		text, title := norm(e.text), norm(e.title)
		var fresh []string
		for _, r := range e.refs {
			if !seenRef[r] {
				fresh = append(fresh, r)
			}
		}
		allSeen := len(e.refs) > 0 && len(fresh) == 0
		if seenText[text] || (allSeen && seenTitle[title]) {
			continue
		}
		seenText[text], seenTitle[title] = true, true
		for _, r := range e.refs {
			seenRef[r] = true
		}
		if len(fresh) > 0 {
			e.refs = fresh
		}
		out = append(out, e)
	}
	return out
}

// releasedRefs returns every issue or pull request number CHANGELOG.md names.
func releasedRefs(changelog string) map[string]bool {
	out := map[string]bool{}
	for _, r := range refRe.FindAllString(changelog, -1) {
		out[r] = true
	}
	return out
}
