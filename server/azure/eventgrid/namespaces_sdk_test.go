package eventgrid_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/messaging"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/eventgrid/aznamespaces"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
)

const nsEndpoint = "https://egns.eastus-1.eventgrid.azure.net"

func createNamespaceStack(ctx context.Context, t *testing.T, cf *armeventgrid.ClientFactory) {
	t.Helper()

	nsPoller, err := cf.NewNamespacesClient().BeginCreateOrUpdate(ctx, testRG, "egns", armeventgrid.Namespace{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"env": to.Ptr("dev")},
	}, nil)
	if err != nil {
		t.Fatalf("create namespace: %v", err)
	}

	ns, err := nsPoller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("namespace poll: %v", err)
	}

	if got := *ns.Properties.TopicsConfiguration.Hostname; got != "egns.eastus-1.eventgrid.azure.net" {
		t.Errorf("hostname = %q", got)
	}

	topicPoller, err := cf.NewNamespaceTopicsClient().BeginCreateOrUpdate(ctx, testRG, "egns", "orders", armeventgrid.NamespaceTopic{
		Properties: &armeventgrid.NamespaceTopicProperties{},
	}, nil)
	if err != nil {
		t.Fatalf("create namespace topic: %v", err)
	}

	if _, err := topicPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("namespace topic poll: %v", err)
	}

	subPoller, err := cf.NewNamespaceTopicEventSubscriptionsClient().BeginCreateOrUpdate(ctx, testRG, "egns", "orders", "q1",
		armeventgrid.Subscription{Properties: &armeventgrid.SubscriptionProperties{
			DeliveryConfiguration: &armeventgrid.DeliveryConfiguration{
				DeliveryMode: to.Ptr(armeventgrid.DeliveryModeQueue),
				Queue:        &armeventgrid.QueueInfo{ReceiveLockDurationInSeconds: to.Ptr[int32](30)},
			},
			FiltersConfiguration: &armeventgrid.FiltersConfiguration{IncludedEventTypes: []*string{to.Ptr("Order.Created")}},
		}}, nil)
	if err != nil {
		t.Fatalf("create namespace subscription: %v", err)
	}

	sub, err := subPoller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("namespace subscription poll: %v", err)
	}

	if got := *sub.Properties.DeliveryConfiguration.Queue.MaxDeliveryCount; got != 10 {
		t.Errorf("maxDeliveryCount default = %d, want 10", got)
	}
}

func namespaceClients(t *testing.T, ts *httptest.Server, key string) (*aznamespaces.SenderClient, *aznamespaces.ReceiverClient) {
	t.Helper()

	co := azcore.ClientOptions{Transport: hostRewriter{ts: ts}, Retry: policy.RetryOptions{MaxRetries: -1}}

	sender, err := aznamespaces.NewSenderClientWithSharedKeyCredential(nsEndpoint, "orders", azcore.NewKeyCredential(key),
		&aznamespaces.SenderClientOptions{ClientOptions: co})
	if err != nil {
		t.Fatalf("sender: %v", err)
	}

	receiver, err := aznamespaces.NewReceiverClientWithSharedKeyCredential(nsEndpoint, "orders", "q1", azcore.NewKeyCredential(key),
		&aznamespaces.ReceiverClientOptions{ClientOptions: co})
	if err != nil {
		t.Fatalf("receiver: %v", err)
	}

	return sender, receiver
}

func TestSDKNamespaceQueueDelivery(t *testing.T) {
	ctx := context.Background()
	cf, ts := newEGFactory(t)
	createNamespaceStack(ctx, t, cf)

	keys, err := cf.NewNamespacesClient().ListSharedAccessKeys(ctx, testRG, "egns", nil)
	if err != nil {
		t.Fatalf("list keys: %v", err)
	}

	sender, receiver := namespaceClients(t, ts, *keys.Key1)

	created, _ := messaging.NewCloudEvent("/orders", "Order.Created", map[string]int{"n": 1}, nil)
	shipped, _ := messaging.NewCloudEvent("/orders", "Order.Shipped", map[string]int{"n": 2}, nil)

	if _, err := sender.SendEvents(ctx, []*messaging.CloudEvent{&created, &shipped}, nil); err != nil {
		t.Fatalf("SendEvents: %v", err)
	}

	got, err := receiver.ReceiveEvents(ctx, &aznamespaces.ReceiveEventsOptions{MaxEvents: to.Ptr[int32](10)})
	if err != nil {
		t.Fatalf("ReceiveEvents: %v", err)
	}

	if len(got.Details) != 1 || got.Details[0].Event.ID != created.ID {
		t.Fatalf("received %d events, want only %s (the filter drops Order.Shipped)", len(got.Details), created.ID)
	}

	token := *got.Details[0].BrokerProperties.LockToken

	again, err := receiver.ReceiveEvents(ctx, nil)
	if err != nil || len(again.Details) != 0 {
		t.Fatalf("locked event was redelivered: %d events, err %v", len(again.Details), err)
	}

	rel, err := receiver.ReleaseEvents(ctx, []string{token}, nil)
	if err != nil || len(rel.SucceededLockTokens) != 1 {
		t.Fatalf("ReleaseEvents: %+v, %v", rel, err)
	}

	redelivered, err := receiver.ReceiveEvents(ctx, nil)
	if err != nil || len(redelivered.Details) != 1 || *redelivered.Details[0].BrokerProperties.DeliveryCount != 2 {
		t.Fatalf("released event not redelivered with deliveryCount 2: %+v, %v", redelivered, err)
	}

	ack, err := receiver.AcknowledgeEvents(ctx, []string{*redelivered.Details[0].BrokerProperties.LockToken, "bogus"}, nil)
	if err != nil {
		t.Fatalf("AcknowledgeEvents: %v", err)
	}

	if len(ack.SucceededLockTokens) != 1 || len(ack.FailedLockTokens) != 1 || *ack.FailedLockTokens[0].LockToken != "bogus" {
		t.Fatalf("acknowledge result = %+v", ack)
	}

	empty, err := receiver.ReceiveEvents(ctx, nil)
	if err != nil || len(empty.Details) != 0 {
		t.Fatalf("acknowledged event came back: %+v, %v", empty, err)
	}
}

func TestSDKNamespaceAuthAndLifecycle(t *testing.T) {
	ctx := context.Background()
	cf, ts := newEGFactory(t)
	createNamespaceStack(ctx, t, cf)

	sender, _ := namespaceClients(t, ts, "bm90LWEta2V5")
	ev, _ := messaging.NewCloudEvent("/orders", "Order.Created", nil, nil)

	var re *azcore.ResponseError
	if _, err := sender.SendEvent(ctx, &ev, nil); !errors.As(err, &re) || re.StatusCode != http.StatusUnauthorized {
		t.Fatalf("send with a wrong key = %v, want 401", err)
	}

	before, err := cf.NewNamespacesClient().ListSharedAccessKeys(ctx, testRG, "egns", nil)
	if err != nil {
		t.Fatalf("list keys: %v", err)
	}

	regen, err := cf.NewNamespacesClient().BeginRegenerateKey(ctx, testRG, "egns",
		armeventgrid.NamespaceRegenerateKeyRequest{KeyName: to.Ptr("key1")}, nil)
	if err != nil {
		t.Fatalf("regenerate key: %v", err)
	}

	after, err := regen.PollUntilDone(ctx, nil)
	if err != nil || *after.Key1 == *before.Key1 || *after.Key2 != *before.Key2 {
		t.Fatalf("regenerate key1: before %v after %v err %v", before, after, err)
	}

	_, err = cf.NewNamespaceTopicsClient().Get(ctx, testRG, "missing", "orders", nil)
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
		t.Fatalf("topic of a missing namespace = %v, want 404", err)
	}

	del, err := cf.NewNamespacesClient().BeginDelete(ctx, testRG, "egns", nil)
	if err != nil {
		t.Fatalf("delete namespace: %v", err)
	}

	if _, err := del.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("delete poll: %v", err)
	}

	_, err = cf.NewNamespaceTopicEventSubscriptionsClient().Get(ctx, testRG, "egns", "orders", "q1", nil)
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
		t.Fatalf("subscription after namespace delete = %v, want 404", err)
	}
}
