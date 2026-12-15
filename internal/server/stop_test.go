package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestStopRunnerHandlers(t *testing.T) {
	s, st := rolesServer(t)
	h := s.Handler()
	op := session("oscar")

	if w := send(h, "POST", "/api/runners/pitlane-gone/stop", "", op); w.Code != http.StatusNotFound {
		t.Fatalf("unknown runner: %d %s, want 404", w.Code, w.Body)
	}
	if w := send(h, "POST", "/api/runners/bad%20name/stop", "", op); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid name: %d, want 400", w.Code)
	}
	w := send(h, "POST", "/api/runners/stop-busy", "", op)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"stopped":0}` {
		t.Fatalf("stop-busy: %d %s", w.Code, w.Body)
	}
	// Nothing was stopped: nothing to audit.
	entries, _, err := st.AuditPage(t.Context(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Action, "runner.") {
			t.Fatalf("audited %+v though nothing was stopped", e)
		}
	}
}
