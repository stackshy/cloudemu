package compute_test

import (
	"net/http"
	"testing"
)

// TestGCEAutoscalersListEmpty checks the lists gcloud reads to tell whether a
// managed instance group is autoscaled.
func TestGCEAutoscalersListEmpty(t *testing.T) {
	ts := newGCPTestServer(t)
	base := "/compute/v1/projects/" + testProject

	for path, kind := range map[string]string{
		"/zones/" + testZone + "/autoscalers": "compute#autoscalerList",
		"/regions/us-central1/autoscalers":    "compute#regionAutoscalerList",
	} {
		out := expectCode(t, ts, http.StatusOK, http.MethodGet, base+path, "")

		items, ok := out["items"].([]any)
		if out["kind"] != kind || !ok || len(items) != 0 {
			t.Errorf("GET %s = %v, want an empty %s", path, out, kind)
		}
	}

	expectCode(t, ts, http.StatusNotFound, http.MethodGet, base+"/zones/nope/autoscalers", "")
	expectCode(t, ts, http.StatusNotFound, http.MethodGet, base+"/regions/nope/autoscalers", "")
	expectCode(t, ts, http.StatusNotImplemented, http.MethodPost, base+"/zones/"+testZone+"/autoscalers", `{"name":"a"}`)
	expectCode(t, ts, http.StatusNotImplemented, http.MethodGet, base+"/zones/"+testZone+"/autoscalers/a", "")
}
