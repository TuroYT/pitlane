package release

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Entry is what a changelog section is made of.
type Entry struct {
	Repo     string // owner/name, for the links
	Version  Version
	Tag      string
	PrevTag  string // "" for the first release
	Date     time.Time
	Commits  []Commit // newest first
	Sections []Section
}

// prSuffix is the "(#123)" GitHub appends to a squashed commit.
var prSuffix = regexp.MustCompile(`\s\(#(\d+)\)$`)

// Changelog renders the section of a release, in the format of
// release-please: a heading with the version, the date and a compare link,
// the breaking changes, then one list per visible section.
func Changelog(e Entry) string {
	var b strings.Builder
	base := "https://github.com/" + e.Repo
	if e.PrevTag != "" {
		fmt.Fprintf(&b, "## [%s](%s/compare/%s...%s) (%s)\n", e.Version, base, e.PrevTag, e.Tag, e.Date.UTC().Format("2006-01-02"))
	} else {
		fmt.Fprintf(&b, "## %s (%s)\n", e.Version, e.Date.UTC().Format("2006-01-02"))
	}
	if lines := breakingLines(e.Commits); len(lines) > 0 {
		b.WriteString("\n### ⚠ BREAKING CHANGES\n\n" + strings.Join(lines, "\n") + "\n")
	}
	for _, s := range e.Sections {
		if lines := sectionLines(e.Commits, s, base); !s.Hidden && len(lines) > 0 {
			fmt.Fprintf(&b, "\n### %s\n\n%s\n", s.Title, strings.Join(lines, "\n"))
		}
	}
	return b.String()
}

// breakingLines lists the breaking changes of the commits.
func breakingLines(commits []Commit) []string {
	var lines []string
	for _, c := range commits {
		if c.Breaking {
			lines = append(lines, "* "+scopePrefix(c)+escapeMD(oneLine(c.BreakingMsg)))
		}
	}
	return lines
}

// sectionLines lists the commits of the type of a section.
func sectionLines(commits []Commit, s Section, base string) []string {
	var lines []string
	for _, c := range commits {
		if c.Type == s.Type {
			lines = append(lines, "* "+commitLine(c, base))
		}
	}
	return lines
}

func scopePrefix(c Commit) string {
	if c.Scope == "" {
		return ""
	}
	return "**" + escapeMD(oneLine(c.Scope)) + ":** "
}

// commitLine is one changelog line: scope, description with its pull
// request linked, and the short commit hash linked.
func commitLine(c Commit, base string) string {
	desc := escapeMD(oneLine(c.Description))
	if m := prSuffix.FindStringSubmatch(desc); m != nil {
		desc = strings.TrimSuffix(desc, m[0]) + fmt.Sprintf(" ([#%s](%s/pull/%s))", m[1], base, m[1])
	}
	line := scopePrefix(c) + desc
	if len(c.SHA) >= 7 {
		line += fmt.Sprintf(" ([%s](%s/commit/%s))", c.SHA[:7], base, c.SHA)
	}
	return line
}

// escapeMD keeps the text of a commit from making links, HTML or mentions of
// its own in the changelog, the pull request and the release notes.
var escapeMD = strings.NewReplacer("[", `\[`, "]", `\]`, "<", "&lt;", ">", "&gt;", "@", "@\u200b").Replace

// oneLine keeps a commit text on one line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Prepend puts a release section at the top of a changelog file, under its
// "# Changelog" heading. An empty file gets the heading.
func Prepend(existing, section string) string {
	section = strings.TrimRight(section, "\n") + "\n"
	existing = strings.ReplaceAll(existing, "\r\n", "\n")
	if strings.TrimSpace(existing) == "" {
		return "# Changelog\n\n" + section
	}
	// Insert before the first release heading; keep whatever stands above it
	// (title, introduction).
	idx := -1
	if strings.HasPrefix(existing, "## ") {
		idx = 0
	} else if i := strings.Index(existing, "\n## "); i >= 0 {
		idx = i + 1
	}
	if idx < 0 {
		return strings.TrimRight(existing, "\n") + "\n\n" + section
	}
	return existing[:idx] + section + "\n" + existing[idx:]
}

const (
	notesStart = "<!-- pitlane-notes -->"
	notesEnd   = "<!-- /pitlane-notes -->"
)

// PRBody is the body of the release pull request: a hidden marker Publish
// reads the version back from, and the changelog section between two
// markers (a person editing the text around them cannot break the notes).
func PRBody(v Version, section string) string {
	return "<!-- pitlane-release: " + v.String() + " -->\n" +
		"Release " + v.String() + ", prepared by Pitlane from the Conventional Commits since the last release.\n\n" +
		notesStart + "\n" + strings.TrimRight(section, "\n") + "\n" + notesEnd + "\n\n" +
		"Merge this pull request, then publish the release from the Releases tab of Pitlane.\n"
}

var prMarker = regexp.MustCompile(`^<!-- pitlane-release: (\d+\.\d+\.\d+) -->`)

// ParsePRBody reads back the version and the release notes of a body made by
// PRBody.
func ParsePRBody(body string) (Version, string, bool) {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	m := prMarker.FindStringSubmatch(body)
	if m == nil {
		return Version{}, "", false
	}
	v, err := ParseVersion(m[1])
	if err != nil {
		return Version{}, "", false
	}
	start, end := strings.Index(body, notesStart), strings.LastIndex(body, notesEnd)
	if start < 0 || end < start {
		return Version{}, "", false
	}
	notes := strings.TrimSpace(body[start+len(notesStart) : end])
	// The release page has its own title: drop the heading line.
	if first, rest, ok := strings.Cut(notes, "\n"); ok && strings.HasPrefix(first, "## ") {
		notes = strings.TrimSpace(rest)
	}
	return v, notes, true
}

// Title renders the pull request title.
func (c Config) Title(v Version) string {
	r := strings.NewReplacer("{version}", v.String(), "{tag}", Tag(c.TagTemplate, v))
	return r.Replace(c.PRTitle)
}
