package eventgrid_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
)

const rgScope = "/subscriptions/" + testSub + "/resourceGroups/" + testRG

func storageScope(name string) string {
	return rgScope + "/providers/Microsoft.Storage/storageAccounts/" + name
}

func hookSubscription(url string) armeventgrid.EventSubscription {
	return armeventgrid.EventSubscription{Properties: &armeventgrid.EventSubscriptionProperties{
		Destination: &armeventgrid.WebHookEventSubscriptionDestination{
			EndpointType: to.Ptr(armeventgrid.EndpointTypeWebHook),
			Properties:   &armeventgrid.WebHookEventSubscriptionDestinationProperties{EndpointURL: to.Ptr(url)},
		},
	}}
}

func (s *blobEGServer) createScoped(ctx context.Context, t *testing.T, scope, name, url string) (armeventgrid.EventSubscription, error) {
	t.Helper()

	poller, err := s.scoped.BeginCreateOrUpdate(ctx, scope, name, hookSubscription(url), nil)
	if err != nil {
		return armeventgrid.EventSubscription{}, err
	}

	res, err := poller.PollUntilDone(ctx, nil)

	return res.EventSubscription, err
}

func requireStatus(t *testing.T, err error, want int, what string) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != want {
		t.Fatalf("%s: err = %v, want HTTP %d", what, err, want)
	}
}

func TestSDKScopedSubscriptionNeedsExistingSource(t *testing.T) {
	ctx := context.Background()
	s := newBlobEGServer(t)

	_, err := s.createScoped(ctx, t, storageScope("ghost"), "s1", "https://example.com/hook")
	requireStatus(t, err, http.StatusNotFound, "subscription on a missing storage account")

	_, err = s.systems.BeginCreateOrUpdate(ctx, testRG, "ghost-st", armeventgrid.SystemTopic{
		Location: to.Ptr("eastus"),
		Properties: &armeventgrid.SystemTopicProperties{
			Source: to.Ptr(storageScope("ghost")), TopicType: to.Ptr("Microsoft.Storage.StorageAccounts"),
		},
	}, nil)
	requireStatus(t, err, http.StatusNotFound, "system topic on a missing storage account")
}

func TestSDKScopedSubscriptionGoesWithItsSource(t *testing.T) {
	ctx := context.Background()
	s := newBlobEGServer(t)

	ensureStorageAccount(t, s.ts, "egcascade")

	if _, err := s.createScoped(ctx, t, storageScope("egcascade"), "s1", "https://example.com/hook"); err != nil {
		t.Fatalf("create subscription: %v", err)
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, s.ts.URL+storageScope("egcascade")+"?api-version=2023-05-01", http.NoBody)

	resp, err := s.ts.Client().Do(req)
	if err != nil {
		t.Fatalf("delete storage account: %v", err)
	}

	_ = resp.Body.Close()

	_, err = s.scoped.Get(ctx, storageScope("egcascade"), "s1", nil)
	requireStatus(t, err, http.StatusNotFound, "subscription after its storage account was deleted")
}

func TestSDKTopicSubscriptionExtensionFormID(t *testing.T) {
	ctx := context.Background()
	s := newBlobEGServer(t)

	s.createCustomTopic(ctx, t, "ext-topic")
	topicID := rgScope + "/providers/Microsoft.EventGrid/topics/ext-topic"

	ext, err := s.createScoped(ctx, t, topicID, "s1", "https://example.com/hook")
	if err != nil {
		t.Fatalf("create via extension path: %v", err)
	}

	if *ext.ID != topicID+"/providers/Microsoft.EventGrid/eventSubscriptions/s1" || *ext.Type != "Microsoft.EventGrid/eventSubscriptions" {
		t.Errorf("extension form id/type = %s / %s", *ext.ID, *ext.Type)
	}

	direct, err := s.topicSubs.Get(ctx, testRG, "ext-topic", "s1", nil)
	if err != nil {
		t.Fatalf("get via topic path: %v", err)
	}

	if *direct.ID != topicID+"/eventSubscriptions/s1" || *direct.Type != "Microsoft.EventGrid/topics/eventSubscriptions" {
		t.Errorf("direct form id/type = %s / %s", *direct.ID, *direct.Type)
	}
}

func TestSDKResourceGroupSubscriptionReceivesResourceEvents(t *testing.T) {
	ctx := context.Background()
	s := newBlobEGServer(t)
	hook := newRawWebhook(t)

	poller, err := s.scoped.BeginCreateOrUpdate(ctx, rgScope, "rm", armeventgrid.EventSubscription{
		Properties: &armeventgrid.EventSubscriptionProperties{
			Destination: hookSubscription(hook.URL).Properties.Destination,
			Filter: &armeventgrid.EventSubscriptionFilter{
				IncludedEventTypes: []*string{to.Ptr("Microsoft.Resources.ResourceWriteSuccess")},
				SubjectBeginsWith:  to.Ptr(rgScope + "/providers/Microsoft.Storage"),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("create resource group subscription: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("resource group subscription poll: %v", err)
	}

	ensureStorageAccount(t, s.ts, "egrmevents")

	bodies, _ := hook.waitFor(1)
	if len(bodies) != 1 {
		t.Fatalf("deliveries = %d, want 1", len(bodies))
	}

	var events []map[string]any
	if err := json.Unmarshal([]byte(bodies[0]), &events); err != nil || len(events) != 1 {
		t.Fatalf("delivery body %s: %v", bodies[0], err)
	}

	data, _ := events[0]["data"].(map[string]any)
	if events[0]["topic"] != rgScope || events[0]["subject"] != storageScope("egrmevents") ||
		data["operationName"] != "Microsoft.Storage/storageAccounts/write" {
		t.Errorf("event = %v", events[0])
	}
}

func TestSDKTopicTypes(t *testing.T) {
	ctx := context.Background()
	s := newBlobEGServer(t)

	var names []string

	pager := s.topicTypes.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("list topic types: %v", err)
		}

		for _, tt := range page.Value {
			names = append(names, *tt.Name)
		}
	}

	if !strings.Contains(strings.Join(names, ","), "Microsoft.Storage.StorageAccounts") {
		t.Fatalf("topic types = %v", names)
	}

	tt, err := s.topicTypes.Get(ctx, "Microsoft.Storage.StorageAccounts", nil)
	if err != nil || *tt.Properties.Provider != "Microsoft.Storage" {
		t.Fatalf("get topic type: %+v, %v", tt, err)
	}

	evPager := s.topicTypes.NewListEventTypesPager("Microsoft.Storage.StorageAccounts", nil)

	page, err := evPager.NextPage(ctx)
	if err != nil || len(page.Value) == 0 || *page.Value[0].Name != "Microsoft.Storage.BlobCreated" {
		t.Fatalf("event types: %+v, %v", page, err)
	}

	_, err = s.topicTypes.Get(ctx, "Microsoft.Nope.Things", nil)
	requireStatus(t, err, http.StatusNotFound, "unknown topic type")
}
