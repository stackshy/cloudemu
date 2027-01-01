package appconfiguration

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/appconfiguration/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a store in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.store, in, "Microsoft.AppConfiguration", "configurationStores",
		func(v *driver.ConfigurationStore) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}
