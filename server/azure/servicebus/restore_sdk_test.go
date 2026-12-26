package servicebus_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestServiceBusAndQueueStorageBothRestore puts a Service Bus queue and a
// Storage queue, both backed by the same provider type, in one export and
// restores it into a fresh server. Each keeps its own message, so the two
// providers are saved under two keys.
func TestServiceBusAndQueueStorageBothRestore(t *testing.T) {
	ctx := context.Background()

	src := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(src))
	t.Cleanup(ts.Close)

	createSBQueue(t, ts, "sb-q")
	sbCall(t, ts, http.MethodPost, "/"+nsName+"/sb-q/messages", "sb-msg", http.StatusCreated)

	store := newStorageQueue(t, ts, "store-q")
	if _, err := store.EnqueueMessage(ctx, "store-msg", nil); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	srcServices, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persisttest.Save(ctx, srcServices, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))

	dstServices, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, dstServices, ps); err != nil {
		t.Fatalf("restore: %v", err)
	}

	ts2 := httptest.NewTLSServer(azureserver.NewFromProvider(dst))
	t.Cleanup(ts2.Close)

	deq, err := storageQueue(t, ts2, "store-q").DequeueMessage(ctx, nil)
	if err != nil {
		t.Fatalf("dequeue after restore: %v", err)
	}

	if len(deq.Messages) != 1 || deq.Messages[0].MessageText == nil || *deq.Messages[0].MessageText != "store-msg" {
		t.Fatalf("storage queue after restore = %+v, want store-msg", deq.Messages)
	}

	if got := sbCall(t, ts2, http.MethodDelete, "/"+nsName+"/sb-q/messages/head", "", http.StatusOK); got != "sb-msg" {
		t.Fatalf("service bus queue after restore = %q, want sb-msg", got)
	}
}

// TestServiceBusAfterRestore restores only the Service Bus provider into a new
// cloud, as a library user does, and drives it with the ARM SDK and the message
// data plane: the namespace, its queue, topic, subscription, rule and keys are
// the provider's state and need no wire handler to come back.
func TestServiceBusAfterRestore(t *testing.T) {
	ctx := context.Background()

	src := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(src))
	t.Cleanup(ts.Close)

	createSBQueue(t, ts, "orders")

	cf := newClientFactory(t, ts)

	if _, err := cf.NewTopicsClient().CreateOrUpdate(ctx, rgName, nsName, "events", armservicebus.SBTopic{}, nil); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	for _, sub := range []string{"all", "eu"} {
		if _, err := cf.NewSubscriptionsClient().CreateOrUpdate(ctx, rgName, nsName, "events", sub, armservicebus.SBSubscription{}, nil); err != nil {
			t.Fatalf("create subscription %s: %v", sub, err)
		}
	}

	rules := cf.NewRulesClient()
	if _, err := rules.CreateOrUpdate(ctx, rgName, nsName, "events", "eu", "only-eu", armservicebus.Rule{
		Properties: &armservicebus.Ruleproperties{SQLFilter: &armservicebus.SQLFilter{SQLExpression: to.Ptr("sys.Label='eu'")}},
	}, nil); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	if _, err := rules.Delete(ctx, rgName, nsName, "events", "eu", "$Default", nil); err != nil {
		t.Fatalf("delete default rule: %v", err)
	}

	sbCall(t, ts, http.MethodPost, "/"+nsName+"/orders/messages", "before", http.StatusCreated)

	keys, err := cf.NewNamespacesClient().ListKeys(ctx, rgName, nsName, "RootManageSharedAccessKey", nil)
	if err != nil {
		t.Fatalf("list keys: %v", err)
	}

	seg, err := snapshottest.Take(ctx, src.ServiceBus, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := cloudemu.NewAzure(config.WithAzureSubscriptions(subID))
	if err := dst.ServiceBus.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	ts2 := httptest.NewTLSServer(azureserver.NewFromProvider(dst))
	t.Cleanup(ts2.Close)
	ensureRG(t, ts2, subID, rgName)

	got, err := newClientFactory(t, ts2).NewNamespacesClient().ListKeys(ctx, rgName, nsName, "RootManageSharedAccessKey", nil)
	if err != nil {
		t.Fatalf("list keys after restore: %v", err)
	}

	if *got.PrimaryConnectionString != *keys.PrimaryConnectionString {
		t.Fatalf("connection string after restore = %s, want %s", *got.PrimaryConnectionString, *keys.PrimaryConnectionString)
	}

	const (
		orders = "/" + nsName + "/orders/messages"
		events = "/" + nsName + "/events"
	)

	sbCall(t, ts2, http.MethodPost, orders, "after", http.StatusCreated)

	for _, want := range []string{"before", "after"} {
		if body := sbCall(t, ts2, http.MethodDelete, orders+"/head", "", http.StatusOK); body != want {
			t.Fatalf("receive after restore = %q, want %q", body, want)
		}
	}

	sbCall(t, ts2, http.MethodPost, events+"/messages", "published", http.StatusCreated)

	if body := sbCall(t, ts2, http.MethodDelete, events+"/subscriptions/all/messages/head", "", http.StatusOK); body != "published" {
		t.Fatalf("subscription receive after restore = %q", body)
	}

	sbCall(t, ts2, http.MethodDelete, events+"/subscriptions/eu/messages/head", "", http.StatusNoContent)
}

// createSBQueue makes the resource group, namespace and queue through the
// Service Bus ARM SDK.
func createSBQueue(t *testing.T, ts *httptest.Server, queue string) {
	t.Helper()

	ensureRG(t, ts, subID, rgName)
	createNS(t, newNamespacesClient(t, ts), rgName, nsName, nil)

	if _, err := newQueuesClient(t, ts).CreateOrUpdate(context.Background(), rgName, nsName, queue,
		armservicebus.SBQueue{}, nil); err != nil {
		t.Fatalf("create queue %s: %v", queue, err)
	}
}

// newStorageQueue creates a Storage queue through azqueue and returns its client.
func newStorageQueue(t *testing.T, ts *httptest.Server, queue string) *azqueue.QueueClient {
	t.Helper()

	svc, err := azqueue.NewServiceClientWithNoCredential(ts.URL+"/", &azqueue.ClientOptions{ClientOptions: tlsOpts(ts)})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.CreateQueue(context.Background(), queue, nil); err != nil {
		t.Fatalf("create storage queue %s: %v", queue, err)
	}

	return storageQueue(t, ts, queue)
}

func storageQueue(t *testing.T, ts *httptest.Server, queue string) *azqueue.QueueClient {
	t.Helper()

	qc, err := azqueue.NewQueueClientWithNoCredential(ts.URL+"/"+queue, &azqueue.ClientOptions{ClientOptions: tlsOpts(ts)})
	if err != nil {
		t.Fatal(err)
	}

	return qc
}

func tlsOpts(ts *httptest.Server) policy.ClientOptions {
	return policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}}
}

// sbCall sends a Service Bus data-plane request and returns the body.
func sbCall(t *testing.T, ts *httptest.Server, method, path, body string, want int) string {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer resp.Body.Close()

	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, out, want)
	}

	return string(out)
}
