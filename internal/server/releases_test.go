package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TuroYT/pitlane/internal/gh"
	"github.com/TuroYT/pitlane/internal/release"
	"github.com/TuroYT/pitlane/internal/store"
)

// fakeRepo is a GitHub repository in memory.
type fakeRepo struct {
	latest    *gh.ReleaseInfo
	commits   []gh.RepoCommit
	head      string
	files     map[string]string // by "branch:path"
	branches  map[string]string
	open      []gh.PullRequest
	closed    []gh.PullRequest
	tags      map[string]bool // tags with a published release
	truncated bool
	failWrite error // returned by WriteFile
	err       error // returned by every call

	created []gh.PullRequest
	updated []int
	release []string // tag, target, notes of each CreateRelease
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{head: "headsha", files: map[string]string{}, branches: map[string]string{"main": "headsha"}, tags: map[string]bool{}}
}

func (f *fakeRepo) DefaultBranch(context.Context) (string, error) { return "main", f.err }
func (f *fakeRepo) LatestRelease(context.Context) (*gh.ReleaseInfo, error) {
	return f.latest, f.err
}
func (f *fakeRepo) CommitsSince(context.Context, string, string) ([]gh.RepoCommit, bool, error) {
	return f.commits, f.truncated, f.err
}
func (f *fakeRepo) BranchSHA(_ context.Context, b string) (string, error) {
	return f.branches[b], f.err
}
func (f *fakeRepo) ResetBranch(_ context.Context, b, sha string) error {
	f.branches[b] = sha
	return f.err
}
func (f *fakeRepo) ReadFile(_ context.Context, path, ref string) (gh.File, bool, error) {
	c, ok := f.files["main:"+path]
	return gh.File{SHA: "blob-" + path, Content: c}, ok, f.err
}
func (f *fakeRepo) WriteFile(_ context.Context, path, branch, msg, content, sha string) error {
	if f.failWrite != nil {
		return f.failWrite
	}
	f.files[branch+":"+path] = content
	return f.err
}
func (f *fakeRepo) PullRequests(_ context.Context, _, state string) ([]gh.PullRequest, error) {
	if state == "open" {
		return f.open, f.err
	}
	return f.closed, f.err
}
func (f *fakeRepo) CreatePullRequest(_ context.Context, head, base, title, body string) (gh.PullRequest, error) {
	pr := gh.PullRequest{Number: 7, Title: title, Body: body, URL: "https://github.com/acme/web/pull/7"}
	f.created = append(f.created, pr)
	return pr, f.err
}
func (f *fakeRepo) UpdatePullRequest(_ context.Context, n int, title, body string) (gh.PullRequest, error) {
	f.updated = append(f.updated, n)
	return gh.PullRequest{Number: n, Title: title, Body: body}, f.err
}
func (f *fakeRepo) ReleaseByTag(_ context.Context, tag string) (*gh.ReleaseInfo, error) {
	if f.tags[tag] {
		return &gh.ReleaseInfo{Tag: tag}, f.err
	}
	return nil, f.err
}
func (f *fakeRepo) CreateRelease(_ context.Context, tag, target, name, notes string) (gh.ReleaseInfo, error) {
	f.release = append(f.release, tag, target, notes)
	f.tags[tag] = true
	return gh.ReleaseInfo{Tag: tag, URL: "https://github.com/acme/web/releases/tag/" + tag}, f.err
}

func commit(sha, msg string) gh.RepoCommit {
	return gh.RepoCommit{SHA: sha + "0000000", URL: "https://github.com/acme/web/commit/" + sha, Message: msg}
}

func releaseServer(t *testing.T, repo *fakeRepo) (*Server, *store.Store, http.Handler, int64) {
	t.Helper()
	s, st, _, h := apiServer(t)
	s.releaseRepo = func(context.Context, store.Target) (releaseRepo, error) { return repo, nil }
	tg, err := st.CreateTarget(store.Target{Kind: "repo", Owner: "acme", Repo: "web", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return s, st, h, tg.ID
}

func decodeView(t *testing.T, w interface {
	Bytes() []byte
}) releaseView {
	t.Helper()
	var v releaseView
	if err := json.Unmarshal(w.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestReleaseView(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "v1.5.2", URL: "u", PublishedAt: time.Unix(1000, 0)}
	repo.commits = []gh.RepoCommit{
		commit("c3", "feat(ui): releases tab (#9)"),
		commit("c2", "chore: noise"),
		commit("c1", "fix: crash"),
	}
	_, _, h, id := releaseServer(t, repo)
	path := "/api/releases/" + itoa(id)

	if w := get(h, path, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", w.Code)
	}
	w := get(h, path, "vera")
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	v := decodeView(t, w.Body)
	if v.Current == nil || v.Current.Version != "1.5.2" || v.Next == nil || v.Next.Version != "1.6.0" || v.Next.Tag != "v1.6.0" || v.Next.Level != "minor" {
		t.Fatalf("%+v %+v", v.Current, v.Next)
	}
	if len(v.Commits) != 3 || v.Commits[0].Effect != "minor" || !v.Commits[0].InChangelog || v.Commits[1].InChangelog || v.Commits[2].Effect != "patch" {
		t.Fatalf("%+v", v.Commits)
	}
	if !strings.Contains(v.Changelog, "### Features") || !strings.Contains(v.Changelog, "compare/v1.5.2...v1.6.0") || strings.Contains(v.Changelog, "noise") {
		t.Fatalf("%s", v.Changelog)
	}
	if v.Branch != "main" || v.PR != nil || v.Publish != nil || v.Problem != "" {
		t.Fatalf("%+v", v)
	}
}

func TestReleaseViewOtherStates(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "v1.5.2"}
	_, _, h, id := releaseServer(t, repo)
	path := "/api/releases/" + itoa(id)

	// Nothing to release.
	repo.commits = []gh.RepoCommit{commit("c2", "chore: noise")}
	if v := decodeView(t, get(h, path, "vera").Body); v.Next != nil || v.Changelog != "" || len(v.Commits) != 1 {
		t.Fatalf("%+v", v)
	}

	// No release yet: the first one is the initial version.
	repo.latest, repo.commits = nil, []gh.RepoCommit{commit("c1", "fix: a")}
	if v := decodeView(t, get(h, path, "vera").Body); v.Current != nil || v.Next == nil || v.Next.Version != "0.1.0" || v.Next.Level != "initial" {
		t.Fatalf("%+v", v)
	}

	// A latest release the template cannot read.
	repo.latest = &gh.ReleaseInfo{Tag: "nightly"}
	if v := decodeView(t, get(h, path, "vera").Body); v.Problem == "" || v.Next != nil {
		t.Fatalf("%+v", v)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestReleaseOrganizationAndUnknown(t *testing.T) {
	t.Parallel()
	_, st, h, _ := releaseServer(t, newFakeRepo())
	org, err := st.CreateTarget(store.Target{Kind: "org", Owner: "acme", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if w := get(h, "/api/releases/"+itoa(org.ID), "vera"); w.Code != http.StatusBadRequest {
		t.Fatalf("org: %d", w.Code)
	}
	if w := get(h, "/api/releases/999", "vera"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown: %d", w.Code)
	}
}

func TestReleaseGitHubErrors(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	_, _, h, id := releaseServer(t, repo)
	for code, want := range map[int]string{403: "permissions", 404: "permissions", 422: "ruleset", 500: "cannot read"} {
		repo.err = &gh.StatusError{Code: code}
		w := get(h, "/api/releases/"+itoa(id), "vera")
		if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%d: %d %s", code, w.Code, w.Body)
		}
	}
}

// GitHub's own words and the status tell the access failures apart.
func TestReleaseGitHubErrorDetail(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	_, _, h, id := releaseServer(t, repo)
	for _, tc := range []struct {
		err  *gh.StatusError
		want []string
	}{
		{&gh.StatusError{Code: 401}, []string{"(401)", "credentials"}},
		{&gh.StatusError{Code: 403, Detail: "Resource not accessible by integration, needs contents=read"}, []string{"(403)", `GitHub said: \"Resource not accessible by integration, needs contents=read\"`}},
		{&gh.StatusError{Code: 404, Detail: "Not Found"}, []string{"(404)", "installation", `GitHub said: \"Not Found\"`}},
	} {
		repo.err = tc.err
		w := get(h, "/api/releases/"+itoa(id), "vera")
		for _, want := range tc.want {
			if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), want) {
				t.Errorf("%d: want %q in %d %s", tc.err.Code, want, w.Code, w.Body)
			}
		}
	}
}

func TestReleaseConfig(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "rel-1.0.0"}
	repo.commits = []gh.RepoCommit{commit("c1", "perf: faster")}
	s, st, h, id := releaseServer(t, repo)
	cfgPath := "/api/releases/" + itoa(id) + "/config"

	good := release.Default()
	good.TagTemplate = "rel-{version}"
	good.Bump["perf"] = release.BumpPatch
	body, _ := json.Marshal(good)
	if w := send(h, "PUT", cfgPath, string(body), session("vera")); w.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", w.Code)
	}
	if w := send(h, "PUT", cfgPath, string(body), session("oscar")); w.Code != http.StatusForbidden {
		t.Fatalf("operator: %d", w.Code)
	}
	for _, bad := range []string{`{`, `{"tagTemplate":"nope"}`, `{"changelogPath":"../x"}`, `{"bump":{"feat":"huge"}}`} {
		if w := send(h, "PUT", cfgPath, bad, session("alice")); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if w := send(h, "PUT", cfgPath, string(body), session("alice")); w.Code != http.StatusOK {
		t.Fatalf("admin: %d %s", w.Code, w.Body)
	}
	v := decodeView(t, get(h, "/api/releases/"+itoa(id), "vera").Body)
	if v.Next == nil || v.Next.Tag != "rel-1.0.1" || v.Config.Bump["perf"] != release.BumpPatch {
		t.Fatalf("%+v %+v", v.Next, v.Config)
	}
	// Fields a request leaves out keep their defaults.
	if w := send(h, "PUT", cfgPath, `{"tagTemplate":"x{version}"}`, session("alice")); w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	if c := s.releaseConfig(store.Target{ID: id}); c.TagTemplate != "x{version}" || c.ChangelogPath != "CHANGELOG.md" || c.Bump["feat"] != release.BumpMinor || len(c.Sections) == 0 {
		t.Fatalf("%+v", c)
	}
	// A stored value that is not valid reads as the defaults.
	_ = st.Set(releaseConfigKey(store.Target{ID: id}), `{"tagTemplate":"bad"}`)
	if c := s.releaseConfig(store.Target{ID: id}); c.TagTemplate != "v{version}" {
		t.Fatalf("%+v", c)
	}
	_ = st.Set(releaseConfigKey(store.Target{ID: id}), `not json`)
	if c := s.releaseConfig(store.Target{ID: id}); c.TagTemplate != "v{version}" {
		t.Fatalf("%+v", c)
	}
	if got := audited(t, st, "release.config"); got != 2 {
		t.Fatalf("%d audit entries", got)
	}
}

func audited(t *testing.T, st *store.Store, action string) int {
	t.Helper()
	entries, _, err := st.AuditPage(context.Background(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.Action == action {
			n++
		}
	}
	return n
}

func TestReleasePR(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "v1.5.2"}
	repo.commits = []gh.RepoCommit{commit("c1", "feat: a tab")}
	repo.files["main:CHANGELOG.md"] = "# Changelog\n\n## 1.5.2 (old)\n\n* x\n"
	_, st, h, id := releaseServer(t, repo)
	pr := "/api/releases/" + itoa(id) + "/pr"

	if w := send(h, "POST", pr, "", session("oscar")); w.Code != http.StatusForbidden {
		t.Fatalf("operator: %d", w.Code)
	}
	w := send(h, "POST", pr, "", session("alice"))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if repo.branches["pitlane/release"] != "c10000000" || len(repo.created) != 1 || len(repo.updated) != 0 {
		t.Fatalf("branches %v, created %d, updated %v", repo.branches, len(repo.created), repo.updated)
	}
	got := repo.files["pitlane/release:CHANGELOG.md"]
	if !strings.HasPrefix(got, "# Changelog\n\n## [1.6.0]") || !strings.Contains(got, "## 1.5.2 (old)") || !strings.Contains(got, "a tab") {
		t.Fatalf("changelog:\n%s", got)
	}
	if repo.created[0].Title != "chore: release 1.6.0" {
		t.Fatalf("title %q", repo.created[0].Title)
	}
	if v, notes, ok := release.ParsePRBody(repo.created[0].Body); !ok || v.String() != "1.6.0" || !strings.Contains(notes, "a tab") {
		t.Fatalf("body %q", repo.created[0].Body)
	}
	if v := decodeView(t, w.Body); v.PR == nil || v.PR.Number != 7 || v.PR.Version != "1.6.0" {
		t.Fatalf("%+v", v.PR)
	}

	releasePRUpdate(t, repo, st, h, id)
}

// With the pull request open, a new run updates it instead of opening another.
func releasePRUpdate(t *testing.T, repo *fakeRepo, st *store.Store, h http.Handler, id int64) {
	t.Helper()
	pr := "/api/releases/" + itoa(id) + "/pr"
	repo.open = []gh.PullRequest{{Number: 7, Title: "t", Body: repo.created[0].Body}}
	repo.commits = append([]gh.RepoCommit{commit("c2", "feat!: breaking")}, repo.commits...)
	if w := send(h, "POST", pr, "", session("alice")); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(repo.created) != 1 || len(repo.updated) != 1 || repo.updated[0] != 7 {
		t.Fatalf("created %d, updated %v", len(repo.created), repo.updated)
	}
	if !strings.Contains(repo.files["pitlane/release:CHANGELOG.md"], "## [2.0.0]") {
		t.Fatalf("not updated:\n%s", repo.files["pitlane/release:CHANGELOG.md"])
	}
	if audited(t, st, "release.pr") != 2 {
		t.Fatal("audit")
	}

	// A version file is written too.
	cfg := release.Default()
	cfg.VersionFile = "version.txt"
	b, _ := json.Marshal(cfg)
	send(h, "PUT", "/api/releases/"+itoa(id)+"/config", string(b), session("alice"))
	send(h, "POST", pr, "", session("alice"))
	if repo.files["pitlane/release:version.txt"] != "2.0.0\n" {
		t.Fatalf("version file %q", repo.files["pitlane/release:version.txt"])
	}
}

func TestReleasePRRefused(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "v1.0.0"}
	_, _, h, id := releaseServer(t, repo)
	pr := "/api/releases/" + itoa(id) + "/pr"
	call := func() *struct {
		code int
		body string
	} {
		w := send(h, "POST", pr, "", session("alice"))
		return &struct {
			code int
			body string
		}{w.Code, w.Body.String()}
	}

	// Nothing to release.
	repo.commits = []gh.RepoCommit{commit("c1", "chore: x")}
	if r := call(); r.code != http.StatusConflict || !strings.Contains(r.body, "no commit") {
		t.Fatalf("%d %s", r.code, r.body)
	}
	repo.commits = []gh.RepoCommit{commit("c1", "fix: x")}

	// No file to change.
	cfg := release.Default()
	cfg.ChangelogPath = ""
	b, _ := json.Marshal(cfg)
	send(h, "PUT", "/api/releases/"+itoa(id)+"/config", string(b), session("alice"))
	if r := call(); r.code != http.StatusBadRequest || !strings.Contains(r.body, "file") {
		t.Fatalf("%d %s", r.code, r.body)
	}
	b, _ = json.Marshal(release.Default())
	send(h, "PUT", "/api/releases/"+itoa(id)+"/config", string(b), session("alice"))

	// A merged release is waiting to be published.
	repo.closed = []gh.PullRequest{{Number: 3, MergedAt: time.Now(), Body: release.PRBody(release.Version{Major: 1, Minor: 0, Patch: 1}, "## x\n\n* y\n")}}
	if r := call(); r.code != http.StatusConflict || !strings.Contains(r.body, "publish it first") {
		t.Fatalf("%d %s", r.code, r.body)
	}
	repo.closed = nil

	// A latest release the template cannot read.
	repo.latest = &gh.ReleaseInfo{Tag: "nightly"}
	if r := call(); r.code != http.StatusConflict {
		t.Fatalf("%d %s", r.code, r.body)
	}
}

func TestReleasePublish(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "v1.5.2"}
	_, st, h, id := releaseServer(t, repo)
	pub := "/api/releases/" + itoa(id) + "/publish"
	view := "/api/releases/" + itoa(id)

	if w := send(h, "POST", pub, "", session("oscar")); w.Code != http.StatusForbidden {
		t.Fatalf("operator: %d", w.Code)
	}
	if w := send(h, "POST", pub, "", session("alice")); w.Code != http.StatusConflict {
		t.Fatalf("nothing merged: %d %s", w.Code, w.Body)
	}

	body := release.PRBody(release.Version{Major: 1, Minor: 6, Patch: 0}, "## [1.6.0](u) (2026-12-08)\n\n### Features\n\n* a tab\n")
	repo.closed = []gh.PullRequest{
		{Number: 9, Body: body},                            // closed without merge
		{Number: 8, Body: "by hand", MergedAt: time.Now()}, // not ours
		{Number: 7, Body: body, MergedAt: time.Now(), MergeCommitSHA: "mergesha", URL: "https://x/pull/7"},
	}
	v := decodeView(t, get(h, view, "vera").Body)
	if v.Publish == nil || v.Publish.Tag != "v1.6.0" || v.Publish.PR != 7 {
		t.Fatalf("%+v", v.Publish)
	}
	w := send(h, "POST", pub, "", session("alice"))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(repo.release) != 3 || repo.release[0] != "v1.6.0" || repo.release[1] != "mergesha" || !strings.Contains(repo.release[2], "a tab") || strings.Contains(repo.release[2], "## [1.6.0]") {
		t.Fatalf("%q", repo.release)
	}
	// Published: nothing is pending any more.
	if v := decodeView(t, get(h, view, "vera").Body); v.Publish != nil {
		t.Fatalf("%+v", v.Publish)
	}
	if w := send(h, "POST", pub, "", session("alice")); w.Code != http.StatusConflict {
		t.Fatalf("twice: %d", w.Code)
	}
	if audited(t, st, "release.publish") != 1 {
		t.Fatal("audit")
	}

	// GitHub refuses (a ruleset on the tag).
	delete(repo.tags, "v1.6.0")
	repo.err = &gh.StatusError{Code: 422}
	if w := send(h, "POST", pub, "", session("alice")); w.Code != http.StatusBadGateway {
		t.Fatalf("%d", w.Code)
	}
}

func TestReleaseConfigBranchPrefix(t *testing.T) {
	t.Parallel()
	_, _, h, id := releaseServer(t, newFakeRepo())
	for _, bad := range []string{`{"releaseBranch":"main"}`, `{"releaseBranch":"develop"}`, `{"releaseBranch":"pitlane/"}`} {
		if w := send(h, "PUT", "/api/releases/"+itoa(id)+"/config", bad, session("alice")); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if w := send(h, "PUT", "/api/releases/"+itoa(id)+"/config", `{"releaseBranch":"pitlane/rel-2","sections":null,"bump":null}`, session("alice")); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"feat"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestReleasePRTruncatedAndRestored(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "v1.0.0"}
	repo.commits = []gh.RepoCommit{commit("c1", "fix: a")}
	repo.branches["pitlane/release"] = "oldsha"
	_, _, h, id := releaseServer(t, repo)
	pr := "/api/releases/" + itoa(id) + "/pr"

	repo.truncated = true
	if w := send(h, "POST", pr, "", session("alice")); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "500 commits") {
		t.Fatalf("truncated: %d %s", w.Code, w.Body)
	}
	if repo.branches["pitlane/release"] != "oldsha" {
		t.Fatal("the release branch was touched")
	}
	repo.truncated = false

	// A write fails: the branch is put back, so an open pull request keeps its content.
	repo.failWrite = &gh.StatusError{Code: 500}
	if w := send(h, "POST", pr, "", session("alice")); w.Code != http.StatusBadGateway {
		t.Fatalf("%d", w.Code)
	}
	if repo.branches["pitlane/release"] != "oldsha" {
		t.Fatalf("branch not restored: %q", repo.branches["pitlane/release"])
	}
	// The branch is built on the newest commit the changelog was built from.
	repo.failWrite = nil
	if w := send(h, "POST", pr, "", session("alice")); w.Code != http.StatusOK || repo.branches["pitlane/release"] != "c10000000" {
		t.Fatalf("%d %q", w.Code, repo.branches["pitlane/release"])
	}
}

func TestReleasePublishChecks(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "v1.5.2"}
	_, _, h, id := releaseServer(t, repo)
	pub := "/api/releases/" + itoa(id) + "/publish"
	merged := func(v release.Version, base string) gh.PullRequest {
		pr := gh.PullRequest{Number: 7, Body: release.PRBody(v, "## x\n\n* y\n"), MergedAt: time.Now(), MergeCommitSHA: "m"}
		pr.Base.Ref = base
		return pr
	}

	// Another tag than the one the page showed.
	repo.closed = []gh.PullRequest{merged(release.Version{Major: 1, Minor: 6}, "main")}
	if w := send(h, "POST", pub, `{"tag":"v9.9.9"}`, session("alice")); w.Code != http.StatusConflict || len(repo.release) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// A pull request into another branch is not ours to publish.
	repo.closed = []gh.PullRequest{merged(release.Version{Major: 1, Minor: 6}, "develop")}
	if w := send(h, "POST", pub, "", session("alice")); w.Code != http.StatusConflict {
		t.Fatalf("%d", w.Code)
	}
	// A version that was passed since (a newer release was made by hand).
	repo.closed = []gh.PullRequest{merged(release.Version{Major: 1, Minor: 5, Patch: 2}, "main")}
	if w := send(h, "POST", pub, "", session("alice")); w.Code != http.StatusConflict {
		t.Fatalf("%d", w.Code)
	}
	// A body edited by a person: the notes between the markers survive.
	pr := merged(release.Version{Major: 1, Minor: 6}, "main")
	pr.Body = strings.Replace(pr.Body, "Merge this", "---\nMerge this", 1)
	repo.closed = []gh.PullRequest{pr}
	if w := send(h, "POST", pub, `{"tag":"v1.6.0"}`, session("alice")); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(repo.release) != 3 || strings.TrimSpace(repo.release[2]) != "* y" {
		t.Fatalf("%q", repo.release)
	}
}

// A tag left by a failed publish, without release, can be published again.
func TestReleasePublishTagWithoutRelease(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	repo.latest = &gh.ReleaseInfo{Tag: "v1.5.2"}
	_, _, h, id := releaseServer(t, repo)
	pr := gh.PullRequest{Number: 7, Body: release.PRBody(release.Version{Major: 1, Minor: 6}, "## x\n\n* y\n"), MergedAt: time.Now(), MergeCommitSHA: "m"}
	pr.Base.Ref = "main"
	repo.closed = []gh.PullRequest{pr}
	if w := send(h, "POST", "/api/releases/"+itoa(id)+"/publish", "", session("alice")); w.Code != http.StatusOK || len(repo.release) != 3 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
