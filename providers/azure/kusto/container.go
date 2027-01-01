package kusto

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a cluster in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.clusters, in, "Microsoft.Kusto", "clusters", func(v *clusterData) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Cluster.Subscription, ResourceGroup: v.Cluster.ResourceGroup}, v.Cluster.Name
	}), nil
}

// AllClusters returns every cluster of every subscription, for the resource inventory.
func (m *Mock) AllClusters() []driver.Cluster {
	stored := m.clusters.SortedValues()
	out := make([]driver.Cluster, 0, len(stored))

	for i := range stored {
		out = append(out, stored[i].Cluster.Clone())
	}

	return out
}
