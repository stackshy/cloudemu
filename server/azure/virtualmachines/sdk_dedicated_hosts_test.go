package virtualmachines_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func pollFast() *runtime.PollUntilDoneOptions { return &runtime.PollUntilDoneOptions{Frequency: 10} }

func putHost(
	ctx context.Context, c *armcompute.DedicatedHostsClient, group, name, sku string, fd int32,
) (armcompute.DedicatedHostsClientCreateOrUpdateResponse, error) {
	poller, err := c.BeginCreateOrUpdate(ctx, "rg-1", group, name, armcompute.DedicatedHost{
		Location:   to.Ptr("eastus"),
		SKU:        &armcompute.SKU{Name: to.Ptr(sku)},
		Tags:       map[string]*string{"env": to.Ptr("a")},
		Properties: &armcompute.DedicatedHostProperties{PlatformFaultDomain: to.Ptr(fd)},
	}, nil)
	if err != nil {
		return armcompute.DedicatedHostsClientCreateOrUpdateResponse{}, err
	}

	return poller.PollUntilDone(ctx, pollFast())
}

func TestSDKDedicatedHostGroupLifecycle(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()
	opts := sdkClientOptions(ts)

	groups, _ := armcompute.NewDedicatedHostGroupsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	hosts, _ := armcompute.NewDedicatedHostsClient(ppgSub, sdkconfig.AzureCredential(), opts)

	created, err := groups.CreateOrUpdate(ctx, "rg-1", "hg-1", armcompute.DedicatedHostGroup{
		Location: to.Ptr("eastus"),
		Zones:    []*string{to.Ptr("1")},
		Tags:     map[string]*string{"env": to.Ptr("a")},
		Properties: &armcompute.DedicatedHostGroupProperties{
			PlatformFaultDomainCount: to.Ptr[int32](2), SupportAutomaticPlacement: to.Ptr(true),
		},
	}, nil)
	if err != nil {
		t.Fatalf("create group: %v", err)
	}

	if *created.ID != "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/hostGroups/hg-1" ||
		*created.Properties.PlatformFaultDomainCount != 2 || !*created.Properties.SupportAutomaticPlacement {
		t.Fatalf("created = %+v", created.DedicatedHostGroup)
	}

	host, err := putHost(ctx, hosts, "hg-1", "h-1", "DSv3-Type3", 1)
	if err != nil {
		t.Fatalf("create host: %v", err)
	}

	p := host.Properties
	if *host.SKU.Name != "DSv3-Type3" || *p.PlatformFaultDomain != 1 || !*p.AutoReplaceOnFailure ||
		*p.ProvisioningState != "Succeeded" || p.HostID == nil || *p.HostID == "" || p.TimeCreated == nil {
		t.Fatalf("host = %+v", host.DedicatedHost)
	}

	got, err := groups.Get(ctx, "rg-1", "hg-1", &armcompute.DedicatedHostGroupsClientGetOptions{
		Expand: to.Ptr(armcompute.InstanceViewTypesInstanceView),
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Properties.Hosts) != 1 || *got.Properties.Hosts[0].ID != *host.ID ||
		len(got.Properties.InstanceView.Hosts) != 1 || *got.Properties.InstanceView.Hosts[0].AssetID != *p.HostID {
		t.Fatalf("group view = %+v", got.Properties)
	}

	upd, err := groups.Update(ctx, "rg-1", "hg-1", armcompute.DedicatedHostGroupUpdate{
		Tags: map[string]*string{"env": to.Ptr("b")},
	}, nil)
	if err != nil || len(upd.Tags) != 1 || *upd.Tags["env"] != "b" || *upd.Properties.PlatformFaultDomainCount != 2 {
		t.Fatalf("update = %+v, %v", upd.DedicatedHostGroup, err)
	}

	_, err = groups.Delete(ctx, "rg-1", "hg-1", nil)
	wantARMError(t, err, http.StatusConflict, "OperationNotAllowed")

	assertHostActions(ctx, t, hosts, *p.HostID)

	delPoller, err := hosts.BeginDelete(ctx, "rg-1", "hg-1", "h-1", nil)
	if err == nil {
		_, err = delPoller.PollUntilDone(ctx, pollFast())
	}

	if err != nil {
		t.Fatalf("delete host: %v", err)
	}

	_, err = hosts.Get(ctx, "rg-1", "hg-1", "h-1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")

	if _, err := groups.Delete(ctx, "rg-1", "hg-1", nil); err != nil {
		t.Fatalf("delete empty group: %v", err)
	}

	_, err = groups.Get(ctx, "rg-1", "hg-1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")
}

// assertHostActions drives restart, redeploy, hostSizes, PATCH and the
// instance view of host h-1 in group hg-1.
func assertHostActions(ctx context.Context, t *testing.T, hosts *armcompute.DedicatedHostsClient, assetID string) {
	t.Helper()

	restart, err := hosts.BeginRestart(ctx, "rg-1", "hg-1", "h-1", nil)
	if err == nil {
		_, err = restart.PollUntilDone(ctx, pollFast())
	}

	if err != nil {
		t.Fatalf("restart: %v", err)
	}

	redeploy, err := hosts.BeginRedeploy(ctx, "rg-1", "hg-1", "h-1", nil)
	if err == nil {
		_, err = redeploy.PollUntilDone(ctx, pollFast())
	}

	if err != nil {
		t.Fatalf("redeploy: %v", err)
	}

	sizes := hosts.NewListAvailableSizesPager("rg-1", "hg-1", "h-1", nil)

	page, err := sizes.NextPage(ctx)
	if err != nil || len(page.Value) == 0 || *page.Value[0] != "DSv3-Type1" {
		t.Fatalf("hostSizes = %v, %v", page.Value, err)
	}

	upd, err := hosts.BeginUpdate(ctx, "rg-1", "hg-1", "h-1", armcompute.DedicatedHostUpdate{
		Properties: &armcompute.DedicatedHostProperties{
			AutoReplaceOnFailure: to.Ptr(false), LicenseType: to.Ptr(armcompute.DedicatedHostLicenseTypesWindowsServerHybrid),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := upd.PollUntilDone(ctx, pollFast())
	if err != nil || *res.Properties.AutoReplaceOnFailure || *res.Properties.LicenseType != "Windows_Server_Hybrid" ||
		*res.SKU.Name != "DSv3-Type3" || *res.Tags["env"] != "a" {
		t.Fatalf("host update = %+v, %v", res.DedicatedHost, err)
	}

	view, err := hosts.Get(ctx, "rg-1", "hg-1", "h-1", &armcompute.DedicatedHostsClientGetOptions{
		Expand: to.Ptr(armcompute.InstanceViewTypesInstanceView),
	})
	if err != nil || view.Properties.InstanceView == nil || *view.Properties.InstanceView.AssetID != assetID {
		t.Fatalf("host instance view = %+v, %v", view.Properties, err)
	}
}

func TestSDKDedicatedHostErrors(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()
	opts := sdkClientOptions(ts)

	groups, _ := armcompute.NewDedicatedHostGroupsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	hosts, _ := armcompute.NewDedicatedHostsClient(ppgSub, sdkconfig.AzureCredential(), opts)

	_, err := groups.CreateOrUpdate(ctx, "rg-1", "hg-bad", armcompute.DedicatedHostGroup{
		Location: to.Ptr("eastus"), Properties: &armcompute.DedicatedHostGroupProperties{PlatformFaultDomainCount: to.Ptr[int32](6)},
	}, nil)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	_, err = groups.CreateOrUpdate(ctx, "rg-1", "hg-zones", armcompute.DedicatedHostGroup{
		Location: to.Ptr("eastus"), Zones: []*string{to.Ptr("1"), to.Ptr("2")},
		Properties: &armcompute.DedicatedHostGroupProperties{PlatformFaultDomainCount: to.Ptr[int32](1)},
	}, nil)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	_, err = putHost(ctx, hosts, "missing", "h-1", "DSv3-Type1", 0)
	wantARMError(t, err, http.StatusNotFound, "ParentResourceNotFound")

	if _, err := groups.CreateOrUpdate(ctx, "rg-1", "hg-1", armcompute.DedicatedHostGroup{
		Location: to.Ptr("eastus"), Properties: &armcompute.DedicatedHostGroupProperties{PlatformFaultDomainCount: to.Ptr[int32](1)},
	}, nil); err != nil {
		t.Fatal(err)
	}

	_, err = groups.CreateOrUpdate(ctx, "rg-1", "hg-1", armcompute.DedicatedHostGroup{
		Location: to.Ptr("eastus"), Properties: &armcompute.DedicatedHostGroupProperties{PlatformFaultDomainCount: to.Ptr[int32](2)},
	}, nil)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	_, err = putHost(ctx, hosts, "hg-1", "h-1", "DSv3-Type1", 1)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	_, err = putHost(ctx, hosts, "hg-1", "h-1", "not a sku", 0)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	if _, err := putHost(ctx, hosts, "hg-1", "h-1", "DSv3-Type1", 0); err != nil {
		t.Fatal(err)
	}

	_, err = putHost(ctx, hosts, "hg-1", "h-1", "ESv3-Type1", 0)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	if _, err := hosts.Get(ctx, "rg-1", "hg-1", "nope", nil); err == nil {
		t.Fatal("get of a missing host succeeded")
	}

	_, err = groups.Delete(ctx, "rg-1", "never-existed", nil)
	if err != nil {
		t.Fatalf("delete of a missing group = %v, want 204", err)
	}
}
