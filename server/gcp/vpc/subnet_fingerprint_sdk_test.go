package vpc_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/iterator"
	"google.golang.org/protobuf/proto"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func TestSDKSubnetFingerprintChangesAndGuards(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()
	nets := newNetClient(t, ts.URL, ts.Client())
	subs := newSubClient(t, ts.URL, ts.Client())

	insertNet(t, ctx, nets, "n1")

	op, err := subs.Insert(ctx, &computepb.InsertSubnetworkRequest{Project: testProject, Region: testRegion,
		SubnetworkResource: &computepb.Subnetwork{
			Name: ptrStr("s1"), Network: ptrStr("global/networks/n1"), IpCidrRange: ptrStr("10.1.0.0/24"),
		}})
	if err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}

	get := func() *computepb.Subnetwork {
		s, gerr := subs.Get(ctx, &computepb.GetSubnetworkRequest{Project: testProject, Region: testRegion, Subnetwork: "s1"})
		if gerr != nil {
			t.Fatalf("Get: %v", gerr)
		}

		return s
	}

	fp0 := get().GetFingerprint()

	patch := func(fp, desc string) error {
		op, perr := subs.Patch(ctx, &computepb.PatchSubnetworkRequest{
			Project: testProject, Region: testRegion, Subnetwork: "s1",
			SubnetworkResource: &computepb.Subnetwork{Description: ptrStr(desc), Fingerprint: ptrStr(fp)},
		})
		if perr != nil {
			return perr
		}

		return op.Wait(ctx)
	}

	if err := patch(fp0, "first"); err != nil {
		t.Fatalf("patch with current fingerprint: %v", err)
	}

	fp1 := get().GetFingerprint()
	if fp1 == fp0 {
		t.Fatal("fingerprint unchanged by PATCH")
	}

	// The stale fingerprint now loses with 412 conditionNotMet.
	err = patch(fp0, "stale")
	if err == nil || !strings.Contains(err.Error(), "412") {
		t.Fatalf("stale patch err = %v, want 412", err)
	}

	if get().GetDescription() != "first" {
		t.Error("a rejected stale patch changed the subnet")
	}

	// setPrivateIpGoogleAccess and expandIpCidrRange also move the fingerprint.
	pgaOp, err := subs.SetPrivateIpGoogleAccess(ctx, &computepb.SetPrivateIpGoogleAccessSubnetworkRequest{
		Project: testProject, Region: testRegion, Subnetwork: "s1",
		SubnetworksSetPrivateIpGoogleAccessRequestResource: &computepb.SubnetworksSetPrivateIpGoogleAccessRequest{
			PrivateIpGoogleAccess: ptrBool(true),
		},
	})
	if err != nil {
		t.Fatalf("SetPrivateIpGoogleAccess: %v", err)
	}

	if err := pgaOp.Wait(ctx); err != nil {
		t.Fatalf("pga wait: %v", err)
	}

	fp2 := get().GetFingerprint()
	if fp2 == fp1 {
		t.Error("fingerprint unchanged by setPrivateIpGoogleAccess")
	}

	if err := patch(fp1, "after pga"); err == nil {
		t.Error("a fingerprint read before setPrivateIpGoogleAccess still passes")
	}

	expOp, err := subs.ExpandIpCidrRange(ctx, &computepb.ExpandIpCidrRangeSubnetworkRequest{
		Project: testProject, Region: testRegion, Subnetwork: "s1",
		SubnetworksExpandIpCidrRangeRequestResource: &computepb.SubnetworksExpandIpCidrRangeRequest{IpCidrRange: ptrStr("10.1.0.0/23")},
	})
	if err != nil {
		t.Fatalf("ExpandIpCidrRange: %v", err)
	}

	if err := expOp.Wait(ctx); err != nil {
		t.Fatalf("expand wait: %v", err)
	}

	if get().GetFingerprint() == fp2 {
		t.Error("fingerprint unchanged by expandIpCidrRange")
	}
}

func TestSDKSubnetPatchRequiresFingerprint(t *testing.T) {
	ts := newGCPNetServer(t)

	st, body := rawCall(t, ts, "POST", "global/networks", `{"name":"n-fp","autoCreateSubnetworks":false}`)
	wantCode(t, "insert network", st, 200, body)

	st, body = rawCall(t, ts, "POST", "regions/"+testRegion+"/subnetworks",
		`{"name":"s-fp","network":"global/networks/n-fp","ipCidrRange":"10.248.0.0/24","description":"orig"}`)
	wantCode(t, "insert subnet", st, 200, body)

	st, body = rawCall(t, ts, "PATCH", "regions/"+testRegion+"/subnetworks/s-fp",
		`{"description":"changed-without-fp"}`)
	wantCode(t, "patch missing fingerprint", st, 412, body)

	st, body = rawCall(t, ts, "PATCH", "regions/"+testRegion+"/subnetworks/s-fp",
		`{"fingerprint":"","description":"changed-empty-fp"}`)
	wantCode(t, "patch empty fingerprint", st, 412, body)

	_, got := rawCall(t, ts, "GET", "regions/"+testRegion+"/subnetworks/s-fp", "")
	if desc, _ := got["description"].(string); desc != "orig" {
		t.Fatalf("description after rejected patch = %q, want orig", desc)
	}

	fp, _ := got["fingerprint"].(string)
	st, body = rawCall(t, ts, "PATCH", "regions/"+testRegion+"/subnetworks/s-fp",
		`{"fingerprint":"`+fp+`","description":"changed-with-fp"}`)
	wantCode(t, "patch valid fingerprint", st, 200, body)

	_, got = rawCall(t, ts, "GET", "regions/"+testRegion+"/subnetworks/s-fp", "")
	if desc, _ := got["description"].(string); desc != "changed-with-fp" {
		t.Fatalf("description after valid patch = %q, want changed-with-fp", desc)
	}
}

func TestSDKProxyOnlySubnetRoleAndListUsable(t *testing.T) {
	ts := newGCPNetServer(t)
	deleteDefaultNetwork(t, ts)
	ctx := context.Background()
	nets := newNetClient(t, ts.URL, ts.Client())
	subs := newSubClient(t, ts.URL, ts.Client())

	insertNet(t, ctx, nets, "n1")

	for _, s := range []*computepb.Subnetwork{
		{Name: ptrStr("proxy"), Network: ptrStr("global/networks/n1"), IpCidrRange: ptrStr("10.9.0.0/23"),
			Purpose: ptrStr("REGIONAL_MANAGED_PROXY"), Role: ptrStr("ACTIVE")},
		{Name: ptrStr("plain"), Network: ptrStr("global/networks/n1"), IpCidrRange: ptrStr("10.1.0.0/24"),
			SecondaryIpRanges: []*computepb.SubnetworkSecondaryRange{{RangeName: ptrStr("pods"), IpCidrRange: ptrStr("10.50.0.0/16")}}},
	} {
		op, err := subs.Insert(ctx, &computepb.InsertSubnetworkRequest{Project: testProject, Region: testRegion, SubnetworkResource: s})
		if err != nil {
			t.Fatalf("Insert %s: %v", s.GetName(), err)
		}

		if err := op.Wait(ctx); err != nil {
			t.Fatalf("wait %s: %v", s.GetName(), err)
		}
	}

	proxy, err := subs.Get(ctx, &computepb.GetSubnetworkRequest{Project: testProject, Region: testRegion, Subnetwork: "proxy"})
	if err != nil || proxy.GetRole() != "ACTIVE" {
		t.Fatalf("proxy-only role = %q (err %v), want ACTIVE", proxy.GetRole(), err)
	}

	// A proxy-only subnet defaults to ACTIVE when no role is sent; a plain one has none.
	op, err := subs.Insert(ctx, &computepb.InsertSubnetworkRequest{Project: testProject, Region: testRegion,
		SubnetworkResource: &computepb.Subnetwork{Name: ptrStr("proxy2"), Network: ptrStr("global/networks/n1"),
			IpCidrRange: ptrStr("10.10.0.0/23"), Purpose: ptrStr("REGIONAL_MANAGED_PROXY")}})
	if err != nil {
		t.Fatalf("Insert proxy2: %v", err)
	}

	_ = op.Wait(ctx)

	if p2, _ := subs.Get(ctx, &computepb.GetSubnetworkRequest{Project: testProject, Region: testRegion, Subnetwork: "proxy2"}); p2.GetRole() != "ACTIVE" {
		t.Errorf("default proxy-only role = %q", p2.GetRole())
	}

	plain, _ := subs.Get(ctx, &computepb.GetSubnetworkRequest{Project: testProject, Region: testRegion, Subnetwork: "plain"})
	if plain.GetRole() != "" {
		t.Errorf("plain subnet role = %q, want empty", plain.GetRole())
	}

	if _, err := subs.Insert(ctx, &computepb.InsertSubnetworkRequest{Project: testProject, Region: testRegion,
		SubnetworkResource: &computepb.Subnetwork{Name: ptrStr("bad-role"), Network: ptrStr("global/networks/n1"),
			IpCidrRange: ptrStr("10.11.0.0/24"), Role: ptrStr("MIDDLE")}}); err == nil {
		t.Error("an unknown role was accepted")
	}

	var usable []*computepb.UsableSubnetwork

	it := subs.ListUsable(ctx, &computepb.ListUsableSubnetworksRequest{Project: testProject})
	for {
		u, err := it.Next()
		if err == iterator.Done {
			break
		}

		if err != nil {
			t.Fatalf("ListUsable: %v", err)
		}

		usable = append(usable, u)
	}

	if len(usable) != 3 {
		t.Fatalf("usable = %d entries, want 3", len(usable))
	}

	for _, u := range usable {
		if !strings.HasSuffix(u.GetNetwork(), "/global/networks/n1") || !strings.Contains(u.GetSubnetwork(), "/regions/"+testRegion+"/subnetworks/") {
			t.Errorf("usable entry = %v", u)
		}
	}

	// The regional path is not a real method.
	if st, _ := rawCall(t, ts, "GET", "regions/"+testRegion+"/subnetworks/listUsable", ""); st != 404 {
		t.Errorf("regional listUsable status = %d, want 404", st)
	}
}

// TestSDKListUsablePagesSameNameSubnets (GCP-119): the subnetworks of an auto
// mode network share one name across regions, and paging must return each once.
func TestSDKListUsablePagesSameNameSubnets(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := t.Context()

	st, body := rawCall(t, ts, "POST", "global/networks", `{"name":"auto","autoCreateSubnetworks":true}`)
	wantCode(t, "insert auto network", st, 200, body)

	_, all := rawCall(t, ts, "GET", "aggregated/subnetworks/listUsable", "")
	items, _ := all["items"].([]any)

	const pageSize = 5
	if len(items) <= pageSize {
		t.Fatalf("auto network has %d usable subnetworks, want more than a page", len(items))
	}

	it := newSubClient(t, ts.URL, ts.Client()).ListUsable(ctx, &computepb.ListUsableSubnetworksRequest{
		Project: testProject, MaxResults: proto.Uint32(pageSize),
	})
	seen := map[string]int{}

	for {
		u, err := it.Next()
		if err == iterator.Done {
			break
		}

		if err != nil {
			t.Fatalf("ListUsable: %v", err)
		}

		seen[u.GetSubnetwork()]++
	}

	for _, raw := range items {
		if link, _ := raw.(map[string]any)["subnetwork"].(string); seen[link] != 1 {
			t.Errorf("paging returned %s %d times, want once", link, seen[link])
		}
	}

	if len(seen) != len(items) {
		t.Errorf("paging returned %d subnetworks, want %d", len(seen), len(items))
	}
}

// TestListUsableOrderByCreation: "creationTimestamp desc" lists the newest
// subnetwork first, though an entry has no creation time.
func TestListUsableOrderByCreation(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithClock(clock))

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Networking: cloudP.VPC, Compute: cloudP.GCE, Operations: cloudP.Operations}))
	t.Cleanup(ts.Close)

	st, b := rawCall(t, ts, "POST", "global/networks", `{"name":"n1","autoCreateSubnetworks":false}`)
	wantCode(t, "seed network", st, 200, b)

	// Created in an order that neither name order nor its reverse gives.
	for i, name := range []string{"b", "c", "a"} {
		clock.Advance(time.Hour)

		st, b = rawCall(t, ts, "POST", "regions/"+testRegion+"/subnetworks",
			fmt.Sprintf(`{"name":%q,"network":"global/networks/n1","ipCidrRange":"10.%d.0.0/24"}`, name, i+1))
		wantCode(t, "seed "+name, st, 200, b)
	}

	_, b = rawCall(t, ts, "GET", "aggregated/subnetworks/listUsable?orderBy=creationTimestamp+desc", "")

	var got []string

	items, _ := b["items"].([]any)
	for _, it := range items {
		entry, _ := it.(map[string]any)
		if _, ok := entry["creationTimestamp"]; ok {
			t.Errorf("entry has a creationTimestamp: %v", entry)
		}

		link, _ := entry["subnetwork"].(string)
		got = append(got, path.Base(link))
	}

	// The older subnetworks of the default network follow.
	if want := "[a c b]"; len(got) < 3 || fmt.Sprint(got[:3]) != want {
		t.Errorf("order = %v, want %s", got, want)
	}
}
