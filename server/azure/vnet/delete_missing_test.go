package vnet_test

import (
	"net/http"
	"testing"
)

// TestDeleteMissingNetworkResourceIsNoContent checks that deleting a virtual
// network or network security group that does not exist answers 204 with no
// body, as ARM does, so cleanup can be retried.
func TestDeleteMissingNetworkResourceIsNoContent(t *testing.T) {
	ts := newVNetServer(t)

	for _, resource := range []string{"virtualNetworks/nope", "networkSecurityGroups/nope"} {
		t.Run(resource, func(t *testing.T) {
			url := ts.URL + "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Network/" +
				resource + "?api-version=2023-05-01"

			req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, url, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}

			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusNoContent {
				t.Errorf("DELETE %s: status %d, want 204", resource, resp.StatusCode)
			}
		})
	}
}
