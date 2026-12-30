package virtualmachines_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestPlacementResourcesInInventory checks both resource types reach the
// cross-service inventory that backs Resource Graph.
func TestPlacementResourcesInInventory(t *testing.T) {
	ts, p := newPlacementServer(t)
	ctx := context.Background()

	ppgs, _ := armcompute.NewProximityPlacementGroupsClient(ppgSub, sdkconfig.AzureCredential(), sdkClientOptions(ts))
	if _, err := ppgs.CreateOrUpdate(ctx, "rg-1", "ppg-inv",
		armcompute.ProximityPlacementGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}

	version := seedKey(t, p, "kv1", "key1")
	keyURL := "https://kv1.vault.azure.net/keys/key1/" + version

	dess, _ := armcompute.NewDiskEncryptionSetsClient(ppgSub, sdkconfig.AzureCredential(), sdkClientOptions(ts))

	poller, err := dess.BeginCreateOrUpdate(ctx, "rg-1", "des-inv", armcompute.DiskEncryptionSet{
		Location:   to.Ptr("eastus"),
		Properties: &armcompute.EncryptionSetProperties{ActiveKey: &armcompute.KeyForDiskEncryptionSet{KeyURL: &keyURL}},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 10})
	}

	if err != nil {
		t.Fatal(err)
	}

	all, err := p.ResourceDiscovery.ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}

	found := map[string]bool{}

	for i := range all {
		arn := all[i].ARN
		if strings.HasSuffix(arn, "/proximityPlacementGroups/ppg-inv") || strings.HasSuffix(arn, "/diskEncryptionSets/des-inv") {
			found[all[i].Type] = true
		}
	}

	if !found["ProximityPlacementGroup"] || !found["DiskEncryptionSet"] {
		t.Errorf("inventory rows = %v, want both resource types", found)
	}
}
