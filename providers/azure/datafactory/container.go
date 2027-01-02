package datafactory

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Holds returns the id of a factory in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.factories, in, "Microsoft.DataFactory", "factories", func(v *driver.Factory) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}

// Purge deletes every factory in the resource group in.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	ctx = scope.Covering(ctx, in)

	all, err := m.ListFactoriesByResourceGroup(ctx, in.ResourceGroup)
	if err != nil || in.ResourceGroup == "" {
		return err
	}

	return containers.DeleteEach(all, func(v *driver.Factory) error {
		return m.DeleteFactory(scope.WithSubscription(ctx, v.Subscription), v.ResourceGroup, v.Name)
	})
}
