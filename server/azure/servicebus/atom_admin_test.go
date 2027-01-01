package servicebus_test

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus/admin"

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

	// Namespace info lives at /$namespaceinfo; GET / returns root discovery feed.
	_, nsBody := atomDo(t, ts, atomHost, http.MethodGet, "/$namespaceinfo?api-version=2021-05", "", nil, http.StatusOK)
	if !strings.Contains(nsBody, "<NamespaceInfo") || !strings.Contains(nsBody, "<Name>"+atomTestNS+"</Name>") {
		t.Fatalf("unexpected namespace info: %s", nsBody)
	}

	_, rootFeed := atomDo(t, ts, atomHost, http.MethodGet, "/?api-version=2021-05", "", nil, http.StatusOK)
	if !strings.Contains(rootFeed, "<feed") || !strings.Contains(rootFeed, "<title type=\"text\">atomq1</title>") {
		t.Fatalf("unexpected root discovery feed: %s", rootFeed)
	}

	// Conflict on duplicate create (XML Error envelope); If-Match updates to 9.
	conflictResp, conflictBody := atomDo(t, ts, atomHost, http.MethodPut, "/atomq1?api-version=2021-05", queueEntryXML, nil, http.StatusConflict)
	assertAtomXMLError(t, conflictResp, conflictBody, http.StatusConflict)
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

	// Hierarchical queue names, message send preserving slashes, prefix discovery feed + $skip/$top across 3 queues.
	atomDo(t, ts, atomHost, http.MethodPut, "/orders/incoming?api-version=2021-05", queueEntryXML, nil, http.StatusCreated)
	atomDo(t, ts, atomHost, http.MethodPut, "/orders/outgoing?api-version=2021-05", queueEntryXML, nil, http.StatusCreated)

	atomDo(t, ts, atomHost, http.MethodPost, "/orders/incoming/messages", "nested-msg",
		map[string]string{"Content-Type": "text/plain"}, http.StatusCreated)
	_, gotNested := atomDo(t, ts, atomHost, http.MethodGet, "/orders/incoming?api-version=2021-05", "", nil, http.StatusOK)
	if !strings.Contains(gotNested, "<d2p1:ActiveMessageCount>1</d2p1:ActiveMessageCount>") {
		t.Fatalf("expected active count 1 on hierarchical queue: %s", gotNested)
	}

	_, prefixFeed := atomDo(t, ts, atomHost, http.MethodGet, "/orders?api-version=2021-05", "", nil, http.StatusOK)
	if !strings.Contains(prefixFeed, "<feed") || !strings.Contains(prefixFeed, "orders/incoming") ||
		!strings.Contains(prefixFeed, "orders/outgoing") || strings.Contains(prefixFeed, "atomq1") {
		t.Fatalf("unexpected prefix discovery feed: %s", prefixFeed)
	}

	_, paged := atomDo(t, ts, atomHost, http.MethodGet, "/$Resources/Queues?$skip=1&$top=1", "", nil, http.StatusOK)
	if !strings.Contains(paged, "orders/incoming") || strings.Contains(paged, "<title type=\"text\">atomq1</title>") ||
		strings.Contains(paged, "orders/outgoing") {
		t.Fatalf("unexpected paged feed: %s", paged)
	}

	// Queue names containing "messages" or "sessions" substrings stay on Atom admin.
	const archiveQueueXML = `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<QueueDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<MaxDeliveryCount>7</MaxDeliveryCount></QueueDescription></content></entry>`

	for _, path := range []string{"/messages-archive?api-version=2021-05", "/sessions-archive?api-version=2021-05"} {
		_, putBody := atomDo(t, ts, atomHost, http.MethodPut, path, archiveQueueXML, nil, http.StatusCreated)
		if !strings.Contains(putBody, "<QueueDescription") || !strings.Contains(putBody, "<MaxDeliveryCount>7</MaxDeliveryCount>") {
			t.Fatalf("PUT %s did not return Atom QueueDescription with MaxDeliveryCount=7: %s", path, putBody)
		}

		_, getBody := atomDo(t, ts, atomHost, http.MethodGet, path, "", nil, http.StatusOK)
		if !strings.Contains(getBody, "<QueueDescription") || !strings.Contains(getBody, "<MaxDeliveryCount>7</MaxDeliveryCount>") {
			t.Fatalf("GET %s did not return Atom QueueDescription with MaxDeliveryCount=7: %s", path, getBody)
		}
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

	// Delete queue and verify second delete returns 404 XML Error envelope.
	atomDo(t, ts, atomHost, http.MethodDelete, "/atomq1?api-version=2021-05", "", nil, http.StatusOK)
	notFoundResp, notFoundBody := atomDo(t, ts, atomHost, http.MethodDelete, "/atomq1?api-version=2021-05", "", nil, http.StatusNotFound)
	assertAtomXMLError(t, notFoundResp, notFoundBody, http.StatusNotFound)

	// Unsupported root element descriptions are rejected on subscription and rule PUT.
	subBadRootResp, subBadRootBody := atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/badroot", archiveQueueXML, nil, http.StatusBadRequest)
	assertAtomXMLError(t, subBadRootResp, subBadRootBody, http.StatusBadRequest)
	ruleBadRootResp, ruleBadRootBody := atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/sub1/Rules/badroot", archiveQueueXML, nil, http.StatusBadRequest)
	assertAtomXMLError(t, ruleBadRootResp, ruleBadRootBody, http.StatusBadRequest)

	// Ancestor-declared namespaces on <entry> work for SubscriptionDescription and RuleDescription.
	nsSubXML := `<entry xmlns="http://www.w3.org/2005/Atom" ` +
		`xmlns:sb="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<content type="application/xml"><sb:SubscriptionDescription>` +
		`<sb:MaxDeliveryCount>6</sb:MaxDeliveryCount></sb:SubscriptionDescription></content></entry>`
	_, nsSubBody := atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/nssub", nsSubXML, nil, http.StatusCreated)
	if !strings.Contains(nsSubBody, "<MaxDeliveryCount>6</MaxDeliveryCount>") {
		t.Fatalf("ancestor-ns subscription body = %s, want MaxDeliveryCount=6", nsSubBody)
	}

	nsRuleXML := `<entry xmlns="http://www.w3.org/2005/Atom" ` +
		`xmlns:sb="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect" ` +
		`xmlns:i="http://www.w3.org/2001/XMLSchema-instance">` +
		`<content type="application/xml"><sb:RuleDescription>` +
		`<sb:Filter i:type="SqlFilter"><sb:SqlExpression>env = 'stage'</sb:SqlExpression></sb:Filter>` +
		`</sb:RuleDescription></content></entry>`
	_, nsRuleBody := atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/nssub/Rules/nsrule", nsRuleXML, nil, http.StatusCreated)
	if !strings.Contains(nsRuleBody, "stage") {
		t.Fatalf("ancestor-ns rule body = %s, want stage", nsRuleBody)
	}

	// Truncated and mismatched Atom envelopes fail with 400 Atom XML and leave state unchanged.
	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{
			name: "queue-truncated",
			path: "/truncq?api-version=2021-05",
			body: `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
				`<QueueDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect"/>`,
		},
		{
			name: "topic-mismatched",
			path: "/badtopic?api-version=2021-05",
			body: `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
				`<TopicDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect"/></wrong></entry>`,
		},
		{
			name: "sub-truncated",
			path: "/events/Subscriptions/truncsub",
			body: `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
				`<SubscriptionDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect"/>`,
		},
		{
			name: "rule-mismatched",
			path: "/events/Subscriptions/sub1/Rules/badrule",
			body: `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
				`<RuleDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect"/></content></wrong>`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badResp, badBody := atomDo(t, ts, atomHost, http.MethodPut, tc.path, tc.body, nil, http.StatusBadRequest)
			assertAtomXMLError(t, badResp, badBody, http.StatusBadRequest)
			atomDo(t, ts, atomHost, http.MethodGet, tc.path, "", nil, http.StatusNotFound)
		})
	}

	// Unsupported SQL parameters, non-string correlation properties, and unknown filter type return 501 Atom XML.
	badSQLParams := `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<RuleDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<Filter xmlns:i="http://www.w3.org/2001/XMLSchema-instance" i:type="SqlFilter">` +
		`<SqlExpression>env = @e</SqlExpression><Parameters><KeyValueOfstringanyType><Key>@e</Key><Value>prod</Value></KeyValueOfstringanyType></Parameters>` +
		`</Filter></RuleDescription></content></entry>`
	sqlParamsResp, sqlParamsBody := atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/sub1/Rules/sqlparams", badSQLParams, nil, http.StatusNotImplemented)
	assertAtomXMLError(t, sqlParamsResp, sqlParamsBody, http.StatusNotImplemented)

	badCorrType := `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<RuleDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<Filter xmlns:i="http://www.w3.org/2001/XMLSchema-instance" i:type="CorrelationFilter">` +
		`<Properties><KeyValueOfstringanyType><Key>n</Key><Value xmlns:d5p1="http://www.w3.org/2001/XMLSchema" i:type="d5p1:int">7</Value></KeyValueOfstringanyType></Properties>` +
		`</Filter></RuleDescription></content></entry>`
	corrResp, corrBody := atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/sub1/Rules/corrint", badCorrType, nil, http.StatusNotImplemented)
	assertAtomXMLError(t, corrResp, corrBody, http.StatusNotImplemented)

	badFilterType := `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<RuleDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<Filter xmlns:i="http://www.w3.org/2001/XMLSchema-instance" i:type="UnsupportedFilter"/>` +
		`</RuleDescription></content></entry>`
	filterResp, filterBody := atomDo(t, ts, atomHost, http.MethodPut, "/events/Subscriptions/sub1/Rules/badtype", badFilterType, nil, http.StatusNotImplemented)
	assertAtomXMLError(t, filterResp, filterBody, http.StatusNotImplemented)
}

func TestAtomHostSessionSettlementLocation(t *testing.T) {
	ts := newAtomServer(t)

	sessQueueXML := `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<QueueDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect">` +
		`<RequiresSession>true</RequiresSession></QueueDescription></content></entry>`
	atomDo(t, ts, atomHost, http.MethodPut, "/sq?api-version=2021-05", sessQueueXML, nil, http.StatusCreated)
	atomDo(t, ts, atomHost, http.MethodPost, "/sq/messages", "hello-session",
		map[string]string{"BrokerProperties": `{"SessionId":"s1"}`}, http.StatusCreated)

	recvResp, _ := atomDo(t, ts, atomHost, http.MethodPost, "/sq/sessions/head", "", nil, http.StatusCreated)
	loc := recvResp.Header.Get("Location")
	if loc == "" {
		t.Fatal("missing Location header on session peek-lock receive")
	}

	parsed, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse Location %q: %v", loc, err)
	}

	if !strings.HasPrefix(parsed.Path, "/sq/messages/") {
		t.Fatalf("session Location path = %q, want prefix /sq/messages/", parsed.Path)
	}

	atomDo(t, ts, atomHost, http.MethodDelete, parsed.Path, "", nil, http.StatusOK)
}

func assertAtomXMLError(t *testing.T, resp *http.Response, body string, wantCode int) {
	t.Helper()

	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/xml") {
		t.Fatalf("error Content-Type = %q, want application/xml; body=%s", ct, body)
	}

	var env struct {
		Code   int    `xml:"Code"`
		Detail string `xml:"Detail"`
	}
	if err := xml.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("error body is not valid XML (%v): %s", err, body)
	}

	if env.Code != wantCode || env.Detail == "" {
		t.Fatalf("XML error = %+v, want Code=%d and non-empty Detail", env, wantCode)
	}
}

func TestAtomAdminEnforcedAuthReturnsXMLError(t *testing.T) {
	p := cloudemu.NewAzure(config.WithAzureSubscriptions(atomTestSub), config.WithEnforceAuth())
	ts := httptest.NewTLSServer(azureserver.New(azureserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL+"/$Resources/Queues?api-version=2021-05", nil)
	if err != nil {
		t.Fatal(err)
	}

	req.Host = atomHost

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d: %s", resp.StatusCode, http.StatusUnauthorized, string(raw))
	}

	if resp.Header.Get("WWW-Authenticate") == "" {
		t.Fatal("missing WWW-Authenticate header on 401")
	}

	assertAtomXMLError(t, resp, string(raw), http.StatusUnauthorized)
	if !strings.Contains(string(raw), strconv.Itoa(http.StatusUnauthorized)) {
		t.Fatalf("expected 401 in XML body: %s", string(raw))
	}
}

type atomHostRewriteTransport struct {
	base   http.RoundTripper
	target string
	host   string
}

func (tr atomHostRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Host = tr.host
	clone.URL.Host = tr.target

	return tr.base.RoundTrip(clone)
}

func newAtomAdminClient(t *testing.T, ts *httptest.Server) *admin.Client {
	t.Helper()

	connStr := "Endpoint=sb://" + atomHost + "/;SharedAccessKeyName=RootManageSharedAccessKey;SharedAccessKey=dGVzdGtleQ=="
	client, err := admin.NewClientFromConnectionString(connStr, &admin.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Transport: &http.Client{
				Transport: atomHostRewriteTransport{
					base:   ts.Client().Transport,
					target: ts.Listener.Addr().String(),
					host:   atomHost,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("admin.NewClientFromConnectionString: %v", err)
	}

	return client
}

func TestAtomAdminSDKRoundTrip(t *testing.T) {
	ts := newAtomServer(t)
	client := newAtomAdminClient(t, ts)
	ctx := context.Background()

	nsResp, err := client.GetNamespaceProperties(ctx, nil)
	if err != nil || nsResp.Name != atomTestNS || nsResp.SKU != "Standard" {
		t.Fatalf("GetNamespaceProperties = (%+v, %v), want Name=%s SKU=Standard", nsResp, err, atomTestNS)
	}

	qProps := &admin.QueueProperties{MaxDeliveryCount: to.Ptr[int32](6), UserMetadata: to.Ptr("q-meta")}
	if _, err := client.CreateQueue(ctx, "sdk-atom-q", &admin.CreateQueueOptions{Properties: qProps}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	gotQ, err := client.GetQueue(ctx, "sdk-atom-q", nil)
	if err != nil || gotQ.MaxDeliveryCount == nil || *gotQ.MaxDeliveryCount != 6 ||
		gotQ.UserMetadata == nil || *gotQ.UserMetadata != "q-meta" {
		t.Fatalf("GetQueue = (%+v, %v)", gotQ, err)
	}

	gotQ.MaxDeliveryCount = to.Ptr[int32](8)
	if _, err := client.UpdateQueue(ctx, "sdk-atom-q", gotQ.QueueProperties, nil); err != nil {
		t.Fatalf("UpdateQueue: %v", err)
	}

	atomDo(t, ts, atomHost, http.MethodPost, "/sdk-atom-q/messages", "hi",
		map[string]string{"Content-Type": "text/plain"}, http.StatusCreated)

	rtQ, err := client.GetQueueRuntimeProperties(ctx, "sdk-atom-q", nil)
	if err != nil || rtQ.ActiveMessageCount != 1 || rtQ.CreatedAt.IsZero() {
		t.Fatalf("GetQueueRuntimeProperties = (%+v, %v)", rtQ, err)
	}

	assertSDKQueuePager(t, ctx, client)
	assertSDKTopicSubAndRules(t, ctx, client)

	if _, err := client.DeleteQueue(ctx, "sdk-atom-q", nil); err != nil {
		t.Fatalf("DeleteQueue: %v", err)
	}
}

func assertSDKQueuePager(t *testing.T, ctx context.Context, client *admin.Client) {
	t.Helper()

	qPager := client.NewListQueuesPager(nil)
	found := false

	for qPager.More() {
		page, err := qPager.NextPage(ctx)
		if err != nil {
			t.Fatalf("ListQueues: %v", err)
		}

		for _, q := range page.Queues {
			if q.QueueName == "sdk-atom-q" {
				found = true
			}
		}
	}

	if !found {
		t.Fatal("ListQueues did not return sdk-atom-q")
	}

	rtPager := client.NewListQueuesRuntimePropertiesPager(nil)
	foundRT := false

	for rtPager.More() {
		page, err := rtPager.NextPage(ctx)
		if err != nil {
			t.Fatalf("ListQueuesRuntimeProperties: %v", err)
		}

		for _, q := range page.QueueRuntimeProperties {
			if q.QueueName == "sdk-atom-q" && q.ActiveMessageCount == 1 {
				foundRT = true
			}
		}
	}

	if !foundRT {
		t.Fatal("ListQueuesRuntimeProperties did not return sdk-atom-q with ActiveMessageCount=1")
	}
}

func assertSDKTopicSubAndRules(t *testing.T, ctx context.Context, client *admin.Client) {
	t.Helper()

	if _, err := client.CreateTopic(ctx, "sdk-atom-t", &admin.CreateTopicOptions{
		Properties: &admin.TopicProperties{UserMetadata: to.Ptr("t-meta")},
	}); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if gotT, err := client.GetTopic(ctx, "sdk-atom-t", nil); err != nil || gotT.UserMetadata == nil || *gotT.UserMetadata != "t-meta" {
		t.Fatalf("GetTopic = (%+v, %v)", gotT, err)
	}

	if rtT, err := client.GetTopicRuntimeProperties(ctx, "sdk-atom-t", nil); err != nil || rtT.CreatedAt.IsZero() {
		t.Fatalf("GetTopicRuntimeProperties = (%+v, %v)", rtT, err)
	}

	if _, err := client.CreateSubscription(ctx, "sdk-atom-t", "sub1", &admin.CreateSubscriptionOptions{
		Properties: &admin.SubscriptionProperties{
			UserMetadata: to.Ptr("s-meta"),
			DefaultRule:  &admin.RuleProperties{Name: "$Default", Filter: &admin.FalseFilter{}},
		},
	}); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}

	if gotS, err := client.GetSubscription(ctx, "sdk-atom-t", "sub1", nil); err != nil || gotS.UserMetadata == nil || *gotS.UserMetadata != "s-meta" {
		t.Fatalf("GetSubscription = (%+v, %v)", gotS, err)
	}

	if defRule, err := client.GetRule(ctx, "sdk-atom-t", "sub1", "$Default", nil); err != nil {
		t.Fatalf("GetRule($Default): %v", err)
	} else if _, ok := defRule.Filter.(*admin.FalseFilter); !ok {
		t.Fatalf("$Default rule filter = %#v, want *admin.FalseFilter", defRule.Filter)
	}

	if rtS, err := client.GetSubscriptionRuntimeProperties(ctx, "sdk-atom-t", "sub1", nil); err != nil || rtS.CreatedAt.IsZero() {
		t.Fatalf("GetSubscriptionRuntimeProperties = (%+v, %v)", rtS, err)
	}

	rules := []struct {
		name   string
		filter admin.RuleFilter
		action admin.RuleAction
	}{
		{
			name:   "sql",
			filter: &admin.SQLFilter{Expression: "env = 'prod'"},
			action: &admin.SQLAction{Expression: "SET tier = 'gold'"},
		},
		{
			name: "corr",
			filter: &admin.CorrelationFilter{
				CorrelationID:         to.Ptr("cid-1"),
				Subject:               to.Ptr("orders"),
				ApplicationProperties: map[string]any{"env": "prod"},
			},
		},
		{name: "allowall", filter: &admin.TrueFilter{}},
		{name: "denynone", filter: &admin.FalseFilter{}},
	}

	for _, tc := range rules {
		if _, err := client.CreateRule(ctx, "sdk-atom-t", "sub1", &admin.CreateRuleOptions{
			Name: to.Ptr(tc.name), Filter: tc.filter, Action: tc.action,
		}); err != nil {
			t.Fatalf("CreateRule(%s): %v", tc.name, err)
		}
	}

	gotSQL, err := client.GetRule(ctx, "sdk-atom-t", "sub1", "sql", nil)
	if err != nil {
		t.Fatalf("GetRule(sql): %v", err)
	}

	if sf, ok := gotSQL.Filter.(*admin.SQLFilter); !ok || sf.Expression != "env = 'prod'" {
		t.Fatalf("sql filter = %#v", gotSQL.Filter)
	}

	if sa, ok := gotSQL.Action.(*admin.SQLAction); !ok || sa.Expression != "SET tier = 'gold'" {
		t.Fatalf("sql action = %#v", gotSQL.Action)
	}

	gotCorr, err := client.GetRule(ctx, "sdk-atom-t", "sub1", "corr", nil)
	if err != nil {
		t.Fatalf("GetRule(corr): %v", err)
	}

	cf, ok := gotCorr.Filter.(*admin.CorrelationFilter)
	if !ok || cf.CorrelationID == nil || *cf.CorrelationID != "cid-1" ||
		cf.Subject == nil || *cf.Subject != "orders" || cf.ApplicationProperties["env"] != "prod" {
		t.Fatalf("corr filter = %#v", gotCorr.Filter)
	}

	gotTrue, err := client.GetRule(ctx, "sdk-atom-t", "sub1", "allowall", nil)
	if err != nil {
		t.Fatalf("GetRule(allowall): %v", err)
	}

	if _, ok := gotTrue.Filter.(*admin.TrueFilter); !ok {
		t.Fatalf("allowall filter = %#v, want *admin.TrueFilter", gotTrue.Filter)
	}

	gotFalse, err := client.GetRule(ctx, "sdk-atom-t", "sub1", "denynone", nil)
	if err != nil {
		t.Fatalf("GetRule(denynone): %v", err)
	}

	if _, ok := gotFalse.Filter.(*admin.FalseFilter); !ok {
		t.Fatalf("denynone filter = %#v, want *admin.FalseFilter", gotFalse.Filter)
	}

	if _, err := client.DeleteRule(ctx, "sdk-atom-t", "sub1", "sql", nil); err != nil {
		t.Fatalf("DeleteRule: %v", err)
	}

	if _, err := client.DeleteSubscription(ctx, "sdk-atom-t", "sub1", nil); err != nil {
		t.Fatalf("DeleteSubscription: %v", err)
	}

	if _, err := client.DeleteTopic(ctx, "sdk-atom-t", nil); err != nil {
		t.Fatalf("DeleteTopic: %v", err)
	}
}

func TestAtomAdminCustomDefaultRuleAndARMFilterlessRules(t *testing.T) {
	ts := newAtomServer(t)
	client := newAtomAdminClient(t, ts)
	ctx := context.Background()

	if _, err := client.CreateTopic(ctx, "t-def", nil); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if _, err := client.CreateSubscription(ctx, "t-def", "sub-orders", &admin.CreateSubscriptionOptions{
		Properties: &admin.SubscriptionProperties{
			DefaultRule: &admin.RuleProperties{Name: "orders", Filter: &admin.FalseFilter{}},
		},
	}); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}

	gotOrders, err := client.GetRule(ctx, "t-def", "sub-orders", "orders", nil)
	if err != nil || gotOrders == nil {
		t.Fatalf("GetRule(orders) = (%+v, %v)", gotOrders, err)
	}

	if _, ok := gotOrders.Filter.(*admin.FalseFilter); !ok {
		t.Fatalf("orders filter = %#v, want *admin.FalseFilter", gotOrders.Filter)
	}

	if gotDef, err := client.GetRule(ctx, "t-def", "sub-orders", "$Default", nil); err != nil || gotDef != nil {
		t.Fatalf("GetRule($Default) = (%+v, %v), want (nil, nil)", gotDef, err)
	}

	if _, err := client.UpdateRule(ctx, "t-def", "sub-orders", admin.RuleProperties{
		Name:   "orders",
		Filter: &admin.TrueFilter{},
	}); err != nil {
		t.Fatalf("UpdateRule(orders): %v", err)
	}

	if _, err := client.DeleteRule(ctx, "t-def", "sub-orders", "orders", nil); err != nil {
		t.Fatalf("DeleteRule(orders): %v", err)
	}

	// ARM rules created without a filter body must still emit <Filter> so azservicebus/admin does not panic.
	ruleBase := "/subscriptions/" + atomTestSub + "/resourceGroups/" + atomTestRG +
		"/providers/Microsoft.ServiceBus/namespaces/" + atomTestNS +
		"/topics/t-def/subscriptions/sub-orders/rules/"
	armDo(t, ts, http.MethodPut, ruleBase+"corr-empty?api-version=2022-10-01-preview",
		`{"properties":{"filterType":"CorrelationFilter"}}`, http.StatusOK)
	armDo(t, ts, http.MethodPut, ruleBase+"default-empty?api-version=2022-10-01-preview",
		`{"properties":{}}`, http.StatusOK)

	gotCorr, err := client.GetRule(ctx, "t-def", "sub-orders", "corr-empty", nil)
	if err != nil || gotCorr == nil {
		t.Fatalf("GetRule(corr-empty) = (%+v, %v)", gotCorr, err)
	}

	if _, ok := gotCorr.Filter.(*admin.CorrelationFilter); !ok {
		t.Fatalf("corr-empty filter = %#v, want *admin.CorrelationFilter", gotCorr.Filter)
	}

	gotEmpty, err := client.GetRule(ctx, "t-def", "sub-orders", "default-empty", nil)
	if err != nil || gotEmpty == nil {
		t.Fatalf("GetRule(default-empty) = (%+v, %v)", gotEmpty, err)
	}

	if _, ok := gotEmpty.Filter.(*admin.TrueFilter); !ok {
		t.Fatalf("default-empty filter = %#v, want *admin.TrueFilter", gotEmpty.Filter)
	}

	pager := client.NewListRulesPager("t-def", "sub-orders", nil)
	seen := map[string]bool{}

	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("ListRules: %v", err)
		}

		for _, r := range page.Rules {
			seen[r.Name] = true
		}
	}

	if !seen["corr-empty"] || !seen["default-empty"] {
		t.Fatalf("ListRules seen = %v, want corr-empty and default-empty", seen)
	}
}

func TestAtomAdminQueueAndTopicAuthorizationRules(t *testing.T) {
	ts := newAtomServer(t)
	client := newAtomAdminClient(t, ts)
	ctx := context.Background()

	rules := []admin.AuthorizationRule{{
		KeyName:      to.Ptr("qkey"),
		AccessRights: []admin.AccessRight{admin.AccessRightListen, admin.AccessRightSend},
		PrimaryKey:   to.Ptr("pk-atom-1"),
		SecondaryKey: to.Ptr("sk-atom-1"),
	}}

	if _, err := client.CreateQueue(ctx, "q-auth", &admin.CreateQueueOptions{
		Properties: &admin.QueueProperties{AuthorizationRules: rules},
	}); err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	gotQ, err := client.GetQueue(ctx, "q-auth", nil)
	if err != nil || len(gotQ.AuthorizationRules) != 1 {
		t.Fatalf("GetQueue = (%+v, %v)", gotQ, err)
	}

	rule := gotQ.AuthorizationRules[0]
	if rule.KeyName == nil || *rule.KeyName != "qkey" ||
		rule.PrimaryKey == nil || *rule.PrimaryKey != "pk-atom-1" ||
		rule.SecondaryKey == nil || *rule.SecondaryKey != "sk-atom-1" ||
		rule.CreatedTime == nil || rule.CreatedTime.IsZero() ||
		rule.ModifiedTime == nil || rule.ModifiedTime.IsZero() ||
		len(rule.AccessRights) != 2 {
		t.Fatalf("queue auth rule = %+v", rule)
	}

	// Cross-API: ARM listKeys sees the Atom-created rule; ARM rule shows up in Atom GetQueue.
	armQueueAuth := "/subscriptions/" + atomTestSub + "/resourceGroups/" + atomTestRG +
		"/providers/Microsoft.ServiceBus/namespaces/" + atomTestNS + "/queues/q-auth/authorizationRules/"
	keys := armDo(t, ts, http.MethodPost, armQueueAuth+"qkey/listKeys?api-version=2022-10-01-preview", "", http.StatusOK)

	if !strings.Contains(keys, `"primaryKey":"pk-atom-1"`) {
		t.Fatalf("ARM listKeys = %s, want primaryKey pk-atom-1", keys)
	}

	armDo(t, ts, http.MethodPut, armQueueAuth+"armkey?api-version=2022-10-01-preview",
		`{"properties":{"rights":["Listen"]}}`, http.StatusOK)

	gotQ, err = client.GetQueue(ctx, "q-auth", nil)
	if err != nil || len(gotQ.AuthorizationRules) != 2 {
		t.Fatalf("GetQueue after ARM rule = (%+v, %v), want 2 rules", gotQ, err)
	}

	// UpdateQueue with nil AuthorizationRules clears rules.
	gotQ.AuthorizationRules = nil
	if _, err := client.UpdateQueue(ctx, "q-auth", gotQ.QueueProperties, nil); err != nil {
		t.Fatalf("UpdateQueue(clear auth): %v", err)
	}

	gotQ, err = client.GetQueue(ctx, "q-auth", nil)
	if err != nil || len(gotQ.AuthorizationRules) != 0 {
		t.Fatalf("GetQueue after clear = (%+v, %v), want 0 rules", gotQ, err)
	}

	// Topic AuthorizationRules round trip and clear.
	if _, err := client.CreateTopic(ctx, "t-auth", &admin.CreateTopicOptions{
		Properties: &admin.TopicProperties{AuthorizationRules: rules},
	}); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	gotT, err := client.GetTopic(ctx, "t-auth", nil)
	if err != nil || len(gotT.AuthorizationRules) != 1 || gotT.AuthorizationRules[0].KeyName == nil ||
		*gotT.AuthorizationRules[0].KeyName != "qkey" {
		t.Fatalf("GetTopic = (%+v, %v)", gotT, err)
	}

	gotT.AuthorizationRules = nil
	if _, err := client.UpdateTopic(ctx, "t-auth", gotT.TopicProperties, nil); err != nil {
		t.Fatalf("UpdateTopic(clear auth): %v", err)
	}

	gotT, err = client.GetTopic(ctx, "t-auth", nil)
	if err != nil || len(gotT.AuthorizationRules) != 0 {
		t.Fatalf("GetTopic after clear = (%+v, %v), want 0 rules", gotT, err)
	}

	// Unsupported AuthorizationRule i:type returns 501 without creating the queue.
	badAuthXML := `<entry xmlns="http://www.w3.org/2005/Atom"><content type="application/xml">` +
		`<QueueDescription xmlns="http://schemas.microsoft.com/netservices/2010/10/servicebus/connect" ` +
		`xmlns:i="http://www.w3.org/2001/XMLSchema-instance"><AuthorizationRules>` +
		`<AuthorizationRule i:type="OtherRule"><KeyName>k</KeyName></AuthorizationRule>` +
		`</AuthorizationRules></QueueDescription></content></entry>`
	atomDo(t, ts, atomHost, http.MethodPut, "/q-bad-auth", badAuthXML, nil, http.StatusNotImplemented)
	atomDo(t, ts, atomHost, http.MethodGet, "/q-bad-auth", "", nil, http.StatusNotFound)
}

func TestAtomAdminRejectsSlashInSubscriptionAndRuleNames(t *testing.T) {
	ts := newAtomServer(t)

	atomDo(t, ts, atomHost, http.MethodPut, "/t-slash", topicEntryXML, nil, http.StatusCreated)
	atomDo(t, ts, atomHost, http.MethodPut, "/t-slash/Subscriptions/a/b", subEntryXML, nil, http.StatusBadRequest)
	atomDo(t, ts, atomHost, http.MethodGet, "/t-slash/Subscriptions/a/b", "", nil, http.StatusNotFound)

	atomDo(t, ts, atomHost, http.MethodPut, "/t-slash/Subscriptions/s1", subEntryXML, nil, http.StatusCreated)
	atomDo(t, ts, atomHost, http.MethodPut, "/t-slash/Subscriptions/s1/Rules/a/b", ruleEntryXML, nil, http.StatusBadRequest)
	atomDo(t, ts, atomHost, http.MethodGet, "/t-slash/Subscriptions/s1/Rules/a/b", "", nil, http.StatusNotFound)
}
