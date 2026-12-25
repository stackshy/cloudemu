package virtualmachines_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestConcurrentTagsSDK sends armcompute BeginUpdate tag PATCHes from 4
// goroutines while 4 others Get the same VM. Before the store handed writers
// a clone, PatchInstance rewrote the stored VM's tags in place while Get
// read them: a -race report, or a crashed server in a plain build.
func TestConcurrentTagsSDK(t *testing.T) {
	const writers, readers, rounds = 4, 4, 15

	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines}))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	client := newSDKClient(t, ts)
	ctx := context.Background()

	createConcurrentVM(t, ctx, client)

	var wg sync.WaitGroup

	for w := range writers + readers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range rounds {
				var err error
				if w < writers {
					err = patchTags(ctx, client, map[string]*string{"writer": to.Ptr(fmt.Sprint(w)), "round": to.Ptr(fmt.Sprint(i))})
				} else {
					_, err = client.Get(ctx, "rg-1", "vm-tags", nil)
				}

				if err != nil {
					t.Error(err)

					return
				}
			}
		}()
	}

	wg.Wait()

	got, err := client.Get(ctx, "rg-1", "vm-tags", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if tagVal(got.Tags, "round") != fmt.Sprint(rounds-1) || tagVal(got.Tags, "writer") == "" {
		t.Errorf("tags after the PATCHes = %v, want one writer's last round", got.Tags)
	}
}

func createConcurrentVM(t *testing.T, ctx context.Context, client *armcompute.VirtualMachinesClient) {
	t.Helper()

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "vm-tags", armcompute.VirtualMachine{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"env": to.Ptr("prod")},
		Properties: &armcompute.VirtualMachineProperties{
			StorageProfile: &armcompute.StorageProfile{ImageReference: &armcompute.ImageReference{
				Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"), SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest"),
			}},
			NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{
				ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/fixture-nic"),
			}}},
			HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3)},
			OSProfile:       &armcompute.OSProfile{ComputerName: to.Ptr("vm-tags"), AdminUsername: to.Ptr("azureuser")},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	if _, err := pollUntilDone(ctx, poller); err != nil {
		t.Fatalf("CreateOrUpdate poll: %v", err)
	}
}

func patchTags(ctx context.Context, client *armcompute.VirtualMachinesClient, tags map[string]*string) error {
	poller, err := client.BeginUpdate(ctx, "rg-1", "vm-tags", armcompute.VirtualMachineUpdate{Tags: tags}, nil)
	if err != nil {
		return fmt.Errorf("BeginUpdate: %w", err)
	}

	if _, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		return fmt.Errorf("BeginUpdate poll: %w", err)
	}

	return nil
}
