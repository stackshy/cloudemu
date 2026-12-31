package aro

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/aro/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a cluster in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.clusters, in, "Microsoft.RedHatOpenShift", "openShiftClusters",
		func(v *driver.OpenShiftCluster) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}
