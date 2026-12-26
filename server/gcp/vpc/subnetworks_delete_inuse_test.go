package vpc_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/option"
)

// zoneInRegion is a zone belonging to testRegion (us-central1); instances live
// in zones while subnets are regional, so an in-region zone puts the instance in
// the subnet under test.
const zoneInRegion = "us-central1-a"

func newSubnetsClient(t *testing.T, ts *httptest.Server) *gcpcompute.SubnetworksClient {
	t.Helper()

	c, err := gcpcompute.NewSubnetworksRESTClient(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewSubnetworksRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func newInstancesClient(t *testing.T, ts *httptest.Server) *gcpcompute.InstancesClient {
	t.Helper()

	c, err := gcpcompute.NewInstancesRESTClient(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewInstancesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func newNetworksClient(t *testing.T, ts *httptest.Server) *gcpcompute.NetworksClient {
	t.Helper()

	c, err := gcpcompute.NewNetworksRESTClient(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("NewNetworksRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func insertNetworkNamed(t *testing.T, ctx context.Context, c *gcpcompute.NetworksClient, name string) {
	t.Helper()

	op, err := c.Insert(ctx, &computepb.InsertNetworkRequest{
		Project: testProject,
		NetworkResource: &computepb.Network{
			Name:                  ptrStr(name),
			AutoCreateSubnetworks: func() *bool { b := false; return &b }(),
		},
	})
	if err != nil {
		t.Fatalf("network Insert %s: %v", name, err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("network Insert wait %s: %v", name, err)
	}
}

func insertInstanceInSubnet(t *testing.T, ctx context.Context, c *gcpcompute.InstancesClient, name, subnetRef string) {
	t.Helper()

	op, err := c.Insert(ctx, &computepb.InsertInstanceRequest{
		Project: testProject, Zone: zoneInRegion,
		InstanceResource: &computepb.Instance{
			Name:        ptrStr(name),
			MachineType: ptrStr("zones/" + zoneInRegion + "/machineTypes/n1-standard-1"),
			NetworkInterfaces: []*computepb.NetworkInterface{
				{Subnetwork: ptrStr(subnetRef)},
			},
		},
	})
	if err != nil {
		t.Fatalf("instance Insert %s: %v", name, err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("instance Insert wait %s: %v", name, err)
	}
}

// TestSDKDeleteSubnetInUseByInstanceRejected proves deleting a subnetwork that
// still has an instance in it is rejected with 400
// resourceInUseByAnotherResource, and that the delete succeeds once the instance
// is gone.
func TestSDKDeleteSubnetInUseByInstanceRejected(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()

	nets := newNetworksClient(t, ts)
	subs := newSubnetsClient(t, ts)
	instances := newInstancesClient(t, ts)

	insertNetworkNamed(t, ctx, nets, "app-vpc")
	insertSubnet2(t, ctx, subs, testRegion, "app-subnet", "app-vpc", "10.5.0.0/16")

	subnetRef := "projects/" + testProject + "/regions/" + testRegion + "/subnetworks/app-subnet"
	insertInstanceInSubnet(t, ctx, instances, "app-vm", subnetRef)

	// Delete while an instance is in the subnet must fail.
	_, err := subs.Delete(ctx, &computepb.DeleteSubnetworkRequest{
		Project: testProject, Region: testRegion, Subnetwork: "app-subnet",
	})
	if err == nil {
		t.Fatal("Delete of in-use subnet succeeded, want 400 resourceInUseByAnotherResource")
	}

	if !strings.Contains(err.Error(), "resourceInUseByAnotherResource") && !strings.Contains(err.Error(), "400") {
		t.Errorf("Delete error = %v, want resourceInUseByAnotherResource/400", err)
	}

	// Subnet survived the rejected delete.
	if _, err := subs.Get(ctx, &computepb.GetSubnetworkRequest{
		Project: testProject, Region: testRegion, Subnetwork: "app-subnet",
	}); err != nil {
		t.Fatalf("Get after rejected delete: %v (subnet should still exist)", err)
	}

	// Remove the instance, then delete must succeed.
	delInst, err := instances.Delete(ctx, &computepb.DeleteInstanceRequest{
		Project: testProject, Zone: zoneInRegion, Instance: "app-vm",
	})
	if err != nil {
		t.Fatalf("instance Delete: %v", err)
	}

	if err := delInst.Wait(ctx); err != nil {
		t.Fatalf("instance Delete wait: %v", err)
	}

	delSub, err := subs.Delete(ctx, &computepb.DeleteSubnetworkRequest{
		Project: testProject, Region: testRegion, Subnetwork: "app-subnet",
	})
	if err != nil {
		t.Fatalf("Delete after instance removed: %v (should succeed)", err)
	}

	if err := delSub.Wait(ctx); err != nil {
		t.Fatalf("Delete after instance removed wait: %v", err)
	}
}

// TestSDKDeleteEmptySubnetSucceeds proves the in-use guard does not block an
// empty subnet (no instances) from being deleted.
func TestSDKDeleteEmptySubnetSucceeds(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()

	nets := newNetworksClient(t, ts)
	subs := newSubnetsClient(t, ts)

	insertNetworkNamed(t, ctx, nets, "empty-vpc")
	insertSubnet2(t, ctx, subs, testRegion, "empty-subnet", "empty-vpc", "10.6.0.0/16")

	op, err := subs.Delete(ctx, &computepb.DeleteSubnetworkRequest{
		Project: testProject, Region: testRegion, Subnetwork: "empty-subnet",
	})
	if err != nil {
		t.Fatalf("Delete of empty subnet: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("Delete wait: %v", err)
	}
}

// TestDeleteSubnetInUseByNATRejected covers every way a Cloud NAT gateway names
// a subnetwork, and that a gateway on another subnetwork, on another region's
// subnetwork of the same name, or on all subnetworks does not block the delete.
func TestDeleteSubnetInUseByNATRejected(t *testing.T) {
	const (
		subnets = "regions/" + testRegion + "/subnetworks"
		routers = "regions/" + testRegion + "/routers"
		ref     = "projects/" + testProject + "/" + subnets + "/s1"
	)

	cases := []struct {
		name, nat string
		blocked   bool
	}{
		{"source subnetwork", `"sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS",` +
			`"subnetworks":[{"name":"` + ref + `","sourceIpRangesToNat":["ALL_IP_RANGES"]}]`, true},
		{"full URL", `"sourceSubnetworkIpRangesToNat":"LIST_OF_SUBNETWORKS",` +
			`"subnetworks":[{"name":"https://www.googleapis.com/compute/v1/` + ref + `"}]`, true},
		{"NAT64 subnetwork", `"sourceSubnetworkIpRangesToNat64":"LIST_OF_IPV6_SUBNETWORKS",` +
			`"nat64Subnetworks":[{"name":"` + ref + `"}]`, true},
		{"Private NAT range", `"type":"PRIVATE","rules":[{"ruleNumber":1,"action":{"sourceNatActiveRanges":["` + ref + `"]}}]`, true},
		{"other subnetwork", `"subnetworks":[{"name":"` + ref + `0"}]`, false},
		{"other region", `"subnetworks":[{"name":"projects/` + testProject + `/regions/us-east1/subnetworks/s1"}]`, false},
		{"other project", `"subnetworks":[{"name":"projects/other/` + subnets + `/s1"}]`, false},
		{"all subnetworks", `"sourceSubnetworkIpRangesToNat":"ALL_SUBNETWORKS_ALL_IP_RANGES"`, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := newGCPNetServer(t)

			for _, s := range []struct{ path, body string }{
				{"global/networks", `{"name":"n1","autoCreateSubnetworks":false}`},
				{subnets, `{"name":"s1","network":"global/networks/n1","ipCidrRange":"10.81.0.0/24"}`},
				{routers, `{"name":"r1","network":"global/networks/n1","nats":[{"name":"nat1",` + c.nat + `}]}`},
			} {
				st, b := rawCall(t, ts, "POST", s.path, s.body)
				wantCode(t, "insert "+s.path, st, 200, b)
			}

			st, b := rawCall(t, ts, "DELETE", subnets+"/s1", "")
			if !c.blocked {
				wantCode(t, "delete", st, 200, b)
				return
			}

			wantCode(t, "delete in use", st, 400, b)

			if raw, _ := json.Marshal(b); !strings.Contains(string(raw), "resourceInUseByAnotherResource") ||
				!strings.Contains(errMessage(b), routers+"/r1'") {
				t.Errorf("error = %s, want resourceInUseByAnotherResource naming the router", raw)
			}

			st, b = rawCall(t, ts, "PATCH", routers+"/r1", `{"nats":[]}`)
			wantCode(t, "remove the NAT", st, 200, b)

			st, b = rawCall(t, ts, "DELETE", subnets+"/s1", "")
			wantCode(t, "delete once released", st, 200, b)
		})
	}
}
