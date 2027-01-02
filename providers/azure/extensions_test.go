package azure

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// purgedIDs is an extension member that records what it is told to purge.
type purgedIDs struct {
	mu  sync.Mutex
	ids []string
}

func (p *purgedIDs) PurgeTree(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.ids = append(p.ids, id)

	return nil
}

func (*purgedIDs) MoveTree(context.Context, scope.Move) error { return nil }

// TestDeletesReportTheARMID covers the services whose records do not have the
// ARM id of the resource: it comes from the tags of the wire handlers or from
// the scope of the record or its parent.
func TestDeletesReportTheARMID(t *testing.T) {
	const group = "/subscriptions/s1/resourceGroups/rg1/providers/"

	in := scope.Scope{Subscription: "s1", ResourceGroup: "rg1"}
	ctx := scope.WithSubscription(context.Background(), "s1")

	must := func(t *testing.T, err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}

	for name, tc := range map[string]struct {
		run  func(t *testing.T, p *Provider)
		want []string
	}{
		"virtual network and subnet": {func(t *testing.T, p *Provider) {
			v, err := p.VNet.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16", Tags: map[string]string{
				"cloudemu:azureVNetResourceGroup": "rg1", "cloudemu:azureNetName": "v1",
			}})
			must(t, err)

			s, err := p.VNet.CreateSubnet(ctx, netdriver.SubnetConfig{
				VPCID: v.ID, CIDRBlock: "10.0.0.0/24", Tags: map[string]string{"cloudemu:azureSubnet": "a"},
			})
			must(t, err)
			must(t, p.VNet.DeleteSubnet(ctx, s.ID))
			must(t, p.VNet.DeleteVPC(ctx, v.ID))
		}, []string{group + "Microsoft.Network/virtualNetworks/v1/subnets/a", group + "Microsoft.Network/virtualNetworks/v1"}},
		"disk": {func(t *testing.T, p *Provider) {
			d, err := p.VirtualMachines.CreateVolume(ctx, computedriver.VolumeConfig{Size: 4, Tags: map[string]string{
				"cloudemu:azureRG": "rg1", "cloudemu:azureSub": "s1", "cloudemu:azureDiskName": "d1",
			}})
			must(t, err)
			must(t, p.VirtualMachines.DeleteVolume(ctx, d.ID))
		}, []string{group + "Microsoft.Compute/disks/d1"}},
		"SQL database and server": {func(t *testing.T, p *Provider) {
			_, err := p.SQL.CreateCluster(ctx, rdsdriver.ClusterConfig{
				ID:                 "srv",
				Location:           "eastus",
				MasterUsername:     "u",
				MasterUserPassword: "Passw0rd!x",
				Scope:              in,
			})
			must(t, err)

			_, err = p.SQL.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "srv", Name: "db"})
			must(t, err)
			must(t, p.SQL.DeleteDatabase(ctx, "srv", "db"))
			must(t, p.SQL.DeleteCluster(ctx, "srv"))
		}, []string{group + "Microsoft.Sql/servers/srv/databases/db", group + "Microsoft.Sql/servers/srv"}},
		"cache": {func(t *testing.T, p *Provider) {
			_, err := p.Cache.CreateCache(ctx, cachedriver.CacheConfig{Name: "c1", Scope: in})
			must(t, err)
			must(t, p.Cache.DeleteCache(ctx, "c1"))
		}, []string{group + "Microsoft.Cache/redis/c1"}},
		"DNS zone": {func(t *testing.T, p *Provider) {
			z, err := p.DNS.CreateZone(ctx, dnsdriver.ZoneConfig{Name: "z.test", Scope: in})
			must(t, err)
			must(t, p.DNS.DeleteZone(ctx, z.ID))
		}, []string{group + "Microsoft.Network/dnsZones/z.test"}},
		"private dns zone purge": {func(t *testing.T, p *Provider) {
			_, _, err := p.PrivateDNS.CreateOrUpdatePrivateZone(ctx, "rg1", "example.internal", pddriver.PrivateZone{})
			must(t, err)

			_, _, err = p.PrivateDNS.CreateOrUpdateVirtualNetworkLink(ctx, "rg1", "example.internal", "link-1", pddriver.VirtualNetworkLink{})
			must(t, err)

			must(t, p.PrivateDNS.Mock.Purge(ctx, scope.Scope{ResourceGroup: "rg1"}))
		}, []string{group + "Microsoft.Network/privateDnsZones/example.internal"}},
		"private dns zone refused delete": {func(t *testing.T, p *Provider) {
			_, _, err := p.PrivateDNS.CreateOrUpdatePrivateZone(ctx, "rg1", "example.internal", pddriver.PrivateZone{})
			must(t, err)

			_, _, err = p.PrivateDNS.CreateOrUpdateVirtualNetworkLink(ctx, "rg1", "example.internal", "link-1", pddriver.VirtualNetworkLink{})
			must(t, err)

			if err := p.PrivateDNS.DeletePrivateZone(ctx, "rg1", "example.internal"); err == nil {
				t.Error("deleted a zone that still has a virtual network link")
			}
		}, nil},
		"failed delete": {func(t *testing.T, p *Provider) {
			if err := p.Cache.DeleteCache(ctx, "missing"); err == nil {
				t.Error("deleted a missing cache")
			}
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			p, seen := New(), &purgedIDs{}
			registry := containers.NewRegistry(containers.Cascade)
			registry.Register(seen)

			for _, r := range p.reporters() {
				r.ReportTo(registry, p.SubscriptionID)
			}

			tc.run(t, p)

			if !slices.Equal(seen.ids, tc.want) {
				t.Errorf("reported %q, want %q", seen.ids, tc.want)
			}
		})
	}
}
