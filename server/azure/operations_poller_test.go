package azure_test

import (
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
)

const pollerSub = "00000000-0000-0000-0000-000000000000"

func pollerOptions(t *testing.T) *arm.ClientOptions {
	t.Helper()

	ts, _ := newFullAzureTLSServerWithProvider(t)

	return &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Audience: "https://management.azure.com", Endpoint: ts.URL},
			},
		},
	}}
}

func fastPoll() *runtime.PollUntilDoneOptions {
	return &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}
}

// TestAzureSDKPollers: the SDK's pollers of a VM create, a VM power action and
// a resource group delete finish against the assembled server.
func TestAzureSDKPollers(t *testing.T) {
	opts := pollerOptions(t)
	ctx := t.Context()

	groups, err := armresources.NewResourceGroupsClient(pollerSub, fakeCred{}, opts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := groups.CreateOrUpdate(ctx, "rg", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	createNIC(t, opts)

	vms, err := armcompute.NewVirtualMachinesClient(pollerSub, fakeCred{}, opts)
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

const pollerNIC = "/subscriptions/" + pollerSub + "/resourceGroups/rg/providers/Microsoft.Network/networkInterfaces/nic"

func createNIC(t *testing.T, opts *arm.ClientOptions) {
	t.Helper()

	networks, err := armnetwork.NewVirtualNetworksClient(pollerSub, fakeCred{}, opts)
	if err != nil {
		t.Fatal(err)
	}

	nics, err := armnetwork.NewInterfacesClient(pollerSub, fakeCred{}, opts)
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
