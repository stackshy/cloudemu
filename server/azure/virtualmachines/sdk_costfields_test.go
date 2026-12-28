package virtualmachines_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// armOptions builds arm.ClientOptions pointed at the TLS test server. fakeCred
// is declared in sdk_roundtrip_test.go (same test package).
func armOptions(t *testing.T, ts *httptest.Server) *arm.ClientOptions {
	t.Helper()

	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
				},
			},
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}
}

// TestSDKVMCostFields asserts priority/licenseType/osType survive a real
// armcompute VirtualMachinesClient create -> get round-trip.
func TestSDKVMCostFields(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "fixture-nic")
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	client, err := armcompute.NewVirtualMachinesClient("sub-1", sdkconfig.AzureCredential(), armOptions(t, ts))
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "cost-vm", armcompute.VirtualMachine{
		Location: to.Ptr("eastus"),
		Zones:    []*string{to.Ptr("1")},
		Properties: &armcompute.VirtualMachineProperties{OSProfile: &armcompute.OSProfile{ComputerName: to.Ptr("vm"), AdminUsername: to.Ptr("azureuser")},
			NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/fixture-nic")}}},

			HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3)},
			Priority:        to.Ptr(armcompute.VirtualMachinePriorityTypesSpot),
			LicenseType:     to.Ptr("Windows_Server"),
			StorageProfile: &armcompute.StorageProfile{ImageReference: &armcompute.ImageReference{Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"), SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest")},
				OSDisk: &armcompute.OSDisk{
					OSType:       to.Ptr(armcompute.OperatingSystemTypesWindows),
					CreateOption: to.Ptr(armcompute.DiskCreateOptionTypesFromImage),
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("create poll: %v", err)
	}

	got, err := client.Get(ctx, "rg-1", "cost-vm", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Properties == nil || got.Properties.Priority == nil ||
		*got.Properties.Priority != armcompute.VirtualMachinePriorityTypesSpot {
		t.Errorf("priority=%v want Spot", got.Properties.Priority)
	}

	if got.Properties.LicenseType == nil || *got.Properties.LicenseType != "Windows_Server" {
		t.Errorf("licenseType=%v want Windows_Server", got.Properties.LicenseType)
	}

	if got.Properties.StorageProfile == nil || got.Properties.StorageProfile.OSDisk == nil ||
		got.Properties.StorageProfile.OSDisk.OSType == nil ||
		*got.Properties.StorageProfile.OSDisk.OSType != armcompute.OperatingSystemTypesWindows {
		t.Errorf("osType did not round-trip: %+v", got.Properties.StorageProfile)
	}

	if len(got.Zones) != 1 || got.Zones[0] == nil || *got.Zones[0] != "1" {
		t.Errorf("zones=%v want [1]", got.Zones)
	}
}

// TestSDKVMSSCostFields asserts sku.capacity + virtualMachineProfile.priority
// survive a real armcompute VirtualMachineScaleSetsClient create -> get.
func TestSDKVMSSCostFields(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "fixture-nic")
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	client, err := armcompute.NewVirtualMachineScaleSetsClient("sub-1", sdkconfig.AzureCredential(), armOptions(t, ts))
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "cost-vmss", armcompute.VirtualMachineScaleSet{
		Location: to.Ptr("eastus"),
		SKU: &armcompute.SKU{
			Name:     to.Ptr("Standard_D2s_v3"),
			Tier:     to.Ptr("Standard"),
			Capacity: to.Ptr[int64](3),
		},
		Properties: &armcompute.VirtualMachineScaleSetProperties{
			VirtualMachineProfile: &armcompute.VirtualMachineScaleSetVMProfile{
				Priority:    to.Ptr(armcompute.VirtualMachinePriorityTypesSpot),
				LicenseType: to.Ptr("Windows_Server"),
				StorageProfile: &armcompute.VirtualMachineScaleSetStorageProfile{
					OSDisk: &armcompute.VirtualMachineScaleSetOSDisk{
						OSType: to.Ptr(armcompute.OperatingSystemTypesWindows),
					},
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("VMSS BeginCreateOrUpdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("VMSS create poll: %v", err)
	}

	got, err := client.Get(ctx, "rg-1", "cost-vmss", nil)
	if err != nil {
		t.Fatalf("VMSS Get: %v", err)
	}

	if got.SKU == nil || got.SKU.Capacity == nil || *got.SKU.Capacity != 3 {
		t.Errorf("sku.capacity=%v want 3", got.SKU)
	}

	vp := got.Properties.VirtualMachineProfile
	if vp == nil || vp.Priority == nil || *vp.Priority != armcompute.VirtualMachinePriorityTypesSpot {
		t.Errorf("virtualMachineProfile.priority=%v want Spot", vp)
	}
}

// TestSDKVMSSScaleToZero asserts an explicit sku.capacity:0 (scale-in-to-zero,
// a standard armcompute request real autoscale/CLI tooling issues) is honored
// rather than silently coerced to the create-time default of 1. See
// https://learn.microsoft.com/en-us/azure/virtual-machine-scale-sets/virtual-machine-scale-sets-scale-in-to-zero
// and armcompute.SKU.Capacity, which is *int64 precisely so "capacity":0 can
// be sent distinctly from omitting the field.
func TestSDKVMSSScaleToZero(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "fixture-nic")
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	client, err := armcompute.NewVirtualMachineScaleSetsClient("sub-1", sdkconfig.AzureCredential(), armOptions(t, ts))
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "zero-vmss", armcompute.VirtualMachineScaleSet{
		Location: to.Ptr("eastus"),
		SKU: &armcompute.SKU{
			Name:     to.Ptr("Standard_D2s_v3"),
			Tier:     to.Ptr("Standard"),
			Capacity: to.Ptr[int64](0),
		},
	}, nil)
	if err != nil {
		t.Fatalf("VMSS BeginCreateOrUpdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("VMSS create poll: %v", err)
	}

	got, err := client.Get(ctx, "rg-1", "zero-vmss", nil)
	if err != nil {
		t.Fatalf("VMSS Get: %v", err)
	}

	if got.SKU == nil || got.SKU.Capacity == nil || *got.SKU.Capacity != 0 {
		t.Errorf("sku.capacity=%v want 0 (explicit scale-in-to-zero must be honored, not coerced to 1)", got.SKU)
	}
}

// TestSDKVMSSCapacityDefaultsWhenOmitted asserts that omitting sku.capacity
// entirely (as opposed to sending an explicit 0) still defaults to 1, so the
// scale-to-zero fix does not regress the default-instance-count behavior.
func TestSDKVMSSCapacityDefaultsWhenOmitted(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "fixture-nic")
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	client, err := armcompute.NewVirtualMachineScaleSetsClient("sub-1", sdkconfig.AzureCredential(), armOptions(t, ts))
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "default-vmss", armcompute.VirtualMachineScaleSet{
		Location: to.Ptr("eastus"),
		SKU: &armcompute.SKU{
			Name: to.Ptr("Standard_D2s_v3"),
			Tier: to.Ptr("Standard"),
			// Capacity intentionally left nil (omitted from the wire request).
		},
	}, nil)
	if err != nil {
		t.Fatalf("VMSS BeginCreateOrUpdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("VMSS create poll: %v", err)
	}

	got, err := client.Get(ctx, "rg-1", "default-vmss", nil)
	if err != nil {
		t.Fatalf("VMSS Get: %v", err)
	}

	if got.SKU == nil || got.SKU.Capacity == nil || *got.SKU.Capacity != 1 {
		t.Errorf("sku.capacity=%v want 1 (default when omitted)", got.SKU)
	}
}
