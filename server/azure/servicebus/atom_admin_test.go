package servicebus_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	atomTestSub = "00000000-0000-0000-0000-000000000000"
	atomTestRG  = "rg1"
	atomTestNS  = "nsatom1"
	atomHost    = atomTestNS + ".servicebus.windows.net"
)

func newAtomServer(t *testing.T) *httptest.Server {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(atomTestSub))))
	t.Cleanup(ts.Close)

	armDo(t, ts, http.MethodPut, "/subscriptions/"+atomTestSub+"/resourceGroups/"+atomTestRG+"?api-version=2021-04-01",
		`{"location":"eastus"}`, http.StatusCreated)
	armDo(t, ts, http.MethodPut,
		"/subscriptions/"+atomTestSub+"/resourceGroups/"+atomTestRG+"/providers/Microsoft.ServiceBus/namespaces/"+atomTestNS+"?api-version=2022-10-01-preview",
		`{"location":"eastus","sku":{"name":"Standard"}}`, http.StatusCreated)

	return ts
}

func armDo(t *testing.T, ts *httptest.Server, method, path, body string, wantStatus int) string {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Authorization", "Bearer x")
	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, wantStatus, string(out))
	}

	return string(out)
}

func atomDo(t *testing.T, ts *httptest.Server, host, method, path, body string, headers map[string]string, wantStatus int) (*http.Response, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Host = host
	req.Header.Set("Authorization", "Bearer x")

	if body != "" {
		req.Header.Set("Content-Type", "application/atom+xml;type=entry;charset=utf-8")
	}

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s https://%s%s = %d, want %d: %s", method, host, path, resp.StatusCode, wantStatus, string(out))
	}

	return resp, string(out)
}

const (
	queueEntryXML = `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<QueueDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<MaxDeliveryCount>5</MaxDeliveryCount></QueueDescription></content></entry>`
	queueUpdateXML = `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<QueueDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<MaxDeliveryCount>9</MaxDeliveryCount></QueueDescription></content></entry>`
	topicEntryXML = `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<TopicDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect"/></content></entry>`
	subEntryXML = `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<SubscriptionDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<MaxDeliveryCount>4</MaxDeliveryCount></SubscriptionDescription></content></entry>`
	ruleEntryXML = `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<RuleDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<Filter xmlns:i="http://www.w3.org/2001/XMLSchema-instance" i:type="SqlFilter">` +
		`<SqlExpression>env = 'prod'</SqlExpression></Filter></RuleDescription></content></entry>`
)

func TestAtomAdminIssue2516AndCoexistence(t *testing.T) {
	ts := newAtomServer(t)

	// Exact issue #2516 repro: PUT queue via Atom on *.servicebus.windows.net.
	resp, body := atomDo(t, ts, atomHost, http.MethodPut, "/atomq1?api-version=2021-05", queueEntryXML, nil, http.StatusCreated)
	if resp.Header.Get("x-ms-version") != "" {
		t.Fatalf("unexpected Storage x-ms-version header: %q", resp.Header.Get("x-ms-version"))
	}

	if !strings.Contains(body, "<QueueDescription") || !strings.Contains(body, "<MaxDeliveryCount>5</MaxDeliveryCount>") {
		t.Fatalf("unexpected queue create body: %s", body)
	}

	// Visible in ARM queues list and Atom $Resources/queues.
	armList := armDo(t, ts, http.MethodGet,
		"/subscriptions/"+atomTestSub+"/resourceGroups/"+atomTestRG+"/providers/Microsoft.ServiceBus/namespaces/"+atomTestNS+"/queues?api-version=2022-10-01-preview",
		"", http.StatusOK)
	if !strings.Contains(armList, `"atomq1"`) {
		t.Fatalf("ARM queue list missing atomq1: %s", armList)
	}

	_, atomFeed := atomDo(t, ts, atomHost, http.MethodGet, "/$Resources/queues?api-version=2021-05", "", nil, http.StatusOK)
	if !strings.Contains(atomFeed, "<title type=\"text\">atomq1</title>") {
		t.Fatalf("$Resources/queues missing atomq1: %s", atomFeed)
	}

	// NOT created in Queue Storage.
	_, sqList := atomDo(t, ts, atomTestNS+".queue.core.windows.net", http.MethodGet, "/?comp=list", "", nil, http.StatusOK)
	if strings.Contains(sqList, "atomq1") {
		t.Fatalf("atomq1 leaked into Storage queue list: %s", sqList)
	}

	// Namespace info.
	_, nsBody := atomDo(t, ts, atomHost, http.MethodGet, "/?api-version=2021-05", "", nil, http.StatusOK)
	if !strings.Contains(nsBody, "<NamespaceInfo") || !strings.Contains(nsBody, "<Name>"+atomTestNS+"</Name>") {
		t.Fatalf("unexpected namespace info: %s", nsBody)
	}

	// Conflict on duplicate create; If-Match updates to 9.
	atomDo(t, ts, atomHost, http.MethodPut, "/atomq1?api-version=2021-05", queueEntryXML, nil, http.StatusConflict)
	_, updated := atomDo(t, ts, atomHost, http.MethodPut, "/atomq1?api-version=2021-05", queueUpdateXML,
		map[string]string{"If-Match": "*"}, http.StatusOK)
	if !strings.Contains(updated, "<MaxDeliveryCount>9</MaxDeliveryCount>") {
		t.Fatalf("queue update body missing MaxDeliveryCount=9: %s", updated)
	}

	// Send via data plane and verify live MessageCount in Atom GET.
	atomDo(t, ts, atomHost, http.MethodPost, "/atomq1/messages", "hello",
		map[string]string{"Content-Type": "text/plain"}, http.StatusCreated)
	_, gotQueue := atomDo(t, ts, atomHost, http.MethodGet, "/atomq1?api-version=2021-05", "", nil, http.StatusOK)
	if !strings.Contains(gotQueue, "<d2p1:ActiveMessageCount>1</d2p1:ActiveMessageCount>") {
		t.Fatalf("expected active count 1: %s", gotQueue)
	}

	// Hierarchical queue name + $skip/$top pagination.
	atomDo(t, ts, atomHost, http.MethodPut, "/orders/incoming?api-version=2021-05", queueEntryXML, nil, http.StatusCreated)
	_, paged := atomDo(t, ts, atomHost, http.MethodGet, "/$Resources/Queues?$skip=1&$top=1", "", nil, http.StatusOK)
	if !strings.Contains(paged, "orders/incoming") || strings.Contains(paged, "<title type=\"text\">atomq1</title>") {
		t.Fatalf("unexpected paged feed: %s", paged)
	}

	// Topic, subscription and rule CRUD.
	atomDo(t, ts, atomHost, http.MethodPut, "/events?api-version=2021-05", topicEntryXML, nil, http.StatusCreated)
	_, topics := atomDo(t, ts, atomHost, http.MethodGet, "/$Resources/Topics", "", nil, http.StatusOK)
	if !strings.Contains(topics, "<TopicDescription") {
		t.Fatalf("expected TopicDescription in feed: %s", topics)
	}

	atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/sub1", subEntryXML, nil, http.StatusCreated)
	atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/sub1/Rules/prod", ruleEntryXML, nil, http.StatusCreated)
	_, rules := atomDo(t, ts, atomHost, http.MethodGet, "/events/Subscriptions/sub1/Rules", "", nil, http.StatusOK)
	if !strings.Contains(rules, "env = &#39;prod&#39;") && !strings.Contains(rules, "env = 'prod'") {
		t.Fatalf("expected rule expression in feed: %s", rules)
	}

	// Notification Hubs registrations path stays on Notification Hubs (404 missing hub, not Atom queue).
	_, nhBody := atomDo(t, ts, atomHost, http.MethodGet, "/hub1/registrations?api-version=2015-01", "", nil, http.StatusNotFound)
	if !strings.Contains(nhBody, "notification hub") {
		t.Fatalf("Notification Hubs route was shadowed: %s", nhBody)
	}

	// Delete queue and verify second delete returns 404.
	atomDo(t, ts, atomHost, http.MethodDelete, "/atomq1?api-version=2021-05", "", nil, http.StatusOK)
	atomDo(t, ts, atomHost, http.MethodDelete, "/atomq1?api-version=2021-05", "", nil, http.StatusNotFound)
}
