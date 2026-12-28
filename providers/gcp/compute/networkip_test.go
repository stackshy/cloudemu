package compute

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gcpvpc "github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// newLeasedCompute returns a GCE mock wired to a VPC with two subnetworks.
func newLeasedCompute(t *testing.T) (m *Mock, network *gcpvpc.Mock, subA, subB string) {
	t.Helper()

	ctx := context.Background()
	opts := config.NewOptions(config.WithRegion("us-central1"), config.WithProjectID("p1"))
	network = gcpvpc.New(opts)
	m = New(opts)
	m.SetNetworkLookup(network)

	v, err := network.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}

	for i, cidr := range []string{"10.0.1.0/24", "10.0.2.0/24"} {
		s, err := network.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: v.ID, CIDRBlock: cidr, AvailabilityZone: "us-central1"})
		if err != nil {
			t.Fatal(err)
		}

		if i == 0 {
			subA = s.ID
		} else {
			subB = s.ID
		}
	}

	return m, network, subA, subB
}

func launchIn(t *testing.T, m *Mock, subnet, ip string) driver.Instance {
	t.Helper()

	insts, err := m.RunInstances(context.Background(),
		driver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-micro", SubnetID: subnet, PrivateIP: ip}, 1)
	if err != nil {
		t.Fatal(err)
	}

	return insts[0]
}

// TestInstanceDeleteReleasesSubnetIP frees an instance's subnet IP when it is
// removed or terminated, so the subnetwork can be deleted and the IP reused.
func TestInstanceDeleteReleasesSubnetIP(t *testing.T) {
	ctx := context.Background()

	for _, del := range []struct {
		name string
		fn   func(m *Mock, id string) error
	}{
		{"remove", func(m *Mock, id string) error { return m.RemoveInstance(ctx, id) }},
		{"terminate", func(m *Mock, id string) error { return m.TerminateInstances(ctx, []string{id}) }},
	} {
		t.Run(del.name, func(t *testing.T) {
			m, network, subA, _ := newLeasedCompute(t)
			inst := launchIn(t, m, subA, "")

			if inst.PrivateIP != "10.0.1.2" {
				t.Fatalf("ip %s, want 10.0.1.2", inst.PrivateIP)
			}

			if err := network.DeleteSubnet(ctx, subA); cerrors.GetCode(err) != cerrors.FailedPrecondition {
				t.Fatalf("delete subnetwork with an instance: err %v, want FailedPrecondition", err)
			}

			if err := del.fn(m, inst.ID); err != nil {
				t.Fatal(err)
			}

			if again := launchIn(t, m, subA, ""); again.PrivateIP != "10.0.1.2" {
				t.Fatalf("ip after delete %s, want 10.0.1.2 reused", again.PrivateIP)
			}
		})
	}
}

// TestRunInstancesExplicitIPTaken refuses an explicit IP another instance in
// the subnetwork holds, and launches nothing.
func TestRunInstancesExplicitIPTaken(t *testing.T) {
	m, _, subA, _ := newLeasedCompute(t)
	launchIn(t, m, subA, "10.0.1.50")

	_, err := m.RunInstances(context.Background(),
		driver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-micro", SubnetID: subA, PrivateIP: "10.0.1.50"}, 1)
	if cerrors.GetCode(err) != cerrors.InvalidArgument {
		t.Fatalf("explicit IP taken: err %v, want InvalidArgument", err)
	}

	if n := m.instances.Len(); n != 1 {
		t.Fatalf("%d instances stored, want 1", n)
	}
}

// TestMoveInstanceNICLeasesNewSubnet moves a stopped instance to another
// subnetwork: it takes an IP there and frees the old one.
func TestMoveInstanceNICLeasesNewSubnet(t *testing.T) {
	ctx := context.Background()
	m, network, subA, subB := newLeasedCompute(t)
	inst := launchIn(t, m, subA, "")

	if err := m.StopInstances(ctx, []string{inst.ID}); err != nil {
		t.Fatal(err)
	}

	if err := m.MoveInstanceNICGCP(ctx, inst.ID, &driver.GCPInstanceUpdate{SubnetworkID: subB}); err != nil {
		t.Fatal(err)
	}

	got, err := m.DescribeInstances(ctx, []string{inst.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got[0].SubnetID != subB || got[0].PrivateIP != "10.0.2.2" {
		t.Fatalf("moved instance: subnet %s ip %s, want %s 10.0.2.2", got[0].SubnetID, got[0].PrivateIP, subB)
	}

	if err := network.DeleteSubnet(ctx, subA); err != nil {
		t.Fatalf("old subnetwork still leased: %v", err)
	}

	if err := network.DeleteSubnet(ctx, subB); cerrors.GetCode(err) != cerrors.FailedPrecondition {
		t.Fatalf("delete the new subnetwork: err %v, want FailedPrecondition", err)
	}
}

// TestCustomNetworkNeedsSubnetwork: an instance that names a custom mode network
// names the subnetwork too. An auto mode network has one per region.
func TestCustomNetworkNeedsSubnetwork(t *testing.T) {
	ctx := t.Context()
	m, network, _, _ := newLeasedCompute(t)

	for name, auto := range map[string]string{"custom": "false", "auto": "true"} {
		if _, err := network.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.128.0.0/9", Tags: map[string]string{
			gcpvpc.NetworkNameTag: name, netdriver.GCPAutoModeTag: auto,
		}}); err != nil {
			t.Fatal(err)
		}
	}

	run := func(networkID string) error {
		_, err := m.RunInstances(ctx, driver.InstanceConfig{
			ImageID: "debian-12", InstanceType: "e2-micro", NetworkID: networkID,
		}, 1)

		return err
	}

	if err := run("global/networks/custom"); !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != netdriver.ReasonGCPSubnetworkRequired {
		t.Errorf("instance on a custom mode network without a subnetwork = %v", err)
	}

	if err := run("global/networks/auto"); err != nil {
		t.Errorf("instance on an auto mode network: %v", err)
	}
}
