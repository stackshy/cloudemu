package snapshots_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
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

func patchOpts(ts *httptest.Server) *arm.ClientOptions {
	return &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
			},
		},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}
}

func TestSDKSnapshotPatchAndAccess(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines, Disks: cloudP.VirtualMachines, Snapshots: cloudP.VirtualMachines,
	}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	ctx := context.Background()
	poll := &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}

	dc, err := armcompute.NewDisksClient("sub-1", sdkconfig.AzureCredential(), patchOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	dp, err := dc.BeginCreateOrUpdate(ctx, "rg-1", "src", armcompute.Disk{
		Location: to.Ptr("eastus"), SKU: &armcompute.DiskSKU{Name: to.Ptr(armcompute.DiskStorageAccountTypesPremiumLRS)},
		Properties: &armcompute.DiskProperties{
			CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)}, DiskSizeGB: to.Ptr[int32](16),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = dp.PollUntilDone(ctx, poll); err != nil {
		t.Fatal(err)
	}

	client := newSnapshotsClient(t, ts)

	sp, err := client.BeginCreateOrUpdate(ctx, "rg-1", "snap", armcompute.Snapshot{
		Location: to.Ptr("eastus"), Tags: map[string]*string{"a": to.Ptr("1"), "b": to.Ptr("2")},
		Properties: &armcompute.SnapshotProperties{CreationData: &armcompute.CreationData{
			CreateOption:     to.Ptr(armcompute.DiskCreateOptionCopy),
			SourceResourceID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/disks/src"),
		}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = sp.PollUntilDone(ctx, poll); err != nil {
		t.Fatal(err)
	}

	// PATCH replaces tags wholesale and keeps the snapshot addressable.
	up, err := client.BeginUpdate(ctx, "rg-1", "snap", armcompute.SnapshotUpdate{Tags: map[string]*string{"c": to.Ptr("3")}}, nil)
	if err != nil {
		t.Fatalf("BeginUpdate: %v", err)
	}

	upd, err := up.PollUntilDone(ctx, poll)
	if err != nil {
		t.Fatal(err)
	}

	if len(upd.Tags) != 1 || *upd.Tags["c"] != "3" {
		t.Errorf("tags after PATCH = %v, want only c=3", upd.Tags)
	}

	got, err := client.Get(ctx, "rg-1", "snap", nil)
	if err != nil || len(got.Tags) != 1 {
		t.Fatalf("get after PATCH: %v tags=%v", err, got.Tags)
	}

	// Size: grow ok, shrink rejected.
	if up, err = client.BeginUpdate(ctx, "rg-1", "snap", armcompute.SnapshotUpdate{
		Properties: &armcompute.SnapshotUpdateProperties{DiskSizeGB: to.Ptr[int32](32)}}, nil); err != nil {
		t.Fatal(err)
	}

	if upd, err = up.PollUntilDone(ctx, poll); err != nil || *upd.Properties.DiskSizeGB != 32 {
		t.Fatalf("grow: %v", err)
	}

	_, err = client.BeginUpdate(ctx, "rg-1", "snap", armcompute.SnapshotUpdate{
		Properties: &armcompute.SnapshotUpdateProperties{DiskSizeGB: to.Ptr[int32](8)}}, nil)

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != 400 {
		t.Errorf("shrink: want 400, got %v", err)
	}

	if _, err = client.BeginUpdate(ctx, "rg-1", "missing", armcompute.SnapshotUpdate{}, nil); !errors.As(err, &re) || re.StatusCode != 404 {
		t.Errorf("patch missing: want 404, got %v", err)
	}

	gp, err := client.BeginGrantAccess(ctx, "rg-1", "snap", armcompute.GrantAccessData{
		Access: to.Ptr(armcompute.AccessLevelRead), DurationInSeconds: to.Ptr[int32](300),
	}, nil)
	if err != nil {
		t.Fatalf("BeginGrantAccess: %v", err)
	}

	granted, err := gp.PollUntilDone(ctx, poll)
	if err != nil || granted.AccessSAS == nil || !strings.HasPrefix(*granted.AccessSAS, "https://") || !strings.Contains(*granted.AccessSAS, "sig=") {
		t.Fatalf("grant: %v %+v", err, granted)
	}

	rp, err := client.BeginRevokeAccess(ctx, "rg-1", "snap", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = rp.PollUntilDone(ctx, poll); err != nil {
		t.Fatal(err)
	}

	if _, err = client.BeginGrantAccess(ctx, "rg-1", "missing", armcompute.GrantAccessData{
		Access: to.Ptr(armcompute.AccessLevelRead), DurationInSeconds: to.Ptr[int32](300)}, nil); !errors.As(err, &re) || re.StatusCode != 404 {
		t.Errorf("grant on missing: want 404, got %v", err)
	}
}
