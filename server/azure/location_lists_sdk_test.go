package azure_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice/v6"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestSDKLocationLists drives the listings of a location, which have no
// resource group, against the whole server.
func TestSDKLocationLists(t *testing.T) {
	const sub = "00000000-0000-0000-0000-000000000000"

	p := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		SubscriptionID: sub, AKS: p.AKS, VirtualMachines: p.VirtualMachines, Network: p.VNet,
	}))
	t.Cleanup(ts.Close)

	opts := &arm.ClientOptions{ClientOptions: policy.ClientOptions{
		Transport: ts.Client(),
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
	}}
	cred := sdkconfig.AzureCredential()
	ctx := context.Background()

	aks, err := armcontainerservice.NewManagedClustersClient(sub, cred, opts)
	must(t, err)

	versions, err := aks.ListKubernetesVersions(ctx, "eastus", nil)
	must(t, err)

	if len(versions.Values) == 0 || versions.Values[0].IsDefault == nil || len(versions.Values[0].PatchVersions) == 0 {
		t.Fatalf("kubernetes versions: %+v", versions.KubernetesVersionListResult)
	}

	commands, err := armcompute.NewVirtualMachineRunCommandsClient(sub, cred, opts)
	must(t, err)

	page, err := commands.NewListPager("eastus", nil).NextPage(ctx)
	must(t, err)

	if len(page.Value) == 0 {
		t.Fatal("no run commands")
	}

	doc, err := commands.Get(ctx, "eastus", "RunShellScript", nil)
	must(t, err)

	if len(doc.Script) == 0 || *doc.OSType != armcompute.OperatingSystemTypesLinux {
		t.Fatalf("run command: %+v", doc.RunCommandDocument)
	}

	lower, err := commands.Get(ctx, "eastus", "runshellscript", nil)
	must(t, err)

	if *lower.ID != "RunShellScript" || *lower.Label != *doc.Label || len(lower.Script) != len(doc.Script) {
		t.Fatalf("run command by its name in lower case: %+v", lower.RunCommandDocument)
	}

	if _, err = commands.Get(ctx, "eastus", "NoSuchCommand", nil); err == nil {
		t.Fatal("get of a missing run command succeeded")
	}

	tags, err := armnetwork.NewServiceTagsClient(sub, cred, opts)
	must(t, err)

	got, err := tags.List(ctx, "eastus", nil)
	must(t, err)

	if len(got.Values) == 0 || got.Values[0].Properties == nil || len(got.Values[0].Properties.AddressPrefixes) == 0 {
		t.Fatalf("service tags: %+v", got.ServiceTagsListResult)
	}
}

func must(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}
