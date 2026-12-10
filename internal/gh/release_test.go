package gh

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func testRepo() Repository { return Repository{Token: "tok", Owner: "acme", Name: "web"} }

// recorded is a request the fake API received.
type recorded struct{ method, path, query, auth, body string }

// serveRoutes serves the routes, keyed by "METHOD /path", and records every
// request. A route's handler may be nil (200, empty JSON object).
func serveRoutes(t *testing.T, routes map[string]http.HandlerFunc) *[]recorded {
	t.Helper()
	var reqs []recorded
	serveAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reqs = append(reqs, recorded{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Get("Authorization"), string(b)})
		h, ok := routes[r.Method+" "+r.URL.EscapedPath()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if h == nil {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		h(w, r)
	}))
	return &reqs
}

func reply(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

func TestDefaultBranchAndLatestRelease(t *testing.T) {
	reqs := serveRoutes(t, map[string]http.HandlerFunc{
		"GET /repos/acme/web":                 reply(`{"default_branch":"trunk"}`),
		"GET /repos/acme/web/releases/latest": reply(`{"tag_name":"v1.2.3","html_url":"u","published_at":"2026-01-02T03:04:05Z"}`),
	})
	r := testRepo()
	if b, err := r.DefaultBranch(context.Background()); err != nil || b != "trunk" {
		t.Fatal(b, err)
	}
	rel, err := r.LatestRelease(context.Background())
	if err != nil || rel == nil || rel.Tag != "v1.2.3" || rel.PublishedAt.Year() != 2026 {
		t.Fatalf("%+v %v", rel, err)
	}
	if (*reqs)[0].auth != "Bearer tok" {
		t.Fatalf("auth %q", (*reqs)[0].auth)
	}

	// No release: nil, no error. Any other failure is an error.
	serveRoutes(t, map[string]http.HandlerFunc{})
	if rel, err := r.LatestRelease(context.Background()); err != nil || rel != nil {
		t.Fatalf("%+v %v", rel, err)
	}
	serveRoutes(t, map[string]http.HandlerFunc{"GET /repos/acme/web/releases/latest": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }})
	if _, err := r.LatestRelease(context.Background()); !IsStatus(err, 403) {
		t.Fatalf("%v", err)
	}
	serveRoutes(t, map[string]http.HandlerFunc{"GET /repos/acme/web": reply(`{}`)})
	if _, err := r.DefaultBranch(context.Background()); err == nil {
		t.Fatal("no default branch must be an error")
	}
}

func commitsJSON(from, to int) string {
	var parts []string
	for i := from; i <= to; i++ {
		parts = append(parts, fmt.Sprintf(`{"sha":"s%d","html_url":"u%d","commit":{"message":"feat: c%d\n\nbody"}}`, i, i, i))
	}
	return strings.Join(parts, ",")
}

func TestCommitsSince(t *testing.T) {
	// Compare lists oldest first, 100 per page: the result is newest first.
	reqs := serveRoutes(t, map[string]http.HandlerFunc{
		"GET /repos/acme/web/compare/v1.0.0...main": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "1" {
				fmt.Fprintf(w, `{"total_commits":130,"commits":[%s]}`, commitsJSON(1, 100))
				return
			}
			fmt.Fprintf(w, `{"total_commits":130,"commits":[%s]}`, commitsJSON(101, 130))
		},
	})
	got, truncated, err := testRepo().CommitsSince(context.Background(), "v1.0.0", "main")
	if err != nil || truncated || len(got) != 130 || got[0].SHA != "s130" || got[129].SHA != "s1" || got[0].Message != "feat: c130\n\nbody" || got[0].URL != "u130" {
		t.Fatalf("%d commits, truncated %v, %v", len(got), truncated, err)
	}
	if len(*reqs) != 2 {
		t.Fatalf("%d requests", len(*reqs))
	}

	// More than the bound: truncated.
	serveRoutes(t, map[string]http.HandlerFunc{
		"GET /repos/acme/web/compare/v1.0.0...main": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"total_commits":900,"commits":[%s]}`, commitsJSON(1, 100))
		},
	})
	got, truncated, err = testRepo().CommitsSince(context.Background(), "v1.0.0", "main")
	if err != nil || !truncated || len(got) != maxCommits {
		t.Fatalf("%d commits, truncated %v, %v", len(got), truncated, err)
	}

	// No tag: the history of the branch, newest first already. Tags and
	// branches with a slash are escaped.
	reqs = serveRoutes(t, map[string]http.HandlerFunc{
		"GET /repos/acme/web/commits": reply(`[` + commitsJSON(1, 3) + `]`),
	})
	got, truncated, err = testRepo().CommitsSince(context.Background(), "", "feat/x y")
	if err != nil || truncated || len(got) != 3 || got[0].SHA != "s1" {
		t.Fatalf("%v %v %v", got, truncated, err)
	}
	if q := (*reqs)[0].query; !strings.Contains(q, "sha=feat%2Fx+y") {
		t.Fatalf("query %q", q)
	}
	reqs = serveRoutes(t, map[string]http.HandlerFunc{"GET /repos/acme/web/compare/rel%2F1...main": reply(`{"total_commits":0,"commits":[]}`)})
	if _, _, err := testRepo().CommitsSince(context.Background(), "rel/1", "main"); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 1 || (*reqs)[0].path != "/repos/acme/web/compare/rel%2F1...main" {
		t.Fatalf("%+v", *reqs)
	}
}

func TestBranches(t *testing.T) {
	r := testRepo()
	reqs := serveRoutes(t, map[string]http.HandlerFunc{
		"GET /repos/acme/web/git/ref/heads/pitlane/release":    reply(`{"object":{"sha":"abc"}}`),
		"PATCH /repos/acme/web/git/refs/heads/pitlane/release": nil,
	})
	if sha, err := r.BranchSHA(context.Background(), "pitlane/release"); err != nil || sha != "abc" {
		t.Fatal(sha, err)
	}
	if err := r.ResetBranch(context.Background(), "pitlane/release", "new"); err != nil {
		t.Fatal(err)
	}
	last := (*reqs)[len(*reqs)-1]
	if last.method != "PATCH" || !strings.Contains(last.body, `"force":true`) || !strings.Contains(last.body, `"sha":"new"`) {
		t.Fatalf("%+v", last)
	}

	// Missing branch: created.
	reqs = serveRoutes(t, map[string]http.HandlerFunc{"POST /repos/acme/web/git/refs": nil})
	if sha, err := r.BranchSHA(context.Background(), "gone"); err != nil || sha != "" {
		t.Fatal(sha, err)
	}
	if err := r.ResetBranch(context.Background(), "gone", "new"); err != nil {
		t.Fatal(err)
	}
	last = (*reqs)[len(*reqs)-1]
	var body map[string]any
	_ = json.Unmarshal([]byte(last.body), &body)
	if last.method != "POST" || body["ref"] != "refs/heads/gone" || body["sha"] != "new" {
		t.Fatalf("%+v", last)
	}
}

func TestFiles(t *testing.T) {
	r := testRepo()
	content := base64.StdEncoding.EncodeToString([]byte("hello\nworld"))
	// GitHub wraps the base64 text every 60 characters.
	wrapped := content[:4] + "\\n" + content[4:]
	serveRoutes(t, map[string]http.HandlerFunc{
		"GET /repos/acme/web/contents/docs/CHANGELOG.md": reply(`{"type":"file","sha":"blob1","size":11,"encoding":"base64","content":"` + wrapped + `"}`),
		"GET /repos/acme/web/contents/dir":               reply(`{"type":"dir","sha":"x"}`),
		"GET /repos/acme/web/contents/big":               reply(`{"type":"file","sha":"x","size":5000000,"encoding":"none","content":""}`),
		"PUT /repos/acme/web/contents/docs/CHANGELOG.md": nil,
	})
	f, found, err := r.ReadFile(context.Background(), "docs/CHANGELOG.md", "main")
	if err != nil || !found || f.SHA != "blob1" || f.Content != "hello\nworld" {
		t.Fatalf("%+v %v %v", f, found, err)
	}
	if _, found, err := r.ReadFile(context.Background(), "nope", "main"); err != nil || found {
		t.Fatal(found, err)
	}
	for _, p := range []string{"dir", "big"} {
		if _, _, err := r.ReadFile(context.Background(), p, "main"); err == nil {
			t.Errorf("%s: want an error", p)
		}
	}
	reqs := serveRoutes(t, map[string]http.HandlerFunc{"PUT /repos/acme/web/contents/docs/CHANGELOG.md": nil})
	if err := r.WriteFile(context.Background(), "docs/CHANGELOG.md", "pitlane/release", "msg", "new text", "blob1"); err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	_ = json.Unmarshal([]byte((*reqs)[0].body), &body)
	if raw, _ := base64.StdEncoding.DecodeString(body["content"]); string(raw) != "new text" || body["sha"] != "blob1" || body["branch"] != "pitlane/release" || body["message"] != "msg" {
		t.Fatalf("%v", body)
	}
	if err := r.WriteFile(context.Background(), "docs/CHANGELOG.md", "b", "m", "c", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains((*reqs)[1].body, `"sha"`) {
		t.Fatalf("a new file has no sha: %s", (*reqs)[1].body)
	}
}

func TestPullRequestsAndReleases(t *testing.T) {
	r := testRepo()
	reqs := serveRoutes(t, map[string]http.HandlerFunc{
		"GET /repos/acme/web/pulls":                reply(`[{"number":7,"title":"t","body":"b","html_url":"u","merged_at":"2026-01-01T00:00:00Z","merge_commit_sha":"m"},{"number":6,"merged_at":null}]`),
		"POST /repos/acme/web/pulls":               reply(`{"number":8,"html_url":"u8"}`),
		"PATCH /repos/acme/web/pulls/8":            reply(`{"number":8,"title":"new"}`),
		"GET /repos/acme/web/releases/tags/v1.0.0": reply(`{"tag_name":"v1.0.0","html_url":"ru"}`),
		"POST /repos/acme/web/releases":            reply(`{"tag_name":"v1.0.0","html_url":"ru"}`),
	})
	prs, err := r.PullRequests(context.Background(), "pitlane/release", "closed")
	if err != nil || len(prs) != 2 || prs[0].MergedAt.IsZero() || prs[0].MergeCommitSHA != "m" || !prs[1].MergedAt.IsZero() {
		t.Fatalf("%+v %v", prs, err)
	}
	if q := (*reqs)[0].query; !strings.Contains(q, "head=acme%3Apitlane%2Frelease") || !strings.Contains(q, "state=closed") {
		t.Fatalf("query %q", q)
	}
	pr, err := r.CreatePullRequest(context.Background(), "pitlane/release", "main", "title", "body")
	if err != nil || pr.Number != 8 {
		t.Fatal(pr, err)
	}
	if b := (*reqs)[1].body; !strings.Contains(b, `"head":"pitlane/release"`) || !strings.Contains(b, `"base":"main"`) {
		t.Fatal(b)
	}
	if pr, err := r.UpdatePullRequest(context.Background(), 8, "new", "b"); err != nil || pr.Title != "new" {
		t.Fatal(pr, err)
	}
	checkReleases(t, r, reqs)
}

func checkReleases(t *testing.T, r Repository, reqs *[]recorded) {
	t.Helper()
	if rel, err := r.ReleaseByTag(context.Background(), "v1.0.0"); err != nil || rel == nil || rel.Tag != "v1.0.0" {
		t.Fatal(rel, err)
	}
	// A tag without release, or no tag: nil.
	if rel, err := r.ReleaseByTag(context.Background(), "v9.9.9"); err != nil || rel != nil {
		t.Fatal(rel, err)
	}
	rel, err := r.CreateRelease(context.Background(), "v1.0.0", "m", "v1.0.0", "notes")
	if err != nil || rel.URL != "ru" {
		t.Fatal(rel, err)
	}
	last := (*reqs)[len(*reqs)-1]
	if !strings.Contains(last.body, `"tag_name":"v1.0.0"`) || !strings.Contains(last.body, `"target_commitish":"m"`) || !strings.Contains(last.body, `"body":"notes"`) {
		t.Fatal(last.body)
	}
}
