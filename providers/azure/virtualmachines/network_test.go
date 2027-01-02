package virtualmachines

import (
	"context"
	"slices"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/vnet"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const testNICBase = "/subscriptions/test-sub/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/"

func putNIC(t *testing.T, net *vnet.Mock, name, subnet string) {
	t.Helper()

	if _, err := net.CreateOrUpdateNetworkInterface(context.Background(), rollbackNICRG, name, netdriver.AzureNICConfig{
		Location: "eastus", IPConfigs: []netdriver.AzureIPConfig{{Name: "ipconfig1", SubnetID: subnet, Primary: true}},
	}); err != nil {
		t.Fatalf("put nic %q: %v", name, err)
	}
}

// TestNetworkInterfaceChecks refuses a VM whose network interface does not
// exist or has a malformed id, on create and on update, and changes nothing.
func TestNetworkInterfaceChecks(t *testing.T) {
	ctx := context.Background()
	m, net := newVMMockWithVNet(nil)
	putNIC(t, net, "nic-1", "")

	cfg := driver.InstanceConfig{
		ImageID: "img", InstanceType: "Standard_B1s", ResourceGroup: rollbackNICRG, NetworkInterfaceIDs: []string{testNICBase + "nic-1"},
	}

	insts, err := m.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name, id string
		code     cerrors.Code
	}{
		{"missing", testNICBase + "nope", cerrors.InvalidArgument},
		{"malformed", "nic-1", cerrors.InvalidArgument},
	} {
		bad := cfg
		bad.NetworkInterfaceIDs, bad.InstanceType = []string{tt.id}, "Standard_B2s"

		_, createErr := m.RunInstances(ctx, bad, 1)
		updateErr := m.UpdateInstance(ctx, insts[0].ID, bad)

		for op, err := range map[string]error{"create": createErr, "update": updateErr} {
			if cerrors.GetCode(err) != tt.code || cerrors.ReasonOf(err) != netdriver.AzureReasonNICNotFound {
				t.Errorf("%s with a %s nic: %v, want %v %s", op, tt.name, err, tt.code, netdriver.AzureReasonNICNotFound)
			}
		}
	}

	all, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil || len(all) != 1 || all[0].InstanceType != "Standard_B1s" ||
		!slices.Equal(all[0].NetworkInterfaceIDs, cfg.NetworkInterfaceIDs) {
		t.Fatalf("VMs after the refused calls: %+v (%v)", all, err)
	}
}

// newSubnets creates a network with two subnets and returns their ids.
func newSubnets(t *testing.T, net *vnet.Mock) (first, second string) {
	t.Helper()

	vpc, err := net.CreateVPC(t.Context(), netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}

	ids := make([]string, 0, 2)

	for _, cidr := range []string{"10.0.1.0/24", "10.0.2.0/24"} {
		s, err := net.CreateSubnet(t.Context(), netdriver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: cidr})
		if err != nil {
			t.Fatal(err)
		}

		ids = append(ids, s.ID)
	}

	return ids[0], ids[1]
}

// TestNetworkFollowsNIC moves the network interface of a VM to another subnet.
// The VM names only its interfaces, so its place in the network is theirs.
func TestNetworkFollowsNIC(t *testing.T) {
	ctx := context.Background()
	m, net := newVMMockWithVNet(nil)
	first, second := newSubnets(t, net)
	putNIC(t, net, "nic-1", first)

	insts, err := m.RunInstances(ctx, driver.InstanceConfig{
		ImageID: "img", InstanceType: "Standard_B1s", ResourceGroup: rollbackNICRG, NetworkInterfaceIDs: []string{testNICBase + "nic-1"},
	}, 1)
	if err != nil {
		t.Fatal(err)
	}

	putNIC(t, net, "nic-1", second)

	got, err := m.DescribeInstances(ctx, []string{insts[0].ID}, nil)
	if err != nil || len(got) != 1 || got[0].SubnetID != "" || got[0].VPCID != "" {
		t.Fatalf("the VM keeps a network of its own: %+v (%v)", got, err)
	}

	ref, _, ok := parseNICID(got[0].NetworkInterfaceIDs[0])
	if !ok {
		t.Fatalf("interface ids %v", got[0].NetworkInterfaceIDs)
	}

	nic, err := net.GetNetworkInterface(ctx, ref.ResourceGroup, ref.Name)
	if err != nil || nic.IPConfigs[0].SubnetID != second {
		t.Fatalf("interface %+v (%v), want it in %s", nic, err, second)
	}
}
