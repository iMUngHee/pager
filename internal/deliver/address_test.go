package deliver

import (
	"errors"
	"testing"

	"github.com/iMUngHee/pager/internal/peers"
	"github.com/iMUngHee/pager/internal/registry"
	"github.com/iMUngHee/pager/internal/store"
	"github.com/iMUngHee/pager/internal/store/storetest"
)

// otherStore is a well-formed id that is not the test store's own.
const otherStore = "0123456789abcdef0123456789abcdef"

func mustAddPeer(t *testing.T, st *store.Store, name string) peers.Peer {
	t.Helper()
	p, err := peers.Add(t.Context(), st, name, otherStore)
	if err != nil {
		t.Fatalf("AddPeer(%s): %v", name, err)
	}
	return p
}

// TestUnknownPeerDoesNotFallThroughToSubstring is the misdelivery the address
// grammar exists to prevent: with no peer "vm", "kipa@vm" must not be answered
// by the substring tier with a local "kipa@vm2".
func TestUnknownPeerDoesNotFallThroughToSubstring(t *testing.T) {
	st, _ := storetest.Open(t)
	storetest.AddSession(t, st, "s1", workspace, "")
	storetest.InsertAlias(t, st, "kipa@vm2", "s1")

	// The trap is real: the wide tiers would match it.
	if got, err := registry.ResolveTarget(t.Context(), st, "kipa@vm", stale, unseen); err != nil || got.Alias != "kipa@vm2" {
		t.Fatalf("precondition: registry.ResolveTarget(kipa@vm) = %+v, %v — the substring tier no longer matches, so this test proves nothing", got, err)
	}

	if _, err := ParseAddress(t.Context(), st, "kipa@vm"); !errors.Is(err, peers.ErrUnknown) {
		t.Errorf("ParseAddress(kipa@vm) with no peer vm: err = %v, want ErrUnknownPeer", err)
	}

	// The legacy name itself still resolves, but only by its exact spelling.
	got, err := ParseAddress(t.Context(), st, "kipa@vm2")
	if err != nil || got != (Address{Ref: "kipa@vm2", Exact: true}) {
		t.Errorf("ParseAddress(kipa@vm2) = %+v, %v, want the exact legacy alias", got, err)
	}

	// A peer that an existing alias ends with is refused, so the legacy name
	// can never shadow it.
	if _, err := peers.Add(t.Context(), st, "VM2", otherStore); err == nil {
		t.Error("AddPeer(vm2) succeeded although kipa@vm2 would shadow it")
	}

	mustAddPeer(t, st, "vm")
	for _, target := range []string{"kipa@vm", "kipa@VM", " kipa@vm "} {
		got, err := ParseAddress(t.Context(), st, target)
		if err != nil || got != (Address{Ref: "kipa", Peer: "vm"}) {
			t.Errorf("ParseAddress(%q) = %+v, %v, want kipa on peer vm", target, got, err)
		}
	}
	for _, target := range []string{"@vm", "a@b@vm"} {
		if got, err := ParseAddress(t.Context(), st, target); err == nil {
			t.Errorf("ParseAddress(%q) = %+v, want an error", target, got)
		}
	}

	// Without '@' nothing changes: no store read, the reference passes through.
	if got, err := ParseAddress(t.Context(), st, "kip"); err != nil || got != (Address{Ref: "kip"}) {
		t.Errorf("ParseAddress(kip) = %+v, %v", got, err)
	}
}
