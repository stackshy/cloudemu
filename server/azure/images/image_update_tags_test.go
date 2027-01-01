package images_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// newImagesClient stands up a server with a source VM and a tagged image, then
// returns the images client for exercising the PATCH tag update.
func newImagesClient(t *testing.T, ctx context.Context) *armcompute.ImagesClient {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines,
		Images:          cloudP.VirtualMachines,
	})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	opts := clientOpts(ts)

	vmClient, err := armcompute.NewVirtualMachinesClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	vmPoller, err := vmClient.BeginCreateOrUpdate(ctx, "rg-1", "tag-src-vm",
		armcompute.VirtualMachine{
			Location: to.Ptr("eastus"),
			Properties: &armcompute.VirtualMachineProperties{StorageProfile: &armcompute.StorageProfile{ImageReference: &armcompute.ImageReference{Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"), SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest")}},
				NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/fixture-nic")}}},

				HardwareProfile: &armcompute.HardwareProfile{
					VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3),
				},
				OSProfile: &armcompute.OSProfile{ComputerName: to.Ptr("src"), AdminUsername: to.Ptr("u")},
			},
		}, nil)
	if err != nil {
		t.Fatalf("vm create: %v", err)
	}

	if _, err := vmPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("vm poll: %v", err)
	}

	imgClient, err := armcompute.NewImagesClient("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	imgPoller, err := imgClient.BeginCreateOrUpdate(ctx, "rg-1", "img-tags",
		armcompute.Image{
			Location: to.Ptr("eastus"),
			Tags:     map[string]*string{"env": to.Ptr("dev"), "owner": to.Ptr("alice")},
			Properties: &armcompute.ImageProperties{
				SourceVirtualMachine: &armcompute.SubResource{
					ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/tag-src-vm"),
				},
			},
		}, nil)
	if err != nil {
		t.Fatalf("img create: %v", err)
	}

	if _, err := imgPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("img poll: %v", err)
	}

	return imgClient
}

// TestSDKImageUpdateTagsReplaces verifies the PATCH tag update replaces the user
// tag set wholesale (a pre-existing tag absent from the body is dropped),
// preserves the untouched osDisk / provisioning state, and returns the full image.
func TestSDKImageUpdateTagsReplaces(t *testing.T) {
	ctx := context.Background()
	imgClient := newImagesClient(t, ctx)

	// The image was created with tags {env: dev, owner: alice}. This PATCH omits
	// owner, so replace semantics must drop it.
	poller, err := imgClient.BeginUpdate(ctx, "rg-1", "img-tags",
		armcompute.ImageUpdate{Tags: map[string]*string{"team": to.Ptr("data"), "env": to.Ptr("prod")}}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate: %v", err)
	}

	updated, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	if err != nil {
		t.Fatalf("update poll: %v", err)
	}

	if updated.Name == nil || *updated.Name != "img-tags" {
		t.Errorf("name=%v want img-tags", updated.Name)
	}

	// Untouched osDisk / provisioning state survive the tag PATCH.
	if updated.Properties == nil || updated.Properties.ProvisioningState == nil ||
		*updated.Properties.ProvisioningState != "Succeeded" {
		t.Errorf("provisioningState not preserved: %+v", updated.Properties)
	}

	// Only the body's tags remain: env overridden, team added, owner dropped.
	wantTags := map[string]string{"env": "prod", "team": "data"}
	assertTags(t, updated.Tags, wantTags)

	if _, ok := updated.Tags["owner"]; ok {
		t.Error("owner tag survived a replace PATCH that omitted it")
	}

	// A fresh GET reports the same replaced tag set.
	got, err := imgClient.Get(ctx, "rg-1", "img-tags", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	assertTags(t, got.Tags, wantTags)
}

// TestSDKImageUpdateTagsIgnoresReserved verifies a PATCH cannot rewrite the
// cloudemu-internal bookkeeping tags: a body carrying reserved cloudemu: keys
// leaves the image's name/id/ARM path unchanged while still applying real tags.
func TestSDKImageUpdateTagsIgnoresReserved(t *testing.T) {
	ctx := context.Background()
	imgClient := newImagesClient(t, ctx)

	poller, err := imgClient.BeginUpdate(ctx, "rg-1", "img-tags",
		armcompute.ImageUpdate{Tags: map[string]*string{
			"cloudemu:azureImageName": to.Ptr("renamed"),
			"cloudemu:sourceVM":       to.Ptr("evil"),
			"keep":                    to.Ptr("yes"),
		}}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate: %v", err)
	}

	updated, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	if err != nil {
		t.Fatalf("update poll: %v", err)
	}

	// The reserved-tag rename attempt must not take effect.
	if updated.Name == nil || *updated.Name != "img-tags" {
		t.Errorf("name=%v want img-tags (a reserved tag must not rename the image)", updated.Name)
	}

	// Reserved keys are never surfaced as user tags; the real tag is applied.
	if _, ok := updated.Tags["cloudemu:azureImageName"]; ok {
		t.Error("reserved cloudemu tag leaked into the image's user tags")
	}

	if updated.Tags["keep"] == nil || *updated.Tags["keep"] != "yes" {
		t.Errorf("keep tag = %v, want yes", updated.Tags["keep"])
	}

	// Replace semantics: the pre-existing user tags (env, owner) are gone.
	if _, ok := updated.Tags["owner"]; ok {
		t.Error("pre-existing owner tag survived a replace PATCH")
	}

	// GET on the original name still resolves...
	got, err := imgClient.Get(ctx, "rg-1", "img-tags", nil)
	if err != nil {
		t.Fatalf("Get original name: %v", err)
	}

	if got.Name == nil || *got.Name != "img-tags" {
		t.Errorf("got.Name=%v want img-tags", got.Name)
	}

	// ...and the attempted rename never became addressable.
	if _, err := imgClient.Get(ctx, "rg-1", "renamed", nil); err == nil {
		t.Error("image was renamed by a reserved-tag PATCH")
	}
}

// TestSDKImageUpdateTagsOmittedPreserves verifies a PATCH without a tags field
// leaves existing user tags intact on both the PATCH response and subsequent GET.
func TestSDKImageUpdateTagsOmittedPreserves(t *testing.T) {
	ctx := context.Background()
	imgClient := newImagesClient(t, ctx)

	poller, err := imgClient.BeginUpdate(ctx, "rg-1", "img-tags",
		armcompute.ImageUpdate{
			Properties: &armcompute.ImageProperties{
				HyperVGeneration: to.Ptr(armcompute.HyperVGenerationTypesV1),
			},
		}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate: %v", err)
	}

	updated, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	if err != nil {
		t.Fatalf("update poll: %v", err)
	}

	wantTags := map[string]string{"env": "dev", "owner": "alice"}
	assertTags(t, updated.Tags, wantTags)

	got, err := imgClient.Get(ctx, "rg-1", "img-tags", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	assertTags(t, got.Tags, wantTags)
}

// TestSDKImageUpdateTagsEmptyClears verifies a PATCH with an explicit empty tags
// map ({}) clears all user tags while keeping the image addressable.
func TestSDKImageUpdateTagsEmptyClears(t *testing.T) {
	ctx := context.Background()
	imgClient := newImagesClient(t, ctx)

	poller, err := imgClient.BeginUpdate(ctx, "rg-1", "img-tags",
		armcompute.ImageUpdate{Tags: map[string]*string{}}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate: %v", err)
	}

	updated, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	if err != nil {
		t.Fatalf("update poll: %v", err)
	}

	assertTags(t, updated.Tags, map[string]string{})

	got, err := imgClient.Get(ctx, "rg-1", "img-tags", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	assertTags(t, got.Tags, map[string]string{})
}

// TestSDKImageUpdateTagsMissing verifies a PATCH on a missing image is a 404.
func TestSDKImageUpdateTagsMissing(t *testing.T) {
	ctx := context.Background()
	imgClient := newImagesClient(t, ctx)

	_, err := imgClient.BeginUpdate(ctx, "rg-1", "no-such-image",
		armcompute.ImageUpdate{Tags: map[string]*string{"x": to.Ptr("y")}}, nil)
	if err == nil {
		t.Fatal("expected error updating a missing image, got nil")
	}
}

func assertTags(t *testing.T, got map[string]*string, want map[string]string) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("tag count=%d want %d (%v)", len(got), len(want), got)
	}

	for k, v := range want {
		if got[k] == nil || *got[k] != v {
			t.Errorf("tag %q=%v want %q", k, got[k], v)
		}
	}
}
