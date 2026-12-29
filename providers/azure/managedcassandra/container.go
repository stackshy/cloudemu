package managedcassandra

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	mcdriver "github.com/stackshy/cloudemu/v2/services/managedcassandra/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a cluster in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.clusters, in, "Microsoft.DocumentDB", "cassandraClusters",
		func(v *mcdriver.Cluster) (scope.Scope, string) {
			return scope.Scope{ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}

// Purge deletes every cluster in the resource group in.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	all, err := m.ListClustersByResourceGroup(ctx, in.ResourceGroup)
	if err != nil || in.ResourceGroup == "" {
		return err
	}

	return containers.DeleteEach(all, func(v *mcdriver.Cluster) error { return m.DeleteCluster(ctx, v.ResourceGroup, v.Name) })
}
