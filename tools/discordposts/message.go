package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
)

// discordLimit is the longest content Discord accepts in one message.
const discordLimit = 2000

const repoURL = "https://github.com/vavallee/bindery"

// fixedMessage is the post that follows a release. It returns "" when the
// release fixed nothing a user would notice.
func fixedMessage(changelog, version string) (string, error) {
	section, err := releaseSection(changelog, version)
	if err != nil {
		return "", err
	}
	var fixes []entry
	for _, e := range parseEntries(section) {
		if e.section == "Fixed" && userFacing(e) {
			fixes = append(fixes, e)
		}
	}
	var items []string
	for _, e := range dedupe(fixes) {
		item := bullet(e)
		if len(e.thanks) > 0 {
			item += ". Thanks " + strings.Join(e.thanks, ", ")
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return "", nil
	}
	head := "**Fixed in " + version + ", please try it**"
	foot := "If you reported one of these, update and give it a go. " +
		"Still broken? Reply on the issue or post in the bug reports forum.\n" +
		"<" + repoURL + "/releases/tag/" + version + ">"
	return assemble(head, items, foot, "in the release notes"), nil
}

// previewMessage is the weekly post about merged work that has no release. It
// returns "" when nothing qualifies. Only fragments carrying the opt in marker
// are listed, and a fragment whose numbers all appear in CHANGELOG.md already
// shipped, so it is left out.
func previewMessage(fragments []string, released map[string]bool) string {
	var entries []entry
	for _, f := range fragments {
		if !hasPreviewMarker(f) {
			continue
		}
		var mine []entry
		shipped := true
		for _, e := range parseEntries(f) {
			if !userFacing(e) {
				continue
			}
			mine = append(mine, e)
			for _, r := range e.refs {
				shipped = shipped && released[r]
			}
			shipped = shipped && len(e.refs) > 0
		}
		if !shipped {
			entries = append(entries, mine...)
		}
	}
	var items []string
	for _, e := range dedupe(entries) {
		items = append(items, bullet(e))
	}
	if len(items) == 0 {
		return ""
	}
	head := "**Coming next, please help test**\n" +
		"These changes are merged but **not in a release yet**."
	foot := "To try them now, run `ghcr.io/vavallee/bindery:development`. " +
		"It is rebuilt from main after merges and can also carry open pull requests under test, " +
		"so a very new change may take a while to show up.\n" +
		"Back up first: a newer build can change your database so that the last release will not start on it.\n" +
		"Something broken? Reply on the issue or post in the bug reports forum.\n" +
		"<" + repoURL + "/tree/main/changelog.d>"
	return assemble(head, items, foot, "in the changelog fragments linked below")
}

func bullet(e entry) string {
	s := "- " + clean(e.title)
	if len(e.refs) > 0 {
		s += " (" + strings.Join(e.refs, ", ") + ")"
	}
	return s
}

// assemble joins head, items and foot, dropping whole items from the end until
// the message fits Discord's limit.
func assemble(head string, items []string, foot, where string) string {
	for n := len(items); ; n-- {
		body := strings.Join(items[:n], "\n")
		if cut := len(items) - n; cut > 0 {
			body = strings.TrimPrefix(body+fmt.Sprintf("\nAnd %d more %s.", cut, where), "\n")
		}
		msg := head + "\n\n" + body + "\n\n" + foot
		if n == 0 || length(msg) <= discordLimit {
			return msg
		}
	}
}

// length counts UTF-16 units, which is never less than the character count.
func length(s string) int { return len(utf16.Encode([]rune(s))) }

var (
	linkRe     = regexp.MustCompile(`\[([^\]]*)\]\((?:[^()]|\([^()]*\))*\)`)
	spanRe     = regexp.MustCompile("`[^`]*`")
	atRe       = regexp.MustCompile(`(^|[^A-Za-z0-9])@+`)
	rangeRe    = regexp.MustCompile(`(\d)\s*[\x{2012}-\x{2015}]\s*(\d)`)
	spacedRe   = regexp.MustCompile(`\s+(?:[\x{2012}-\x{2015}]+|-+)\s+`)
	flagRe     = regexp.MustCompile("(^|[\\s(\\[\"'])--+")
	longDashRe = regexp.MustCompile(`\s*[\x{2012}-\x{2015}]+\s*`)
	hyphensRe  = regexp.MustCompile(`-{2,}`)
	dashesRe   = regexp.MustCompile(`[\x{2012}-\x{2015}]`)
)

// clean makes changelog text safe to post: no mentions, no masked links, and
// no em dash, en dash or double hyphen. Code spans keep their text, so a flag
// such as `--force` stays readable, apart from any long dash in them.
func clean(s string) string {
	spans := spanRe.FindAllStringIndex(s, -1)
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		b.WriteString(cleanProse(s[last:sp[0]]))
		b.WriteString(dashesRe.ReplaceAllString(s[sp[0]:sp[1]], "-"))
		last = sp[1]
	}
	b.WriteString(cleanProse(s[last:]))
	return strings.Trim(strings.Join(strings.Fields(b.String()), " "), " ,")
}

func cleanProse(s string) string {
	s = linkRe.ReplaceAllString(s, "$1")
	s = atRe.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("\u2010", "-", "\u2011", "-", "\u2212", " minus ").Replace(s)
	s = rangeRe.ReplaceAllString(s, "$1 to $2")
	s = spacedRe.ReplaceAllString(s, ", ")
	s = flagRe.ReplaceAllString(s, "$1")
	s = longDashRe.ReplaceAllString(s, ", ")
	return hyphensRe.ReplaceAllString(s, "-")
}
