package pool

import (
	"context"
	"testing"
)

// An abandoned lease frees its slot without wiping it, and the slot is
// leased again at once.
func TestAbandonFreesTheSlotWithoutCleaning(t *testing.T) {
	p, ops := slotPool(1, SlotState{Index: 0, Status: statusReady, Owner: "other"})
	l, reason := p.Admit(context.Background(), Request{Owner: "acme", TargetID: 1, Predicted: 1})
	if reason != "" || !l.wipe {
		t.Fatalf("lease %+v reason %q: the test needs a slot to wipe", l, reason)
	}
	p.Abandon(context.Background(), l)
	s := p.slots[0]
	if s.Status != statusReady || s.wiping || s.Owner != "other" || len(p.reserved) != 0 {
		t.Fatalf("slot %+v reserved %v", s, p.reserved)
	}
	if ops.wipes != 0 {
		t.Fatalf("%d wipes: nothing ran in the slot", ops.wipes)
	}
	if _, reason := p.Admit(context.Background(), Request{Owner: "acme", TargetID: 1}); reason != "" {
		t.Fatalf("the slot must be available again, got %q", reason)
	}
}

// A slot found dirty while leased stays out of service until rebuilt.
func TestAbandonKeepsDirtySlotOutOfService(t *testing.T) {
	p, _ := slotPool(1, SlotState{Index: 0, Status: statusReady, Owner: "other"})
	l, reason := p.Admit(context.Background(), Request{Owner: "acme", TargetID: 1})
	if reason != "" {
		t.Fatalf("admit: %q", reason)
	}
	p.slots[0].dirty = true
	p.Abandon(context.Background(), l)
	if s := p.slots[0]; s.Status != statusError || !s.dirty {
		t.Fatalf("slot %+v", s)
	}
}
