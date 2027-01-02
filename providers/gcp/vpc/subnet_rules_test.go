package vpc

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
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
		"mask from /4 to /29": {cidr: "10.9.0.0/30"},
		"Invalid CIDR range":  {cidr: "10.9.0.1/24"},
		"resource.purpose":    {"10.9.0.0/24", map[string]string{driver.GCPSubnetPurposeTag: "WEB"}},
		"resource.stackType":  {"10.9.0.0/24", map[string]string{driver.GCPSubnetStackTag: "IPV5"}},
		"proxy-only":          {"10.9.0.0/24", map[string]string{driver.GCPSubnetRoleTag: "BACKUP"}},
		"secondaryIpRanges[0]": {"10.9.0.0/24", map[string]string{
			driver.GCPSubnetSecondaryTag: `[{"rangeName":"a","ipCidrRange":"10.10.0.0/30"}]`,
		}},
		"conflicts with existing subnetwork": {cidr: "10.0.0.0/28"},
	} {
		wantRefusal(t, create(c.cidr, c.tags), want)
	}

	withLogs := func(cidr, raw string) (*driver.SubnetInfo, error) {
		return m.CreateSubnet(context.Background(), driver.SubnetConfig{
			VPCID: net, CIDRBlock: cidr, AvailabilityZone: "us-east1", GCPLogConfig: json.RawMessage(raw),
		})
	}

	_, err := withLogs("10.9.0.0/24", `{"enable":true,"metadata":"SOME"}`)
	wantRefusal(t, err, "resource.logConfig.metadata")

	_, err = withLogs("10.9.0.0/24", `{"enable":false,"flowSampling":0.25}`)
	wantRefusal(t, err, "resource.logConfig.flowSampling")

	sub, err := withLogs("10.9.0.0/24", `{"enable":true}`)
	requireNoError(t, err)

	if got := string(sub.GCPLogConfig); got != defaultLogs {
		t.Errorf("stored logConfig = %s, want %s", got, defaultLogs)
	}
}

const defaultLogs = `{"enable":true,"aggregationInterval":"INTERVAL_5_SEC","flowSampling":0.5,"metadata":"EXCLUDE_ALL_METADATA"}`

// TestFlowLogInputs: the caller's enableFlowLogs is not written to, and settings
// sent while logging is off are refused while stored ones stay.
func TestFlowLogInputs(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	namedNetwork(t, m, "net")

	on := true
	cfg, err := m.NewSubnetworkGCP(ctx, &driver.GCPNewSubnetwork{
		Name: "s", Region: "us-central1", Network: "net", IPCIDRRange: "10.1.0.0/24",
		EnableFlowLogs: &on, LogConfig: json.RawMessage(`{"enable":false}`),
	})
	requireNoError(t, err)

	if !on {
		t.Error("the caller's EnableFlowLogs was changed")
	}

	cfg.GCPLogConfig = json.RawMessage(`{"enable":true}`)
	sub, err := m.CreateSubnet(ctx, *cfg)
	requireNoError(t, err)

	patch := func(raw string) error {
		return m.PatchGCPSubnet(ctx, sub.ID, driver.GCPSubnetPatch{
			Request: &driver.GCPSubnetPatchRequest{LogConfig: json.RawMessage(raw)},
		})
	}

	requireNoError(t, patch(`{"enable":false}`))
	wantRefusal(t, patch(`{"filterExpr":"true"}`), "resource.logConfig.filterExpr")

	subs, err := m.DescribeSubnets(ctx, []string{sub.ID})
	requireNoError(t, err)

	if got := string(subs[0].GCPLogConfig); !strings.Contains(got, `"enable":false`) || !strings.Contains(got, "INTERVAL_5_SEC") {
		t.Errorf("logConfig after disable = %s, want the stored settings kept", got)
	}

	requireNoError(t, patch(" \nnull\t"))

	subs, err = m.DescribeSubnets(ctx, []string{sub.ID})
	requireNoError(t, err)

	if got := string(subs[0].GCPLogConfig); got != "" {
		t.Errorf("logConfig after a null patch = %s, want it cleared", got)
	}

	for key, value := range subs[0].Tags {
		if strings.Contains(value, "INTERVAL_5_SEC") {
			t.Errorf("flow log settings are in tag %s", key)
		}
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

	if got := string(sub.GCPLogConfig); got != defaultLogs || sub.VPCID != net {
		t.Errorf("logConfig = %s, want %s", got, defaultLogs)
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
