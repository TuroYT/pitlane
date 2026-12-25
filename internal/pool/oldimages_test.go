package pool

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/image"
)

func runnerImage(version string, created int64) image.Summary {
	return image.Summary{
		ID: "sha256:" + version, Created: created,
		RepoTags:    []string{runnerRepo + ":" + version},
		RepoDigests: []string{runnerRepo + "@sha256:" + version},
	}
}

func TestSupersededRunnerImages(t *testing.T) {
	v := func(n string) string { return runnerRepo + ":" + n }
	// Not in order of age, as Docker may list them.
	all := []image.Summary{runnerImage("v1.2.0", 20), runnerImage("v1.4.0", 40), runnerImage("v1.1.0-rc.1", 10), runnerImage("v1.3.0", 30)}
	untagged := runnerImage("v1.0.0", 1)
	untagged.RepoTags = nil
	twoTags := runnerImage("v1.0.0", 1)
	twoTags.RepoTags = []string{v("v1.0.0"), v("mine"), legacyRunnerImage}

	for _, tc := range []struct {
		name       string
		images     []image.Summary
		configured string
		used       map[string]bool
		want       []string
	}{
		{"none", nil, v("v1.4.0"), nil, nil},
		{"one", all[:1], v("v1.2.0"), nil, nil},
		{"two are kept", all[:2], v("v1.4.0"), nil, nil},
		{"oldest first", all, v("v1.4.0"), nil, []string{v("v1.1.0-rc.1"), v("v1.2.0")}},
		{"configured by tag", all, v("v1.2.0"), nil, []string{v("v1.1.0-rc.1")}},
		{"configured by digest", all, runnerRepo + "@sha256:v1.2.0", nil, []string{v("v1.1.0-rc.1")}},
		{"configured by tag and digest", all, v("v1.2.0") + "@sha256:v1.2.0", nil, []string{v("v1.1.0-rc.1")}},
		{"another image configured", all, OfficialRunnerImage, nil, []string{v("v1.1.0-rc.1"), v("v1.2.0")}},
		{"used by a container, by ID", all, v("v1.4.0"), map[string]bool{"sha256:v1.2.0": true}, []string{v("v1.1.0-rc.1")}},
		{"used by a container, by tag", all, v("v1.4.0"), map[string]bool{v("v1.1.0-rc.1"): true}, []string{v("v1.2.0")}},
		{"untagged", append([]image.Summary{untagged}, all[:2]...), v("v1.4.0"), nil, nil},
		{"only release tags and :latest", append([]image.Summary{twoTags}, all[:2]...), v("v1.4.0"), nil, []string{legacyRunnerImage, v("v1.0.0")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := supersededRunnerImages(tc.images, tc.configured, tc.used)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// A locally built image is not a release: it neither goes nor takes the place
// of a release that is kept.
func TestSupersededRunnerImagesIgnoresLocalBuilds(t *testing.T) {
	images := []image.Summary{runnerImage("dev", 99), runnerImage("test", 98), runnerImage("v1.4.0", 40), runnerImage("v1.3.0", 30)}
	if got := supersededRunnerImages(images, "", nil); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

type imgFailDisk struct {
	*fakeDisk
	fail    string
	listErr error
}

func (f *imgFailDisk) oldRunnerImages(ctx context.Context) ([]string, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.fakeDisk.oldRunnerImages(ctx)
}

func (f *imgFailDisk) removeImage(ctx context.Context, ref string) error {
	if ref == f.fail {
		f.calls = append(f.calls, "img:"+ref)
		return errors.New("image in use")
	}
	return f.fakeDisk.removeImage(ctx, ref)
}

// Old runner images go before anything a job could reuse, one at a time until
// enough is free. One that Docker refuses to remove does not stop the run.
func TestReclaimDiskRemovesOldRunnerImagesFirst(t *testing.T) {
	p := newTestPool("shared", SlotState{Index: 0, Status: "ready"})
	f := &imgFailDisk{fakeDisk: newFake(p, 18*gib), fail: "a"}
	f.images = []string{"a", "b", "c", "d"}
	f.vols = []volInfo{{Name: "pitlane-cache-old"}}
	f.freed["b"], f.freed["c"] = gib, gib // exactly the minimum
	p.reclaimDisk(context.Background(), 20*gib, f)
	if got := strings.Join(f.calls, ","); got != "img:a,img:b,img:c" {
		t.Fatalf("calls %v", f.calls)
	}
}

// Without the image list, or when the images were not enough, the rest is
// pruned as before.
func TestReclaimDiskGoesOnAfterRunnerImages(t *testing.T) {
	for name, tc := range map[string]struct {
		listErr error
		want    string
	}{
		"list fails": {errors.New("daemon down"), "vol:pitlane-cache-old,0/buildx,0/build"},
		"not enough": {nil, "img:a,vol:pitlane-cache-old,0/buildx,0/build"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newTestPool("shared", SlotState{Index: 0, Status: "ready"})
			f := &imgFailDisk{fakeDisk: newFake(p, 10*gib), listErr: tc.listErr}
			f.images = []string{"a"}
			f.vols = []volInfo{{Name: "pitlane-cache-old"}}
			f.freed["a"], f.freed["0/build"] = gib, 15*gib
			p.reclaimDisk(context.Background(), 20*gib, f)
			if got := strings.Join(f.calls, ","); got != tc.want {
				t.Fatalf("calls %v, want %s", f.calls, tc.want)
			}
		})
	}
}

func TestDockerDiskOpsOldRunnerImages(t *testing.T) {
	p := newTestPool("owner")
	p.cfg.RunnerImage = runnerRepo + ":v1.5.0"
	var query string
	images := func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("filters")
		var list []image.Summary
		for i, v := range []string{"v1.1.0", "v1.2.0", "v1.3.0", "v1.4.0", "v1.5.0"} {
			list = append(list, runnerImage(v, int64(i)))
		}
		reply(list)(w, r)
	}
	containers := reply([]map[string]any{{"Id": "c1", "Image": runnerRepo + ":v1.1.0"}, {"Id": "c2", "Image": "x", "ImageID": "sha256:v1.2.0"}})
	newDockerAPI(t, p, map[string]http.HandlerFunc{"GET /images/json": images, "GET /containers/json": containers})
	got, err := dockerDiskOps{p}.oldRunnerImages(context.Background())
	if err != nil || strings.Join(got, ",") != runnerRepo+":v1.3.0" {
		t.Fatalf("old images %v, error %v", got, err)
	}
	if !strings.Contains(query, runnerRepo) {
		t.Fatalf("filters %q: only Pitlane's runner images may be listed", query)
	}

	for name, routes := range map[string]map[string]http.HandlerFunc{
		"images":     {"GET /images/json": replyStatus(http.StatusInternalServerError)},
		"containers": {"GET /images/json": images, "GET /containers/json": replyStatus(http.StatusInternalServerError)},
	} {
		newDockerAPI(t, p, routes)
		if _, err := (dockerDiskOps{p}).oldRunnerImages(context.Background()); err == nil {
			t.Fatalf("a failed list of %s must be reported", name)
		}
	}
}

// removeImage is not forced, and an image already gone is a success.
func TestDockerDiskOpsRemoveImage(t *testing.T) {
	const ref = runnerRepo + ":v1.1.0"
	for _, tc := range []struct {
		name    string
		status  int
		wantErr bool
	}{{"removed", http.StatusOK, false}, {"already gone", http.StatusNotFound, false}, {"in use", http.StatusConflict, true}} {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestPool("owner")
			var force string
			newDockerAPI(t, p, map[string]http.HandlerFunc{"DELETE /images/" + ref: func(w http.ResponseWriter, r *http.Request) {
				force = r.URL.Query().Get("force")
				if tc.status == http.StatusOK {
					reply([]map[string]string{{"Untagged": ref}})(w, r)
					return
				}
				replyStatus(tc.status)(w, r)
			}})
			if err := (dockerDiskOps{p}).removeImage(context.Background(), ref); (err != nil) != tc.wantErr {
				t.Fatalf("error %v, want error: %v", err, tc.wantErr)
			}
			if force == "1" || force == "true" {
				t.Fatal("the removal must not be forced: Docker has to refuse an image in use")
			}
		})
	}
}
