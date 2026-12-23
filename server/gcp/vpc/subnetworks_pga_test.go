package vpc_test

import (
	"context"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
)

// TestSDKSubnetworkSetPrivateIpGoogleAccess covers subnetworks.setPrivateIpGoogleAccess,
// the verb Terraform and gcloud use to flip private_ip_google_access (was 405).
func TestSDKSubnetworkSetPrivateIpGoogleAccess(t *testing.T) {
	ts := newGCPNetServer(t)
	ctx := context.Background()

	_, subClient := newNetAndSubnetClients(t, ctx, ts, "vpc-pga")

	insertSubnet2(t, ctx, subClient, testRegion, "sub-pga", "vpc-pga", "10.0.0.0/24")

	set := func(sub string, enabled bool) error {
		op, err := subClient.SetPrivateIpGoogleAccess(ctx, &computepb.SetPrivateIpGoogleAccessSubnetworkRequest{
			Project: testProject, Region: testRegion, Subnetwork: sub,
			SubnetworksSetPrivateIpGoogleAccessRequestResource: &computepb.SubnetworksSetPrivateIpGoogleAccessRequest{
				PrivateIpGoogleAccess: ptrBool(enabled),
			},
		})
		if err != nil {
			return err
		}

		return op.Wait(ctx)
	}

	get := func() *computepb.Subnetwork {
		got, err := subClient.Get(ctx, &computepb.GetSubnetworkRequest{
			Project: testProject, Region: testRegion, Subnetwork: "sub-pga",
		})
		if err != nil {
			t.Fatalf("Get: %v", err)
		}

		return got
	}

	if get().GetPrivateIpGoogleAccess() {
		t.Fatal("privateIpGoogleAccess true before any set")
	}

	before := get().GetFingerprint()

	if err := set("sub-pga", true); err != nil {
		t.Fatalf("set true: %v", err)
	}

	got := get()
	if !got.GetPrivateIpGoogleAccess() {
		t.Error("privateIpGoogleAccess=false after enabling")
	}

	if got.GetIpCidrRange() != "10.0.0.0/24" || got.GetFingerprint() == before {
		t.Errorf("cidr=%s, want it unchanged and a new fingerprint (%s -> %s)", got.GetIpCidrRange(), before, got.GetFingerprint())
	}

	if err := set("sub-pga", false); err != nil {
		t.Fatalf("set false: %v", err)
	}

	if get().GetPrivateIpGoogleAccess() {
		t.Error("privateIpGoogleAccess=true after disabling")
	}

	if err := set("missing", true); err == nil {
		t.Error("set on unknown subnetwork succeeded, want NotFound")
	}
}
