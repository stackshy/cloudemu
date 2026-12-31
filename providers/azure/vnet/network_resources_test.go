package vnet

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestNetworkResourceRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	put := func(typ, rg, name, loc string, props map[string]any) (driver.AzureNetworkResource, bool, error) {
		return m.PutAzureNetworkResource(ctx, driver.AzureNetworkResource{
			Type: typ, ResourceGroup: rg, Name: name, Location: loc, Properties: props,
		})
	}

	w, created, err := put(driver.AzureTypeNetworkWatchers, "rg", "nw", "eastus", nil)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "nw", w.Name)

	_, created, err = put(driver.AzureTypeNetworkWatchers, "RG", "NW", "eastus", nil)
	require.NoError(t, err, "re-PUT of the same watcher is an update")
	assert.False(t, created)

	_, _, err = put(driver.AzureTypeNetworkWatchers, "other", "nw2", "EastUS", nil)
	assert.Equal(t, cerrors.ResourceExhausted, cerrors.GetCode(err), "second watcher in a region")

	_, _, err = put(driver.AzureTypeIPGroups, "rg", "g", "eastus", map[string]any{"ipAddresses": []any{"10.0.0.0/8", "1.1.1.1-1.1.1.5", "::1"}})
	require.NoError(t, err)

	_, _, err = put(driver.AzureTypeIPGroups, "rg", "bad", "eastus", map[string]any{"ipAddresses": []any{"1.1.1.1-x"}})
	assert.True(t, cerrors.IsInvalidArgument(err))

	wan, _, err := put(driver.AzureTypeVirtualWans, "rg", "wan", "eastus", map[string]any{"allowBranchToBranchTraffic": false})
	require.NoError(t, err)
	assert.Equal(t, "Standard", wan.Properties["type"])
	assert.Equal(t, false, wan.Properties["allowBranchToBranchTraffic"], "explicit value kept")

	_, _, err = put(driver.AzureTypeVirtualWans, "rg", "wan2", "eastus", map[string]any{"type": "Premium"})
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, _, err = put("bogus", "rg", "x", "eastus", nil)
	assert.True(t, cerrors.IsInvalidArgument(err))

	d1, _, err := put(driver.AzureTypeDdosProtectionPlans, "rg", "d", "eastus", nil)
	require.NoError(t, err)
	d2, _, err := put(driver.AzureTypeDdosProtectionPlans, "rg", "d", "eastus", nil)
	require.NoError(t, err)
	assert.NotEmpty(t, d1.ResourceGUID)
	assert.Equal(t, d1.ResourceGUID, d2.ResourceGUID)

	assert.Len(t, m.ListAzureNetworkResources(ctx, driver.AzureTypeIPGroups, ""), 1)
	assert.Empty(t, m.ListAzureNetworkResources(ctx, driver.AzureTypeIPGroups, "other"))

	require.NoError(t, m.DeleteAzureNetworkResource(ctx, driver.AzureTypeIPGroups, "rg", "g"))
	assert.True(t, cerrors.IsNotFound(m.DeleteAzureNetworkResource(ctx, driver.AzureTypeIPGroups, "rg", "g")))

	_, err = m.GetAzureNetworkResource(ctx, driver.AzureTypeIPGroups, "rg", "g")
	assert.True(t, cerrors.IsNotFound(err))
}

func TestPrivateDNSZoneGroups(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	group := driver.AzurePrivateDNSZoneGroup{Name: "default", Configs: []driver.AzurePrivateDNSZoneConfig{{Name: "a", PrivateDNSZoneID: "z"}}}

	_, _, err := m.PutAzurePrivateDNSZoneGroup(ctx, "rg", "pe", group)
	assert.True(t, cerrors.IsNotFound(err), "missing endpoint")

	m.PutAzurePrivateEndpoint(ctx, driver.AzurePrivateEndpoint{Name: "pe", ResourceGroup: "rg"})

	_, created, err := m.PutAzurePrivateDNSZoneGroup(ctx, "rg", "pe", group)
	require.NoError(t, err)
	assert.True(t, created)

	_, created, err = m.PutAzurePrivateDNSZoneGroup(ctx, "rg", "pe", group)
	require.NoError(t, err)
	assert.False(t, created)

	// An endpoint PUT keeps its groups.
	m.PutAzurePrivateEndpoint(ctx, driver.AzurePrivateEndpoint{Name: "pe", ResourceGroup: "rg", Location: "westus"})

	got, err := m.ListAzurePrivateDNSZoneGroups(ctx, "rg", "pe")
	require.NoError(t, err)
	assert.Len(t, got, 1)

	_, _, err = m.PutAzurePrivateDNSZoneGroup(ctx, "rg", "pe", driver.AzurePrivateDNSZoneGroup{
		Name: "dup", Configs: []driver.AzurePrivateDNSZoneConfig{{Name: "a", PrivateDNSZoneID: "z"}, {Name: "A", PrivateDNSZoneID: "y"}},
	})
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, _, err = m.PutAzurePrivateDNSZoneGroup(ctx, "rg", "pe", driver.AzurePrivateDNSZoneGroup{
		Name: "nozone", Configs: []driver.AzurePrivateDNSZoneConfig{{Name: "a"}},
	})
	assert.True(t, cerrors.IsInvalidArgument(err))

	require.NoError(t, m.DeleteAzurePrivateDNSZoneGroup(ctx, "rg", "pe", "DEFAULT"))
	assert.True(t, cerrors.IsNotFound(m.DeleteAzurePrivateDNSZoneGroup(ctx, "rg", "pe", "default")))
}

func TestNetworkResourcesSurviveSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	_, _, err := src.PutAzureNetworkResource(ctx, driver.AzureNetworkResource{
		Type: driver.AzureTypeIPGroups, ResourceGroup: "rg", Name: "g", Location: "eastus",
		Tags: map[string]string{"k": "v"}, Properties: map[string]any{"ipAddresses": []any{"10.0.0.0/8"}},
	})
	require.NoError(t, err)

	src.PutAzurePrivateEndpoint(ctx, driver.AzurePrivateEndpoint{Name: "pe", ResourceGroup: "rg"})
	_, _, err = src.PutAzurePrivateDNSZoneGroup(ctx, "rg", "pe", driver.AzurePrivateDNSZoneGroup{
		Name: "default", Configs: []driver.AzurePrivateDNSZoneConfig{{Name: "a", PrivateDNSZoneID: "z"}},
	})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	again, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	require.NoError(t, err)
	assert.JSONEq(t, string(data.State), string(again.State))

	g, err := dst.GetAzureNetworkResource(ctx, driver.AzureTypeIPGroups, "rg", "g")
	require.NoError(t, err)
	assert.Equal(t, []any{"10.0.0.0/8"}, g.Properties["ipAddresses"])

	_, err = dst.GetAzurePrivateDNSZoneGroup(ctx, "rg", "pe", "default")
	require.NoError(t, err)
}

func TestNICInUseError(t *testing.T) {
	ctx := context.Background()
	m := newNICMock(t)

	_, err := m.CreateOrUpdateNetworkInterface(ctx, "rg", "nic", dynamicConfig("subnet-1"))
	require.NoError(t, err)
	require.NoError(t, m.AttachNetworkInterface(ctx, "rg", "nic", "vm-1"))

	err = m.AttachNetworkInterface(ctx, "rg", "nic", "vm-2")
	assert.Equal(t, driver.AzureReasonNICInUse, cerrors.ReasonOf(err))

	inUse, ok := cerrors.DetailOf[driver.AzureNICHolder](err)
	require.True(t, ok)
	assert.Equal(t, "vm-1", inUse.VMID)
	assert.True(t, cerrors.IsFailedPrecondition(err), "still a FailedPrecondition")

	err = m.DeleteNetworkInterface(ctx, "rg", "nic")
	assert.Equal(t, driver.AzureReasonNICInUse, cerrors.ReasonOf(err))
}

func TestRouteTableRoutesEnforcedByProvider(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	good := driver.AzureRoute{Name: "good", AddressPrefix: "0.0.0.0/0", NextHopType: "Internet"}
	stored := driver.AzureRouteTableMetadata{Location: "eastus", Routes: []driver.AzureRoute{good}}
	require.NoError(t, m.PutAzureRouteTableMetadata(ctx, "rt", stored))

	for name, bad := range map[string]driver.AzureRoute{
		"appliance without IP": {Name: "bad", AddressPrefix: "10.1.0.0/16", NextHopType: "VirtualAppliance"},
		"unknown next hop":     {Name: "bad", AddressPrefix: "10.1.0.0/16", NextHopType: "Teleport"},
	} {
		err := m.PutAzureRouteTableMetadata(ctx, "rt", driver.AzureRouteTableMetadata{Routes: []driver.AzureRoute{good, bad}})
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)

		got, ok := m.GetAzureRouteTableMetadata(ctx, "rt")
		assert.True(t, ok, name)
		assert.Equal(t, stored, got, "%s: the stored table must stay as it was", name)
	}
}

func TestNSGRulesEnforcedByProvider(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "nsg", VPCID: vpc.ID})
	require.NoError(t, err)

	rule := func(name string, prio int) driver.AzureNSGRule {
		return driver.AzureNSGRule{Name: name, Priority: prio, Direction: "Inbound", Access: "Allow", Protocol: "Tcp"}
	}

	err = m.PutAzureNSGMetadata(ctx, sg.ID, driver.AzureNSGMetadata{SecurityRules: []driver.AzureNSGRule{rule("a", 100), rule("b", 100)}})
	assert.Equal(t, driver.AzureReasonSecurityRuleConflict, cerrors.ReasonOf(err))

	require.NoError(t, m.PutAzureNSGMetadata(ctx, sg.ID, driver.AzureNSGMetadata{SecurityRules: []driver.AzureNSGRule{rule("a", 100)}}))

	_, err = m.UpsertAzureNSGRule(ctx, sg.ID, rule("b", 100))
	assert.Equal(t, driver.AzureReasonSecurityRuleConflict, cerrors.ReasonOf(err))

	_, err = m.UpsertAzureNSGRule(ctx, sg.ID, rule("c", 5000))
	assert.Equal(t, driver.AzureReasonSecurityRuleInvalidPriority, cerrors.ReasonOf(err))
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, err = m.UpsertAzureNSGRule(ctx, sg.ID, rule("DenyAllInBound", 200))
	assert.True(t, cerrors.IsInvalidArgument(err))

	got, err := m.UpsertAzureNSGRule(ctx, sg.ID, rule("a", 300))
	require.NoError(t, err, "re-PUT of a rule may change its own priority")
	assert.Len(t, got.SecurityRules, 1)
}

func TestPeeringOverlapEnforcedByProvider(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vpc, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)

	same, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.128.0/17"})
	require.NoError(t, err)

	other, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.1.0.0/16"})
	require.NoError(t, err)

	_, err = m.UpsertAzureVNetPeering(ctx, vpc.ID, driver.AzureVNetPeering{Name: "p", RemoteVirtualNetworkID: same.ID})

	assert.Equal(t, driver.AzureReasonVnetAddressSpacesOverlap, cerrors.ReasonOf(err))

	overlap, ok := cerrors.DetailOf[driver.AzureOverlappingPrefixes](err)
	require.True(t, ok)
	assert.Equal(t, []string{"10.0.0.0/16"}, overlap.Prefixes)

	p, err := m.UpsertAzureVNetPeering(ctx, vpc.ID, driver.AzureVNetPeering{Name: "p", RemoteVirtualNetworkID: other.ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"10.1.0.0/16"}, p.RemoteAddressSpace)
}

// A zone group put racing an endpoint delete never writes the endpoint back.
func TestPrivateEndpointDeleteRacesZoneGroupPut(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	group := driver.AzurePrivateDNSZoneGroup{Name: "g", Configs: []driver.AzurePrivateDNSZoneConfig{{Name: "a", PrivateDNSZoneID: "z"}}}

	for range 200 {
		m.PutAzurePrivateEndpoint(ctx, driver.AzurePrivateEndpoint{Name: "pe", ResourceGroup: "rg"})

		var wg sync.WaitGroup

		wg.Add(2)

		go func() {
			defer wg.Done()

			_, _, _ = m.PutAzurePrivateDNSZoneGroup(ctx, "rg", "pe", group)
		}()

		go func() {
			defer wg.Done()

			m.DeleteAzurePrivateEndpoint(ctx, "rg", "pe")
		}()

		wg.Wait()

		_, found := m.GetAzurePrivateEndpoint(ctx, "rg", "pe")
		require.False(t, found, "a deleted endpoint came back")
	}
}
