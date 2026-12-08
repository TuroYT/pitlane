package release

import (
	"strings"
	"testing"
	"time"
)

func TestParseCommit(t *testing.T) {
	for _, tc := range []struct {
		msg              string
		typ, scope, desc string
		breaking         bool
		note, releaseAs  string
	}{
		{msg: "feat: add a tab", typ: "feat", desc: "add a tab"},
		{msg: "fix(scaler): stop preparing slots (#117)", typ: "fix", scope: "scaler", desc: "stop preparing slots (#117)"},
		{msg: "FEAT(api)!: drop v1\n\nbody", typ: "feat", scope: "api", desc: "drop v1", breaking: true, note: "drop v1"},
		{msg: "fix: x\n\nBREAKING CHANGE: the flag is gone", typ: "fix", desc: "x", breaking: true, note: "the flag is gone"},
		{msg: "chore: x\n\nBREAKING-CHANGE: y\nRelease-As: 2.0.0", typ: "chore", desc: "x", breaking: true, note: "y", releaseAs: "2.0.0"},
		{msg: "Merge pull request #5 from a/b"},
		{msg: "wip: ", typ: ""},
		{msg: "feat:no space", typ: "feat", desc: "no space"},
		{msg: "feat: a\r\n\r\nBREAKING CHANGE: b\r\n", typ: "feat", desc: "a", breaking: true, note: "b"},
		{msg: "text mentioning BREAKING CHANGE: inline"},
		// Footers inside a quote or a code block, or Release-As away from the footer block, are not read.
		{msg: "fix: a\n\n> BREAKING CHANGE: quoted\n\n```\nBREAKING CHANGE: code\n```\n\nRelease-As: 9.0.0\n\nmore text", typ: "fix", desc: "a"},
	} {
		c := ParseCommit("abc1234def", "u", tc.msg)
		ra := ""
		if c.ReleaseAs != nil {
			ra = c.ReleaseAs.String()
		}
		if c.Type != tc.typ || c.Scope != tc.scope || c.Description != tc.desc || c.Breaking != tc.breaking || c.BreakingMsg != tc.note || ra != tc.releaseAs {
			t.Errorf("%q: got %+v (releaseAs %q)", tc.msg, c, ra)
		}
	}
}

func TestVersion(t *testing.T) {
	for _, bad := range []string{"", "1", "1.2", "1.2.3.4", "a.b.c", "1.2.-3", "1.+2.3", "01.2.3", "1..3", "1.2.3-rc1", "1.2.9999999999"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("%q should not parse", bad)
		}
	}
	v, err := ParseVersion("v1.2.3")
	if err != nil || v != (Version{1, 2, 3}) || v.String() != "1.2.3" {
		t.Fatalf("got %v, %v", v, err)
	}
	if got := Tag("rel-{version}-x", v); got != "rel-1.2.3-x" {
		t.Fatal(got)
	}
	if got, err := VersionFromTag("rel-{version}-x", "rel-4.5.6-x"); err != nil || got != (Version{4, 5, 6}) {
		t.Fatal(got, err)
	}
	if _, err := VersionFromTag("{version}", "v1.2.3"); err == nil {
		t.Error("a leading v is not part of an empty-prefix template")
	}
	for _, tag := range []string{"v4.5.6", "rel-4.5.6", "rel--x", "x", "rel-v4.5.6-x"} {
		if _, err := VersionFromTag("rel-{version}-x", tag); err == nil {
			t.Errorf("tag %q should not match", tag)
		}
	}
	if !(Version{1, 2, 3}).Less(Version{1, 3, 0}) || (Version{2, 0, 0}).Less(Version{1, 9, 9}) || (Version{1, 2, 3}).Less(Version{1, 2, 3}) {
		t.Error("Less")
	}
}

func commits(msgs ...string) []Commit {
	var out []Commit
	for _, m := range msgs {
		out = append(out, ParseCommit("0123456789abcdef", "", m))
	}
	return out
}

func TestNext(t *testing.T) {
	cfg := Default()
	cur := Version{1, 5, 2}
	for _, tc := range []struct {
		name string
		cur  *Version
		cfg  func(*Config)
		msgs []string
		want string
		lvl  string
		err  error
	}{
		{name: "fix", cur: &cur, msgs: []string{"fix: a", "chore: b"}, want: "1.5.3", lvl: BumpPatch},
		{name: "feat beats fix", cur: &cur, msgs: []string{"fix: a", "feat: b"}, want: "1.6.0", lvl: BumpMinor},
		{name: "breaking", cur: &cur, msgs: []string{"feat: a", "fix!: b"}, want: "2.0.0", lvl: BumpMajor},
		{name: "breaking footer on a chore", cur: &cur, msgs: []string{"chore: a\n\nBREAKING CHANGE: x"}, want: "2.0.0", lvl: BumpMajor},
		{name: "nothing", cur: &cur, msgs: []string{"chore: a", "docs: b", "random text"}, err: ErrNothingToRelease},
		{name: "no commits", cur: &cur, err: ErrNothingToRelease},
		{name: "first release", msgs: []string{"fix: a"}, want: "0.1.0", lvl: "initial"},
		{name: "first release, nothing", msgs: []string{"chore: a"}, err: ErrNothingToRelease},
		{name: "pre-major breaking", cur: &Version{0, 4, 1}, cfg: func(c *Config) { c.PreMajor = true }, msgs: []string{"feat!: a"}, want: "0.5.0", lvl: BumpMinor},
		{name: "pre-major off", cur: &Version{0, 4, 1}, msgs: []string{"feat!: a"}, want: "1.0.0", lvl: BumpMajor},
		{name: "pre-major only below 1", cur: &cur, cfg: func(c *Config) { c.PreMajor = true }, msgs: []string{"feat!: a"}, want: "2.0.0", lvl: BumpMajor},
		{name: "custom bump", cur: &cur, cfg: func(c *Config) { c.Bump["perf"] = BumpPatch; c.Bump["feat"] = BumpPatch }, msgs: []string{"perf: a", "feat: b"}, want: "1.5.3", lvl: BumpPatch},
		{name: "release-as", cur: &cur, msgs: []string{"fix: a", "chore: b\n\nRelease-As: 3.0.0"}, want: "3.0.0", lvl: "release-as"},
		{name: "release-as behind is ignored", cur: &cur, msgs: []string{"fix: a\n\nRelease-As: 1.0.0"}, want: "1.5.3", lvl: BumpPatch},
	} {
		c := cfg
		c.Bump = map[string]string{"feat": BumpMinor, "fix": BumpPatch}
		if tc.cfg != nil {
			tc.cfg(&c)
		}
		got, lvl, err := Next(tc.cur, commits(tc.msgs...), c)
		if err != tc.err {
			t.Errorf("%s: error %v, want %v", tc.name, err, tc.err)
			continue
		}
		if tc.err == nil && (got.String() != tc.want || lvl != tc.lvl) {
			t.Errorf("%s: got %v (%s), want %s (%s)", tc.name, got, lvl, tc.want, tc.lvl)
		}
	}
}

func TestChangelog(t *testing.T) {
	cs := []Commit{
		ParseCommit("1111111aaaa", "", "feat(ui): releases tab (#9)"),
		ParseCommit("2222222bbbb", "", "fix: crash\n\nBREAKING CHANGE: config renamed"),
		ParseCommit("3333333cccc", "", "chore: noise"),
		ParseCommit("4444444dddd", "", "docs: more\nwords"),
	}
	e := Entry{Repo: "o/r", Version: Version{1, 6, 0}, Tag: "v1.6.0", PrevTag: "v1.5.2", Date: time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC), Commits: cs, Sections: Default().Sections}
	want := `## [1.6.0](https://github.com/o/r/compare/v1.5.2...v1.6.0) (2026-12-08)

### ⚠ BREAKING CHANGES

* config renamed

### Features

* **ui:** releases tab ([#9](https://github.com/o/r/pull/9)) ([1111111](https://github.com/o/r/commit/1111111aaaa))

### Bug Fixes

* crash ([2222222](https://github.com/o/r/commit/2222222bbbb))

### Documentation

* more ([4444444](https://github.com/o/r/commit/4444444dddd))
`
	if got := Changelog(e); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	e.PrevTag = ""
	if got := Changelog(e); !strings.HasPrefix(got, "## 1.6.0 (2026-12-08)\n") {
		t.Fatalf("first release heading: %q", got)
	}
	// Links, HTML and mentions of a commit are neutralised.
	e.Commits = []Commit{{Type: "fix", Description: "see [x](http://evil) <b>hi</b> @octocat", Scope: "a<b", SHA: "abc"}}
	if got := Changelog(e); !strings.Contains(got, `\[x\]`) || strings.Contains(got, "<b>") || strings.Contains(got, "@octocat") || strings.Contains(got, "a<b") {
		t.Fatalf("not escaped: %q", got)
	}
	// Markup in a commit stays on its line.
	e.Commits = []Commit{{Type: "fix", Description: "a\n## b", SHA: "abc"}}
	if got := Changelog(e); strings.Contains(got, "\n## b") {
		t.Fatalf("heading injected: %q", got)
	}
}

func TestPrepend(t *testing.T) {
	sec := "## 2.0.0 (x)\n\n### Features\n\n* a\n"
	for _, tc := range []struct{ name, in, want string }{
		{"empty", "", "# Changelog\n\n" + sec},
		{"under the title", "# Changelog\n\n## 1.0.0 (y)\n\n* b\n", "# Changelog\n\n" + sec + "\n## 1.0.0 (y)\n\n* b\n"},
		{"no previous release", "# Changelog\n", "# Changelog\n\n" + sec},
		{"starts with a release", "## 1.0.0\n", sec + "\n## 1.0.0\n"},
		{"crlf", "# Changelog\r\n\r\n## 1.0.0\r\n", "# Changelog\n\n" + sec + "\n## 1.0.0\n"},
	} {
		if got := Prepend(tc.in, sec); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPRBody(t *testing.T) {
	sec := "## [1.6.0](u) (2026-12-08)\n\n### Features\n\n* a\n"
	body := PRBody(Version{1, 6, 0}, sec)
	v, notes, ok := ParsePRBody(body)
	if !ok || v != (Version{1, 6, 0}) || notes != "### Features\n\n* a" {
		t.Fatalf("got %v %q %v", v, notes, ok)
	}
	// Text added around the notes does not disturb them, whatever it holds.
	edited := strings.Replace(body, "Merge this", "---\n\nMerge this", 1)
	if _, notes, ok := ParsePRBody(edited); !ok || notes != "### Features\n\n* a" {
		t.Fatalf("edited: %q %v", notes, ok)
	}
	if _, _, ok := ParsePRBody(strings.ReplaceAll(body, notesStart, "")); ok {
		t.Fatal("a body without notes markers must not be published")
	}
	if _, _, ok := ParsePRBody("hand written"); ok {
		t.Fatal("a body without marker is not ours")
	}
	if _, _, ok := ParsePRBody("<!-- pitlane-release: 1.x.0 -->"); ok {
		t.Fatal("bad version")
	}
}

func TestTitle(t *testing.T) {
	c := Default()
	c.PRTitle = "release {tag} ({version})"
	if got := c.Title(Version{1, 2, 3}); got != "release v1.2.3 (1.2.3)" {
		t.Fatal(got)
	}
}

func TestValidate(t *testing.T) {
	good, err := Default().Validate()
	if err != nil {
		t.Fatal(err)
	}
	if good.Bump["feat"] != BumpMinor || good.TagTemplate != "v{version}" {
		t.Fatalf("%+v", good)
	}
	for name, mod := range map[string]func(*Config){
		"type":           func(c *Config) { c.Sections[0].Type = "a b" },
		"dup type":       func(c *Config) { c.Sections[1].Type = "feat" },
		"empty title":    func(c *Config) { c.Sections[0].Title = " " },
		"multiline":      func(c *Config) { c.Sections[0].Title = "a\nb" },
		"many sections":  func(c *Config) { c.Sections = append(c.Sections, make([]Section, 40)...) },
		"bump level":     func(c *Config) { c.Bump["feat"] = "huge" },
		"bump type":      func(c *Config) { c.Bump["A/B"] = BumpPatch },
		"initial":        func(c *Config) { c.InitialVersion = "1" },
		"no {version}":   func(c *Config) { c.TagTemplate = "v1" },
		"two {version}":  func(c *Config) { c.TagTemplate = "{version}{version}" },
		"tag space":      func(c *Config) { c.TagTemplate = "v {version}" },
		"tag dotdot":     func(c *Config) { c.TagTemplate = "a..b{version}" },
		"branch":         func(c *Config) { c.Branch = "a b" },
		"release branch": func(c *Config) { c.ReleaseBranch = "-x" },
		"not ours":       func(c *Config) { c.ReleaseBranch = "main" },
		"only prefix":    func(c *Config) { c.ReleaseBranch = BranchPrefix },
		"workflow file":  func(c *Config) { c.ChangelogPath = ".github/workflows/x.yml" },
		"same branch":    func(c *Config) { c.Branch = c.ReleaseBranch },
		"abs path":       func(c *Config) { c.ChangelogPath = "/etc/passwd" },
		"dotdot path":    func(c *Config) { c.ChangelogPath = "a/../b" },
		"git path":       func(c *Config) { c.ChangelogPath = ".git/config" },
		"version file":   func(c *Config) { c.VersionFile = "a b" },
		"same files":     func(c *Config) { c.VersionFile = c.ChangelogPath },
		"empty title pr": func(c *Config) { c.PRTitle = "" },
		"pr newline":     func(c *Config) { c.PRTitle = "a\nb" },
	} {
		c := Default()
		mod(&c)
		if _, err := c.Validate(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	c := Default()
	c.Sections[0].Type = " FEAT "
	c.Bump = map[string]string{" Feat ": BumpMinor, "chore": BumpNone}
	c.ChangelogPath, c.VersionFile, c.Branch = "", "version.txt", "main"
	got, err := c.Validate()
	if err != nil || got.Sections[0].Type != "feat" || got.Bump["feat"] != BumpMinor || len(got.Bump) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
}
