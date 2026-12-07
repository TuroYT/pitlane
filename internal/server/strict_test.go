package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TuroYT/pitlane/internal/pool"
	"github.com/TuroYT/pitlane/internal/scaler"
	"github.com/TuroYT/pitlane/internal/store"
)

// fakeGitHub answers the strict check per target full name; a missing name
// fails like an unreachable GitHub.
type fakeGitHub map[string]string

func (f fakeGitHub) check(_ context.Context, t store.Target) (string, error) {
	r, ok := f[t.FullName()]
	if !ok {
		return "", errors.New("github unreachable")
	}
	return r, nil
}

func newStrictServer(t *testing.T, gh fakeGitHub) *Server {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Config{InsecureNoAuth: true}, st, &pool.Pool{}, log, nil) // signed in as an admin
	s.strictCheck = gh.check
	// Not started: Sync only notifies.
	s.SetManager(scaler.New(st, nil, t.TempDir(), func() scaler.Credentials { return scaler.Credentials{} }, func() {}, log))
	return s
}

func call(t *testing.T, h http.HandlerFunc, method, path, id, body string) (int, store.Target, string) {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if id != "" {
		r.SetPathValue("id", id)
	}
	w := httptest.NewRecorder()
	h(w, r)
	var tg store.Target
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &tg); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, tg, w.Body.String()
}

func TestCreateTargetStrictPolicy(t *testing.T) {
	s := newStrictServer(t, fakeGitHub{"acme/public": store.StrictPublicRepo, "acme/private": ""})
	for _, tc := range []struct {
		name, body string
		code       int
		strict     bool
	}{
		{"public, nothing asked", `{"kind":"repo","owner":"acme","repo":"public"}`, 200, true},
		{"private, nothing asked", `{"kind":"repo","owner":"acme","repo":"private"}`, 200, false},
		{"github unreachable: fail closed", `{"kind":"repo","owner":"acme","repo":"unknown","strict":false}`, 200, true},
	} {
		code, tg, body := call(t, s.handleCreateTarget, "POST", "/api/targets", "", tc.body)
		if code != tc.code || (code == 200 && tg.Strict != tc.strict) {
			t.Errorf("%s: code %d strict %v (%s)", tc.name, code, tg.Strict, body)
		}
	}
	s2 := newStrictServer(t, fakeGitHub{"acme/public": store.StrictPublicRepo})
	code, _, body := call(t, s2.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"repo","owner":"acme","repo":"public","strict":false}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "acknowledgeRisk") {
		t.Fatalf("public repository created non-strict: %d %s", code, body)
	}
}

func TestUpdateTargetCannotTurnStrictOff(t *testing.T) {
	gh := fakeGitHub{"acme/api": store.StrictPublicRepo}
	s := newStrictServer(t, gh)
	_, tg, _ := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"repo","owner":"acme","repo":"api"}`)
	id := "1"
	if code, _, body := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", id, `{"strict":false}`); code != http.StatusBadRequest {
		t.Fatalf("public repository turned non-strict: %d %s", code, body)
	}
	delete(gh, "acme/api") // GitHub unreachable: strict stays on
	if code, _, _ := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", id, `{"strict":false}`); code != http.StatusBadGateway {
		t.Fatalf("visibility unknown must keep strict on, got %d", code)
	}
	gh["acme/api"] = "" // made private
	code, got, body := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", id, `{"strict":false}`)
	if code != 200 || got.Strict {
		t.Fatalf("private repository must be allowed non-strict: %d %s", code, body)
	}
	if stored, _ := s.store.Target(tg.ID); stored.Strict || stored.StrictRequired != "" {
		t.Fatalf("stored %+v", stored)
	}
}

func TestInstallationListingSwitchesPublicReposToStrict(t *testing.T) {
	s := newStrictServer(t, fakeGitHub{"acme/api": ""})
	_, tg, _ := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"repo","owner":"acme","repo":"api"}`)
	if tg.Strict {
		t.Fatal("private repository created strict")
	}
	s.enforcePublicRepos(map[string]bool{"acme/api": false, "acme/other": true})
	got, _ := s.store.Target(tg.ID)
	if !got.Strict || got.StrictRequired != store.StrictPublicRepo || got.StrictForcedAt == 0 {
		t.Fatalf("repository made public not switched to strict: %+v", got)
	}
}

func TestOrgTargetStrictWhenRunnerGroupAllowsPublic(t *testing.T) {
	s := newStrictServer(t, fakeGitHub{"open": store.StrictPublicRunnerGroup, "closed": ""})
	if code, tg, body := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"org","owner":"open"}`); code != 200 || !tg.Strict || tg.StrictRequired == "" {
		t.Fatalf("org open to public repositories: %d %+v %s", code, tg, body)
	}
	if code, tg, _ := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"org","owner":"open2","strict":false}`); code != 200 || !tg.Strict {
		t.Fatal("unknown runner group: created strict (fail closed)")
	}
	if code, tg, _ := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"org","owner":"closed"}`); code != 200 || tg.Strict {
		t.Fatalf("org closed to public repositories must not be forced strict: %+v", tg)
	}
	if code, _, body := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"strict":false}`); code != http.StatusBadRequest {
		t.Fatalf("strict turned off on an org open to public repositories: %d %s", code, body)
	}
}

func TestWarmRunnerDefaults(t *testing.T) {
	s := newStrictServer(t, fakeGitHub{"acme/pub": store.StrictPublicRepo, "acme/priv": "", "acme/priv2": "", "acme/pub2": store.StrictPublicRepo})
	for _, tc := range []struct {
		body string
		warm int
	}{
		{`{"kind":"repo","owner":"acme","repo":"pub"}`, 0},
		{`{"kind":"repo","owner":"acme","repo":"priv"}`, store.DefaultMinRunners},
		{`{"kind":"repo","owner":"acme","repo":"priv2","strict":true}`, 0},
		{`{"kind":"repo","owner":"acme","repo":"pub2","minRunners":1}`, 1}, // explicit: kept
		{`{"kind":"repo","owner":"acme","repo":"unknown"}`, 0},             // fail closed: strict
	} {
		code, tg, body := call(t, s.handleCreateTarget, "POST", "/api/targets", "", tc.body)
		if code != 200 || tg.MinRunners != tc.warm {
			t.Errorf("%s: code %d warm %d, want %d (%s)", tc.body, code, tg.MinRunners, tc.warm, body)
		}
	}
}

func TestDuplicateRepoAndOrgTargets(t *testing.T) {
	s := newStrictServer(t, fakeGitHub{"acme": "", "acme/api": "", "acme/web": "", "other/api": ""})
	if code, _, _ := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"org","owner":"acme"}`); code != 200 {
		t.Fatal("org target")
	}
	code, _, body := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"repo","owner":"ACME","repo":"api"}`)
	if code != http.StatusConflict || !strings.Contains(body, "only one of them") {
		t.Fatalf("repository with its organization's label accepted: %d %s", code, body)
	}
	for _, ok := range []string{
		`{"kind":"repo","owner":"acme","repo":"api","scaleSetName":"api-runners"}`, // another label
		`{"kind":"repo","owner":"other","repo":"api"}`,                             // another owner
	} {
		if code, _, body := call(t, s.handleCreateTarget, "POST", "/api/targets", "", ok); code != 200 {
			t.Errorf("%s: %d %s", ok, code, body)
		}
	}
	// Disabled org: a repository may take the label; re-enabling the org
	// or relabelling the repository onto it is then refused.
	if code, _, _ := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"enabled":false}`); code != 200 {
		t.Fatal("disable org")
	}
	if code, _, body := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"repo","owner":"acme","repo":"web"}`); code != 200 {
		t.Fatalf("org disabled: %d %s", code, body)
	}
	if code, _, _ := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"enabled":true}`); code != http.StatusConflict {
		t.Fatalf("re-enabling the org over a repository with its label: %d", code)
	}
	for _, step := range []struct{ id, body string }{{"4", `{"enabled":false}`}, {"1", `{"enabled":true}`}} {
		if code, _, body := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/"+step.id, step.id, step.body); code != 200 {
			t.Fatalf("%s %s: %d %s", step.id, step.body, code, body)
		}
	}
	if code, _, _ := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/2", "2", `{"scaleSetName":"Pitlane"}`); code != http.StatusConflict {
		t.Fatalf("relabelling acme/api onto its organization's label: %d", code)
	}
	// Unrelated changes of an existing target stay possible.
	if code, _, body := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"maxRunners":3}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
}

func TestCreateTargetPublicNonStrictNeedsAcknowledgement(t *testing.T) {
	s := newStrictServer(t, fakeGitHub{"acme/public": store.StrictPublicRepo})
	code, tg, body := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"repo","owner":"acme","repo":"public","strict":false,"acknowledgeRisk":true}`)
	if code != 200 || tg.Strict || !tg.StrictOverride || tg.StrictRequired != store.StrictPublicRepo {
		t.Fatalf("acknowledged non-strict public target: %d %+v %s", code, tg, body)
	}
	if tg.MinRunners != store.DefaultWarmRunners(false) {
		t.Errorf("warm runners follow the non-strict default, got %d", tg.MinRunners)
	}
	if stored, _ := s.store.Target(tg.ID); stored.Strict || !stored.StrictOverride {
		t.Fatalf("stored %+v", stored)
	}
	// Acknowledging without asking for non-strict changes nothing.
	if code, tg, _ := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"repo","owner":"acme","repo":"public2","acknowledgeRisk":true}`); code != 200 {
		t.Fatalf("code %d", code)
	} else if tg.StrictOverride {
		t.Fatal("override set without asking for non-strict")
	}
}

func TestUpdateTargetStrictOverride(t *testing.T) {
	gh := fakeGitHub{"acme/api": store.StrictPublicRepo}
	s := newStrictServer(t, gh)
	_, tg, _ := call(t, s.handleCreateTarget, "POST", "/api/targets", "", `{"kind":"repo","owner":"acme","repo":"api"}`)
	// Without the acknowledgement: refused, and the message says how.
	if code, _, body := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"strict":false}`); code != http.StatusBadRequest || !strings.Contains(body, "acknowledgeRisk") {
		t.Fatalf("%d %s", code, body)
	}
	code, got, body := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"strict":false,"acknowledgeRisk":true}`)
	if code != 200 || got.Strict || !got.StrictOverride {
		t.Fatalf("acknowledged: %d %+v %s", code, got, body)
	}
	// GitHub unreachable still keeps strict on when it is on: checked above in
	// TestUpdateTargetCannotTurnStrictOff. Here other edits keep the override.
	if code, got, _ := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"maxRunners":2}`); code != 200 || got.Strict || !got.StrictOverride {
		t.Fatalf("unrelated edit lost the override: %d %+v", code, got)
	}
	// The hourly check and a listing leave it non-strict.
	s.mgr.ApplyStrictRequirement(got, store.StrictPublicRepo)
	s.enforcePublicRepos(map[string]bool{"acme/api": false})
	if stored, _ := s.store.Target(tg.ID); stored.Strict || !stored.StrictOverride {
		t.Fatalf("enforcement overrode the admin: %+v", stored)
	}
	// Turning strict back on clears it, and it cannot be turned off again
	// without the acknowledgement.
	if code, got, _ := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"strict":true}`); code != 200 || !got.Strict || got.StrictOverride {
		t.Fatalf("strict back on: %d %+v", code, got)
	}
	if code, _, _ := call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"strict":false}`); code != http.StatusBadRequest {
		t.Fatalf("code %d", code)
	}
	// The override goes when the requirement does (repository made private).
	call(t, s.handleUpdateTarget, "PATCH", "/api/targets/1", "1", `{"strict":false,"acknowledgeRisk":true}`)
	s.mgr.ApplyStrictRequirement(mustTarget(t, s, tg.ID), "")
	if stored, _ := s.store.Target(tg.ID); stored.StrictOverride || stored.StrictRequired != "" {
		t.Fatalf("override kept after the requirement went: %+v", stored)
	}
}

func mustTarget(t *testing.T, s *Server, id int64) store.Target {
	t.Helper()
	tg, err := s.store.Target(id)
	if err != nil {
		t.Fatal(err)
	}
	return tg
}
