package kubernetes

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Each delete of a deletecollection receives the caller's DeleteOptions.
func TestInternalRequest_ForwardsDeleteOptions(t *testing.T) {
	const body = `{"propagationPolicy":"Foreground","gracePeriodSeconds":0,"preconditions":{"uid":"u"}}`

	r := httptest.NewRequest(http.MethodDelete,
		"/api/v1/namespaces/default/configmaps?labelSelector=a&limit=1&propagationPolicy=Orphan", http.NoBody)

	req := internalRequest(r, http.MethodDelete, []byte(body), true)

	got, err := io.ReadAll(req.Body)
	if err != nil || string(got) != body {
		t.Fatalf("body: %q, %v", got, err)
	}

	q := req.URL.Query()
	if q.Get("propagationPolicy") != "Orphan" || q.Get("labelSelector") != "a" || q.Has("limit") || !isDryRun(req) {
		t.Fatalf("query: %s", req.URL.RawQuery)
	}
}
