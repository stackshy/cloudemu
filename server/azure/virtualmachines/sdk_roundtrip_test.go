package virtualmachines_test

import (
	"context"
	"net/http/httptest"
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
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// fakeCred is a static-token credential for tests. The real ARM endpoint
// requires AAD tokens; our handler ignores the Authorization header, but the
// SDK still demands a credential implementation.
type fakeCred struct{}

func (fakeCred) GetToken(_ context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "fake", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

// sdkClientOptions builds the arm.ClientOptions shared by every armcompute
// client in these tests: point Cloud.ResourceManager at the httptest server
// and disable retries so a test failure is visible immediately rather than
// masked by the SDK's retry loop.
func sdkClientOptions(ts *httptest.Server) *arm.ClientOptions {
	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {
				Endpoint: ts.URL,
				Audience: "https://management.azure.com",
			},
		},
	}

	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud:     myCloud,
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}
}

// newSDKClient builds an azure-sdk-for-go armcompute VirtualMachinesClient
// configured to talk to the given httptest server.
func newSDKClient(t *testing.T, ts *httptest.Server) *armcompute.VirtualMachinesClient {
	t.Helper()

	client, err := armcompute.NewVirtualMachinesClient("sub-1", fakeCred{}, sdkClientOptions(ts))
	if err != nil {
		t.Fatal(err)
	}

	return client
}

// TestSDKVMRoundTrip is the load-bearing parity test: a real
// azure-sdk-for-go armcompute client drives the full lifecycle (create →
// get → list → start/stop/restart → delete) against our handler and
// receives well-shaped responses for every step.
//
// The Azure SDK refuses bearer-token credentials over plain HTTP, so this
// test spins up a TLS httptest server. The SDK uses ts.Client() which
// trusts the test server's self-signed cert.
func TestSDKVMRoundTrip(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "fixture-nic")
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	client := newSDKClient(t, ts)
	ctx := context.Background()

	// CreateOrUpdate is a long-running operation in real ARM. Our handler
	// returns 200 with the body immediately; the SDK's poller treats any
	// terminal status as DONE on the first poll.
	poller, err := client.BeginCreateOrUpdate(ctx, "rg-1", "sdk-vm",
		armcompute.VirtualMachine{
			Location: to.Ptr("eastus"),
			Properties: &armcompute.VirtualMachineProperties{NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/fixture-nic")}}},

				HardwareProfile: &armcompute.HardwareProfile{
					VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3),
				},
				StorageProfile: &armcompute.StorageProfile{
					ImageReference: &armcompute.ImageReference{
						Publisher: to.Ptr("Canonical"),
						Offer:     to.Ptr("UbuntuServer"),
						SKU:       to.Ptr("22.04-LTS"),
						Version:   to.Ptr("latest"),
					},
				},
				OSProfile: &armcompute.OSProfile{
					ComputerName:  to.Ptr("sdk-vm"),
					AdminUsername: to.Ptr("azureuser"),
				},
			},
		}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	created, err := pollUntilDone(ctx, poller)
	if err != nil {
		t.Fatalf("CreateOrUpdate poll: %v", err)
	}

	if created.Name == nil || *created.Name != "sdk-vm" {
		t.Errorf("created.Name=%v want sdk-vm", created.Name)
	}

	if created.Properties == nil || created.Properties.ProvisioningState == nil ||
		*created.Properties.ProvisioningState != "Succeeded" {
		t.Errorf("provisioningState=%v want Succeeded", created.Properties.ProvisioningState)
	}

	// Get the VM by name.
	got, err := client.Get(ctx, "rg-1", "sdk-vm", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Name == nil || *got.Name != "sdk-vm" {
		t.Errorf("got.Name=%v", got.Name)
	}

	// List in the resource group; we should see the VM we created.
	pager := client.NewListPager("rg-1", nil)

	found := false
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("NextPage: %v", err)
		}

		for _, vm := range page.Value {
			if vm.Name != nil && *vm.Name == "sdk-vm" {
				found = true
			}
		}
	}

	if !found {
		t.Error("List did not return sdk-vm")
	}

	// Lifecycle: Stop, Start, Restart should all succeed via the SDK.
	powerOff, err := client.BeginPowerOff(ctx, "rg-1", "sdk-vm", nil)
	if err != nil {
		t.Fatalf("BeginPowerOff: %v", err)
	}

	if _, err := powerOff.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Errorf("PowerOff poll: %v", err)
	}

	startPoller, err := client.BeginStart(ctx, "rg-1", "sdk-vm", nil)
	if err != nil {
		t.Fatalf("BeginStart: %v", err)
	}

	if _, err := startPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Errorf("Start poll: %v", err)
	}

	restartPoller, err := client.BeginRestart(ctx, "rg-1", "sdk-vm", nil)
	if err != nil {
		t.Fatalf("BeginRestart: %v", err)
	}

	if _, err := restartPoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Errorf("Restart poll: %v", err)
	}

	deletePoller, err := client.BeginDelete(ctx, "rg-1", "sdk-vm", nil)
	if err != nil {
		t.Fatalf("BeginDelete: %v", err)
	}

	if _, err := deletePoller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Errorf("Delete poll: %v", err)
	}
}

// pollUntilDone runs a CreateOrUpdate poller to completion and returns the VM.
func pollUntilDone(ctx context.Context,
	p *runtime.Poller[armcompute.VirtualMachinesClientCreateOrUpdateResponse],
) (armcompute.VirtualMachine, error) {
	resp, err := p.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	if err != nil {
		return armcompute.VirtualMachine{}, err
	}

	return resp.VirtualMachine, nil
}

// TestSDKVMRecordsLocationAndResourceGroup verifies the ARM create path carries
// the request's location and resource group onto the compute driver instance,
// so cross-service discovery (Resource Graph) can report where the VM actually
// lives instead of the emulator defaults (issue #409 item #1).
func TestSDKVMRecordsLocationAndResourceGroup(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	seedNICs(t, cloudP.VNet, "fixture-nic")
	srv := azureserver.New(azureserver.Drivers{VirtualMachines: cloudP.VirtualMachines})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-prod")

	client := newSDKClient(t, ts)
	ctx := context.Background()

	poller, err := client.BeginCreateOrUpdate(ctx, "rg-prod", "vm-loc",
		armcompute.VirtualMachine{
			Location: to.Ptr("westeurope"),
			Properties: &armcompute.VirtualMachineProperties{StorageProfile: &armcompute.StorageProfile{ImageReference: &armcompute.ImageReference{Publisher: to.Ptr("Canonical"), Offer: to.Ptr("UbuntuServer"), SKU: to.Ptr("22.04-LTS"), Version: to.Ptr("latest")}},
				OSProfile:      &armcompute.OSProfile{ComputerName: to.Ptr("vm"), AdminUsername: to.Ptr("azureuser")},
				NetworkProfile: &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: to.Ptr("/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/networkInterfaces/fixture-nic")}}},

				HardwareProfile: &armcompute.HardwareProfile{
					VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardD2SV3),
				},
			},
		}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	if _, err := pollUntilDone(ctx, poller); err != nil {
		t.Fatalf("CreateOrUpdate poll: %v", err)
	}

	insts, err := cloudP.VirtualMachines.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatalf("DescribeInstances: %v", err)
	}

	if len(insts) != 1 {
		t.Fatalf("got %d instances, want 1", len(insts))
	}

	if insts[0].Region != "westeurope" {
		t.Errorf("Region=%q, want westeurope", insts[0].Region)
	}

	if insts[0].ResourceGroup != "rg-prod" {
		t.Errorf("ResourceGroup=%q, want rg-prod", insts[0].ResourceGroup)
	}

	// The ARM read path (GET) must report the created region, not the "eastus"
	// default: this is what an `az vm show` / armcompute Get client reads.
	got, err := client.Get(ctx, "rg-prod", "vm-loc", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Location == nil || *got.Location != "westeurope" {
		t.Errorf("Get location=%v, want westeurope", got.Location)
	}
}
