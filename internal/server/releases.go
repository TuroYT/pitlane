package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TuroYT/pitlane/internal/gh"
	"github.com/TuroYT/pitlane/internal/release"
	"github.com/TuroYT/pitlane/internal/store"
)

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
	TagExists(ctx context.Context, tag string) (bool, error)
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

// releaseState reads GitHub and works out what a release would be.
func (s *Server) releaseState(ctx context.Context, t store.Target, repo releaseRepo) (releaseView, error) {
	cfg := s.releaseConfig(t)
	v := releaseView{Repo: t.FullName(), Config: cfg, Commits: []releaseItem{}}
	var err error
	if v.Branch = cfg.Branch; v.Branch == "" {
		if v.Branch, err = repo.DefaultBranch(ctx); err != nil {
			return v, err
		}
	}
	latest, err := repo.LatestRelease(ctx)
	if err != nil {
		return v, err
	}
	var cur *release.Version
	prevTag := ""
	if latest != nil {
		ver, verr := release.VersionFromTag(cfg.TagTemplate, latest.Tag)
		if verr != nil {
			v.Problem = "The latest release of the repository (" + latest.Tag + ") does not match the tag template " +
				strconv.Quote(cfg.TagTemplate) + ": change the template, or the release it follows."
			return v, nil
		}
		cur, prevTag = &ver, latest.Tag
		v.Current = &releaseTag{Tag: latest.Tag, Version: ver.String(), URL: latest.URL, PublishedAt: latest.PublishedAt.Unix()}
	}
	raw, truncated, err := repo.CommitsSince(ctx, prevTag, v.Branch)
	if err != nil {
		return v, err
	}
	v.Truncated = truncated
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
	if v.PR, v.Publish, err = s.releasePRs(ctx, repo, cfg); err != nil {
		return v, err
	}
	return v, nil
}

// releasePRs finds the open release pull request and a merged one whose
// release is not published yet.
func (s *Server) releasePRs(ctx context.Context, repo releaseRepo, cfg release.Config) (*releasePR, *releasePublish, error) {
	var open *releasePR
	prs, err := repo.PullRequests(ctx, cfg.ReleaseBranch, "open")
	if err != nil {
		return nil, nil, err
	}
	if len(prs) > 0 {
		open = &releasePR{Number: prs[0].Number, Title: prs[0].Title, URL: prs[0].URL}
		if ver, _, ok := release.ParsePRBody(prs[0].Body); ok {
			open.Version = ver.String()
		}
	}
	closed, err := repo.PullRequests(ctx, cfg.ReleaseBranch, "closed")
	if err != nil {
		return nil, nil, err
	}
	for _, pr := range closed {
		if pr.MergedAt.IsZero() {
			continue
		}
		ver, notes, ok := release.ParsePRBody(pr.Body)
		if !ok {
			continue
		}
		// Only the most recent merged release pull request can be pending.
		tag := release.Tag(cfg.TagTemplate, ver)
		exists, err := repo.TagExists(ctx, tag)
		if err != nil || exists {
			return open, nil, err
		}
		return open, &releasePublish{Version: ver.String(), Tag: tag, PR: pr.Number, PRURL: pr.URL, notes: notes, target: pr.MergeCommitSHA}, nil
	}
	return open, nil, nil
}

// releaseFailure answers a failed GitHub call of the Releases tab.
func (s *Server) releaseFailure(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case gh.IsStatus(err, http.StatusUnauthorized), gh.IsStatus(err, http.StatusForbidden), gh.IsStatus(err, http.StatusNotFound):
		s.internalErr(w, r, http.StatusBadGateway, "github_releases_access",
			"GitHub refused the request: the GitHub App needs the Contents and Pull requests permissions on this repository, and the installation must accept them (see docs/releases.md)", err)
	case gh.IsStatus(err, http.StatusUnprocessableEntity), gh.IsStatus(err, http.StatusConflict):
		s.internalErr(w, r, http.StatusBadGateway, "github_releases_rejected",
			"GitHub rejected the change: a ruleset or branch protection may forbid creating this branch or tag for the GitHub App", err)
	default:
		s.internalErr(w, r, http.StatusBadGateway, "github_releases", "cannot read or change the releases of this repository on GitHub", err)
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
		s.internalErr(w, r, http.StatusBadGateway, "github_token", "cannot get a GitHub token for "+t.FullName(), err)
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
	cfg := release.Default()
	cfg.Bump = nil // a body that leaves bump out must not keep the defaults' rules half way
	if !readJSON(w, http.MaxBytesReader(w, r.Body, 64<<10), &cfg) {
		return
	}
	if cfg.Bump == nil {
		cfg.Bump = release.Default().Bump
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
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), releaseTimeout)
	defer cancel()
	repo, err := s.repoClient(ctx, t)
	if err != nil {
		s.internalErr(w, r, http.StatusBadGateway, "github_token", "cannot get a GitHub token for "+t.FullName(), err)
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

// writeReleasePR rebuilds the release branch on the head of the released
// branch, commits the changelog and the version file, and opens or updates
// the pull request.
func (s *Server) writeReleasePR(ctx context.Context, repo releaseRepo, v releaseView, next release.Version) (gh.PullRequest, error) {
	cfg := v.Config
	base, err := repo.BranchSHA(ctx, v.Branch)
	if err != nil {
		return gh.PullRequest{}, err
	}
	if base == "" {
		return gh.PullRequest{}, errors.New("the released branch does not exist: " + v.Branch)
	}
	// The branch is Pitlane's own: it is rebuilt from scratch each time.
	if err := repo.ResetBranch(ctx, cfg.ReleaseBranch, base); err != nil {
		return gh.PullRequest{}, err
	}
	title := cfg.Title(next)
	if cfg.ChangelogPath != "" {
		f, _, err := repo.ReadFile(ctx, cfg.ChangelogPath, base)
		if err != nil {
			return gh.PullRequest{}, err
		}
		if err := repo.WriteFile(ctx, cfg.ChangelogPath, cfg.ReleaseBranch, title, release.Prepend(f.Content, v.Changelog), f.SHA); err != nil {
			return gh.PullRequest{}, err
		}
	}
	if cfg.VersionFile != "" {
		f, _, err := repo.ReadFile(ctx, cfg.VersionFile, base)
		if err != nil {
			return gh.PullRequest{}, err
		}
		if err := repo.WriteFile(ctx, cfg.VersionFile, cfg.ReleaseBranch, title, next.String()+"\n", f.SHA); err != nil {
			return gh.PullRequest{}, err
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
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), releaseTimeout)
	defer cancel()
	repo, err := s.repoClient(ctx, t)
	if err != nil {
		s.internalErr(w, r, http.StatusBadGateway, "github_token", "cannot get a GitHub token for "+t.FullName(), err)
		return
	}
	cfg := s.releaseConfig(t)
	_, pub, err := s.releasePRs(ctx, repo, cfg)
	if err != nil {
		s.releaseFailure(w, r, err)
		return
	}
	if pub == nil {
		writeErr(w, http.StatusConflict, "no merged release pull request is waiting to be published")
		return
	}
	target := pub.target
	if target == "" {
		target = cfg.Branch
	}
	if target == "" {
		if target, err = repo.DefaultBranch(ctx); err != nil {
			s.releaseFailure(w, r, err)
			return
		}
	}
	rel, err := repo.CreateRelease(ctx, pub.Tag, target, pub.Tag, pub.notes)
	if err != nil {
		s.releaseFailure(w, r, err)
		return
	}
	s.audit(r, "release.publish", t.FullName(), strings.TrimSpace(pub.Tag))
	writeJSON(w, map[string]string{"tag": rel.Tag, "url": rel.URL})
}
