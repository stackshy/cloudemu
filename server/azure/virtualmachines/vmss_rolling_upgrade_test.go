package virtualmachines_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKVMSSRollingUpgradeLatestNotFound is the regression test for #1999:
// the azurerm provider reads rollingUpgrades/latest while destroying a scale
// set. No rolling upgrade ever runs in the emulator, so — like real Azure —
// the read must answer 404 NotFound, not 501 Not Implemented, or the destroy
// fails. A scale set that does not exist at all is likewise a 404.
func TestSDKVMSSRollingUpgradeLatestNotFound(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ssClient, err := armcompute.NewVirtualMachineScaleSetsClient("sub-1", sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	ruClient, err := armcompute.NewVirtualMachineScaleSetRollingUpgradesClient("sub-1", sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	putResourceGroup(ctx, t, ts, "sub-1", "rg-1")
	createVMSS(ctx, t, ssClient, "rg-1", "ru-vmss")

	if _, err := ruClient.GetLatest(ctx, "rg-1", "ru-vmss", nil); !isNotFound(err) {
		t.Fatalf("GetLatest on existing scale set: err=%v, want 404 NotFound", err)
	}

	if _, err := ruClient.GetLatest(ctx, "rg-1", "no-such-vmss", nil); !isNotFound(err) {
		t.Fatalf("GetLatest on missing scale set: err=%v, want 404 NotFound", err)
	}
}
