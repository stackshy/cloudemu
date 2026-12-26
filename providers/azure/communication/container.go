package communication

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/communication/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a service in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.Held(m.store, in, "Microsoft.Communication", "communicationServices",
		func(v *driver.Communication) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}
