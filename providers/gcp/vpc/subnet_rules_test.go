package vpc

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestCreateSubnetRules: CreateSubnet itself refuses what compute refuses, so a
// Go caller gets the same answer as the server.
func TestCreateSubnetRules(t *testing.T) {
	m := newTestMock()
	net := namedNetwork(t, m, "net", "10.0.0.0/24")

	create := func(cidr string, tags map[string]string) error {
		_, err := m.CreateSubnet(context.Background(), driver.SubnetConfig{
			VPCID: net, CIDRBlock: cidr, AvailabilityZone: "us-east1", Tags: tags,
		})

		return err
	}

	for want, c := range map[string]struct {
		cidr string
		tags map[string]string
	}{
		"mask from /4 to /29":         {cidr: "10.9.0.0/30"},
		"Invalid CIDR range":          {cidr: "10.9.0.1/24"},
		"resource.purpose":            {"10.9.0.0/24", map[string]string{driver.GCPSubnetPurposeTag: "WEB"}},
		"resource.stackType":          {"10.9.0.0/24", map[string]string{driver.GCPSubnetStackTag: "IPV5"}},
		"proxy-only":                  {"10.9.0.0/24", map[string]string{driver.GCPSubnetRoleTag: "BACKUP"}},
		"resource.logConfig.metadata": {"10.9.0.0/24", map[string]string{driver.GCPSubnetLogConfigTag: `{"metadata":"SOME"}`}},
		"secondaryIpRanges[0]": {"10.9.0.0/24", map[string]string{
			driver.GCPSubnetSecondaryTag: `[{"rangeName":"a","ipCidrRange":"10.10.0.0/30"}]`,
		}},
		"conflicts with existing subnetwork": {cidr: "10.0.0.0/28"},
	} {
		wantRefusal(t, create(c.cidr, c.tags), want)
	}
}

// TestPatchGCPSubnetRules: the patch checks the fingerprint, the new range and
// the flow log settings itself.
func TestPatchGCPSubnetRules(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	net := namedNetwork(t, m, "net", "10.0.0.0/24")

	sub, err := m.FindSubnetworkGCP(ctx, "net-s0", "")
	requireNoError(t, err)

	patch := func(p driver.GCPSubnetPatch) error { return m.PatchGCPSubnet(ctx, sub.ID, p) }
	stale := 7
	logs := func(raw string) driver.GCPSubnetPatch {
		return driver.GCPSubnetPatch{Request: &driver.GCPSubnetPatchRequest{LogConfig: json.RawMessage(raw)}}
	}

	wantRefusal(t, patch(driver.GCPSubnetPatch{Request: &driver.GCPSubnetPatchRequest{RequireGeneration: true}}), "Fingerprint is required.")
	wantRefusal(t, patch(driver.GCPSubnetPatch{IfGeneration: &stale}), "Precondition Failed")
	wantRefusal(t, patch(driver.GCPSubnetPatch{CIDRBlock: "0.0.0.0/2"}), "mask from /4 to /29")
	wantRefusal(t, patch(logs(`{"flowSampling":2}`)), "flowSampling")

	requireNoError(t, patch(logs(`{"enable":true}`)))

	sub, err = m.FindSubnetworkGCP(ctx, "net-s0", "")
	requireNoError(t, err)

	const defaults = `{"enable":true,"aggregationInterval":"INTERVAL_5_SEC","flowSampling":0.5,"metadata":"EXCLUDE_ALL_METADATA"}`
	if got := sub.Tags[driver.GCPSubnetLogConfigTag]; got != defaults || sub.VPCID != net {
		t.Errorf("logConfig = %s, want %s", got, defaults)
	}
}

// TestDeleteSubnetUsedByNAT: a subnetwork that a Cloud NAT gateway names stays.
func TestDeleteSubnetUsedByNAT(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	namedNetwork(t, m, "net", "10.0.0.0/24")

	sub, err := m.FindSubnetworkGCP(ctx, "net-s0", "")
	requireNoError(t, err)

	key := driver.GCPNetKey{Collection: driver.GCPColRouters, Project: m.project(ctx), Scope: "us-central1", Name: "r"}
	requireNoError(t, m.PutGCPNetResource(ctx, key, json.RawMessage(
		`{"network":"global/networks/net","nats":[{"subnetworks":[{"name":"regions/us-central1/subnetworks/net-s0"}]}]}`)))

	wantRefusal(t, m.DeleteSubnet(ctx, sub.ID), "is already being used by 'projects/test-project/regions/us-central1/routers/r'")
	requireNoError(t, m.DeleteGCPNetResource(ctx, key))
	requireNoError(t, m.DeleteSubnet(ctx, sub.ID))
}

// TestSubnetOverlapWithPeer: CreateSubnet and expansion refuse a range of a
// peered network, also while the peering is being added.
func TestSubnetOverlapWithPeer(t *testing.T) {
	ctx := context.Background()

	for i := range 20 {
		m := newTestMock()
		n1 := namedNetwork(t, m, "n1")
		namedNetwork(t, m, "n2", "10.1.0.0/24")
		requireNoError(t, m.AddGCPPeering(ctx, "test-project", "n2", peeringTo("back", "n1")))

		var (
			wg                 sync.WaitGroup
			peerErr, subnetErr error
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			peerErr = m.AddGCPPeering(ctx, "test-project", "n1", peeringTo("p", "n2"))
		}()
		go func() {
			defer wg.Done()

			_, subnetErr = m.CreateSubnet(ctx, driver.SubnetConfig{
				VPCID: n1, CIDRBlock: "10.1.0.0/24", AvailabilityZone: "us-east1",
				Tags: map[string]string{subnetNameTag: "s" + strconv.Itoa(i)},
			})
		}()
		wg.Wait()

		if (peerErr == nil) == (subnetErr == nil) {
			t.Fatalf("peering err = %v, subnet err = %v, want exactly one refused", peerErr, subnetErr)
		}
	}
}
