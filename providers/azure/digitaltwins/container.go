package digitaltwins

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/digitaltwins/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of an instance in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.store, in, "Microsoft.DigitalTwins", "digitalTwinsInstances", func(v *driver.Instance) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}
