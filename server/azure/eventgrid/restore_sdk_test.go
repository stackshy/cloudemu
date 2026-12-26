package eventgrid_test

import (
	"context"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// finish waits for a long-running operation and fails the test on an error.
func finish[T any](t *testing.T, what string) func(p *runtime.Poller[T], err error) T {
	return func(p *runtime.Poller[T], err error) T {
		t.Helper()

		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		out, err := p.PollUntilDone(context.Background(), nil)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		return out
	}
}

// TestSDKResourcesSurviveProviderRestore: the snapshot of the provider alone
// holds the domains, system topics, scope-bound event subscriptions and rotated
// keys, so a new server on the restored provider answers them.
func TestSDKResourcesSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAzure()
	cf := eventGridFactoryOn(t, src)

	finish[armeventgrid.TopicsClientCreateOrUpdateResponse](t, "create topic")(
		cf.NewTopicsClient().BeginCreateOrUpdate(ctx, testRG, "orders", armeventgrid.Topic{Location: to.Ptr("eastus")}, nil))
	finish[armeventgrid.DomainsClientCreateOrUpdateResponse](t, "create domain")(
		cf.NewDomainsClient().BeginCreateOrUpdate(ctx, testRG, "dom", armeventgrid.Domain{Location: to.Ptr("eastus")}, nil))
	finish[armeventgrid.DomainTopicsClientCreateOrUpdateResponse](t, "create domain topic")(
		cf.NewDomainTopicsClient().BeginCreateOrUpdate(ctx, testRG, "dom", "dt", nil))
	finish[armeventgrid.SystemTopicsClientCreateOrUpdateResponse](t, "create system topic")(
		cf.NewSystemTopicsClient().BeginCreateOrUpdate(ctx, testRG, "sys", armeventgrid.SystemTopic{
			Location: to.Ptr("global"),
			Properties: &armeventgrid.SystemTopicProperties{
				Source: to.Ptr(rgScope), TopicType: to.Ptr("Microsoft.Resources.ResourceGroups"),
			},
		}, nil))
	finish[armeventgrid.SystemTopicEventSubscriptionsClientCreateOrUpdateResponse](t, "create system topic subscription")(
		cf.NewSystemTopicEventSubscriptionsClient().BeginCreateOrUpdate(ctx, testRG, "sys", "es", webhookSubscription("/a"), nil))
	finish[armeventgrid.EventSubscriptionsClientCreateOrUpdateResponse](t, "create scoped subscription")(
		cf.NewEventSubscriptionsClient().BeginCreateOrUpdate(ctx, rgScope, "scoped", webhookSubscription("/b"), nil))

	topicKeys := finish[armeventgrid.TopicsClientRegenerateKeyResponse](t, "rotate topic key")(
		cf.NewTopicsClient().BeginRegenerateKey(ctx, testRG, "orders", armeventgrid.TopicRegenerateKeyRequest{KeyName: to.Ptr("key1")}, nil))

	domainKeys, err := cf.NewDomainsClient().RegenerateKey(ctx, testRG, "dom",
		armeventgrid.DomainRegenerateKeyRequest{KeyName: to.Ptr("key2")}, nil)
	if err != nil {
		t.Fatalf("rotate domain key: %v", err)
	}

	seg, err := snapshottest.Take(ctx, src.EventGrid, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := cloudemu.NewAzure()
	if err := dst.EventGrid.Restore(ctx, seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	cf = eventGridFactoryOn(t, dst)

	if _, err := cf.NewDomainTopicsClient().Get(ctx, testRG, "dom", "dt", nil); err != nil {
		t.Errorf("domain topic after restore: %v", err)
	}

	sys, err := cf.NewSystemTopicsClient().Get(ctx, testRG, "sys", nil)
	if err != nil {
		t.Errorf("system topic after restore: %v", err)
	} else if got := *sys.Properties.Source; got != rgScope {
		t.Errorf("system topic source after restore = %q, want %q", got, rgScope)
	}

	if _, err := cf.NewSystemTopicEventSubscriptionsClient().Get(ctx, testRG, "sys", "es", nil); err != nil {
		t.Errorf("system topic subscription after restore: %v", err)
	}

	if _, err := cf.NewEventSubscriptionsClient().Get(ctx, rgScope, "scoped", nil); err != nil {
		t.Errorf("scoped subscription after restore: %v", err)
	}

	gotTopic, err := cf.NewTopicsClient().ListSharedAccessKeys(ctx, testRG, "orders", nil)
	if err != nil {
		t.Errorf("topic keys after restore: %v", err)
	} else if *gotTopic.Key1 != *topicKeys.Key1 || *gotTopic.Key2 != *topicKeys.Key2 {
		t.Error("topic keys changed in the restore")
	}

	gotDomain, err := cf.NewDomainsClient().ListSharedAccessKeys(ctx, testRG, "dom", nil)
	if err != nil {
		t.Errorf("domain keys after restore: %v", err)
	} else if *gotDomain.Key1 != *domainKeys.Key1 || *gotDomain.Key2 != *domainKeys.Key2 {
		t.Error("domain keys changed in the restore")
	}
}
