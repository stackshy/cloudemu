package images_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKImageFromSnapshot creates a managed image whose OS disk is a snapshot
// (storageProfile.osDisk.snapshot.id), reads it back, and checks a missing
// snapshot is rejected.
func TestSDKImageFromSnapshot(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines, Disks: cloudP.VirtualMachines,
		Snapshots: cloudP.VirtualMachines, Images: cloudP.VirtualMachines,
	}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	ctx := context.Background()
	opts := clientOpts(ts)
	poll := &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}
	base := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/"

	dc, _ := armcompute.NewDisksClient("sub-1", sdkconfig.AzureCredential(), opts)

	dp, err := dc.BeginCreateOrUpdate(ctx, "rg-1", "os", armcompute.Disk{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.DiskProperties{
			CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)}, DiskSizeGB: to.Ptr[int32](40),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = dp.PollUntilDone(ctx, poll); err != nil {
		t.Fatal(err)
	}

	sc, _ := armcompute.NewSnapshotsClient("sub-1", sdkconfig.AzureCredential(), opts)

	sp, err := sc.BeginCreateOrUpdate(ctx, "rg-1", "snap", armcompute.Snapshot{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.SnapshotProperties{CreationData: &armcompute.CreationData{
			CreateOption: to.Ptr(armcompute.DiskCreateOptionCopy), SourceResourceID: to.Ptr(base + "disks/os"),
		}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = sp.PollUntilDone(ctx, poll); err != nil {
		t.Fatal(err)
	}

	ic, _ := armcompute.NewImagesClient("sub-1", sdkconfig.AzureCredential(), opts)

	mk := func(name, snap string) error {
		p, err := ic.BeginCreateOrUpdate(ctx, "rg-1", name, armcompute.Image{
			Location: to.Ptr("eastus"),
			Properties: &armcompute.ImageProperties{StorageProfile: &armcompute.ImageStorageProfile{OSDisk: &armcompute.ImageOSDisk{
				OSType: to.Ptr(armcompute.OperatingSystemTypesLinux), OSState: to.Ptr(armcompute.OperatingSystemStateTypesGeneralized),
				Snapshot: &armcompute.SubResource{ID: to.Ptr(snap)},
			}}},
		}, nil)
		if err != nil {
			return err
		}

		_, err = p.PollUntilDone(ctx, poll)

		return err
	}

	if err = mk("img", base+"snapshots/snap"); err != nil {
		t.Fatalf("image from snapshot: %v", err)
	}

	got, err := ic.Get(ctx, "rg-1", "img", nil)
	if err != nil {
		t.Fatal(err)
	}

	od := got.Properties.StorageProfile.OSDisk
	if od.Snapshot == nil || *od.Snapshot.ID != base+"snapshots/snap" || od.ManagedDisk != nil || *od.DiskSizeGB != 40 {
		t.Errorf("osDisk = snapshot:%v managedDisk:%v size:%v", od.Snapshot, od.ManagedDisk, od.DiskSizeGB)
	}

	if len(got.Tags) != 0 {
		t.Errorf("internal tags leaked: %v", got.Tags)
	}

	var re *azcore.ResponseError
	if err = mk("img2", base+"snapshots/nope"); !errors.As(err, &re) || re.StatusCode != 404 {
		t.Errorf("missing snapshot: want 404, got %v", err)
	}
}
