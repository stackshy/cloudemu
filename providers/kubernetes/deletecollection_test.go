package kubernetes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Each delete of a deletecollection receives the caller's DeleteOptions.
func TestInternalRequest_ForwardsDeleteOptions(t *testing.T) {
	const body = `{"dryRun":["All"],"propagationPolicy":"Foreground","preconditions":{"uid":"u"}}`

	r := httptest.NewRequest(http.MethodDelete,
		"/api/v1/namespaces/default/configmaps?labelSelector=a&limit=1", strings.NewReader(body))

	r, ok := withDeleteOptions(httptest.NewRecorder(), r, &Route{})
	if !ok {
		t.Fatal("options rejected")
	}

	req := internalRequest(r, http.MethodDelete)

	opts, _ := req.Context().Value(deleteOptionsKey{}).(metav1.DeleteOptions)
	if opts.Preconditions == nil || *opts.Preconditions.UID != "u" || *opts.PropagationPolicy != metav1.DeletePropagationForeground {
		t.Fatalf("options: %+v", opts)
	}

	q := req.URL.Query()
	if q.Get("labelSelector") != "a" || q.Has("limit") || !isDryRun(req) {
		t.Fatalf("query: %s", req.URL.RawQuery)
	}
}
