package scaler

import "errors"

// ErrNoRunner is returned for a runner that is not live (unknown or gone).
var ErrNoRunner = errors.New("no such runner")

// StopRunner stops a live runner on request. The runner gets SIGTERM, so it
// cancels its job and reports it to GitHub, then it is killed after
// timeoutStopGrace. Its exit then goes through finishRunner as for any other
// exit: the slot is cleaned, which removes the job's containers and frees
// their memory. It returns at once; the stop runs in the background. A
// runner already being stopped is not stopped twice.
func (m *Manager) StopRunner(name string) error {
	t, r := m.liveRunner(name)
	if r == nil {
		return ErrNoRunner
	}
	if t.claimStop(r) {
		t.log.Warn("stopping runner on request", "runner", r.name, "job", r.jobName)
		m.changed() // shows it as stopping
		go t.stopClaimed(r)
	}
	return nil
}

// StopBusyRunners stops every runner that runs a job, as StopRunner does,
// and returns how many it stopped. Idle runners are left: they hold no job
// and little memory.
func (m *Manager) StopBusyRunners() int {
	n := 0
	for _, t := range m.liveTargets() {
		t.mu.Lock()
		var claimed []*runner
		for _, r := range t.runners {
			if r.busy && !r.exited && !r.killed {
				r.killed = true
				claimed = append(claimed, r)
			}
		}
		t.mu.Unlock()
		for _, r := range claimed {
			t.log.Warn("stopping runner on request", "runner", r.name, "job", r.jobName)
			go t.stopClaimed(r)
		}
		n += len(claimed)
	}
	if n > 0 {
		m.changed()
	}
	return n
}

// liveRunner finds a live runner by name, with its target.
func (m *Manager) liveRunner(name string) (*target, *runner) {
	for _, t := range m.liveTargets() {
		t.mu.Lock()
		r, ok := t.runners[name]
		t.mu.Unlock()
		if ok {
			return t, r
		}
	}
	return nil, nil
}

// claimStop marks a runner as being stopped and reports whether the caller
// should stop it (false when it is gone or already being stopped).
func (t *target) claimStop(r *runner) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r.exited || r.killed {
		return false
	}
	r.killed = true
	return true
}
