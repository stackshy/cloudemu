package vpc_test

import (
	"net/http"
	"slices"
	"testing"
)

// TestDefaultNetwork reads and deletes the default network of a project as a
// client sees it: its firewall rules block the delete, its auto subnetworks go
// with it, and a deleted one does not come back.
func TestDefaultNetwork(t *testing.T) {
	ts := newGCPNetServer(t)

	st, n := rawCall(t, ts, http.MethodGet, "global/networks/default", "")
	if st != http.StatusOK || n["autoCreateSubnetworks"] != true || n["description"] != "Default network for the project" {
		t.Fatalf("default network: %d %v", st, n)
	}

	st, sub := rawCall(t, ts, http.MethodGet, "regions/europe-west1/subnetworks/default", "")
	if st != http.StatusOK || sub["ipCidrRange"] != "10.132.0.0/20" {
		t.Fatalf("default subnetwork: %d %v", st, sub)
	}

	st, rules := rawCall(t, ts, http.MethodGet, "global/firewalls", "")
	if st != http.StatusOK {
		t.Fatalf("firewalls: %d %v", st, rules)
	}

	var names []string

	for _, item := range rules["items"].([]any) {
		f := item.(map[string]any)
		names = append(names, f["name"].(string))

		if f["priority"] != float64(65534) || f["direction"] != "INGRESS" || f["description"] == "" {
			t.Errorf("rule %v", f)
		}
	}

	slices.Sort(names)

	if want := []string{"default-allow-icmp", "default-allow-internal", "default-allow-rdp", "default-allow-ssh"}; !slices.Equal(names, want) {
		t.Fatalf("firewalls %v, want %v", names, want)
	}

	if st, b := rawCall(t, ts, http.MethodPost, "global/networks", `{"name":"default"}`); st != http.StatusConflict {
		t.Errorf("second default network: %d %v, want 409", st, b)
	}

	if st, b := rawCall(t, ts, http.MethodDelete, "global/networks/default", ""); st != http.StatusBadRequest {
		t.Errorf("delete with firewall rules: %d %v, want 400", st, b)
	}

	deleteDefaultNetwork(t, ts)

	for _, path := range []string{"global/networks/default", "regions/europe-west1/subnetworks/default"} {
		if st, b := rawCall(t, ts, http.MethodGet, path, ""); st != http.StatusNotFound {
			t.Errorf("%s after the delete: %d %v, want 404", path, st, b)
		}
	}
}
