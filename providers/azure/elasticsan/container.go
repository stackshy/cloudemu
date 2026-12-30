package elasticsan

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/elasticsan/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of an elastic SAN in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.store, in, "Microsoft.ElasticSan", "elasticSans", func(v *driver.ElasticSan) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
