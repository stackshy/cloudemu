package vpc

import (
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// heldBy is a LeaseHolder with these holders.
type heldBy []string

func (h heldBy) HoldsSubnetIP(holder string) bool { return slices.Contains(h, holder) }

// TestValidateNamesLeaseWithoutHolder: a leased IP is refused when no wired
// service has its holder, or when its reserved address is gone.
func TestValidateNamesLeaseWithoutHolder(t *testing.T) {
	const vm, lost = "projects/p/zones/z/instances/vm", "projects/p/zones/z/instances/lost"

	ctx := t.Context()
	m := New(config.NewOptions())

	n, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}

	s, err := m.CreateSubnet(ctx, driver.SubnetConfig{VPCID: n.ID, CIDRBlock: "10.0.0.0/24"})
	if err != nil {
		t.Fatal(err)
	}

	for _, holder := range []string{vm, lost} {
		if _, err := m.ReserveSubnetIP(ctx, s.ID, "", holder); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.ValidateRestored(ctx); err != nil {
		t.Fatalf("with no service wired: %v", err)
	}

	m.SetLeaseHolders(heldBy{vm})

	err = m.ValidateRestored(ctx)
	if err == nil || !strings.Contains(err.Error(), lost) || !strings.Contains(err.Error(), s.ID) || strings.Contains(err.Error(), vm) {
		t.Fatalf("err = %v, want it to name the subnet and the lost instance only", err)
	}

	m.SetLeaseHolders(heldBy{vm}, heldBy{lost})

	if err := m.ValidateRestored(ctx); err != nil {
		t.Errorf("with every holder: %v", err)
	}

	m.subnets.Update(s.ID, func(d *subnetData) *subnetData {
		c := *d
		c.Leases = map[string]subnetLease{"10.0.0.9": {Holder: "projects/p/regions/r/addresses/gone", Address: true}}

		return &c
	})

	if err := m.ValidateRestored(ctx); err == nil || !strings.Contains(err.Error(), "addresses/gone") {
		t.Errorf("err = %v, want it to name the reserved address", err)
	}
}
