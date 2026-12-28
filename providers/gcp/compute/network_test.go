package compute

import (
	"context"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gcpvpc "github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// newDefaultNetCompute returns a GCE mock in a project with a default network.
func newDefaultNetCompute(t *testing.T) (*Mock, *gcpvpc.Mock) {
	t.Helper()

	opts := config.NewOptions(config.WithRegion("us-central1"), config.WithProjectID("p1"))
	network, m := gcpvpc.New(opts), New(opts)
	network.CreateDefaultNetwork(context.Background(), "p1")
	m.SetNetworkLookup(network)

	return m, network
}

func launch(m *Mock, cfg *driver.InstanceConfig) (driver.Instance, error) {
	cfg.ImageID, cfg.InstanceType = "debian-12", "e2-micro"
	if cfg.Tags == nil {
		cfg.Tags = map[string]string{driver.GCPNameTag: "vm", gcpZoneTagKey: "europe-west1-b"}
	}

	insts, err := m.RunInstances(context.Background(), *cfg, 1)
	if err != nil {
		return driver.Instance{}, err
	}

	return insts[0], nil
}

// TestNetworkDefault attaches an instance that names no network to "default",
// in the subnetwork of its zone's region.
func TestNetworkDefault(t *testing.T) {
	m, network := newDefaultNetCompute(t)

	inst, err := launch(m, &driver.InstanceConfig{})
	if err != nil {
		t.Fatal(err)
	}

	if inst.NetworkID != "projects/p1/global/networks/default" ||
		inst.SubnetworkID != "projects/p1/regions/europe-west1/subnetworks/default" || inst.PrivateIP != "10.132.0.2" {
		t.Fatalf("network %q subnetwork %q ip %q", inst.NetworkID, inst.SubnetworkID, inst.PrivateIP)
	}

	vpcs, err := network.DescribeVPCs(context.Background(), nil)
	if err != nil || len(vpcs) != 1 || inst.VPCID != vpcs[0].ID {
		t.Fatalf("vpc %q, want the one of %v (%v)", inst.VPCID, vpcs, err)
	}
}

// TestNetworkRefused refuses an instance whose network or subnetwork does not
// fit, and creates nothing.
func TestNetworkRefused(t *testing.T) {
	ctx := context.Background()

	for _, tt := range []struct {
		name string
		cfg  driver.InstanceConfig
		code cerrors.Code
		msg  string
	}{
		{"missing network", driver.InstanceConfig{NetworkID: "global/networks/ghost"},
			cerrors.NotFound, "The resource 'projects/p1/global/networks/ghost' was not found"},
		{"missing subnetwork", driver.InstanceConfig{SubnetworkID: "ghost"},
			cerrors.NotFound, "The resource 'projects/p1/regions/europe-west1/subnetworks/ghost' was not found"},
		{"subnetwork of another region", driver.InstanceConfig{SubnetworkID: "regions/us-east1/subnetworks/default"},
			cerrors.InvalidArgument, "Invalid value for field 'resource.networkInterfaces[0].subnetwork': " +
				"'regions/us-east1/subnetworks/default'. The subnetwork must be in the instance's region."},
		{"subnetwork of another network", driver.InstanceConfig{NetworkID: "other", SubnetworkID: "default"},
			cerrors.InvalidArgument, "Invalid value for field 'resource.networkInterfaces[0].subnetwork': " +
				"'default'. The subnetwork does not belong to the network."},
		{"missing reserved address", driver.InstanceConfig{PrivateIP: "ghost"}, cerrors.NotFound, "The resource 'ghost' was not found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, network := newDefaultNetCompute(t)
			if _, err := network.CreateVPC(ctx, netdriver.VPCConfig{
				CIDRBlock: "10.0.0.0/16", Tags: map[string]string{netdriver.GCPNetworkNameTag: "other"},
			}); err != nil {
				t.Fatal(err)
			}

			_, err := launch(m, &tt.cfg)
			if cerrors.GetCode(err) != tt.code || cerrors.Message(err) != tt.msg {
				t.Fatalf("got %v, want %v %q", err, tt.code, tt.msg)
			}

			if m.instances.Len() != 0 {
				t.Fatal("the refused instance exists")
			}
		})
	}
}

// TestNetworkDefaultDeleted refuses an instance with no network once the
// project's default network is gone.
func TestNetworkDefaultDeleted(t *testing.T) {
	ctx := context.Background()
	m, network := newDefaultNetCompute(t)

	rules, err := network.ListGCPFirewalls(ctx)
	if err != nil {
		t.Fatal(err)
	}

	for i := range rules {
		if err := network.DeleteGCPFirewall(ctx, rules[i].Name); err != nil {
			t.Fatal(err)
		}
	}

	vpcs, err := network.DescribeVPCs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := network.DeleteVPC(ctx, vpcs[0].ID); err != nil {
		t.Fatal(err)
	}

	if _, err := launch(m, &driver.InstanceConfig{}); !cerrors.IsNotFound(err) {
		t.Fatalf("got %v, want NotFound", err)
	}
}

// TestNetworkTagsSurviveUpdate changes one typed field at a time: the others
// stay, and the caller's slices are not shared.
func TestNetworkTagsSurviveUpdate(t *testing.T) {
	ctx := context.Background()
	m, _ := newDefaultNetCompute(t)

	tags := []string{"web"}

	inst, err := launch(m, &driver.InstanceConfig{
		NetworkTags: tags, ServiceAccounts: []string{"a@p1.iam.gserviceaccount.com"}, ServiceAccountScopes: []string{"cloud-platform"},
	})
	if err != nil {
		t.Fatal(err)
	}

	tags[0] = "changed"

	if err := m.UpdateInstanceGCP(ctx, inst.ID, &driver.GCPInstanceUpdate{Set: map[string]string{"env": "dev"}}); err != nil {
		t.Fatal(err)
	}

	got := describeOne(t, ctx, m, inst.ID)
	if !slices.Equal(got.NetworkTags, []string{"web"}) || !slices.Equal(got.ServiceAccounts, []string{"a@p1.iam.gserviceaccount.com"}) ||
		got.NetworkID != inst.NetworkID {
		t.Fatalf("after a label update: tags %v accounts %v network %q", got.NetworkTags, got.ServiceAccounts, got.NetworkID)
	}

	if err := m.StopInstances(ctx, []string{inst.ID}); err != nil {
		t.Fatal(err)
	}

	if err := m.UpdateStoppedInstanceGCP(ctx, inst.ID, "service account", &driver.GCPInstanceUpdate{
		NetworkTags: &[]string{"db"}, ServiceAccount: &driver.GCPServiceAccount{},
	}); err != nil {
		t.Fatal(err)
	}

	got = describeOne(t, ctx, m, inst.ID)
	if !slices.Equal(got.NetworkTags, []string{"db"}) || len(got.ServiceAccounts) != 0 || len(got.ServiceAccountScopes) != 0 {
		t.Fatalf("after the replace: tags %v accounts %v scopes %v", got.NetworkTags, got.ServiceAccounts, got.ServiceAccountScopes)
	}
}
