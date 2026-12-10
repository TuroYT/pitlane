package release

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Version is a MAJOR.MINOR.PATCH version. Pre-release and build parts are
// not handled: Pitlane releases plain versions.
type Version struct{ Major, Minor, Patch int }

func (v Version) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// ParseVersion reads "1.2.3" (a leading "v" is accepted).
func ParseVersion(s string) (Version, error) {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(s), "v"), ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("not a MAJOR.MINOR.PATCH version: %q", s)
	}
	var n [3]int
	for i, p := range parts {
		// Digits only: Atoi would accept "+1" and "-1".
		if p == "" || len(p) > 9 || strings.Trim(p, "0123456789") != "" || (len(p) > 1 && p[0] == '0') {
			return Version{}, fmt.Errorf("not a MAJOR.MINOR.PATCH version: %q", s)
		}
		n[i], _ = strconv.Atoi(p)
	}
	return Version{n[0], n[1], n[2]}, nil
}

// Tag builds the tag of v from the template.
func Tag(template string, v Version) string {
	return strings.ReplaceAll(template, "{version}", v.String())
}

// VersionFromTag reads the version of a tag made with the template.
func VersionFromTag(template, tag string) (Version, error) {
	prefix, suffix, ok := strings.Cut(template, "{version}")
	if !ok || !strings.HasPrefix(tag, prefix) || !strings.HasSuffix(tag, suffix) || len(tag) < len(prefix)+len(suffix) {
		return Version{}, fmt.Errorf("the tag %q does not match the template %q", tag, template)
	}
	v := tag[len(prefix) : len(tag)-len(suffix)]
	if strings.HasPrefix(v, "v") || v != strings.TrimSpace(v) {
		return Version{}, fmt.Errorf("the tag %q does not match the template %q", tag, template)
	}
	return ParseVersion(v)
}

// Less reports whether v is lower than o.
func (v Version) Less(o Version) bool {
	if v.Major != o.Major {
		return v.Major < o.Major
	}
	if v.Minor != o.Minor {
		return v.Minor < o.Minor
	}
	return v.Patch < o.Patch
}

// bump raises v by a level.
func (v Version) bump(level string) Version {
	switch level {
	case BumpMajor:
		return Version{v.Major + 1, 0, 0}
	case BumpMinor:
		return Version{v.Major, v.Minor + 1, 0}
	default:
		return Version{v.Major, v.Minor, v.Patch + 1}
	}
}

// ErrNothingToRelease is returned by Next when no commit asks for a release.
var ErrNothingToRelease = errors.New("no commit asks for a release")

// Next returns the version that follows cur once commits are released, and
// the level that decided it. A "Release-As: x.y.z" footer in a commit sets
// the version outright. cur is nil for a repository without release: the
// first one is the initial version of cfg.
func Next(cur *Version, commits []Commit, cfg Config) (Version, string, error) {
	level := BumpNone
	for _, c := range commits {
		// A Release-As that would not move forward is ignored.
		if c.ReleaseAs != nil && (cur == nil || cur.Less(*c.ReleaseAs)) {
			return *c.ReleaseAs, "release-as", nil
		}
		level = higher(level, cfg.Level(c, cur))
	}
	if level == BumpNone {
		return Version{}, "", ErrNothingToRelease
	}
	if cur == nil {
		v, err := ParseVersion(cfg.InitialVersion)
		return v, "initial", err
	}
	return cur.bump(level), level, nil
}

// Level is the bump c asks for, given the current version (nil: none yet).
func (cfg Config) Level(c Commit, cur *Version) string {
	if c.Breaking {
		if cfg.PreMajor && cur != nil && cur.Major == 0 {
			return BumpMinor
		}
		return BumpMajor
	}
	if lvl, ok := cfg.Bump[c.Type]; ok {
		return lvl
	}
	return BumpNone
}

var bumpRank = map[string]int{BumpNone: 0, BumpPatch: 1, BumpMinor: 2, BumpMajor: 3}

func higher(a, b string) string {
	if bumpRank[b] > bumpRank[a] {
		return b
	}
	return a
}
