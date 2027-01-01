package azure_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestVirtualMachinePutObservesChaos: a PUT of a virtual machine reaches the
// backend as compute RunInstances and CreateVolume, so fault rules on those
// operations reach an ARM SDK client.
func TestVirtualMachinePutObservesChaos(t *testing.T) {
	const (
		sub   = "00000000-0000-0000-0000-000000000001"
		group = "rg-chaos"
		nic   = "/subscriptions/" + sub + "/resourceGroups/" + group + "/providers/Microsoft.Network/networkInterfaces/nic"
	)

	engine := chaos.New(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(engine.Stop)

	cloud := cloudemu.NewAzure(config.WithAccountID(sub), config.WithInterceptors(engine))
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloud.VirtualMachines, ResourceGroups: cloud.ResourceGroups,
	}))
	t.Cleanup(ts.Close)

	groups, err := armresources.NewResourceGroupsClient(sub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := groups.CreateOrUpdate(t.Context(), group, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	vms, err := armcompute.NewVirtualMachinesClient(sub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	put := func(ctx context.Context, name string) error {
		_, err := vms.BeginCreateOrUpdate(ctx, group, name, armcompute.VirtualMachine{
			Location: to.Ptr("eastus"),
			Properties: &armcompute.VirtualMachineProperties{
				HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardB1S)},
				OSProfile:       &armcompute.OSProfile{ComputerName: to.Ptr("vm"), AdminUsername: to.Ptr("azureuser")},
				StorageProfile: &armcompute.StorageProfile{
					ImageReference: &armcompute.ImageReference{
						Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"),
						SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest"),
					},
					OSDisk: &armcompute.OSDisk{CreateOption: to.Ptr(armcompute.DiskCreateOptionTypesFromImage)},
				},
				NetworkProfile: &armcompute.NetworkProfile{
					NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: to.Ptr(nic)}},
				},
			},
		}, nil)

		return err
	}

	for i, operation := range []string{"RunInstances", "CreateVolume"} {
		rule := engine.Apply(chaos.ProbabilisticFailure("compute", operation, errors.New("boom"), 1, time.Hour))
		if err := put(t.Context(), "vm-"+operation); err == nil {
			t.Errorf("%d: the PUT succeeded under a certain fault on %s", i, operation)
		}

		rule.Stop()

		if err := put(t.Context(), "vm-"+operation+"-ok"); err != nil {
			t.Errorf("the PUT without a fault on %s: %v", operation, err)
		}
	}
}
