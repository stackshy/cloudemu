package kubernetes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Each delete of a deletecollection receives the caller's DeleteOptions.
func TestInternalRequest_ForwardsDeleteOptions(t *testing.T) {
	const body = `{"dryRun":["All"],"propagationPolicy":"Foreground","preconditions":{"uid":"u"}}`

	var stated metav1.DeleteOptions
	if err := json.Unmarshal([]byte(body), &stated); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest(http.MethodDelete, "/api/v1/namespaces/default/configmaps?labelSelector=a&limit=1", http.NoBody)
	r = r.WithContext(WithDeleteOptions(r.Context(), &stated, nil))

	r, ok := withDeleteOptions(httptest.NewRecorder(), r)
	if !ok {
		t.Fatal("options rejected")
	}

	req := internalRequest(r, http.MethodDelete)

	opts := deleteOptionsFrom(req)
	if opts.Preconditions == nil || *opts.Preconditions.UID != "u" || *opts.PropagationPolicy != metav1.DeletePropagationForeground {
		t.Fatalf("options: %+v", opts)
	}

	q := req.URL.Query()
	if q.Get("labelSelector") != "a" || q.Has("limit") || !isDryRun(req) {
		t.Fatalf("query: %s", req.URL.RawQuery)
	}
}
