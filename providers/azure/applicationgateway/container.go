package applicationgateway

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// PurgePhase implements scope.PurgePhaser.
func (*Mock) PurgePhase() int { return scope.PurgePhaseNetworkUsers }

// Holds returns the id of an application gateway in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.gws, in, "Microsoft.Network", "applicationGateways",
		func(v *driver.AzureAppGateway) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}

// Purge deletes every application gateway in the resource group in.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	ctx = scope.Covering(ctx, in)

	all, err := m.ListAzureApplicationGateways(ctx, in.ResourceGroup)
	if err != nil || in.ResourceGroup == "" {
		return err
	}

	return containers.DeleteEach(all, func(v *driver.AzureAppGateway) error {
		return m.DeleteAzureApplicationGateway(scope.WithSubscription(ctx, v.Subscription), v.ResourceGroup, v.Name)
	})
}
