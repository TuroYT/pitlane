package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TuroYT/pitlane/internal/gh"
	"github.com/TuroYT/pitlane/internal/release"
	"github.com/TuroYT/pitlane/internal/store"
)

// errReleaseToken is the message of a request for which no GitHub token could
// be had.
const errReleaseToken = "cannot get a GitHub token for "

// releaseTimeout bounds the GitHub calls of one Releases request.
const releaseTimeout = 90 * time.Second

// releaseRepo is what the Releases tab uses of GitHub (gh.Repository): an
// interface so tests can serve it without GitHub.
type releaseRepo interface {
	DefaultBranch(ctx context.Context) (string, error)
	LatestRelease(ctx context.Context) (*gh.ReleaseInfo, error)
	CommitsSince(ctx context.Context, tag, branch string) ([]gh.RepoCommit, bool, error)
	BranchSHA(ctx context.Context, branch string) (string, error)
	ResetBranch(ctx context.Context, branch, sha string) error
	ReadFile(ctx context.Context, path, ref string) (gh.File, bool, error)
	WriteFile(ctx context.Context, path, branch, message, content, sha string) error
	PullRequests(ctx context.Context, branch, state string) ([]gh.PullRequest, error)
	CreatePullRequest(ctx context.Context, head, base, title, body string) (gh.PullRequest, error)
	UpdatePullRequest(ctx context.Context, number int, title, body string) (gh.PullRequest, error)
	ReleaseByTag(ctx context.Context, tag string) (*gh.ReleaseInfo, error)
	CreateRelease(ctx context.Context, tag, target, name, notes string) (gh.ReleaseInfo, error)
}

var _ releaseRepo = gh.Repository{}

// repoClient returns a GitHub client on the repository of a target.
func (s *Server) repoClient(ctx context.Context, t store.Target) (releaseRepo, error) {
	if s.releaseRepo != nil {
		return s.releaseRepo(ctx, t)
	}
	tok, err := s.token(ctx, t)
	if err != nil {
		return nil, err
	}
	return gh.Repository{Token: tok, Owner: t.Owner, Name: t.Repo}, nil
}

// releaseLock returns the lock serializing the changes made on one
// repository.
func (s *Server) releaseLock(t store.Target) *sync.Mutex {
	m, _ := s.releaseLocks.LoadOrStore(t.ID, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// releaseConfigKey is the setting holding the release configuration of a
// target.
func releaseConfigKey(t store.Target) string { return "release_config_" + strconv.FormatInt(t.ID, 10) }

// releaseConfig reads the release configuration of a target: the defaults
// for what was never set, and for a stored value that is no longer valid.
func (s *Server) releaseConfig(t store.Target) release.Config {
	cfg := release.Default()
	if raw := s.store.Get(releaseConfigKey(t), ""); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return release.Default()
		}
		if cfg, err := cfg.Validate(); err == nil {
			return cfg
		}
		return release.Default()
	}
	return cfg
}

// releaseView is the answer of GET /api/releases/{id}: where the repository
// stands and what releasing it would do.
type releaseView struct {
	Repo    string         `json:"repo"`
	Config  release.Config `json:"config"`
	Branch  string         `json:"branch"`
	Current *releaseTag    `json:"current"`
	Next    *releaseNext   `json:"next"`
	Commits []releaseItem  `json:"commits"`
	// Truncated says more commits exist than are listed.
	Truncated bool   `json:"truncated,omitempty"`
	Changelog string `json:"changelog,omitempty"`
	// PR is the open release pull request.
	PR *releasePR `json:"pr"`
	// Publish is a merged release pull request whose release is not published.
	Publish *releasePublish `json:"publish"`
	// Problem says why nothing can be computed (a tag that does not match the
	// template), so the configuration can be fixed.
	Problem string `json:"problem,omitempty"`

	head string // newest commit read: what the changelog was built from
}

type releaseTag struct {
	Tag         string `json:"tag"`
	Version     string `json:"version"`
	URL         string `json:"url"`
	PublishedAt int64  `json:"publishedAt"`
}

type releaseNext struct {
	Version string `json:"version"`
	Tag     string `json:"tag"`
	// Level is what decided the version: major, minor, patch, initial or
	// release-as.
	Level string `json:"level"`
}

type releaseItem struct {
	release.Commit
	// Effect is the bump the commit asks for.
	Effect string `json:"effect"`
	// InChangelog says the commit appears in the changelog.
	InChangelog bool `json:"inChangelog"`
}

type releasePR struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Version string `json:"version,omitempty"`
}

type releasePublish struct {
	Version string `json:"version"`
	Tag     string `json:"tag"`
	PR      int    `json:"pr"`
	PRURL   string `json:"prUrl"`

	notes, target string // not sent: Publish uses them
}

// releaseTarget finds the target of the request and checks it is a repository.
func (s *Server) releaseTarget(w http.ResponseWriter, r *http.Request) (store.Target, bool) {
	t, ok := s.targetFromPath(w, r)
	if ok && t.Kind != "repo" {
		writeErr(w, http.StatusBadRequest, "releases are made per repository, not per organization")
		return t, false
	}
	return t, ok
}

// releaseBase finds the released branch and the latest release. problem is
// set instead of cur when the latest release does not match the template.
func releaseBase(ctx context.Context, repo releaseRepo, cfg release.Config) (branch string, latest *gh.ReleaseInfo, cur *release.Version, problem string, err error) {
	if branch = cfg.Branch; branch == "" {
		if branch, err = repo.DefaultBranch(ctx); err != nil {
			return
		}
	}
	if latest, err = repo.LatestRelease(ctx); err != nil || latest == nil {
		return
	}
	ver, verr := release.VersionFromTag(cfg.TagTemplate, latest.Tag)
	if verr != nil {
		problem = "The latest release of the repository (" + latest.Tag + ") does not match the tag template " +
			strconv.Quote(cfg.TagTemplate) + ": change the template, or the release it follows."
		return
	}
	cur = &ver
	return
}

// releaseState reads GitHub and works out what a release would be.
func (s *Server) releaseState(ctx context.Context, t store.Target, repo releaseRepo) (releaseView, error) {
	cfg := s.releaseConfig(t)
	v := releaseView{Repo: t.FullName(), Config: cfg, Commits: []releaseItem{}}
	branch, latest, cur, problem, err := releaseBase(ctx, repo, cfg)
	v.Branch, v.Problem = branch, problem
	if err != nil || problem != "" {
		return v, err
	}
	prevTag := ""
	if latest != nil {
		prevTag = latest.Tag
		v.Current = &releaseTag{Tag: latest.Tag, Version: cur.String(), URL: latest.URL, PublishedAt: latest.PublishedAt.Unix()}
	}
	raw, truncated, err := repo.CommitsSince(ctx, prevTag, v.Branch)
	if err != nil {
		return v, err
	}
	v.Truncated = truncated
	if len(raw) > 0 {
		v.head = raw[0].SHA
	}
	commits := make([]release.Commit, len(raw))
	for i, c := range raw {
		commits[i] = release.ParseCommit(c.SHA, c.URL, c.Message)
	}
	shown := map[string]bool{}
	for _, sec := range cfg.Sections {
		shown[sec.Type] = !sec.Hidden
	}
	for _, c := range commits {
		v.Commits = append(v.Commits, releaseItem{Commit: c, Effect: cfg.Level(c, cur), InChangelog: c.Type != "" && (shown[c.Type] || c.Breaking)})
	}
	if next, level, err := release.Next(cur, commits, cfg); err == nil {
		v.Next = &releaseNext{Version: next.String(), Tag: release.Tag(cfg.TagTemplate, next), Level: level}
		v.Changelog = release.Changelog(release.Entry{
			Repo: t.FullName(), Version: next, Tag: v.Next.Tag, PrevTag: prevTag,
			Date: time.Now(), Commits: commits, Sections: cfg.Sections,
		})
	} else if !errors.Is(err, release.ErrNothingToRelease) {
		return v, err
	}
	if v.PR, v.Publish, err = s.releasePRs(ctx, repo, cfg, v.Branch, cur); err != nil {
		return v, err
	}
	return v, nil
}

// releasePRs finds the open release pull request and a merged one whose
// release is not published yet.
func (s *Server) releasePRs(ctx context.Context, repo releaseRepo, cfg release.Config, branch string, cur *release.Version) (*releasePR, *releasePublish, error) {
	open, err := openReleasePR(ctx, repo, cfg)
	if err != nil {
		return nil, nil, err
	}
	closed, err := repo.PullRequests(ctx, cfg.ReleaseBranch, "closed")
	if err != nil {
		return nil, nil, err
	}
	for _, pr := range closed {
		if pr.MergedAt.IsZero() || (pr.Base.Ref != "" && pr.Base.Ref != branch) {
			continue
		}
		ver, notes, ok := release.ParsePRBody(pr.Body)
		if !ok {
			continue
		}
		// Only the most recent merged release pull request can be pending.
		pub, err := pendingPublish(ctx, repo, cfg, cur, pr, ver, notes)
		return open, pub, err
	}
	return open, nil, nil
}

// openReleasePR returns the open release pull request, nil when there is none.
func openReleasePR(ctx context.Context, repo releaseRepo, cfg release.Config) (*releasePR, error) {
	prs, err := repo.PullRequests(ctx, cfg.ReleaseBranch, "open")
	if err != nil || len(prs) == 0 {
		return nil, err
	}
	open := &releasePR{Number: prs[0].Number, Title: prs[0].Title, URL: prs[0].URL}
	if ver, _, ok := release.ParsePRBody(prs[0].Body); ok {
		open.Version = ver.String()
	}
	return open, nil
}

// pendingPublish says whether the merged release pull request still waits to
// be published: not once its version was passed or its release published (a
// tag without release, left by a failed publish, still is pending).
func pendingPublish(ctx context.Context, repo releaseRepo, cfg release.Config, cur *release.Version, pr gh.PullRequest, ver release.Version, notes string) (*releasePublish, error) {
	if cur != nil && !cur.Less(ver) {
		return nil, nil
	}
	tag := release.Tag(cfg.TagTemplate, ver)
	published, err := repo.ReleaseByTag(ctx, tag)
	if err != nil || published != nil {
		return nil, err
	}
	return &releasePublish{Version: ver.String(), Tag: tag, PR: pr.Number, PRURL: pr.URL, notes: notes, target: pr.MergeCommitSHA}, nil
}

// releaseFailure answers a failed GitHub call of the Releases tab.
func (s *Server) releaseFailure(w http.ResponseWriter, r *http.Request, err error) {
	// What GitHub said ("Resource not accessible by integration", the
	// permissions the call needs…) tells the cases below apart.
	said := ""
	if d := gh.ErrorDetail(err); d != "" {
		said = ` GitHub said: "` + d + `".`
	}
	switch {
	case gh.IsStatus(err, http.StatusUnauthorized):
		s.internalErr(w, r, http.StatusBadGateway, "github_releases_access",
			"GitHub rejected the credentials (401): the GitHub App key or installation token is invalid or expired, check the GitHub App settings of Pitlane."+said, err)
	case gh.IsStatus(err, http.StatusForbidden):
		s.internalErr(w, r, http.StatusBadGateway, "github_releases_access",
			"GitHub refused the request (403): most often the GitHub App lacks the Contents and Pull requests permissions (read & write), or the installation did not accept them yet, or a rate limit applies (see docs/releases.md)."+said, err)
	case gh.IsStatus(err, http.StatusNotFound):
		s.internalErr(w, r, http.StatusBadGateway, "github_releases_access",
			"GitHub could not find what was asked (404): the repository is not in the installation of the GitHub App, or the App lacks the Contents and Pull requests permissions on it (GitHub answers 'not found' for a private repository it cannot access; see docs/releases.md)."+said, err)
	case gh.IsStatus(err, http.StatusUnprocessableEntity), gh.IsStatus(err, http.StatusConflict):
		s.internalErr(w, r, http.StatusBadGateway, "github_releases_rejected",
			"GitHub rejected the change: a ruleset or branch protection may forbid it for the GitHub App, or the tag or release already exists (see docs/releases.md)."+said, err)
	default:
		s.internalErr(w, r, http.StatusBadGateway, "github_releases", "cannot read or change the releases of this repository on GitHub."+said, err)
	}
}

func (s *Server) handleRelease(w http.ResponseWriter, r *http.Request) {
	t, ok := s.releaseTarget(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), releaseTimeout)
	defer cancel()
	repo, err := s.repoClient(ctx, t)
	if err != nil {
		s.internalErr(w, r, http.StatusBadGateway, "github_token", errReleaseToken+t.FullName(), err)
		return
	}
	v, err := s.releaseState(ctx, t, repo)
	if err != nil {
		s.releaseFailure(w, r, err)
		return
	}
	writeJSON(w, v)
}

func (s *Server) handlePutReleaseConfig(w http.ResponseWriter, r *http.Request) {
	t, ok := s.releaseTarget(w, r)
	if !ok {
		return
	}
	lock := s.releaseLock(t)
	lock.Lock()
	defer lock.Unlock()
	cfg := release.Default()
	if !readJSON(w, http.MaxBytesReader(w, r.Body, 64<<10), &cfg) {
		return
	}
	// An explicit null reads as "keep the default", not as "nothing".
	if d := release.Default(); cfg.Sections == nil || cfg.Bump == nil {
		if cfg.Sections == nil {
			cfg.Sections = d.Sections
		}
		if cfg.Bump == nil {
			cfg.Bump = d.Bump
		}
	}
	cfg, err := cfg.Validate()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	b, _ := json.Marshal(cfg)
	if err := s.store.Set(releaseConfigKey(t), string(b)); err != nil {
		s.internalErr(w, r, http.StatusInternalServerError, "release_config_save", "cannot save the release configuration", err)
		return
	}
	s.audit(r, "release.config", t.FullName(), "")
	writeJSON(w, cfg)
}

// handleReleasePR opens the release pull request, or brings the open one up
// to date.
func (s *Server) handleReleasePR(w http.ResponseWriter, r *http.Request) {
	t, ok := s.releaseTarget(w, r)
	if !ok {
		return
	}
	lock := s.releaseLock(t)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), releaseTimeout)
	defer cancel()
	repo, err := s.repoClient(ctx, t)
	if err != nil {
		s.internalErr(w, r, http.StatusBadGateway, "github_token", errReleaseToken+t.FullName(), err)
		return
	}
	v, err := s.releaseState(ctx, t, repo)
	if err != nil {
		s.releaseFailure(w, r, err)
		return
	}
	cfg := v.Config
	switch {
	case v.Problem != "":
		writeErr(w, http.StatusConflict, v.Problem)
		return
	case v.Publish != nil:
		writeErr(w, http.StatusConflict, "the release "+v.Publish.Tag+" was merged and is not published yet: publish it first")
		return
	case v.Truncated:
		writeErr(w, http.StatusConflict, "more than 500 commits since the last release: the newest ones cannot be read, so the version and the changelog would be wrong. Publish a release by hand first")
		return
	case v.Next == nil:
		writeErr(w, http.StatusConflict, "no commit since the last release asks for a new one")
		return
	case cfg.ChangelogPath == "" && cfg.VersionFile == "":
		writeErr(w, http.StatusBadRequest, "set a changelog file or a version file in the configuration: the release pull request needs a file to change")
		return
	}
	next, _ := release.ParseVersion(v.Next.Version)
	pr, err := s.writeReleasePR(ctx, repo, v, next)
	if err != nil {
		s.releaseFailure(w, r, err)
		return
	}
	s.audit(r, "release.pr", t.FullName(), cfg.Title(next)+" (#"+strconv.Itoa(pr.Number)+")")
	v.PR = &releasePR{Number: pr.Number, Title: pr.Title, URL: pr.URL, Version: next.String()}
	writeJSON(w, v)
}

// writeReleasePR rebuilds the release branch on the newest commit the
// changelog was built from, commits the changelog and the version file, and
// opens or updates the pull request. Files are read before the branch is
// touched, and the branch is put back if a write fails, so an open pull
// request never ends up empty.
func (s *Server) writeReleasePR(ctx context.Context, repo releaseRepo, v releaseView, next release.Version) (pr gh.PullRequest, err error) {
	cfg := v.Config
	base := v.head
	if base == "" {
		return pr, errors.New("no commit to release")
	}
	title := cfg.Title(next)
	type change struct{ path, content, sha string }
	var changes []change
	if cfg.ChangelogPath != "" {
		f, _, err := repo.ReadFile(ctx, cfg.ChangelogPath, base)
		if err != nil {
			return pr, err
		}
		changes = append(changes, change{cfg.ChangelogPath, release.Prepend(f.Content, v.Changelog), f.SHA})
	}
	if cfg.VersionFile != "" {
		f, _, err := repo.ReadFile(ctx, cfg.VersionFile, base)
		if err != nil {
			return pr, err
		}
		changes = append(changes, change{cfg.VersionFile, next.String() + "\n", f.SHA})
	}
	old, err := repo.BranchSHA(ctx, cfg.ReleaseBranch)
	if err != nil {
		return pr, err
	}
	// The branch is Pitlane's own: it is rebuilt from scratch each time.
	if err := repo.ResetBranch(ctx, cfg.ReleaseBranch, base); err != nil {
		return pr, err
	}
	defer func() {
		if err != nil && old != "" {
			if rerr := repo.ResetBranch(context.WithoutCancel(ctx), cfg.ReleaseBranch, old); rerr != nil {
				s.log.Error("restore the release branch", "branch", cfg.ReleaseBranch, "error", rerr)
			}
		}
	}()
	for _, c := range changes {
		if err := repo.WriteFile(ctx, c.path, cfg.ReleaseBranch, title, c.content, c.sha); err != nil {
			return pr, err
		}
	}
	body := release.PRBody(next, v.Changelog)
	if v.PR != nil {
		return repo.UpdatePullRequest(ctx, v.PR.Number, title, body)
	}
	return repo.CreatePullRequest(ctx, cfg.ReleaseBranch, v.Branch, title, body)
}

// handleReleasePublish publishes the release of the merged release pull
// request: it creates the tag and the GitHub release.
func (s *Server) handleReleasePublish(w http.ResponseWriter, r *http.Request) {
	t, ok := s.releaseTarget(w, r)
	if !ok {
		return
	}
	lock := s.releaseLock(t)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), releaseTimeout)
	defer cancel()
	repo, err := s.repoClient(ctx, t)
	if err != nil {
		s.internalErr(w, r, http.StatusBadGateway, "github_token", errReleaseToken+t.FullName(), err)
		return
	}
	var body struct {
		Tag string `json:"tag"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body) // the tag is optional
	cfg := s.releaseConfig(t)
	branch, _, cur, problem, err := releaseBase(ctx, repo, cfg)
	if err != nil {
		s.releaseFailure(w, r, err)
		return
	}
	if problem != "" {
		writeErr(w, http.StatusConflict, problem)
		return
	}
	_, pub, err := s.releasePRs(ctx, repo, cfg, branch, cur)
	if err != nil {
		s.releaseFailure(w, r, err)
		return
	}
	if pub == nil {
		writeErr(w, http.StatusConflict, "no merged release pull request is waiting to be published")
		return
	}
	if body.Tag != "" && body.Tag != pub.Tag {
		writeErr(w, http.StatusConflict, "the release waiting to be published is "+pub.Tag+", not "+body.Tag+": check it and try again")
		return
	}
	target := pub.target
	if target == "" {
		target = branch
	}
	rel, err := repo.CreateRelease(ctx, pub.Tag, target, pub.Tag, pub.notes)
	if err != nil {
		s.releaseFailure(w, r, err)
		return
	}
	s.audit(r, "release.publish", t.FullName(), strings.TrimSpace(pub.Tag))
	writeJSON(w, map[string]string{"tag": rel.Tag, "url": rel.URL})
}
