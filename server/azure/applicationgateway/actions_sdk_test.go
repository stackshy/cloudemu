package applicationgateway_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
)

// Stop and start move properties.operationalState, backend health lists each
// pool per HTTP settings, and a PUT keeps the operational state.
func TestSDKStopStartAndBackendHealth(t *testing.T) {
	client := newClient(t)
	ctx := context.Background()

	created := createGateway(t, client, fullGateway(2))
	if s := created.Properties.OperationalState; s == nil || *s != armnetwork.ApplicationGatewayOperationalStateRunning {
		t.Fatalf("new gateway operationalState = %v, want Running", s)
	}

	stop, err := client.BeginStop(ctx, testRG, gwName, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := stop.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	got, err := client.Get(ctx, testRG, gwName, nil)
	if err != nil || *got.Properties.OperationalState != armnetwork.ApplicationGatewayOperationalStateStopped {
		t.Fatalf("after stop = %v, %v", got.Properties.OperationalState, err)
	}

	health, err := client.BeginBackendHealth(ctx, testRG, gwName, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := health.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(res.BackendAddressPools) == 0 || res.BackendAddressPools[0].BackendAddressPool.ID == nil ||
		len(res.BackendAddressPools[0].BackendHTTPSettingsCollection) == 0 {
		t.Fatalf("backend health = %+v", res.ApplicationGatewayBackendHealth)
	}

	// A PUT does not restart a stopped gateway.
	again := createGateway(t, client, fullGateway(2))
	if *again.Properties.OperationalState != armnetwork.ApplicationGatewayOperationalStateStopped {
		t.Fatalf("PUT changed operationalState to %s", *again.Properties.OperationalState)
	}

	start, err := client.BeginStart(ctx, testRG, gwName, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := start.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	got, err = client.Get(ctx, testRG, gwName, nil)
	if err != nil || *got.Properties.OperationalState != armnetwork.ApplicationGatewayOperationalStateRunning {
		t.Fatalf("after start = %v, %v", got.Properties.OperationalState, err)
	}

	if _, err := client.BeginStop(ctx, testRG, "missing", nil); err == nil {
		t.Fatal("stop of a missing gateway succeeded")
	}
}
