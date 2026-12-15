package scaler

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/TuroYT/pitlane/internal/store"
)

func TestStopRunnerOnRequest(t *testing.T) {
	h := newHarness(t, store.Target{Kind: "org", Owner: "acme", Enabled: true, MaxRunners: 4}, 0)
	busy := h.addRunner("busy", 1, time.Hour, true, false)

	if err := h.m.StopRunner("nope"); !errors.Is(err, ErrNoRunner) {
		t.Fatalf("unknown runner: %v, want ErrNoRunner", err)
	}
	if err := h.m.StopRunner("busy"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stop", func() bool { return len(h.stopped()) == 1 })
	if !h.m.Snapshot()[0].Runners[0].Stopping {
		t.Fatal("a runner being stopped must show as stopping")
	}
	// A second click while it stops does not stop it again.
	if err := h.m.StopRunner("busy"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if got := h.stopped(); !slices.Equal(got, []string{"ctr-busy"}) {
		t.Fatalf("stopped %v, want ctr-busy once", got)
	}

	// A runner that exited is not stopped, and no longer shows as stopping.
	h.t.mu.Lock()
	busy.exited = true
	h.t.mu.Unlock()
	if h.m.Snapshot()[0].Runners[0].Stopping {
		t.Fatal("an exited runner is not stopping")
	}
}

func TestStopRunnerFailureAllowsRetry(t *testing.T) {
	h := newHarness(t, store.Target{Kind: "org", Owner: "acme", Enabled: true, MaxRunners: 4}, 0)
	r := h.addRunner("busy", 1, time.Hour, true, false)
	h.p.stopErr = errors.New("daemon busy")
	if err := h.m.StopRunner("busy"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "claim dropped after the failed stop", func() bool {
		h.t.mu.Lock()
		defer h.t.mu.Unlock()
		return len(h.stopped()) == 1 && !r.killed
	})
	h.p.mu.Lock()
	h.p.stopErr = nil
	h.p.mu.Unlock()
	if err := h.m.StopRunner("busy"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "retried stop", func() bool { return len(h.stopped()) == 2 })
}

func TestStopBusyRunners(t *testing.T) {
	h := newHarness(t, store.Target{Kind: "org", Owner: "acme", Enabled: true, MaxRunners: 4, MaxJobMinutes: 1}, 0)
	h.addRunner("a", 1, time.Hour, true, false)
	b := h.addRunner("b", 2, time.Hour, true, false)
	b.busySince = time.Now().Add(-2 * time.Minute) // over its limit too
	h.addRunner("idle", 3, time.Hour, false, false)
	gone := h.addRunner("gone", 4, time.Hour, true, false)
	gone.exited = true

	if n := h.m.StopBusyRunners(); n != 2 {
		t.Fatalf("stopped %d, want the 2 busy live runners", n)
	}
	waitFor(t, "stops", func() bool { return len(h.stopped()) == 2 })
	// The time limit check does not stop b a second time.
	h.m.enforceTimeouts()
	if n := h.m.StopBusyRunners(); n != 0 {
		t.Fatalf("second call stopped %d, want 0", n)
	}
	time.Sleep(20 * time.Millisecond)
	got := h.stopped()
	slices.Sort(got)
	if !slices.Equal(got, []string{"ctr-a", "ctr-b"}) {
		t.Fatalf("stopped %v, want ctr-a and ctr-b once each", got)
	}
}
