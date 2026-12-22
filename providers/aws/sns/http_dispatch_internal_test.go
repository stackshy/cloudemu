package sns

import "testing"

// TestFreedSlotGoesToParkedDelivery: when an endpoint's POST finishes while a
// delivery is parked for it, the slot passes to that delivery, so a newer
// delivery arriving in between is parked behind it instead of overtaking.
func TestFreedSlotGoesToParkedDelivery(t *testing.T) {
	disp := newDispatcher()
	defer disp.cancel()

	const ep = "http://subscriber"

	for range httpPerEndpoint {
		if ok, _ := disp.acquire(&httpDelivery{endpoint: ep}); !ok {
			t.Fatal("expected a free slot")
		}
	}

	old := &httpDelivery{endpoint: ep, msgID: "old"}
	if ok, parked := disp.acquire(old); ok || !parked {
		t.Fatalf("saturated endpoint: acquire = %v, parked = %v", ok, parked)
	}

	next := disp.release(ep)
	if next != old || !next.slotHeld {
		t.Fatalf("release handed off %+v, want the parked delivery holding the slot", next)
	}

	newer := &httpDelivery{endpoint: ep, msgID: "new"}
	if ok, parked := disp.acquire(newer); ok || !parked {
		t.Fatalf("newer delivery overtook the parked one: acquire = %v, parked = %v", ok, parked)
	}

	if got := disp.inflight[ep]; got != httpPerEndpoint {
		t.Fatalf("inflight = %d, want %d", got, httpPerEndpoint)
	}
}

// TestUnusedHandedOffSlotIsFreed: a handed-off slot that is never used gives the
// capacity back.
func TestUnusedHandedOffSlotIsFreed(t *testing.T) {
	disp := newDispatcher()
	defer disp.cancel()

	const ep = "http://subscriber"

	disp.acquire(&httpDelivery{endpoint: ep})
	disp.freeSlot(ep)

	if _, ok := disp.inflight[ep]; ok {
		t.Fatalf("inflight entry left behind: %v", disp.inflight)
	}
}
