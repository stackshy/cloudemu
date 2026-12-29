package servicebus_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
)

func createNSWith(ctx context.Context, c *armservicebus.NamespacesClient, name string, ns armservicebus.SBNamespace) (
	armservicebus.NamespacesClientCreateOrUpdateResponse, error,
) {
	ns.Location = to.Ptr("eastus")

	poller, err := c.BeginCreateOrUpdate(ctx, rgName, name, ns, nil)
	if err != nil {
		return armservicebus.NamespacesClientCreateOrUpdateResponse{}, err
	}

	return poller.PollUntilDone(ctx, nil)
}

// TestSDKNamespaceSettingsDefaultsAndUpdate covers the namespace properties
// azurerm_servicebus_namespace manages: documented defaults on create, a PUT
// that sets them, and a PATCH that changes one and keeps the rest.
func TestSDKNamespaceSettingsDefaultsAndUpdate(t *testing.T) {
	ts := pubsubServer(t)
	c := newClientFactory(t, ts).NewNamespacesClient()
	ctx := context.Background()

	got, err := createNSWith(ctx, c, "ns-def", armservicebus.SBNamespace{})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	p := got.Properties
	if *p.MinimumTLSVersion != armservicebus.TLSVersionOne2 || *p.PublicNetworkAccess != armservicebus.PublicNetworkAccessEnabled ||
		*p.DisableLocalAuth || *p.ZoneRedundant {
		t.Fatalf("defaults = tls %v access %v disableLocalAuth %v zone %v", *p.MinimumTLSVersion, *p.PublicNetworkAccess,
			*p.DisableLocalAuth, *p.ZoneRedundant)
	}

	if *got.SKU.Name != armservicebus.SKUNameStandard || got.SKU.Capacity != nil {
		t.Fatalf("default sku = %v capacity %v, want Standard without capacity", *got.SKU.Name, got.SKU.Capacity)
	}

	if _, err := createNSWith(ctx, c, "ns-def", armservicebus.SBNamespace{
		SKU: &armservicebus.SBSKU{Name: to.Ptr(armservicebus.SKUNameStandard)},
		Properties: &armservicebus.SBNamespaceProperties{
			MinimumTLSVersion:   to.Ptr(armservicebus.TLSVersionOne1),
			PublicNetworkAccess: to.Ptr(armservicebus.PublicNetworkAccessDisabled),
			DisableLocalAuth:    to.Ptr(true),
		},
	}); err != nil {
		t.Fatalf("update via PUT: %v", err)
	}

	upd, err := c.Update(ctx, rgName, "ns-def", armservicebus.SBNamespaceUpdateParameters{
		Properties: &armservicebus.SBNamespaceUpdateProperties{DisableLocalAuth: to.Ptr(false)},
	}, nil)
	if err != nil {
		t.Fatalf("PATCH: %v", err)
	}

	p = upd.Properties
	if *p.MinimumTLSVersion != armservicebus.TLSVersionOne1 || *p.PublicNetworkAccess != armservicebus.PublicNetworkAccessDisabled ||
		*p.DisableLocalAuth {
		t.Fatalf("after PATCH = tls %v access %v disableLocalAuth %v", *p.MinimumTLSVersion, *p.PublicNetworkAccess, *p.DisableLocalAuth)
	}
}

// TestSDKNamespaceInvalidSettings400 checks the values Service Bus rejects.
func TestSDKNamespaceInvalidSettings400(t *testing.T) {
	ts := pubsubServer(t)
	c := newClientFactory(t, ts).NewNamespacesClient()
	ctx := context.Background()

	cases := map[string]armservicebus.SBNamespace{
		"sku name": {SKU: &armservicebus.SBSKU{Name: to.Ptr(armservicebus.SKUName("Gold"))}},
		"premium capacity": {SKU: &armservicebus.SBSKU{
			Name: to.Ptr(armservicebus.SKUNamePremium), Capacity: to.Ptr[int32](3),
		}},
		"tls": {Properties: &armservicebus.SBNamespaceProperties{MinimumTLSVersion: to.Ptr(armservicebus.TLSVersion("0.9"))}},
		"partitions on standard": {Properties: &armservicebus.SBNamespaceProperties{
			PremiumMessagingPartitions: to.Ptr[int32](2),
		}},
		"public access": {Properties: &armservicebus.SBNamespaceProperties{
			PublicNetworkAccess: to.Ptr(armservicebus.PublicNetworkAccess("Sometimes")),
		}},
	}

	for name, ns := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := createNSWith(ctx, c, "ns-bad", ns)
			wantStatus(t, err, http.StatusBadRequest)
		})
	}

	if _, err := c.Get(ctx, rgName, "ns-bad", nil); err == nil {
		t.Fatal("a rejected PUT must not create the namespace")
	}
}

// TestSDKPremiumNamespace covers Premium capacity and partition defaults and
// the Premium-only maxMessageSizeInKilobytes range.
func TestSDKPremiumNamespace(t *testing.T) {
	ts := pubsubServer(t)
	cf := newClientFactory(t, ts)
	ctx := context.Background()

	got, err := createNSWith(ctx, cf.NewNamespacesClient(), "ns-prem", armservicebus.SBNamespace{
		SKU: &armservicebus.SBSKU{Name: to.Ptr(armservicebus.SKUNamePremium)},
	})
	if err != nil {
		t.Fatalf("create premium: %v", err)
	}

	if *got.SKU.Capacity != 1 || *got.Properties.PremiumMessagingPartitions != 1 {
		t.Fatalf("premium capacity %d partitions %d, want 1 and 1", *got.SKU.Capacity, *got.Properties.PremiumMessagingPartitions)
	}

	queues := cf.NewQueuesClient()

	q, err := queues.CreateOrUpdate(ctx, rgName, "ns-prem", "big", armservicebus.SBQueue{}, nil)
	if err != nil || *q.Properties.MaxMessageSizeInKilobytes != 1024 {
		t.Fatalf("premium queue default max message size: %v %v", err, q.Properties)
	}

	q, err = queues.CreateOrUpdate(ctx, rgName, "ns-prem", "big", armservicebus.SBQueue{
		Properties: &armservicebus.SBQueueProperties{MaxMessageSizeInKilobytes: to.Ptr[int64](102400)},
	}, nil)
	if err != nil || *q.Properties.MaxMessageSizeInKilobytes != 102400 {
		t.Fatalf("premium queue 100 MB: %v", err)
	}

	_, err = queues.CreateOrUpdate(ctx, rgName, "ns-prem", "big", armservicebus.SBQueue{
		Properties: &armservicebus.SBQueueProperties{MaxMessageSizeInKilobytes: to.Ptr[int64](512)},
	}, nil)
	wantStatus(t, err, http.StatusBadRequest)
}

// TestSDKTierLimits covers what Basic and Standard namespaces refuse: topics
// and sessions on Basic, and maxMessageSizeInKilobytes outside Premium.
func TestSDKTierLimits(t *testing.T) {
	ts := pubsubServer(t)
	cf := newClientFactory(t, ts)
	ctx := context.Background()

	if _, err := createNSWith(ctx, cf.NewNamespacesClient(), "ns-basic", armservicebus.SBNamespace{
		SKU: &armservicebus.SBSKU{Name: to.Ptr(armservicebus.SKUNameBasic)},
	}); err != nil {
		t.Fatalf("create basic: %v", err)
	}

	_, err := cf.NewTopicsClient().CreateOrUpdate(ctx, rgName, "ns-basic", "t", armservicebus.SBTopic{}, nil)
	wantStatus(t, err, http.StatusBadRequest)

	if err == nil || !strings.Contains(err.Error(), "Basic") {
		t.Fatalf("topic on Basic error = %v, want it to name the Basic tier", err)
	}

	queues := cf.NewQueuesClient()

	_, err = queues.CreateOrUpdate(ctx, rgName, "ns-basic", "s", armservicebus.SBQueue{
		Properties: &armservicebus.SBQueueProperties{RequiresSession: to.Ptr(true)},
	}, nil)
	wantStatus(t, err, http.StatusBadRequest)

	q, err := queues.CreateOrUpdate(ctx, rgName, "ns-basic", "plain", armservicebus.SBQueue{}, nil)
	if err != nil || *q.Properties.MaxMessageSizeInKilobytes != 256 {
		t.Fatalf("basic queue: %v", err)
	}

	createNS(t, cf.NewNamespacesClient(), rgName, "ns-std", nil)

	_, err = cf.NewTopicsClient().CreateOrUpdate(ctx, rgName, "ns-std", "t", armservicebus.SBTopic{
		Properties: &armservicebus.SBTopicProperties{MaxMessageSizeInKilobytes: to.Ptr[int64](2048)},
	}, nil)
	wantStatus(t, err, http.StatusBadRequest)
}

// TestNamespacePutAsyncOperation checks a namespace PUT carries an
// Azure-AsyncOperation URL that reports Succeeded.
func TestNamespacePutAsyncOperation(t *testing.T) {
	srv, _ := newTestServer(t)

	resp := doRequest(t, srv, http.MethodPut, nsURL()+apiVer, `{"location":"East US"}`)
	_ = readBody(t, resp)

	op := resp.Header.Get("Azure-AsyncOperation")
	if resp.StatusCode != http.StatusCreated || !strings.Contains(op, "/locations/eastus/operationStatuses/") {
		t.Fatalf("PUT = %d, Azure-AsyncOperation %q", resp.StatusCode, op)
	}

	poll := doRequest(t, srv, http.MethodGet, op, "")

	var status struct{ Status string }
	if err := json.Unmarshal([]byte(readBody(t, poll)), &status); err != nil || status.Status != "Succeeded" {
		t.Fatalf("poll = %d %v %+v", poll.StatusCode, err, status)
	}
}
