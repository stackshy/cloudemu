package applicationgateway

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
)

func TestOperationalState(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	gw, _, err := m.CreateOrUpdateAzureApplicationGateway(ctx, "rg", "gw", driver.AzureAppGateway{})
	if err != nil || gw.OperationalState != driver.AppGatewayRunning {
		t.Fatalf("new gateway state = %q, %v", gw.OperationalState, err)
	}

	if _, err := m.SetAzureApplicationGatewayOperationalState(ctx, "rg", "gw", driver.AppGatewayStopped); err != nil {
		t.Fatal(err)
	}

	// A PUT keeps the state, even when the body claims another one.
	gw, _, _ = m.CreateOrUpdateAzureApplicationGateway(ctx, "rg", "gw",
		driver.AzureAppGateway{OperationalState: driver.AppGatewayRunning})
	if gw.OperationalState != driver.AppGatewayStopped {
		t.Fatalf("state after PUT = %q, want Stopped", gw.OperationalState)
	}

	if _, err := m.SetAzureApplicationGatewayOperationalState(ctx, "rg", "gw", "Starting"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad state: %v", err)
	}

	if _, err := m.SetAzureApplicationGatewayOperationalState(ctx, "rg", "nope", driver.AppGatewayRunning); !cerrors.IsNotFound(err) {
		t.Fatalf("missing gateway: %v", err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	got, err := dst.GetAzureApplicationGateway(ctx, "rg", "gw")
	if err != nil || got.OperationalState != driver.AppGatewayStopped {
		t.Fatalf("restored state = %v, %v", got, err)
	}
}
