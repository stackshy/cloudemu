package servicebus_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/server/azure/servicebus"
)

// TestHandlerStateRoundTrip checks the control-plane state (namespace
// settings, queues, topics, subscriptions, rules) survives ExportState and
// ImportState into a fresh handler sharing the same message store.
func TestHandlerStateRoundTrip(t *testing.T) {
	cloud := cloudemu.NewAzure()
	src := servicebus.New(cloud.ServiceBus)
	srcSrv := httptest.NewServer(src)
	t.Cleanup(srcSrv.Close)

	puts := []struct{ path, body string }{
		{nsURL(), `{"location":"eastus","properties":{"minimumTlsVersion":"1.1","disableLocalAuth":true}}`},
		{queueURL("q1"), `{"properties":{"maxDeliveryCount":4}}`},
		{nsURL() + "/topics/t1", `{}`},
		{nsURL() + "/topics/t1/subscriptions/s1", `{}`},
		{nsURL() + "/topics/t1/subscriptions/s1/rules/r1", `{"properties":{"filterType":"SqlFilter","sqlFilter":{"sqlExpression":"a = 1"}}}`},
	}

	for _, p := range puts {
		if r := doRequest(t, srcSrv, http.MethodPut, p.path+apiVer, p.body); r.StatusCode >= 300 {
			t.Fatalf("PUT %s = %d %s", p.path, r.StatusCode, readBody(t, r))
		}
	}

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := servicebus.New(cloud.ServiceBus)
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	dstSrv := httptest.NewServer(dst)
	t.Cleanup(dstSrv.Close)

	checks := map[string]string{
		nsURL():        `"minimumTlsVersion":"1.1"`,
		queueURL("q1"): `"maxDeliveryCount":4`,
		nsURL() + "/topics/t1/subscriptions/s1/rules/r1": `"sqlExpression":"a = 1"`,
	}

	for path, want := range checks {
		r := doRequest(t, dstSrv, http.MethodGet, path+apiVer, "")
		if body := readBody(t, r); r.StatusCode != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("GET %s after import = %d %s, want %s", path, r.StatusCode, body, want)
		}
	}

	// The restored queue still reaches its message store.
	if r := doRequest(t, dstSrv, http.MethodPost, "/"+nsName+"/q1/messages", "m"); r.StatusCode != http.StatusCreated {
		t.Fatalf("send after import = %d", r.StatusCode)
	}
}

// TestImportStateWithoutChildMaps checks a namespace whose collections are
// absent from the snapshot still takes new children.
func TestImportStateWithoutChildMaps(t *testing.T) {
	h := servicebus.New(cloudemu.NewAzure().ServiceBus)

	raw := `{"namespaces":[{"Name":"` + nsName + `","Subscription":"` + subID + `","ResourceGroup":"` + rgName + `",
		"SKU":{"name":"Standard"},"Queues":{"q0":{"Name":"q0"}},"Topics":{"t0":{"Name":"t0","Subs":{"s0":{"Name":"s0"}}},"t1":{"Name":"t1"}}}]}`
	if err := h.ImportState([]byte(raw)); err != nil {
		t.Fatalf("import: %v", err)
	}

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	rights := `{"properties":{"rights":["Listen"]}}`
	for path, body := range map[string]string{
		nsURL() + "/authorizationRules/a":                rights,
		queueURL("q0") + "/authorizationRules/a":         rights,
		nsURL() + "/topics/t0/authorizationRules/a":      rights,
		nsURL() + "/topics/t0/subscriptions/s0/rules/r1": `{}`,
		nsURL() + "/topics/t1/subscriptions/new":         `{}`,
	} {
		if r := doRequest(t, srv, http.MethodPut, path+apiVer, body); r.StatusCode != http.StatusOK {
			t.Fatalf("PUT %s = %d %s", path, r.StatusCode, readBody(t, r))
		}
	}

	bare := servicebus.New(cloudemu.NewAzure().ServiceBus)
	if err := bare.ImportState([]byte(strings.Replace(raw, `"Queues"`, `"X"`, 1))); err != nil {
		t.Fatalf("import: %v", err)
	}

	bareSrv := httptest.NewServer(bare)
	t.Cleanup(bareSrv.Close)

	if r := doRequest(t, bareSrv, http.MethodPut, queueURL("q")+apiVer, `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create queue = %d", r.StatusCode)
	}
}

// TestRecreateOverOrphanStores covers a snapshot taken before namespaces were
// persisted: the message stores are back but the namespace is not. Recreating
// the entities takes the stores over, with their messages and the new settings.
func TestRecreateOverOrphanStores(t *testing.T) {
	cloud := cloudemu.NewAzure()

	start := func() *httptest.Server {
		srv := httptest.NewServer(servicebus.New(cloud.ServiceBus))
		t.Cleanup(srv.Close)

		return srv
	}

	create := func(srv *httptest.Server, props string) {
		t.Helper()

		sub := nsURL() + "/topics/t/subscriptions/s"
		for _, p := range [][2]string{{nsURL(), `{}`}, {queueURL("q"), props}, {nsURL() + "/topics/t", `{}`}, {sub, props}} {
			if r := doRequest(t, srv, http.MethodPut, p[0]+apiVer, p[1]); r.StatusCode >= 300 {
				t.Fatalf("PUT %s = %d %s", p[0], r.StatusCode, readBody(t, r))
			}
		}
	}

	first := start()
	create(first, `{}`)

	if r := doRequest(t, first, http.MethodPost, "/"+nsName+"/q/messages", "old"); r.StatusCode != http.StatusCreated {
		t.Fatalf("send = %d", r.StatusCode)
	}

	second := start()
	create(second, `{"properties":{"maxDeliveryCount":1}}`)

	entities := []struct{ send, receive, body string }{
		{"/q", "/q", "old"}, {"/t", "/t/subscriptions/s", "new"},
	}

	for _, e := range entities {
		if r := doRequest(t, second, http.MethodPost, "/"+nsName+e.send+"/messages", "new"); r.StatusCode != http.StatusCreated {
			t.Fatalf("send to %s = %d %s", e.send, r.StatusCode, readBody(t, r))
		}

		base := "/" + nsName + e.receive

		lock := doRequest(t, second, http.MethodPost, base+"/messages/head", "")
		if body := readBody(t, lock); lock.StatusCode != http.StatusCreated || body != e.body {
			t.Fatalf("receive %s = %d %q, want %q", base, lock.StatusCode, body, e.body)
		}

		if r := doRequest(t, second, http.MethodPut, lock.Header.Get("Location"), ""); r.StatusCode != http.StatusOK {
			t.Fatalf("abandon = %d", r.StatusCode)
		}

		// maxDeliveryCount 1 is in force and the dead-letter store is linked.
		dead := doRequest(t, second, http.MethodDelete, base+"/$DeadLetterQueue/messages/head", "")
		if body := readBody(t, dead); dead.StatusCode != http.StatusOK || body != e.body {
			t.Fatalf("dead-letter receive %s = %d %q", base, dead.StatusCode, body)
		}
	}
}
