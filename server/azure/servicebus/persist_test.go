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

	raw, err := src.ExportState()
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
