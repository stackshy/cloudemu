// Real-SDK regression for A1: Azure Resource Graph rows for non-compute
// resources must report the resource's real resourceGroup and Azure region
// (not the literal "default" / an AWS-style "us-east-1"), and must never leak
// the internal "cloudemu:"-prefixed ARM bookkeeping tags. Resources are created
// through the live ARM wire (armnetwork / armcompute) so the resource-group tag
// and region metadata the walker reads are actually populated, then discovered
// through the live armresourcegraph client.

package resourcegraph_test

import (
	"context"
	"net/http"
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
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// ensureRG creates a resource group so tests can PUT resources into it. Real
// Azure requires the group to exist first (the emulator enforces this via a
// pre-dispatch gate), so tests must provision it before their resource ops.
func ensureRG(t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatalf("ensureRG new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("ensureRG PUT %s: %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("ensureRG %s: unexpected status %d", url, resp.StatusCode)
	}
}

func armClientOpts(t *testing.T, ts *httptest.Server) *arm.ClientOptions {
	t.Helper()

	return &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}
}

// rowByType returns the first ARG row whose `type` equals typ, failing the test
// when none is present.
func rowByType(t *testing.T, data []any, typ string) map[string]any {
	t.Helper()

	for _, d := range data {
		row, ok := d.(map[string]any)
		if ok && row["type"] == typ {
			return row
		}
	}

	t.Fatalf("no ARG row of type %q in %d rows", typ, len(data))

	return nil
}

// TestSDKResourceGraph_RealResourceGroupAndLocation pins A1: an Azure VNet
// created under a specific resource group and region reports both faithfully in
// its Resource Graph row, and a VM row carries no internal cloudemu:* tag.
func TestSDKResourceGraph_RealResourceGroupAndLocation(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	const (
		rg     = "rg-prod"
		region = "westus2"
	)

	srv := azureserver.New(azureserver.Drivers{
		Network:           cloudP.VNet,
		VirtualMachines:   cloudP.VirtualMachines,
		ResourceDiscovery: cloudP.ResourceDiscovery,
		SubscriptionID:    "123456789012",
	})
	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "123456789012", rg)

	opts := armClientOpts(t, ts)

	// Create a VNet through the ARM wire so the resource-group tag and region
	// metadata the discovery walker reads are actually populated.
	vnets, err := armnetwork.NewVirtualNetworksClient("123456789012", sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	vnetPoller, err := vnets.BeginCreateOrUpdate(ctx, rg, "vnet-app", armnetwork.VirtualNetwork{
		Location: to.Ptr(region),
		Tags:     map[string]*string{"env": to.Ptr("prod")},
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.0.0.0/16")}},
		},
	}, nil)
	require.NoError(t, err)

	_, err = vnetPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	require.NoError(t, err)

	// Create a VM through the ARM wire so it carries the internal cloudemu:azureName
	// tag the wire handler stamps: the tag that must not leak into an ARG row.
	nics, err := armnetwork.NewInterfacesClient("123456789012", sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	nicPoller, err := nics.BeginCreateOrUpdate(ctx, rg, "nic-app", armnetwork.Interface{
		Location: to.Ptr(region),
		Properties: &armnetwork.InterfacePropertiesFormat{
			IPConfigurations: []*armnetwork.InterfaceIPConfiguration{{
				Name:       to.Ptr("ip"),
				Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{Primary: to.Ptr(true)},
			}},
		},
	}, nil)
	require.NoError(t, err)

	_, err = nicPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	require.NoError(t, err)

	vms, err := armcompute.NewVirtualMachinesClient("123456789012", sdkconfig.AzureCredential(), opts)
	require.NoError(t, err)

	vmPoller, err := vms.BeginCreateOrUpdate(ctx, rg, "vm-app", armcompute.VirtualMachine{
		Location: to.Ptr(region),
		Tags:     map[string]*string{"env": to.Ptr("prod")},
		Properties: &armcompute.VirtualMachineProperties{StorageProfile: &armcompute.StorageProfile{ImageReference: &armcompute.ImageReference{Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"), SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest")}},
			OSProfile:      &armcompute.OSProfile{ComputerName: to.Ptr("vm"), AdminUsername: to.Ptr("azureuser")},
			NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: to.Ptr("/subscriptions/123456789012/resourceGroups/" + rg + "/providers/Microsoft.Network/networkInterfaces/nic-app")}}},

			HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3)},
		},
	}, nil)
	require.NoError(t, err)

	_, err = vmPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	require.NoError(t, err)

	client := newResourceGraphClient(t, ts)

	out, err := client.Resources(ctx, armresourcegraph.QueryRequest{Query: to.Ptr("Resources")}, nil)
	require.NoError(t, err)

	data, ok := out.Data.([]any)
	require.True(t, ok, "expected []any data, got %T", out.Data)

	t.Run("vnet reports its real resourceGroup and Azure region", func(t *testing.T) {
		row := rowByType(t, data, "microsoft.network/virtualnetworks")

		assert.Equal(t, rg, row["resourceGroup"],
			"VNet row must carry its real resource group, not the literal \"default\"")
		assert.Equal(t, region, row["location"],
			"VNet row must carry its real Azure region, not the AWS-style engine default")
		assert.Contains(t, row["id"].(string), "/resourceGroups/"+rg+"/",
			"the VNet resource id must embed its real resource group")

		// Real user tags survive; internal ones do not.
		tags := row["tags"].(map[string]any)
		assert.Equal(t, "prod", tags["env"])
		assertNoInternalTags(t, tags)
	})

	t.Run("vm row carries no internal cloudemu:* tag", func(t *testing.T) {
		row := rowByType(t, data, "microsoft.compute/virtualmachines")

		tags := row["tags"].(map[string]any)
		assert.Equal(t, "prod", tags["env"], "the real user tag survives")
		assertNoInternalTags(t, tags)
	})
}

func assertNoInternalTags(t *testing.T, tags map[string]any) {
	t.Helper()

	for k := range tags {
		assert.Falsef(t, strings.HasPrefix(k, "cloudemu:"),
			"internal tag %q leaked into the ARG row", k)
	}
}
