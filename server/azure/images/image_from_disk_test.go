package images_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKImageFromDisk exercises creating a managed image directly from a source
// OS disk (no sourceVirtualMachine) and verifies Get round-trips osType/osState/
// diskSizeGB and the source managedDisk reference.
func TestSDKImageFromDisk(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines,
		Disks:           cloudP.VirtualMachines,
		Images:          cloudP.VirtualMachines,
	})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	ctx := context.Background()
	opts := clientOpts(ts)

	// Create the source managed disk.
	diskClient, err := armcompute.NewDisksClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	diskPoller, err := diskClient.BeginCreateOrUpdate(ctx, "rg-1", "os-disk",
		armcompute.Disk{
			Location: to.Ptr("eastus"),
			SKU:      &armcompute.DiskSKU{Name: to.Ptr(armcompute.DiskStorageAccountTypesPremiumLRS)},
			Properties: &armcompute.DiskProperties{
				CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)},
				DiskSizeGB:   to.Ptr[int32](64),
			},
		}, nil)
	if err != nil {
		t.Fatalf("disk create: %v", err)
	}

	if _, err := diskPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("disk poll: %v", err)
	}

	diskID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/os-disk"

	// Create the image from that disk: no sourceVirtualMachine.
	imgClient, err := armcompute.NewImagesClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	imgPoller, err := imgClient.BeginCreateOrUpdate(ctx, "rg-1", "img-from-disk",
		armcompute.Image{
			Location: to.Ptr("eastus"),
			Properties: &armcompute.ImageProperties{
				StorageProfile: &armcompute.ImageStorageProfile{
					OSDisk: &armcompute.ImageOSDisk{
						OSType:      to.Ptr(armcompute.OperatingSystemTypesLinux),
						OSState:     to.Ptr(armcompute.OperatingSystemStateTypesGeneralized),
						ManagedDisk: &armcompute.SubResource{ID: to.Ptr(diskID)},
					},
				},
			},
		}, nil)
	if err != nil {
		t.Fatalf("img BeginCreateOrUpdate: %v", err)
	}

	if _, err := imgPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("img poll: %v", err)
	}

	got, err := imgClient.Get(ctx, "rg-1", "img-from-disk", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	osDisk := got.Properties.StorageProfile.OSDisk
	if osDisk == nil {
		t.Fatal("storageProfile.osDisk missing on disk-sourced image")
	}

	if osDisk.OSType == nil || *osDisk.OSType != armcompute.OperatingSystemTypesLinux {
		t.Errorf("osType=%v want Linux", osDisk.OSType)
	}

	if osDisk.OSState == nil || *osDisk.OSState != armcompute.OperatingSystemStateTypesGeneralized {
		t.Errorf("osState=%v want Generalized", osDisk.OSState)
	}

	if osDisk.DiskSizeGB == nil || *osDisk.DiskSizeGB != 64 {
		t.Errorf("diskSizeGB=%v want 64", osDisk.DiskSizeGB)
	}

	if osDisk.ManagedDisk == nil || osDisk.ManagedDisk.ID == nil || *osDisk.ManagedDisk.ID != diskID {
		t.Errorf("managedDisk.id=%v want %s", osDisk.ManagedDisk, diskID)
	}

	// A disk-sourced image carries no VM capture reference.
	if got.Properties.SourceVirtualMachine != nil {
		t.Errorf("sourceVirtualMachine should be absent, got %v", got.Properties.SourceVirtualMachine)
	}
}

// TestSDKImageFromDiskMissingDisk verifies creating an image from a disk that
// does not exist fails rather than silently producing an empty image.
// TestSDKImageFromDiskRejectsBadOSFields verifies, through the real Azure SDK,
// that an image made from a disk is refused when osDisk.osType or osDisk.osState
// is missing or unknown, as Azure refuses it. A VM capture carries neither field
// and keeps working.
func TestSDKImageFromDiskRejectsBadOSFields(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC))
	cloudP := cloudemu.NewAzure(config.WithClock(fc))
	srv := azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines,
		Disks:           cloudP.VirtualMachines,
		Images:          cloudP.VirtualMachines,
	})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	ctx := context.Background()
	opts := clientOpts(ts)

	diskClient, err := armcompute.NewDisksClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	diskPoller, err := diskClient.BeginCreateOrUpdate(ctx, "rg-1", "os-disk",
		armcompute.Disk{
			Location:   to.Ptr("eastus"),
			Properties: &armcompute.DiskProperties{CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)}, DiskSizeGB: to.Ptr[int32](16)},
		}, nil)
	if err != nil {
		t.Fatalf("disk create: %v", err)
	}

	if _, err := diskPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("disk poll: %v", err)
	}

	diskID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/os-disk"
	imageClient, err := armcompute.NewImagesClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	// Unknown values go through the typed enum so the request carries what a
	// real client sends; missing values are nil fields.
	for name, osDisk := range map[string]*armcompute.ImageOSDisk{
		"unknown osType":  {OSType: to.Ptr(armcompute.OperatingSystemTypes("Bogus")), OSState: to.Ptr(armcompute.OperatingSystemStateTypesGeneralized), ManagedDisk: &armcompute.SubResource{ID: &diskID}},
		"missing osType":  {OSState: to.Ptr(armcompute.OperatingSystemStateTypesGeneralized), ManagedDisk: &armcompute.SubResource{ID: &diskID}},
		"unknown osState": {OSType: to.Ptr(armcompute.OperatingSystemTypesLinux), OSState: to.Ptr(armcompute.OperatingSystemStateTypes("Bogus")), ManagedDisk: &armcompute.SubResource{ID: &diskID}},
		"missing osState": {OSType: to.Ptr(armcompute.OperatingSystemTypesLinux), ManagedDisk: &armcompute.SubResource{ID: &diskID}},
	} {
		_, err := imageClient.BeginCreateOrUpdate(ctx, "rg-1", "bad", armcompute.Image{
			Location:   to.Ptr("eastus"),
			Properties: &armcompute.ImageProperties{StorageProfile: &armcompute.ImageStorageProfile{OSDisk: osDisk}},
		}, nil)

		var re *azcore.ResponseError
		if !errors.As(err, &re) || re.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: err = %v, want a 400 ResponseError", name, err)
			continue
		}

		if re.ErrorCode != "InvalidParameter" {
			t.Errorf("%s: error code = %q, want InvalidParameter", name, re.ErrorCode)
		}
	}
}

func TestSDKImageFromDiskMissingDisk(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines,
		Disks:           cloudP.VirtualMachines,
		Images:          cloudP.VirtualMachines,
	})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ctx := context.Background()
	opts := clientOpts(ts)

	imgClient, err := armcompute.NewImagesClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	missing := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/ghost"

	poller, err := imgClient.BeginCreateOrUpdate(ctx, "rg-1", "img-ghost",
		armcompute.Image{
			Location: to.Ptr("eastus"),
			Properties: &armcompute.ImageProperties{
				StorageProfile: &armcompute.ImageStorageProfile{
					OSDisk: &armcompute.ImageOSDisk{
						OSType:      to.Ptr(armcompute.OperatingSystemTypesLinux),
						OSState:     to.Ptr(armcompute.OperatingSystemStateTypesGeneralized),
						ManagedDisk: &armcompute.SubResource{ID: to.Ptr(missing)},
					},
				},
			},
		}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	}

	if err == nil {
		t.Fatal("expected error creating image from a non-existent disk")
	}
}

// TestSDKImageRejectedReplacementKeepsExisting verifies that a disk-sourced
// PUT which is refused leaves the image it would have replaced in place:
// the refusal must not cost the caller the stored image.
func TestSDKImageRejectedReplacementKeepsExisting(t *testing.T) {
	cloudP := cloudemu.NewAzure(config.WithClock(config.NewFakeClock(time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC))))
	srv := azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines,
		Disks:           cloudP.VirtualMachines,
		Images:          cloudP.VirtualMachines,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	diskID := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/os-disk"
	putRaw(t, ts, diskID, `{"location":"eastus","properties":{"creationData":{"createOption":"Empty"},"diskSizeGB":16}}`)

	imagePath := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/images/keep"
	// The stored image carries a tag of its own, so the comparison below covers
	// more than the OS fields.
	putRaw(t, ts, imagePath, `{"location":"eastus","tags":{"team":"images"},"properties":{"storageProfile":{"osDisk":{"osType":"Linux","osState":"Generalized","managedDisk":{"id":"`+diskID+`"}}}}}`)

	// Snapshot the stored image as it is before the refused request.
	resp, before := getRaw(t, ts, imagePath)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET image before the refused replacement = %d %s, want 200", resp.StatusCode, before)
	}

	// A replacement that omits osType is refused. The image named keep must survive it.
	_, refusal := putRawExpect(t, ts, http.StatusBadRequest, imagePath,
		`{"location":"eastus","properties":{"storageProfile":{"osDisk":{"osState":"Generalized","managedDisk":{"id":"`+diskID+`"}}}}}`)
	if !strings.Contains(refusal, "osDisk.osType") {
		t.Errorf("refusal body = %s, want it to name osDisk.osType", refusal)
	}

	// The stored image must come back exactly as it was: same OS fields, tags and
	// every other property, not merely a 200.
	resp, after := getRaw(t, ts, imagePath)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("after a refused replacement, GET image = %d %s, want 200: the stored image was lost", resp.StatusCode, after)
	}

	if after != before {
		t.Errorf("the refused replacement changed the stored image.\nbefore: %s\nafter:  %s", before, after)
	}
}
