package eventhub_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// TestSDKEventHubNameCasing exercises the case-insensitive Event Hubs ARM
// resources through the real SDK, using only the local emulator.
func TestSDKEventHubNameCasing(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	cred, opts := sdkconfig.AzureCredential(), clientOpts(ts)

	nsClient, err := armeventhub.NewNamespacesClient(subID, cred, opts)
	if err != nil {
		t.Fatal(err)
	}
	createNamespace(t, ctx, nsClient)

	ehClient, err := armeventhub.NewEventHubsClient(subID, cred, opts)
	if err != nil {
		t.Fatal(err)
	}

	const hubName = "MixedHub"

	if _, err := ehClient.CreateOrUpdate(ctx, rgName, nsName, hubName, armeventhub.Eventhub{}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := ehClient.Get(ctx, rgName, nsName, "MIXEDHUB", nil)
	if err != nil || got.Name == nil || *got.Name != hubName {
		t.Fatalf("alternate-case event hub GET: name %v, error %v", got.Name, err)
	}
	updated, err := ehClient.CreateOrUpdate(ctx, rgName, nsName, "mixedhub",
		armeventhub.Eventhub{Properties: &armeventhub.Properties{PartitionCount: to.Ptr[int64](2)}}, nil)
	if err != nil || updated.Name == nil || *updated.Name != hubName || updated.Properties == nil ||
		updated.Properties.PartitionCount == nil || *updated.Properties.PartitionCount != 2 {
		t.Fatalf("alternate-case event hub PUT: name %v, properties %v, error %v", updated.Name, updated.Properties, err)
	}

	pager := ehClient.NewListByNamespacePager(rgName, nsName, nil)
	page, err := pager.NextPage(ctx)
	if err != nil || len(page.Value) != 1 || page.Value[0].Name == nil || *page.Value[0].Name != hubName {
		t.Fatalf("unexpected event hub list: %v, error %v", page.Value, err)
	}

	t.Run("consumer group", func(t *testing.T) {
		cgClient, err := armeventhub.NewConsumerGroupsClient(subID, cred, opts)
		if err != nil {
			t.Fatal(err)
		}
		testSDKConsumerGroupNameCasing(t, ctx, cgClient, hubName)
	})

	t.Run("authorization rules", func(t *testing.T) {
		testSDKRuleNameCasing(t, ctx, nsClient, ehClient, hubName)
	})

	if _, err := ehClient.Delete(ctx, rgName, nsName, "MIXEDHUB", nil); err != nil {
		t.Fatal(err)
	}
	_, err = ehClient.Get(ctx, rgName, nsName, hubName, nil)
	assertCasingNotFound(t, err)
}

func testSDKConsumerGroupNameCasing(t *testing.T, ctx context.Context, c *armeventhub.ConsumerGroupsClient, hubName string) {
	t.Helper()

	const groupName = "MixedGroup"
	if _, err := c.CreateOrUpdate(ctx, rgName, nsName, hubName, groupName, armeventhub.ConsumerGroup{}, nil); err != nil {
		t.Fatal(err)
	}
	aliasHub := strings.ToUpper(hubName)
	got, err := c.Get(ctx, rgName, nsName, aliasHub, "MIXEDGROUP", nil)
	if err != nil || got.Name == nil || *got.Name != groupName {
		t.Fatalf("alternate-case consumer group GET: name %v, error %v", got.Name, err)
	}
	updated, err := c.CreateOrUpdate(ctx, rgName, nsName, aliasHub, "mixedgroup", armeventhub.ConsumerGroup{
		Properties: &armeventhub.ConsumerGroupProperties{UserMetadata: to.Ptr("updated")},
	}, nil)
	if err != nil || updated.Name == nil || *updated.Name != groupName ||
		updated.Properties == nil || updated.Properties.UserMetadata == nil || *updated.Properties.UserMetadata != "updated" {
		t.Fatalf("alternate-case consumer group PUT: name %v, properties %v, error %v", updated.Name, updated.Properties, err)
	}
	builtin, err := c.Get(ctx, rgName, nsName, aliasHub, "$DEFAULT", nil)
	if err != nil || builtin.Name == nil || *builtin.Name != "$Default" {
		t.Fatalf("alternate-case default group: name %v, error %v", builtin.Name, err)
	}
	pager := c.NewListByEventHubPager(rgName, nsName, aliasHub, nil)
	page, err := pager.NextPage(ctx)
	if err != nil || len(page.Value) != 2 {
		t.Fatalf("unexpected consumer group list: %v, error %v", page.Value, err)
	}
	if _, err := c.Delete(ctx, rgName, nsName, aliasHub, "MIXEDGROUP", nil); err != nil {
		t.Fatal(err)
	}
	_, err = c.Get(ctx, rgName, nsName, hubName, groupName, nil)
	assertCasingNotFound(t, err)
}

func testSDKRuleNameCasing(t *testing.T, ctx context.Context, ns *armeventhub.NamespacesClient, eh *armeventhub.EventHubsClient, hubName string) {
	t.Helper()

	root, err := ns.GetAuthorizationRule(ctx, rgName, nsName, "rootmanagesharedaccesskey", nil)
	if err != nil || root.Name == nil || *root.Name != "RootManageSharedAccessKey" {
		t.Fatalf("alternate-case root rule GET: name %v, error %v", root.Name, err)
	}
	const ruleName = "MixedRule"
	rule := armeventhub.AuthorizationRule{
		Properties: &armeventhub.AuthorizationRuleProperties{
			Rights: []*armeventhub.AccessRights{to.Ptr(armeventhub.AccessRightsListen)},
		},
	}
	if _, err := ns.CreateOrUpdateAuthorizationRule(ctx, rgName, nsName, ruleName, rule, nil); err != nil {
		t.Fatal(err)
	}
	gotNS, err := ns.GetAuthorizationRule(ctx, rgName, nsName, "MIXEDRULE", nil)
	if err != nil || gotNS.Name == nil || *gotNS.Name != ruleName {
		t.Fatalf("alternate-case namespace rule GET: name %v, error %v", gotNS.Name, err)
	}
	if _, err := ns.DeleteAuthorizationRule(ctx, rgName, nsName, "mixedrule", nil); err != nil {
		t.Fatal(err)
	}
	_, err = ns.GetAuthorizationRule(ctx, rgName, nsName, ruleName, nil)
	assertCasingNotFound(t, err)

	if _, err := eh.CreateOrUpdateAuthorizationRule(ctx, rgName, nsName, hubName, ruleName, rule, nil); err != nil {
		t.Fatal(err)
	}
	keys, err := eh.ListKeys(ctx, rgName, nsName, hubName, ruleName, nil)
	if err != nil || keys.PrimaryKey == nil || keys.SecondaryKey == nil || keys.PrimaryConnectionString == nil {
		t.Fatal("original key lookup failed")
	}
	aliasHub := strings.ToUpper(hubName)
	got, err := eh.GetAuthorizationRule(ctx, rgName, nsName, aliasHub, "MIXEDRULE", nil)
	if err != nil || got.Name == nil || *got.Name != ruleName {
		t.Fatalf("alternate-case hub rule GET: name %v, error %v", got.Name, err)
	}
	rule.Properties.Rights = []*armeventhub.AccessRights{to.Ptr(armeventhub.AccessRightsSend)}
	updated, err := eh.CreateOrUpdateAuthorizationRule(ctx, rgName, nsName, aliasHub, "mixedrule", rule, nil)
	if err != nil || updated.Name == nil || *updated.Name != ruleName || updated.Properties == nil ||
		len(updated.Properties.Rights) != 1 || updated.Properties.Rights[0] == nil || *updated.Properties.Rights[0] != armeventhub.AccessRightsSend {
		t.Fatalf("alternate-case hub rule PUT: name %v, error %v", updated.Name, err)
	}
	aliasKeys, err := eh.ListKeys(ctx, rgName, nsName, aliasHub, "MIXEDRULE", nil)
	if err != nil || aliasKeys.PrimaryKey == nil || *aliasKeys.PrimaryKey != *keys.PrimaryKey ||
		aliasKeys.PrimaryConnectionString == nil || *aliasKeys.PrimaryConnectionString != *keys.PrimaryConnectionString {
		t.Fatal("alternate-case lookup changed original key or connection string")
	}
	regen, err := eh.RegenerateKeys(ctx, rgName, nsName, aliasHub, "mixedrule", armeventhub.RegenerateAccessKeyParameters{
		KeyType: to.Ptr(armeventhub.KeyTypeSecondaryKey),
	}, nil)
	if err != nil || regen.PrimaryKey == nil || *regen.PrimaryKey != *keys.PrimaryKey ||
		regen.SecondaryKey == nil || *regen.SecondaryKey == *keys.SecondaryKey {
		t.Fatal("alternate-case regeneration did not update only the secondary key")
	}
	if _, err := eh.DeleteAuthorizationRule(ctx, rgName, nsName, aliasHub, "MIXEDRULE", nil); err != nil {
		t.Fatal(err)
	}
	_, err = eh.GetAuthorizationRule(ctx, rgName, nsName, hubName, ruleName, nil)
	assertCasingNotFound(t, err)
}

func assertCasingNotFound(t *testing.T, err error) {
	t.Helper()
	var responseErr *azcore.ResponseError
	if !errors.As(err, &responseErr) || responseErr.StatusCode != http.StatusNotFound {
		t.Fatalf("expected HTTP 404, got %v", err)
	}
}
