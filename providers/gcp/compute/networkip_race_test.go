package compute

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// hookedIPs runs a hook once, right after a lease or right after a release, to
// place another call in the middle of a NIC move or an instance delete.
type hookedIPs struct {
	netdriver.GCPNetworkLookup
	reserved, released func()
}

func (h *hookedIPs) ReserveSubnetIP(ctx context.Context, subnet, want, holder string) (string, error) {
	ip, err := h.GCPNetworkLookup.ReserveSubnetIP(ctx, subnet, want, holder)
	runOnce(&h.reserved)

	return ip, err
}

func (h *hookedIPs) ReleaseSubnetIP(ctx context.Context, subnet, ip, holder string) {
	h.GCPNetworkLookup.ReleaseSubnetIP(ctx, subnet, ip, holder)
	runOnce(&h.released)
}

func runOnce(fn *func()) {
	if f := *fn; f != nil {
		*fn = nil

		f()
	}
}

// TestRacingNICChangesLeakNoLease places a second NIC change of the same
// instance in the middle of a move or a delete. Whatever the order, once the
// instance is gone neither subnetwork holds a lease, and while it exists its IP
// is leased.
func TestRacingNICChangesLeakNoLease(t *testing.T) {
	ctx := context.Background()

	type call func(m *Mock, id, subA, subB string) error

	moveTo := func(ip string) call {
		return func(m *Mock, id, _, subB string) error {
			return m.MoveInstanceNICGCP(ctx, id, &driver.GCPInstanceUpdate{SubnetworkID: subB, PrivateIP: ip})
		}
	}
	remove := func(m *Mock, id, _, _ string) error { return m.RemoveInstance(ctx, id) }
	start := func(m *Mock, id, _, _ string) error { return m.StartInstances(ctx, []string{id}) }

	for _, tt := range []struct {
		name         string
		outer, inner call
		onRelease    bool // run inner after outer's first release instead of its lease
		outerFails   bool
	}{
		{name: "two moves", outer: moveTo(""), inner: moveTo("")},
		{name: "two moves to one IP", outer: moveTo("10.0.2.9"), inner: moveTo("10.0.2.9")},
		{name: "move, then deleted before the write", outer: moveTo(""), inner: remove, outerFails: true},
		{name: "move, then started before the write", outer: moveTo(""), inner: start, outerFails: true},
		{name: "delete, moved before the record goes", outer: remove, inner: moveTo(""), onRelease: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, network, subA, subB := newLeasedCompute(t)
			inst := launchIn(t, m, subA, "")

			if err := m.StopInstances(ctx, []string{inst.ID}); err != nil {
				t.Fatal(err)
			}

			inner := func() {
				if err := tt.inner(m, inst.ID, subA, subB); err != nil {
					t.Errorf("inner call: %v", err)
				}
			}

			ips := &hookedIPs{GCPNetworkLookup: network}
			if tt.onRelease {
				ips.released = inner
			} else {
				ips.reserved = inner
			}

			m.SetNetworkLookup(ips)

			if err := tt.outer(m, inst.ID, subA, subB); (err != nil) != tt.outerFails {
				t.Fatalf("outer call: err %v, want an error: %v", err, tt.outerFails)
			}

			if cur, ok := m.instances.Get(inst.ID); ok {
				if _, err := network.ReserveSubnetIP(ctx, cur.SubnetID, cur.PrivateIP, "other"); err == nil {
					t.Errorf("another resource can lease %s, the IP of the instance", cur.PrivateIP)
				}

				if err := m.RemoveInstance(ctx, inst.ID); err != nil {
					t.Fatal(err)
				}
			}

			for _, s := range []string{subA, subB} {
				if err := network.DeleteSubnet(ctx, s); err != nil {
					t.Errorf("no instance is left: %v", err)
				}
			}
		})
	}
}
