package eventhub_test

import (
	"context"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"

	"github.com/stackshy/cloudemu/v2/server/azure/eventhub"
)

// ehClients are the armeventhub clients of one server.
type ehClients struct {
	ns  *armeventhub.NamespacesClient
	eh  *armeventhub.EventHubsClient
	cgs *armeventhub.ConsumerGroupsClient
}

func newEHClients(t *testing.T, h *eventhub.Handler) ehClients {
	t.Helper()

	ts := httptest.NewTLSServer(h)
	t.Cleanup(ts.Close)

	ns, err := armeventhub.NewNamespacesClient(subID, fakeCred{}, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	eh, err := armeventhub.NewEventHubsClient(subID, fakeCred{}, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	cgs, err := armeventhub.NewConsumerGroupsClient(subID, fakeCred{}, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	return ehClients{ns: ns, eh: eh, cgs: cgs}
}

// TestHandlerStateRoundTrip checks a namespace with its event hub, consumer
// group, rules and generated keys survives ExportState and ImportState into
// a fresh handler, read back with the real SDK.
func TestHandlerStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := eventhub.New()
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

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := eventhub.New()
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	r := newEHClients(t, dst)

	ns, err := r.ns.Get(ctx, rgName, nsName, nil)
	if err != nil {
		t.Fatalf("Get namespace after import: %v", err)
	}

	if *ns.Tags["env"] != "prod" || *ns.SKU.Capacity != 2 {
		t.Fatalf("namespace after import = tags %v sku %+v", ns.Tags, ns.SKU)
	}

	hub, err := r.eh.Get(ctx, rgName, nsName, ehName, nil)
	if err != nil || *hub.Properties.PartitionCount != 3 || *hub.Properties.MessageRetentionInDays != 2 {
		t.Fatalf("Get event hub after import = %+v, %v", hub.Properties, err)
	}

	cg, err := r.cgs.Get(ctx, rgName, nsName, ehName, "workers", nil)
	if err != nil || *cg.Properties.UserMetadata != "team-a" {
		t.Fatalf("Get consumer group after import = %+v, %v", cg.Properties, err)
	}

	got, err := r.ns.ListKeys(ctx, rgName, nsName, "send", nil)
	if err != nil || *got.PrimaryKey != *keys.PrimaryKey || *got.SecondaryKey != *keys.SecondaryKey {
		t.Fatalf("ListKeys after import: %v; keys changed: %v", err, *got.PrimaryKey != *keys.PrimaryKey)
	}

	// The restored hub still takes new children.
	if _, err := r.cgs.CreateOrUpdate(ctx, rgName, nsName, ehName, "late", armeventhub.ConsumerGroup{}, nil); err != nil {
		t.Fatalf("create consumer group after import: %v", err)
	}
}

// TestImportStateWithoutChildMaps checks a namespace whose collections are
// absent from the snapshot still takes new children.
func TestImportStateWithoutChildMaps(t *testing.T) {
	ctx := context.Background()
	h := eventhub.New()

	raw := `{"namespaces":[{"Name":"` + nsName + `","Subscription":"` + subID + `","ResourceGroup":"` + rgName + `",
		"Location":"eastus","SKU":{"name":"Standard","tier":"Standard"},"EventHubs":{"old":{"Name":"old"}}}]}`
	if err := h.ImportState([]byte(raw)); err != nil {
		t.Fatalf("import: %v", err)
	}

	c := newEHClients(t, h)

	if _, err := c.eh.CreateOrUpdate(ctx, rgName, nsName, ehName, armeventhub.Eventhub{}, nil); err != nil {
		t.Fatalf("create event hub: %v", err)
	}

	if _, err := c.cgs.CreateOrUpdate(ctx, rgName, nsName, "old", "cg", armeventhub.ConsumerGroup{}, nil); err != nil {
		t.Fatalf("create consumer group under a restored hub: %v", err)
	}

	rights := armeventhub.AuthorizationRule{
		Properties: &armeventhub.AuthorizationRuleProperties{Rights: []*armeventhub.AccessRights{to.Ptr(armeventhub.AccessRightsListen)}},
	}

	if _, err := c.ns.CreateOrUpdateAuthorizationRule(ctx, rgName, nsName, "r", rights, nil); err != nil {
		t.Fatalf("create namespace rule: %v", err)
	}

	if _, err := c.eh.CreateOrUpdateAuthorizationRule(ctx, rgName, nsName, "old", "r", rights, nil); err != nil {
		t.Fatalf("create hub rule under a restored hub: %v", err)
	}

	if err := h.ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}
}

// TestExportStateConcurrent exports while requests create namespaces and
// event hubs, as the persist flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := eventhub.New()
	c := newEHClients(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			name := "ns" + strconv.Itoa(i)

			p, err := c.ns.BeginCreateOrUpdate(ctx, rgName, name, armeventhub.EHNamespace{Location: to.Ptr("eastus")}, nil)
			if err == nil {
				_, err = p.PollUntilDone(ctx, nil)
			}

			if err == nil {
				_, err = c.eh.CreateOrUpdate(ctx, rgName, name, ehName, armeventhub.Eventhub{}, nil)
			}

			if err != nil {
				t.Error(err)
			}
		})

		wg.Go(func() {
			if _, err := h.ExportState(true); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()
}
