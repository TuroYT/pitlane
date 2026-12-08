package gh

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// IsStatus reports whether err is a GitHub API answer with the status code.
func IsStatus(err error, code int) bool { return statusCode(err) == code }

// Repository is the part of the GitHub API the Releases tab uses, on one
// repository, with one token.
type Repository struct {
	Token, Owner, Name string
}

// maxCommits bounds the commits read for a release.
const maxCommits = 500

func (r Repository) path(format string, a ...any) string {
	return fmt.Sprintf("%s/repos/%s/%s/%s", apiBase, url.PathEscape(r.Owner), url.PathEscape(r.Name), fmt.Sprintf(format, a...))
}

// auth is the Authorization header value.
func (r Repository) auth() string { return "Bearer " + r.Token }

func (r Repository) get(ctx context.Context, u string, out any) error {
	return do(ctx, http.MethodGet, u, r.auth(), nil, out)
}

// getOptional is get, but a 404 is no error: found is false.
func (r Repository) getOptional(ctx context.Context, u string, out any) (found bool, err error) {
	err = r.get(ctx, u, out)
	if IsStatus(err, http.StatusNotFound) {
		return false, nil
	}
	return err == nil, err
}

// DefaultBranch returns the default branch of the repository.
func (r Repository) DefaultBranch(ctx context.Context) (string, error) {
	var v struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := r.get(ctx, strings.TrimSuffix(r.path(""), "/"), &v); err != nil {
		return "", err
	}
	if v.DefaultBranch == "" {
		return "", errors.New("github returned no default branch")
	}
	return v.DefaultBranch, nil
}

// ReleaseInfo is a published GitHub release.
type ReleaseInfo struct {
	Tag         string    `json:"tag_name"`
	URL         string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
}

// LatestRelease returns the latest published release, nil when there is none.
func (r Repository) LatestRelease(ctx context.Context) (*ReleaseInfo, error) {
	var v ReleaseInfo
	found, err := r.getOptional(ctx, r.path("releases/latest"), &v)
	if err != nil || !found {
		return nil, err
	}
	return &v, nil
}

// RepoCommit is a commit as listed by the REST API.
type RepoCommit struct {
	SHA     string `json:"sha"`
	URL     string `json:"html_url"`
	Message string `json:"-"`
}

type apiCommit struct {
	SHA    string `json:"sha"`
	URL    string `json:"html_url"`
	Commit struct {
		Message string `json:"message"`
	} `json:"commit"`
}

func (c apiCommit) commit() RepoCommit {
	return RepoCommit{SHA: c.SHA, URL: c.URL, Message: c.Commit.Message}
}

// CommitsSince lists the commits of branch since the tag, newest first. An
// empty tag lists the history of the branch. truncated is set when more
// commits exist than are returned.
func (r Repository) CommitsSince(ctx context.Context, tag, branch string) (commits []RepoCommit, truncated bool, err error) {
	if tag == "" {
		return r.history(ctx, branch)
	}
	commits, truncated, err = r.compare(ctx, tag, branch)
	// The compare endpoint lists the commits oldest first.
	for i, j := 0, len(commits)-1; i < j; i, j = i+1, j-1 {
		commits[i], commits[j] = commits[j], commits[i]
	}
	return commits, truncated, err
}

const perPage = 100

// compare lists, oldest first, the commits between a tag and a branch.
func (r Repository) compare(ctx context.Context, tag, branch string) (commits []RepoCommit, truncated bool, err error) {
	total := 0
	for page := 1; page <= maxCommits/perPage; page++ {
		var v struct {
			Total   int         `json:"total_commits"`
			Commits []apiCommit `json:"commits"`
		}
		u := r.path("compare/%s...%s?per_page=%d&page=%d", url.PathEscape(tag), url.PathEscape(branch), perPage, page)
		if err := r.get(ctx, u, &v); err != nil {
			return nil, false, err
		}
		total = v.Total
		for _, c := range v.Commits {
			commits = append(commits, c.commit())
		}
		if len(v.Commits) < perPage || len(commits) >= total {
			break
		}
	}
	return commits, len(commits) < total, nil
}

// history lists, newest first, the commits of a branch.
func (r Repository) history(ctx context.Context, branch string) (commits []RepoCommit, truncated bool, err error) {
	for page := 1; page <= maxCommits/perPage; page++ {
		var v []apiCommit
		u := r.path("commits?sha=%s&per_page=%d&page=%d", url.QueryEscape(branch), perPage, page)
		if err := r.get(ctx, u, &v); err != nil {
			return nil, false, err
		}
		for _, c := range v {
			commits = append(commits, c.commit())
		}
		if len(v) < perPage {
			return commits, false, nil
		}
	}
	return commits, true, nil
}

// BranchSHA returns the commit a branch points at, "" when it does not exist.
func (r Repository) BranchSHA(ctx context.Context, branch string) (string, error) {
	var v struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	found, err := r.getOptional(ctx, r.path("git/ref/heads/%s", escapeRef(branch)), &v)
	if err != nil || !found {
		return "", err
	}
	return v.Object.SHA, nil
}

// escapeRef escapes each segment of a ref name, keeping the slashes.
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// ResetBranch points branch at sha, creating it when it does not exist. It
// overwrites whatever the branch held: only use it on a branch Pitlane owns.
func (r Repository) ResetBranch(ctx context.Context, branch, sha string) error {
	cur, err := r.BranchSHA(ctx, branch)
	if err != nil {
		return err
	}
	if cur == "" {
		return do(ctx, http.MethodPost, r.path("git/refs"), r.auth(),
			map[string]any{"ref": "refs/heads/" + branch, "sha": sha}, nil)
	}
	return do(ctx, http.MethodPatch, r.path("git/refs/heads/%s", escapeRef(branch)), r.auth(),
		map[string]any{"sha": sha, "force": true}, nil)
}

// File is a file of the repository.
type File struct {
	SHA     string
	Content string
}

// maxFileBytes is the largest file read back (the contents API returns up to
// 1 MB inline).
const maxFileBytes = 1 << 20

// ReadFile reads a file at a ref; found is false when it does not exist.
func (r Repository) ReadFile(ctx context.Context, path, ref string) (f File, found bool, err error) {
	var v struct {
		Type     string `json:"type"`
		SHA      string `json:"sha"`
		Size     int    `json:"size"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	found, err = r.getOptional(ctx, r.path("contents/%s?ref=%s", escapeRef(path), url.QueryEscape(ref)), &v)
	if err != nil || !found {
		return File{}, false, err
	}
	if v.Type != "file" || v.Encoding != "base64" || v.Size > maxFileBytes {
		return File{}, false, fmt.Errorf("%s is not a regular file smaller than 1 MB", path)
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(v.Content, "\n", ""))
	if err != nil {
		return File{}, false, fmt.Errorf("read %s: %w", path, err)
	}
	return File{SHA: v.SHA, Content: string(b)}, true, nil
}

// WriteFile commits a file on a branch. sha is the blob being replaced ("" to
// create the file).
func (r Repository) WriteFile(ctx context.Context, path, branch, message, content, sha string) error {
	body := map[string]any{
		"message": message,
		"content": base64.StdEncoding.EncodeToString([]byte(content)),
		"branch":  branch,
	}
	if sha != "" {
		body["sha"] = sha
	}
	return do(ctx, http.MethodPut, r.path("contents/%s", escapeRef(path)), r.auth(), body, nil)
}

// PullRequest is a pull request.
type PullRequest struct {
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	Body           string    `json:"body"`
	URL            string    `json:"html_url"`
	MergedAt       time.Time `json:"merged_at"`
	MergeCommitSHA string    `json:"merge_commit_sha"`
	// Base is the branch the pull request targets.
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// PullRequests lists the pull requests from a branch of the repository,
// newest first.
func (r Repository) PullRequests(ctx context.Context, branch, state string) ([]PullRequest, error) {
	var v []PullRequest
	u := r.path("pulls?state=%s&head=%s&sort=updated&direction=desc&per_page=30", state, url.QueryEscape(r.Owner+":"+branch))
	if err := r.get(ctx, u, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// CreatePullRequest opens a pull request from head into base.
func (r Repository) CreatePullRequest(ctx context.Context, head, base, title, body string) (PullRequest, error) {
	var pr PullRequest
	err := do(ctx, http.MethodPost, r.path("pulls"), r.auth(),
		map[string]any{"title": title, "head": head, "base": base, "body": body}, &pr)
	return pr, err
}

// UpdatePullRequest changes the title and body of a pull request.
func (r Repository) UpdatePullRequest(ctx context.Context, number int, title, body string) (PullRequest, error) {
	var pr PullRequest
	err := do(ctx, http.MethodPatch, r.path("pulls/%d", number), r.auth(),
		map[string]any{"title": title, "body": body}, &pr)
	return pr, err
}

// ReleaseByTag returns the published release of a tag, nil when there is none
// (the tag itself may exist).
func (r Repository) ReleaseByTag(ctx context.Context, tag string) (*ReleaseInfo, error) {
	var v ReleaseInfo
	found, err := r.getOptional(ctx, r.path("releases/tags/%s", escapeRef(tag)), &v)
	if err != nil || !found {
		return nil, err
	}
	return &v, nil
}

// CreateRelease publishes a release, creating its tag at target (a commit
// SHA or a branch) when the tag does not exist.
func (r Repository) CreateRelease(ctx context.Context, tag, target, name, notes string) (ReleaseInfo, error) {
	var v ReleaseInfo
	err := do(ctx, http.MethodPost, r.path("releases"), r.auth(),
		map[string]any{"tag_name": tag, "target_commitish": target, "name": name, "body": notes}, &v)
	return v, err
}
