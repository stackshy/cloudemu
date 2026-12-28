package eventhub_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// ehClients are the armeventhub clients of one server.
type ehClients struct {
	ns  *armeventhub.NamespacesClient
	eh  *armeventhub.EventHubsClient
	cgs *armeventhub.ConsumerGroupsClient
}

func newEHClients(t *testing.T, p *azureprovider.Provider) ehClients {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, subID, rgName)

	ns, err := armeventhub.NewNamespacesClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	eh, err := armeventhub.NewEventHubsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	cgs, err := armeventhub.NewConsumerGroupsClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	return ehClients{ns: ns, eh: eh, cgs: cgs}
}

// TestEventHubAfterRestore checks a namespace with its event hub, consumer
// group, rules and generated keys is served after its provider's state is
// restored into a fresh one, read back with the real SDK.
func TestEventHubAfterRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	c := newEHClients(t, src)

	p, err := c.ns.BeginCreateOrUpdate(ctx, rgName, nsName, armeventhub.EHNamespace{
		Location: to.Ptr("eastus"), Tags: map[string]*string{"env": to.Ptr("prod")},
		SKU: &armeventhub.SKU{Name: to.Ptr(armeventhub.SKUNameStandard), Tier: to.Ptr(armeventhub.SKUTierStandard), Capacity: to.Ptr[int32](2)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := c.eh.CreateOrUpdate(ctx, rgName, nsName, ehName, armeventhub.Eventhub{
		Properties: &armeventhub.Properties{PartitionCount: to.Ptr[int64](3), MessageRetentionInDays: to.Ptr[int64](2)},
	}, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := c.cgs.CreateOrUpdate(ctx, rgName, nsName, ehName, "workers", armeventhub.ConsumerGroup{
		Properties: &armeventhub.ConsumerGroupProperties{UserMetadata: to.Ptr("team-a")},
	}, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := c.ns.CreateOrUpdateAuthorizationRule(ctx, rgName, nsName, "send", armeventhub.AuthorizationRule{
		Properties: &armeventhub.AuthorizationRuleProperties{Rights: []*armeventhub.AccessRights{to.Ptr(armeventhub.AccessRightsSend)}},
	}, nil); err != nil {
		t.Fatal(err)
	}

	keys, err := c.ns.ListKeys(ctx, rgName, nsName, "send", nil)
	if err != nil {
		t.Fatal(err)
	}

	dst := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	if err := snapshottest.Copy(ctx, src, dst); err != nil {
		t.Fatal(err)
	}

	r := newEHClients(t, dst)

	ns, err := r.ns.Get(ctx, rgName, nsName, nil)
	if err != nil {
		t.Fatalf("Get namespace after restore: %v", err)
	}

	if *ns.Tags["env"] != "prod" || *ns.SKU.Capacity != 2 {
		t.Fatalf("namespace after restore = tags %v sku %+v", ns.Tags, ns.SKU)
	}

	hub, err := r.eh.Get(ctx, rgName, nsName, ehName, nil)
	if err != nil || *hub.Properties.PartitionCount != 3 || *hub.Properties.MessageRetentionInDays != 2 {
		t.Fatalf("Get event hub after restore = %+v, %v", hub.Properties, err)
	}

	cg, err := r.cgs.Get(ctx, rgName, nsName, ehName, "workers", nil)
	if err != nil || *cg.Properties.UserMetadata != "team-a" {
		t.Fatalf("Get consumer group after restore = %+v, %v", cg.Properties, err)
	}

	got, err := r.ns.ListKeys(ctx, rgName, nsName, "send", nil)
	if err != nil || *got.PrimaryKey != *keys.PrimaryKey || *got.SecondaryKey != *keys.SecondaryKey {
		t.Fatalf("ListKeys after restore: %v; keys changed: %v", err, *got.PrimaryKey != *keys.PrimaryKey)
	}

	// The restored hub still takes new children.
	if _, err := r.cgs.CreateOrUpdate(ctx, rgName, nsName, ehName, "late", armeventhub.ConsumerGroup{}, nil); err != nil {
		t.Fatalf("create consumer group after restore: %v", err)
	}
}
