package privatedns_test

import (
	"net/http"
	"testing"
)

// Zone, link and record lifecycle through the wire: tag updates, child lists,
// type-scoped record lists, deletes and the 404s after them.
func TestPrivateDNSLifecycle(t *testing.T) {
	ts := newServer(t)
	zone := zonePath("life.internal")
	link := zone + "/virtualNetworkLinks/l1"
	rec := zone + "/A/www"

	steps := []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodPut, "/subscriptions/" + testSub + "/resourceGroups/" + testRG + "/providers/Microsoft.Network/virtualNetworks/vn",
			map[string]any{"location": "eastus", "properties": map[string]any{"addressSpace": map[string]any{"addressPrefixes": []any{"10.0.0.0/16"}}}},
			http.StatusCreated},
		{http.MethodPut, zone, map[string]any{"location": "global"}, http.StatusCreated},
		{http.MethodPatch, zone, map[string]any{"tags": map[string]any{"k": "v"}}, http.StatusOK},
		{http.MethodPost, zone, nil, http.StatusMethodNotAllowed},
		{http.MethodPut, link, map[string]any{"location": "global", "properties": map[string]any{
			"virtualNetwork": map[string]any{"id": "/subscriptions/" + testSub + "/resourceGroups/" + testRG +
				"/providers/Microsoft.Network/virtualNetworks/vn"}, "registrationEnabled": false,
		}}, http.StatusCreated},
		{http.MethodPatch, link, map[string]any{"tags": map[string]any{"a": "b"}}, http.StatusOK},
		{http.MethodGet, link, nil, http.StatusOK},
		{http.MethodGet, zone + "/virtualNetworkLinks", nil, http.StatusOK},
		{http.MethodPost, zone + "/virtualNetworkLinks", nil, http.StatusMethodNotAllowed},
		{http.MethodPut, rec, map[string]any{"properties": map[string]any{"ttl": 60, "aRecords": []any{map[string]any{"ipv4Address": "10.0.0.5"}}}}, http.StatusCreated},
		{http.MethodGet, zone + "/A", nil, http.StatusOK},
		{http.MethodPost, zone + "/A", nil, http.StatusMethodNotAllowed},
		{http.MethodPost, zone + "/ALL", nil, http.StatusMethodNotAllowed},
		{http.MethodPatch, rec, map[string]any{"properties": map[string]any{"ttl": 30}}, http.StatusOK},
		{http.MethodPost, rec, nil, http.StatusMethodNotAllowed},
		{http.MethodDelete, rec, nil, http.StatusOK},
		{http.MethodGet, rec, nil, http.StatusNotFound},
		{http.MethodDelete, link, nil, http.StatusOK},
		{http.MethodGet, link, nil, http.StatusNotFound},
		{http.MethodDelete, zone, nil, http.StatusOK},
		{http.MethodGet, zone, nil, http.StatusNotFound},
	}

	for i, s := range steps {
		if code, out := doJSON(t, ts, s.method, s.path, s.body); code != s.want {
			t.Fatalf("step %d %s %s = %d (%v), want %d", i, s.method, s.path, code, out, s.want)
		}
	}
}
