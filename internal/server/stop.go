package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/TuroYT/pitlane/internal/scaler"
)

// handleStopRunner stops a live runner: its job is canceled and its slot
// cleaned, which frees the memory the job used. The stop runs in the
// background: the answer only says it began.
func (s *Server) handleStopRunner(w http.ResponseWriter, r *http.Request) {
	name, ok := runnerName(w, r)
	if !ok {
		return
	}
	if err := s.mgr.StopRunner(name); errors.Is(err, scaler.ErrNoRunner) {
		writeErr(w, http.StatusNotFound, "this runner is not running")
		return
	}
	s.audit(r, "runner.stop", name, "")
	writeJSON(w, map[string]int{"stopped": 1})
}

// handleStopBusyRunners stops every runner that runs a job.
func (s *Server) handleStopBusyRunners(w http.ResponseWriter, r *http.Request) {
	n := s.mgr.StopBusyRunners()
	if n > 0 {
		s.audit(r, "runner.stop_all", "", strconv.Itoa(n)+" runners")
	}
	writeJSON(w, map[string]int{"stopped": n})
}
