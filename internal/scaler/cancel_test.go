package scaler

import (
	"testing"

	"github.com/actions/scaleset"

	"github.com/TuroYT/pitlane/internal/pool"
	"github.com/TuroYT/pitlane/internal/store"
)

func launchHarness(t *testing.T, starting, desired int) *harness {
	t.Helper()
	h := newHarness(t, store.Target{Kind: "org", Owner: "acme", Enabled: true, MaxRunners: 4}, 4)
	h.t.mu.Lock()
	h.t.starting, h.t.desired = starting, desired
	h.t.mu.Unlock()
	return h
}

// A runner whose job was canceled before its slot was touched gives the slot
// back without preparing, starting or releasing (cleaning) it.
func TestLaunchAbandonsUnneededRunnerBeforePrepare(t *testing.T) {
	h := launchHarness(t, 1, 0)
	lease := pool.Lease{Slot: 1, Owner: "acme"}
	h.t.launch(lease)
	got := h.p.snapshot()
	if len(got.abandoned) != 1 || got.abandoned[0] != lease || len(got.prepared) != 0 || len(got.released) != 0 || len(got.started) != 0 {
		t.Fatalf("abandoned %v prepared %v released %v started %d", got.abandoned, got.prepared, got.released, len(got.started))
	}
	if h.startingCount() != 0 {
		t.Fatalf("starting %d: the launch must count once", h.startingCount())
	}
}

// The job is canceled while the slot is being prepared: no runner registers.
func TestLaunchAbandonsAfterPrepareWhenDemandVanished(t *testing.T) {
	h := launchHarness(t, 1, 1)
	h.p.onPrepare = func() {
		h.t.mu.Lock()
		h.t.desired = 0
		h.t.mu.Unlock()
	}
	h.t.launch(pool.Lease{Slot: 1, Owner: "acme"})
	got := h.p.snapshot()
	if len(got.prepared) != 1 || len(got.abandoned) != 1 || len(got.started) != 0 {
		t.Fatalf("prepared %d abandoned %d started %d", len(got.prepared), len(got.abandoned), len(got.started))
	}
	if h.startingCount() != 0 {
		t.Fatalf("starting %d", h.startingCount())
	}
}

// With one runner too many among several launches, exactly one gives up.
func TestLaunchesGiveUpOnlyTheSurplus(t *testing.T) {
	h := launchHarness(t, 2, 1)
	h.t.launch(pool.Lease{Slot: 1, Owner: "acme"})
	h.t.launch(pool.Lease{Slot: 2, Owner: "acme"})
	got := h.p.snapshot()
	if len(got.abandoned) != 1 || len(got.started) != 1 {
		t.Fatalf("abandoned %d started %d", len(got.abandoned), len(got.started))
	}
	if h.startingCount() != 0 || h.runnerCount() != 1 {
		t.Fatalf("starting %d runners %d", h.startingCount(), h.runnerCount())
	}
}

// A started runner stops counting as starting at once: a launch beside it
// does not see it twice and keeps its slot.
func TestLaunchDoesNotCountStartedRunnerTwice(t *testing.T) {
	h := launchHarness(t, 2, 2)
	h.t.launch(pool.Lease{Slot: 1, Owner: "acme"})
	h.t.launch(pool.Lease{Slot: 2, Owner: "acme"})
	if got := h.p.snapshot(); len(got.abandoned) != 0 || len(got.started) != 2 {
		t.Fatalf("abandoned %d started %d", len(got.abandoned), len(got.started))
	}
}

// A stopping target keeps the old behavior: stop() cleans up its runners.
func TestLaunchKeepsSlotWhenTargetStops(t *testing.T) {
	h := launchHarness(t, 1, 0)
	h.t.cancel()
	h.t.launch(pool.Lease{Slot: 1, Owner: "acme"})
	if got := h.p.snapshot(); len(got.abandoned) != 0 {
		t.Fatalf("abandoned %d", len(got.abandoned))
	}
}

func canceledMsg(job string) *scaleset.JobCompleted {
	return &scaleset.JobCompleted{Result: "canceled", JobMessageBase: scaleset.JobMessageBase{JobID: job}}
}

// A job canceled while queued leaves the demand at once, even when the
// message carries no statistics, and a job that started does not.
func TestCanceledQueuedJobLeavesDemand(t *testing.T) {
	h := launchHarness(t, 0, 2)
	s := &scaler{t: h.t, session: h.api.session}
	h.t.mu.Lock()
	h.t.pending["j1"] = pendingJob{}
	h.t.mu.Unlock()
	if err := s.Scale(t.Context(), &scaleset.RunnerScaleSetMessage{JobCompletedMessages: []*scaleset.JobCompleted{canceledMsg("j1"), canceledMsg("j2")}}); err != nil {
		t.Fatal(err)
	}
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	if h.t.desired != 1 || len(h.t.pending) != 0 {
		t.Fatalf("desired %d pending %d: only the queued job leaves the demand", h.t.desired, len(h.t.pending))
	}
}

// Statistics win over the local estimate.
func TestStatisticsOverrideCanceledEstimate(t *testing.T) {
	h := launchHarness(t, 0, 2)
	s := &scaler{t: h.t, session: h.api.session}
	h.t.mu.Lock()
	h.t.pending["j1"] = pendingJob{}
	h.t.mu.Unlock()
	msg := &scaleset.RunnerScaleSetMessage{JobCompletedMessages: []*scaleset.JobCompleted{canceledMsg("j1")}, Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 3}}
	if err := s.Scale(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	if h.t.desired != 3 {
		t.Fatalf("desired %d", h.t.desired)
	}
}

// Demand never goes below zero, however many canceled jobs come.
func TestCanceledJobsNeverMakeDemandNegative(t *testing.T) {
	h := launchHarness(t, 0, 0)
	s := &scaler{t: h.t, session: h.api.session}
	h.t.mu.Lock()
	h.t.pending["j1"] = pendingJob{}
	h.t.mu.Unlock()
	_ = s.Scale(t.Context(), &scaleset.RunnerScaleSetMessage{JobCompletedMessages: []*scaleset.JobCompleted{canceledMsg("j1")}})
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	if h.t.desired != 0 {
		t.Fatalf("desired %d", h.t.desired)
	}
}
