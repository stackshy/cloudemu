package loadbalancer_test

import (
	"context"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
)

// TestSDKGCPForwardingRuleMirroringCollector checks isMirroringCollector
// round-trips, so a packet mirroring collector does not drift in Terraform.
func TestSDKGCPForwardingRuleMirroringCollector(t *testing.T) {
	ctx := context.Background()
	ts, frc, bsc := w9Clients(t)

	insertHealthCheck(ctx, t, ts, "hc")

	if err := insertRegionBS(ctx, bsc, "bs", "INTERNAL", hcRef("hc")); err != nil {
		t.Fatalf("regional BS: %v", err)
	}

	if err := insertRegionalFR(ctx, frc, &computepb.ForwardingRule{
		Name:                 ptrStr("collector"),
		LoadBalancingScheme:  ptrStr("INTERNAL"),
		BackendService:       ptrStr("projects/" + testProject + "/regions/" + w9Region + "/backendServices/bs"),
		AllPorts:             ptrBool(true),
		IsMirroringCollector: ptrBool(true),
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if got := getRegionalFR(ctx, t, frc, "collector"); !got.GetIsMirroringCollector() {
		t.Errorf("isMirroringCollector = %v, want true", got.IsMirroringCollector)
	}

	if err := insertRegionalFR(ctx, frc, &computepb.ForwardingRule{Name: ptrStr("plain"), PortRange: ptrStr("80")}); err != nil {
		t.Fatalf("Insert plain: %v", err)
	}

	if plain := getRegionalFR(ctx, t, frc, "plain"); plain.IsMirroringCollector != nil {
		t.Errorf("plain rule isMirroringCollector = %v, want absent", *plain.IsMirroringCollector)
	}
}
