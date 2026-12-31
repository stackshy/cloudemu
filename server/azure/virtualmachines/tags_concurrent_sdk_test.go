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
	seedNICs(t, cloudP.VNet, "fixture-nic")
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

// TestPowerNextToTagPatchSDK sends armcompute BeginPowerOff and BeginStart
// each next to a BeginUpdate tag PATCH, then reads the instance view. The
// PATCH stores a clone of the VM; a power action that wrote the stored VM
// outside the store lock was lost whenever the clone was taken first, so the
// VM read stopped after a successful start and the next start was refused.
func TestPowerNextToTagPatchSDK(t *testing.T) {
	const rounds = 200

	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "fixture-nic")
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines}))
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	client := newSDKClient(t, ts)
	ctx := context.Background()

	createConcurrentVM(t, ctx, client)

	steps := []struct {
		name string
		do   func() error
		want string
	}{
		{"power off", func() error { return powerAction(ctx, client.BeginPowerOff) }, "stopped"},
		{"start", func() error { return powerAction(ctx, client.BeginStart) }, "running"},
	}

	for i := range rounds {
		for _, s := range steps {
			v := fmt.Sprint(i)

			var actErr, patchErr error

			var wg sync.WaitGroup

			wg.Add(2)

			go func() { defer wg.Done(); actErr = s.do() }()
			go func() { defer wg.Done(); patchErr = patchTags(ctx, client, map[string]*string{"round": to.Ptr(v)}) }()

			wg.Wait()

			if actErr != nil || patchErr != nil {
				t.Fatalf("round %d: %s: %v, tag PATCH: %v", i, s.name, actErr, patchErr)
			}

			if got := powerStateFromInstanceView(t, ts, "vm-tags"); got != s.want {
				t.Fatalf("round %d: power state after a concurrent %s and tag PATCH = %q, want %q", i, s.name, got, s.want)
			}

			got, err := client.Get(ctx, "rg-1", "vm-tags", nil)
			if err != nil || tagVal(got.Tags, "round") != v {
				t.Fatalf("round %d: Get: %v, tags %v, want round=%s", i, err, got.Tags, v)
			}

			if err := s.do(); err != nil {
				t.Fatalf("round %d: a second %s: %v", i, s.name, err)
			}
		}
	}
}

// powerAction runs one armcompute power poller (Begin*) on vm-tags to the end.
func powerAction[O any, R any](
	ctx context.Context, begin func(context.Context, string, string, *O) (*runtime.Poller[R], error),
) error {
	poller, err := begin(ctx, "rg-1", "vm-tags", nil)
	if err != nil {
		return err
	}

	_, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})

	return err
}
