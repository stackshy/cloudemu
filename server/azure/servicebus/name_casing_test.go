package servicebus_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
)

// TestSDKEntityNamesIgnoreCase follows the steps of issue #2768 with the ARM
// SDK: entities created in one casing are found in another, and every answer
// carries the names and ids they were created with.
func TestSDKEntityNamesIgnoreCase(t *testing.T) {
	ts := pubsubServer(t)
	cf := newClientFactory(t, ts)
	ctx := context.Background()

	createNS(t, cf.NewNamespacesClient(), rgName, nsName, nil)

	prefix := "/subscriptions/" + subID + "/resourceGroups/" + rgName +
		"/providers/Microsoft.ServiceBus/namespaces/" + nsName

	qc := cf.NewQueuesClient()
	if _, err := qc.CreateOrUpdate(ctx, rgName, nsName, "src", armservicebus.SBQueue{}, nil); err != nil {
		t.Fatalf("create queue src: %v", err)
	}

	q, err := qc.Get(ctx, rgName, nsName, "SRC", nil)
	if err != nil {
		t.Fatalf("get queue SRC: %v", err)
	}

	assertNameID(t, "queue", q.Name, q.ID, "src", prefix+"/queues/src")

	if _, err := qc.CreateOrUpdateAuthorizationRule(ctx, rgName, nsName, "src", "send",
		rights(armservicebus.AccessRightsSend), nil); err != nil {
		t.Fatalf("create queue rule: %v", err)
	}

	qr, err := qc.GetAuthorizationRule(ctx, rgName, nsName, "Src", "send", nil)
	if err != nil {
		t.Fatalf("get queue rule under Src: %v", err)
	}

	assertNameID(t, "queue rule", qr.Name, qr.ID, "send", prefix+"/queues/src/authorizationRules/send")

	tc := cf.NewTopicsClient()
	if _, err := tc.CreateOrUpdate(ctx, rgName, nsName, "Events", armservicebus.SBTopic{}, nil); err != nil {
		t.Fatalf("create topic Events: %v", err)
	}

	if _, err := cf.NewSubscriptionsClient().CreateOrUpdate(ctx, rgName, nsName, "events", "All",
		armservicebus.SBSubscription{}, nil); err != nil {
		t.Fatalf("create subscription All under events: %v", err)
	}

	sub, err := cf.NewSubscriptionsClient().Get(ctx, rgName, nsName, "EVENTS", "all", nil)
	if err != nil {
		t.Fatalf("get subscription all under EVENTS: %v", err)
	}

	assertNameID(t, "subscription", sub.Name, sub.ID, "All", prefix+"/topics/Events/subscriptions/All")

	rc := cf.NewRulesClient()
	if _, err := rc.CreateOrUpdate(ctx, rgName, nsName, "events", "all", "OnlyEU", armservicebus.Rule{
		Properties: &armservicebus.Ruleproperties{
			FilterType: to.Ptr(armservicebus.FilterTypeSQLFilter),
			SQLFilter:  &armservicebus.SQLFilter{SQLExpression: to.Ptr("region = 'eu'")},
		},
	}, nil); err != nil {
		t.Fatalf("create rule OnlyEU: %v", err)
	}

	rule, err := rc.Get(ctx, rgName, nsName, "EVENTS", "ALL", "onlyeu", nil)
	if err != nil {
		t.Fatalf("get rule onlyeu: %v", err)
	}

	assertNameID(t, "rule", rule.Name, rule.ID, "OnlyEU", prefix+"/topics/Events/subscriptions/All/rules/OnlyEU")

	if _, err := qc.Delete(ctx, rgName, nsName, "sRc", nil); err != nil {
		t.Fatalf("delete queue sRc: %v", err)
	}

	_, err = qc.Get(ctx, rgName, nsName, "src", nil)
	wantStatus(t, err, http.StatusNotFound)
}

// TestEntityNamesIgnoreCaseOnDataPlane sends to a queue and receives from it
// with names in other casings than it was created with.
func TestEntityNamesIgnoreCaseOnDataPlane(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	if r := doRequest(t, srv, http.MethodPut, queueURL("src")+apiVer, `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("PUT queue src = %d, body: %s", r.StatusCode, readBody(t, r))
	}

	send := doRequest(t, srv, http.MethodPost, "/"+nsName+"/Src/messages", "hello")
	if send.StatusCode != http.StatusCreated {
		t.Fatalf("send to Src = %d, want 201, body: %s", send.StatusCode, readBody(t, send))
	}

	_ = send.Body.Close()

	rcv := doRequest(t, srv, http.MethodDelete, "/"+nsName+"/SRC/messages/head", "")
	if body := readBody(t, rcv); rcv.StatusCode != http.StatusOK || body != "hello" {
		t.Fatalf("receive from SRC = %d %q, want 200 hello", rcv.StatusCode, body)
	}
}

func assertNameID(t *testing.T, what string, name, id *string, wantName, wantID string) {
	t.Helper()

	deref := func(s *string) string {
		if s == nil {
			return "<nil>"
		}

		return *s
	}

	if deref(name) != wantName || deref(id) != wantID {
		t.Fatalf("%s name, id = %s, %s; want %s, %s", what, deref(name), deref(id), wantName, wantID)
	}
}
