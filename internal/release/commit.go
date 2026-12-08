package release

import (
	"regexp"
	"strings"
)

// Commit is a commit read as a Conventional Commit. Type is "" for a commit
// that is not one.
type Commit struct {
	SHA         string   `json:"sha"`
	URL         string   `json:"url,omitempty"`
	Type        string   `json:"type"`
	Scope       string   `json:"scope,omitempty"`
	Description string   `json:"description"`
	Breaking    bool     `json:"breaking,omitempty"`
	BreakingMsg string   `json:"breakingNote,omitempty"`
	ReleaseAs   *Version `json:"-"`
}

// header is "type(scope)!: description".
var header = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_-]*)(?:\(([^()\r\n]*)\))?(!)?:[ \t]*(\S.*)$`)

// breakingFooter is a "BREAKING CHANGE: note" footer.
var breakingFooter = regexp.MustCompile(`(?m)^BREAKING[ -]CHANGE:[ \t]*(.*)$`)

// releaseAsFooter is a "Release-As: 1.2.3" footer.
var releaseAsFooter = regexp.MustCompile(`(?mi)^Release-As:[ \t]*v?(\d+\.\d+\.\d+)[ \t]*$`)

// ParseCommit reads a commit message.
func ParseCommit(sha, url, message string) Commit {
	message = strings.ReplaceAll(message, "\r\n", "\n")
	first, body, _ := strings.Cut(message, "\n")
	c := Commit{SHA: sha, URL: url}
	if m := header.FindStringSubmatch(strings.TrimSpace(first)); m != nil {
		c.Type, c.Scope, c.Breaking, c.Description = strings.ToLower(m[1]), strings.TrimSpace(m[2]), m[3] == "!", strings.TrimSpace(m[4])
	}
	if c.Type == "" {
		return c // free-form message: nothing else is read
	}
	// Footers are read outside code blocks and quotes, and Release-As only in
	// the last paragraph: a pull request description pasted as the body must
	// not steer the version.
	body = unquoted(body)
	if m := breakingFooter.FindStringSubmatch(body); m != nil {
		c.Breaking = true
		c.BreakingMsg = strings.TrimSpace(m[1])
	}
	if c.Breaking && c.BreakingMsg == "" {
		c.BreakingMsg = c.Description
	}
	if m := releaseAsFooter.FindStringSubmatch(lastParagraph(body)); m != nil {
		if v, err := ParseVersion(m[1]); err == nil {
			c.ReleaseAs = &v
		}
	}
	return c
}

// unquoted drops the fenced code blocks and the quoted lines of a message body.
func unquoted(body string) string {
	var out []string
	fenced := false
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || strings.HasPrefix(t, ">") {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// lastParagraph is the text after the last blank line: the footer block.
func lastParagraph(body string) string {
	body = strings.TrimSpace(body)
	if i := strings.LastIndex(body, "\n\n"); i >= 0 {
		return body[i+2:]
	}
	return body
}
