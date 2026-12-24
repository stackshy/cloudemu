package servicebus_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
)

// TestSDKQueueLimits covers the queue settings Service Bus rejects, the
// settings fixed at creation, and status being stored.
func TestSDKQueueLimits(t *testing.T) {
	cf := newClientFactory(t, pubsubServer(t))
	ctx := context.Background()
	queues := cf.NewQueuesClient()

	createNS(t, cf.NewNamespacesClient(), rgName, "ns-limits", nil)

	bad := map[string]armservicebus.SBQueueProperties{
		"lockDuration":  {LockDuration: to.Ptr("PT6M")},
		"autoDelete":    {AutoDeleteOnIdle: to.Ptr("PT1M")},
		"dup window":    {DuplicateDetectionHistoryTimeWindow: to.Ptr("P8D")},
		"status":        {Status: to.Ptr(armservicebus.EntityStatus("Paused"))},
		"deliveryCount": {MaxDeliveryCount: to.Ptr[int32](-1)},
	}

	for name, props := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := queues.CreateOrUpdate(ctx, rgName, "ns-limits", "bad", armservicebus.SBQueue{Properties: &props}, nil)
			wantStatus(t, err, http.StatusBadRequest)
		})
	}

	put := func(props armservicebus.SBQueueProperties) (armservicebus.QueuesClientCreateOrUpdateResponse, error) {
		return queues.CreateOrUpdate(ctx, rgName, "ns-limits", "q", armservicebus.SBQueue{Properties: &props}, nil)
	}

	if _, err := put(armservicebus.SBQueueProperties{RequiresSession: to.Ptr(true), LockDuration: to.Ptr("PT5M")}); err != nil {
		t.Fatalf("create: %v", err)
	}

	_, err := put(armservicebus.SBQueueProperties{RequiresSession: to.Ptr(false)})
	wantStatus(t, err, http.StatusBadRequest)

	_, err = put(armservicebus.SBQueueProperties{RequiresSession: to.Ptr(true), RequiresDuplicateDetection: to.Ptr(true)})
	wantStatus(t, err, http.StatusBadRequest)

	got, err := put(armservicebus.SBQueueProperties{
		RequiresSession: to.Ptr(true), Status: to.Ptr(armservicebus.EntityStatusDisabled),
	})
	if err != nil || *got.Properties.Status != armservicebus.EntityStatusDisabled {
		t.Fatalf("disable queue: %v %v", err, got.Properties)
	}
}

// TestSDKTopicSubscriptionRuleLimits covers the same rules on topics and
// subscriptions, and the SQL filter length quota.
func TestSDKTopicSubscriptionRuleLimits(t *testing.T) {
	cf := newClientFactory(t, pubsubServer(t))
	ctx := context.Background()
	topics, subs := cf.NewTopicsClient(), cf.NewSubscriptionsClient()

	createNS(t, cf.NewNamespacesClient(), rgName, "ns-limits", nil)

	if _, err := topics.CreateOrUpdate(ctx, rgName, "ns-limits", "t", armservicebus.SBTopic{}, nil); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	_, err := topics.CreateOrUpdate(ctx, rgName, "ns-limits", "t", armservicebus.SBTopic{
		Properties: &armservicebus.SBTopicProperties{RequiresDuplicateDetection: to.Ptr(true)},
	}, nil)
	wantStatus(t, err, http.StatusBadRequest)

	if _, err := subs.CreateOrUpdate(ctx, rgName, "ns-limits", "t", "s", armservicebus.SBSubscription{}, nil); err != nil {
		t.Fatalf("create subscription: %v", err)
	}

	for name, props := range map[string]armservicebus.SBSubscriptionProperties{
		"session change": {RequiresSession: to.Ptr(true)},
		"lockDuration":   {LockDuration: to.Ptr("PT10M")},
	} {
		_, err := subs.CreateOrUpdate(ctx, rgName, "ns-limits", "t", "s", armservicebus.SBSubscription{Properties: &props}, nil)
		if err == nil {
			t.Fatalf("%s accepted", name)
		}

		wantStatus(t, err, http.StatusBadRequest)
	}

	_, err = cf.NewRulesClient().CreateOrUpdate(ctx, rgName, "ns-limits", "t", "s", "r", armservicebus.Rule{
		Properties: &armservicebus.Ruleproperties{
			FilterType: to.Ptr(armservicebus.FilterTypeSQLFilter),
			SQLFilter:  &armservicebus.SQLFilter{SQLExpression: to.Ptr("a = '" + strings.Repeat("x", 1024) + "'")},
		},
	}, nil)
	wantStatus(t, err, http.StatusBadRequest)
}

// TestSDKNamespaceSKUChange checks Basic moves to Standard in place while a
// move into Premium is refused.
func TestSDKNamespaceSKUChange(t *testing.T) {
	c := newClientFactory(t, pubsubServer(t)).NewNamespacesClient()
	ctx := context.Background()

	// The stale Basic tier is what a read-modify-write client sends back.
	put := func(sku armservicebus.SKUName) error {
		_, err := createNSWith(ctx, c, "ns-sku", armservicebus.SBNamespace{SKU: &armservicebus.SBSKU{
			Name: to.Ptr(sku), Tier: to.Ptr(armservicebus.SKUTierBasic),
		}})

		return err
	}

	for _, sku := range []armservicebus.SKUName{armservicebus.SKUNameBasic, armservicebus.SKUNameStandard} {
		if err := put(sku); err != nil {
			t.Fatalf("PUT %s: %v", sku, err)
		}
	}

	wantStatus(t, put(armservicebus.SKUNamePremium), http.StatusBadRequest)

	_, err := c.Update(ctx, rgName, "ns-sku", armservicebus.SBNamespaceUpdateParameters{
		SKU: &armservicebus.SBSKU{Name: to.Ptr(armservicebus.SKUNamePremium)},
	}, nil)
	wantStatus(t, err, http.StatusBadRequest)
}

// TestSDKNamespaceNameRules covers the length, character and suffix rules.
func TestSDKNamespaceNameRules(t *testing.T) {
	c := newClientFactory(t, pubsubServer(t)).NewNamespacesClient()
	ctx := context.Background()

	for _, name := range []string{
		"short", strings.Repeat("a", 51), "1abcdef", "abcdef-", "abcdef-sb", "abcdef-mgmt", "ABCDEF-SB", "abc_def", "abc.defg",
	} {
		_, err := createNSWith(ctx, c, name, armservicebus.SBNamespace{})
		if err == nil {
			t.Fatalf("%q accepted", name)
		}

		wantStatus(t, err, http.StatusBadRequest)
	}

	for _, name := range []string{"abcdef", strings.Repeat("a", 50), "Abc-123", "abcdefsb"} {
		if _, err := createNSWith(ctx, c, name, armservicebus.SBNamespace{}); err != nil {
			t.Fatalf("%q refused: %v", name, err)
		}
	}
}

// TestSDKBasicTierTTL checks a Basic queue's message TTL is 14 days by default
// and at most.
func TestSDKBasicTierTTL(t *testing.T) {
	cf := newClientFactory(t, pubsubServer(t))
	ctx := context.Background()

	if _, err := createNSWith(ctx, cf.NewNamespacesClient(), "ns-basic", armservicebus.SBNamespace{
		SKU: &armservicebus.SBSKU{Name: to.Ptr(armservicebus.SKUNameBasic)},
	}); err != nil {
		t.Fatalf("create namespace: %v", err)
	}

	put := func(ttl *string) (armservicebus.QueuesClientCreateOrUpdateResponse, error) {
		return cf.NewQueuesClient().CreateOrUpdate(ctx, rgName, "ns-basic", "q", armservicebus.SBQueue{
			Properties: &armservicebus.SBQueueProperties{DefaultMessageTimeToLive: ttl},
		}, nil)
	}

	got, err := put(nil)
	if err != nil || *got.Properties.DefaultMessageTimeToLive != "P14D" {
		t.Fatalf("default TTL: %v %v", err, got.Properties)
	}

	if _, err := put(to.Ptr("P7D")); err != nil {
		t.Fatalf("7 days: %v", err)
	}

	for _, ttl := range []string{"P15D", "P10675199DT2H48M5.4775807S"} {
		_, err := put(&ttl)
		wantStatus(t, err, http.StatusBadRequest)
	}
}
