package azure_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const pollerSub = "00000000-0000-0000-0000-000000000000"

func pollerOptions(t *testing.T) *arm.ClientOptions {
	t.Helper()

	opts, _ := pollerOptionsWithProvider(t)

	return opts
}

func pollerOptionsWithProvider(t *testing.T) (*arm.ClientOptions, *azureprovider.Provider) {
	t.Helper()

	ts, p := newFullAzureTLSServerWithProvider(t)

	return &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Audience: "https://management.azure.com", Endpoint: ts.URL},
			},
		},
	}}, p
}

func fastPoll() *runtime.PollUntilDoneOptions {
	return &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}
}

// TestAzureSDKPollers: the SDK's pollers of a VM create, a VM power action and
// a resource group delete finish against the assembled server.
func TestAzureSDKPollers(t *testing.T) {
	opts := pollerOptions(t)
	ctx := t.Context()

	groups, err := armresources.NewResourceGroupsClient(pollerSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := groups.CreateOrUpdate(ctx, "rg", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	createNIC(t, opts)

	vms, err := armcompute.NewVirtualMachinesClient(pollerSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	create, err := vms.BeginCreateOrUpdate(ctx, "rg", "vm", armcompute.VirtualMachine{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.VirtualMachineProperties{
			HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardB1S)},
			StorageProfile: &armcompute.StorageProfile{ImageReference: &armcompute.ImageReference{
				Publisher: to.Ptr("Canonical"), Offer: to.Ptr("0001-com-ubuntu-server-jammy"),
				SKU: to.Ptr("22_04-lts"), Version: to.Ptr("latest"),
			}},
			NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{
				{ID: to.Ptr(pollerNIC)},
			}},
			OSProfile: &armcompute.OSProfile{
				ComputerName: to.Ptr("vm"), AdminUsername: to.Ptr("u"), AdminPassword: to.Ptr("Passw0rd!x"),
			},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := create.PollUntilDone(ctx, fastPoll()); err != nil {
		t.Fatalf("VM create: %v", err)
	}

	stop, err := vms.BeginDeallocate(ctx, "rg", "vm", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := stop.PollUntilDone(ctx, fastPoll()); err != nil {
		t.Fatalf("VM deallocate: %v", err)
	}

	del, err := groups.BeginDelete(ctx, "rg", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := del.PollUntilDone(ctx, fastPoll()); err != nil {
		t.Fatalf("resource group delete: %v", err)
	}
}

// TestGroupDeleteLeavesOneOperation: a client of a resource group delete polls
// the operation of the group, so the deletes of what is in it leave none.
func TestGroupDeleteLeavesOneOperation(t *testing.T) {
	opts, p := pollerOptionsWithProvider(t)

	groups, err := armresources.NewResourceGroupsClient(pollerSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := groups.CreateOrUpdate(t.Context(), "rg", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	createNIC(t, opts)

	del, err := groups.BeginDelete(t.Context(), "rg", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := del.PollUntilDone(t.Context(), fastPoll()); err != nil {
		t.Fatal(err)
	}

	ops, err := p.Operations.ListOperations(t.Context(), pollerSub, opdriver.Filter{Type: "delete"})
	if err != nil {
		t.Fatal(err)
	}

	if len(ops) != 1 || ops[0].Service != "Microsoft.Resources" {
		t.Errorf("delete operations = %+v, want the one of the group", ops)
	}
}

const pollerNIC = "/subscriptions/" + pollerSub + "/resourceGroups/rg/providers/Microsoft.Network/networkInterfaces/nic"

func createNIC(t *testing.T, opts *arm.ClientOptions) {
	t.Helper()

	networks, err := armnetwork.NewVirtualNetworksClient(pollerSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	nics, err := armnetwork.NewInterfacesClient(pollerSub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	vnet, err := networks.BeginCreateOrUpdate(t.Context(), "rg", "net", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
			Subnets: []*armnetwork.Subnet{{
				Name: to.Ptr("s"), Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.0.1.0/24")},
			}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	net, err := vnet.PollUntilDone(t.Context(), fastPoll())
	if err != nil {
		t.Fatalf("virtual network create: %v", err)
	}

	nic, err := nics.BeginCreateOrUpdate(t.Context(), "rg", "nic", armnetwork.Interface{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.InterfacePropertiesFormat{IPConfigurations: []*armnetwork.InterfaceIPConfiguration{{
			Name: to.Ptr("ip"),
			Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{
				Primary: to.Ptr(true), Subnet: &armnetwork.Subnet{ID: net.Properties.Subnets[0].ID},
			},
		}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := nic.PollUntilDone(t.Context(), fastPoll()); err != nil {
		t.Fatalf("network interface create: %v", err)
	}
}

// TestAsyncOpsRejectsUnknownAndServesIssued: a poll of an operation nobody
// started is 404; an issued one answers with the time it was issued, also
// when azurerm joins an endpoint ending in "/" with the issued path.
func TestAsyncOpsRejectsUnknownAndServesIssued(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC))
	srv := azureserver.NewFromProvider(cloudemu.NewAzure(config.WithClock(clock), config.WithAzureSubscriptions(pollerSub)))

	do := func(method, target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer t")

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)

		return rec
	}

	const (
		sub     = "/subscriptions/" + pollerSub
		compute = sub + "/providers/Microsoft.Compute/locations/eastus/"
	)

	for _, p := range []string{
		compute + "operationStatuses/totally-bogus?api-version=2023-09-01", compute + "operationresults/nope?api-version=2023-09-01",
		sub + "/operationresults/nope?api-version=2021-04-01",
	} {
		if rec := do(http.MethodGet, p, ""); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, rec.Code)
		}
	}

	if rec := do(http.MethodPut, sub+"/resourceGroups/rg?api-version=2021-04-01", `{"location":"eastus"}`); rec.Code >= http.StatusBadRequest {
		t.Fatalf("PUT resource group = %d %s", rec.Code, rec.Body)
	}

	started := do(http.MethodPut, sub+"/resourceGroups/rg/providers/Microsoft.Compute/disks/d?api-version=2023-04-02",
		`{"location":"eastus","properties":{"creationData":{"createOption":"Empty"},"diskSizeGB":4}}`)

	// ARM's spelling of the header is not the canonical one Get looks up.
	issued, err := url.Parse(strings.Join(started.Header()["Azure-AsyncOperation"], ""))
	if err != nil || issued.Path == "" {
		t.Fatalf("PUT disk = %d %s, async header %v (%v)", started.Code, started.Body, started.Header(), err)
	}

	clock.Advance(time.Hour)

	for _, p := range []string{issued.Path, "/" + issued.Path} {
		rec := do(http.MethodGet, "https://management.azure.com"+p+"?"+issued.RawQuery, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"startTime":"2030-05-06T07:08:09Z"`) {
			t.Errorf("GET %s = %d %q, want 200 with the issue time", p, rec.Code, rec.Body)
		}
	}
}
