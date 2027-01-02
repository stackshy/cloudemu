package aws

import (
	"context"
	"net/http"
	"strings"
	"testing"

	osdriver "github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// TestAuthzMatrixOpenSearchDataPlane authorizes each data-plane request as the
// es:ESHttp action of its method on the domain sub-resource it names.
func TestAuthzMatrixOpenSearchDataPlane(t *testing.T) {
	ts, cloud := matrixServer(t, nil)

	if _, err := cloud.OpenSearch.CreateDomain(context.Background(), osdriver.CreateDomainInput{DomainName: "shop"}); err != nil {
		t.Fatal(err)
	}

	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["es:ESHttpGet","es:ESHttpPut"],` +
		`"Resource":"arn:aws:es:us-east-1:*:domain/shop/logs/*"}]}`
	creds := userWithPolicy(t, cloud, "logsonly", policy)

	const base = "/_opensearch/us-east-1/shop"

	req := func(method, path, body string) (int, string) {
		return doSigned(t, ts, creds, sreq{method: method, path: base + path, body: body, ctype: "application/json", service: "es"})
	}

	if status, body := req(http.MethodPut, "/logs/_doc/1", `{"a":1}`); status != http.StatusCreated {
		t.Fatalf("allowed write = %d %s", status, body)
	}

	for _, rq := range [][2]string{{http.MethodDelete, "/logs/_doc/1"}, {http.MethodGet, "/other/_doc/1"}, {http.MethodGet, "/_cat/indices"}} {
		status, body := req(rq[0], rq[1], "")
		wantDenied(t, status, body, `"Message":"User: `)
	}

	resp, err := http.Get(ts.URL + base + "/logs/_doc/1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("unsigned request = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}
