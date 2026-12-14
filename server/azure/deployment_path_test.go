package azure

import "testing"

func TestIsDeploymentMatchesOnlyTheDeploymentsSegment(t *testing.T) {
	base := "/subscriptions/s/resourceGroups/r/providers/Microsoft.Resources/"

	for path, want := range map[string]bool{
		base + "deployments":                true,
		base + "deployments/d1":             true,
		base + "deployments/d1/operations":  true,
		base + "deploymentScripts/s1":       false,
		base + "deploymentStacks/s1":        false,
		base + "tags/default":               false,
		"/subscriptions/s/resourceGroups/r": false,
	} {
		if got := isDeployment(path); got != want {
			t.Errorf("isDeployment(%q) = %v, want %v", path, got, want)
		}
	}
}
