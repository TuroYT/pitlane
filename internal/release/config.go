// Package release computes releases the way release-please does, from the
// Conventional Commits of a repository: the next version, the changelog and
// the text of the release pull request. It does not talk to GitHub (see
// internal/gh and internal/server).
package release

import (
	"errors"
	"fmt"
	"strings"
)

// Section is a changelog section: the commits of one Conventional Commits
// type, under a heading.
type Section struct {
	Type   string `json:"type"`
	Title  string `json:"section"`
	Hidden bool   `json:"hidden,omitempty"`
}

// Bump levels a commit type can ask for.
const (
	BumpNone  = "none"
	BumpPatch = "patch"
	BumpMinor = "minor"
	BumpMajor = "major"
)

// Config tunes how a repository is released. The zero value is not valid:
// start from Default.
type Config struct {
	// Sections lists, in order, the changelog sections. A commit type that is
	// not listed, or whose section is hidden, is left out of the changelog.
	Sections []Section `json:"sections"`
	// Bump maps a commit type to the bump it asks for (none, patch, minor or
	// major); a type that is not listed asks for none. A breaking change
	// always asks for a major bump (see PreMajor).
	Bump map[string]string `json:"bump"`
	// PreMajor makes a breaking change bump the minor version while the
	// major version is 0.
	PreMajor bool `json:"preMajor"`
	// InitialVersion is the first release of a repository without any.
	InitialVersion string `json:"initialVersion"`
	// TagTemplate builds the tag from the version; it holds {version}.
	TagTemplate string `json:"tagTemplate"`
	// Branch is the branch released ("" = the default branch of the repository).
	Branch string `json:"branch"`
	// ReleaseBranch is the branch of the release pull request.
	ReleaseBranch string `json:"releaseBranch"`
	// ChangelogPath is the changelog file the release pull request updates
	// ("" = leave it alone: the changelog is only in the pull request and the
	// release notes).
	ChangelogPath string `json:"changelogPath"`
	// VersionFile is a plain text file holding the version, written by the
	// release pull request ("" = none).
	VersionFile string `json:"versionFile"`
	// PRTitle titles the release pull request and its commit; it may hold
	// {version} and {tag}.
	PRTitle string `json:"prTitle"`
}

// Default is the configuration of a repository nobody customized: the
// release-please defaults, with the sections Pitlane itself uses.
func Default() Config {
	return Config{
		Sections: []Section{
			{Type: "feat", Title: "Features"},
			{Type: "fix", Title: "Bug Fixes"},
			{Type: "perf", Title: "Performance"},
			{Type: "refactor", Title: "Refactoring"},
			{Type: "docs", Title: "Documentation"},
			{Type: "test", Title: "Tests", Hidden: true},
			{Type: "style", Title: "Style", Hidden: true},
			{Type: "build", Title: "Build", Hidden: true},
			{Type: "ci", Title: "CI", Hidden: true},
			{Type: "chore", Title: "Chores", Hidden: true},
		},
		Bump:           map[string]string{"feat": BumpMinor, "fix": BumpPatch},
		InitialVersion: "0.1.0",
		TagTemplate:    "v{version}",
		ReleaseBranch:  "pitlane/release",
		ChangelogPath:  "CHANGELOG.md",
		PRTitle:        "chore: release {version}",
	}
}

// BranchPrefix starts the name of every release branch.
const BranchPrefix = "pitlane/"

// Limits on what a configuration may hold.
const (
	maxSections = 30
	maxText     = 200
)

// Validate checks c and returns it cleaned (types lower-cased, spaces
// trimmed). Every value ends up in a Git ref, a file path, a pull request
// title or a changelog, so each is checked.
func (c Config) Validate() (Config, error) {
	var err error
	if c.Sections, err = cleanSections(c.Sections); err != nil {
		return c, err
	}
	if c.Bump, err = cleanBump(c.Bump); err != nil {
		return c, err
	}
	c.InitialVersion = strings.TrimSpace(c.InitialVersion)
	if _, err := ParseVersion(c.InitialVersion); err != nil {
		return c, errors.New("invalid initial version: use MAJOR.MINOR.PATCH")
	}
	if err := c.cleanRefs(); err != nil {
		return c, err
	}
	if c.ChangelogPath, err = cleanPath(c.ChangelogPath); err != nil {
		return c, fmt.Errorf("changelog path: %w", err)
	}
	if c.VersionFile, err = cleanPath(c.VersionFile); err != nil {
		return c, fmt.Errorf("version file: %w", err)
	}
	if c.ChangelogPath != "" && c.ChangelogPath == c.VersionFile {
		return c, errors.New("the changelog and the version file must be two files")
	}
	c.PRTitle = strings.TrimSpace(c.PRTitle)
	if c.PRTitle == "" || len(c.PRTitle) > maxText || strings.ContainsAny(c.PRTitle, "\r\n") {
		return c, errors.New("invalid pull request title: 1 to 200 characters on one line")
	}
	return c, nil
}

const errBadType = "invalid commit type %q: use letters, digits, '-' and '_'"

func cleanSections(in []Section) ([]Section, error) {
	if len(in) > maxSections {
		return nil, fmt.Errorf("at most %d changelog sections", maxSections)
	}
	seen := map[string]bool{}
	out := make([]Section, 0, len(in))
	for _, s := range in {
		s.Type, s.Title = strings.ToLower(strings.TrimSpace(s.Type)), strings.TrimSpace(s.Title)
		switch {
		case !validType(s.Type):
			return nil, fmt.Errorf(errBadType, s.Type)
		case seen[s.Type]:
			return nil, fmt.Errorf("the commit type %q has two sections", s.Type)
		case s.Title == "" || len(s.Title) > 60 || strings.ContainsAny(s.Title, "\r\n"):
			return nil, fmt.Errorf("invalid section title for %q: 1 to 60 characters on one line", s.Type)
		}
		seen[s.Type] = true
		out = append(out, s)
	}
	return out, nil
}

func cleanBump(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for typ, lvl := range in {
		typ = strings.ToLower(strings.TrimSpace(typ))
		if !validType(typ) {
			return nil, fmt.Errorf(errBadType, typ)
		}
		if _, ok := bumpRank[lvl]; !ok {
			return nil, fmt.Errorf("invalid bump %q for %q: use none, patch, minor or major", lvl, typ)
		}
		if lvl != BumpNone {
			out[typ] = lvl
		}
	}
	return out, nil
}

// cleanRefs checks the tag template and the two branches.
func (c *Config) cleanRefs() error {
	c.TagTemplate = strings.TrimSpace(c.TagTemplate)
	if strings.Count(c.TagTemplate, "{version}") != 1 || !validRef(strings.ReplaceAll(c.TagTemplate, "{version}", "1.0.0")) {
		return errors.New("invalid tag template: it needs exactly one {version} and only letters, digits and . _ - / characters")
	}
	c.Branch = strings.TrimSpace(c.Branch)
	if c.Branch != "" && !validRef(c.Branch) {
		return errors.New("invalid branch name")
	}
	// Pitlane force-pushes this branch on every update: it must be one of its
	// own, never a branch someone works on.
	c.ReleaseBranch = strings.TrimSpace(c.ReleaseBranch)
	if !validRef(c.ReleaseBranch) || !strings.HasPrefix(c.ReleaseBranch, BranchPrefix) || len(c.ReleaseBranch) == len(BranchPrefix) {
		return errors.New("invalid release branch name: it must start with " + BranchPrefix + ", Pitlane rewrites it on every update")
	}
	if c.ReleaseBranch == c.Branch {
		return errors.New("the release branch must differ from the released branch")
	}
	return nil
}

func validType(s string) bool {
	if s == "" || len(s) > 30 {
		return false
	}
	for _, r := range s {
		if r != '-' && r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') {
			return false
		}
	}
	return true
}

// validRef accepts a branch or tag name made of letters, digits and . _ - /,
// without the forms Git refuses.
func validRef(s string) bool {
	if s == "" || len(s) > 100 || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") ||
		strings.HasPrefix(s, "-") || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") ||
		strings.HasSuffix(s, ".lock") || strings.Contains(s, "..") || strings.Contains(s, "//") || strings.Contains(s, "/.") {
		return false
	}
	for _, r := range s {
		if r != '.' && r != '_' && r != '-' && r != '/' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// cleanPath checks a repository file path: relative, without "..", made of
// ordinary characters. "" is allowed (no file).
func cleanPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if len(p) > maxText || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.Contains(p, "//") {
		return "", errors.New("use a path relative to the repository root")
	}
	if strings.HasPrefix(strings.ToLower(p), ".github/") {
		return "", errors.New("files under .github cannot be changed by Pitlane")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." || seg == ".git" || seg == "" {
			return "", errors.New("use a path relative to the repository root")
		}
	}
	for _, r := range p {
		if r != '.' && r != '_' && r != '-' && r != '/' && r != '+' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return "", errors.New("only letters, digits and . _ - + / are allowed")
		}
	}
	return p, nil
}
