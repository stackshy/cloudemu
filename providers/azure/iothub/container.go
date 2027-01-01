package iothub

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/iothub/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a hub in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.hubs, in, "Microsoft.Devices", "IotHubs", func(v *driver.Hub) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
