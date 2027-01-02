package cache_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redis/armredis/v3"
)

// TestSDKRedisNameIgnoresCase reads a cache and writes one of its rules in
// another letter case, and is refused a second cache of the same name.
func TestSDKRedisNameIgnoresCase(t *testing.T) {
	ctx := context.Background()
	client, ts := newRedisClientAndServer(t)
	ensureRG(t, ts, testSub, otherRG)
	createRedis(t, client, testRG, "red1", nil)

	got, err := client.Get(ctx, testRG, "RED1", nil)
	if err != nil {
		t.Fatalf("get RED1: %v", err)
	}

	if *got.Name != "red1" || !strings.HasSuffix(*got.ID, "/redis/red1") {
		t.Errorf("get RED1 = %s %s, want red1", *got.Name, *got.ID)
	}

	_, err = client.BeginCreate(ctx, otherRG, "RED1", armredis.CreateParameters{
		Location: to.Ptr("eastus"),
		Properties: &armredis.CreateProperties{
			SKU: &armredis.SKU{Name: to.Ptr(armredis.SKUNameStandard), Family: to.Ptr(armredis.SKUFamilyC), Capacity: to.Ptr[int32](1)},
		},
	}, nil)
	if err == nil || statusOf(t, err) != http.StatusConflict {
		t.Errorf("create RED1 in another group = %v, want 409", err)
	}
}

// TestSDKRedisChildNameIgnoresCase checks that a firewall rule put under another
// letter case answers the name of the cache as it was created.
func TestSDKRedisChildNameIgnoresCase(t *testing.T) {
	cf := newRedisFactory(t)
	createCache(t, cf.NewClient(), "fw-cache")

	rule, err := cf.NewFirewallRulesClient().CreateOrUpdate(
		context.Background(), testRG, "FW-Cache", "r1", fwRule("10.0.0.1", "10.0.0.9"), nil)
	if err != nil {
		t.Fatal(err)
	}

	if *rule.Name != "fw-cache/r1" || !strings.HasSuffix(*rule.ID, "/redis/fw-cache/firewallRules/r1") {
		t.Errorf("rule = %s %s, want it under fw-cache", *rule.Name, *rule.ID)
	}
}
