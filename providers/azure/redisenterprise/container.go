package redisenterprise

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/redisenterprise/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a cluster in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.clusters, in, "Microsoft.Cache", "redisEnterprise", func(v *driver.Cluster) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
