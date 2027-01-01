package frontdoor

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// PurgePhase implements scope.PurgePhaser.
func (*Mock) PurgePhase() int { return scope.PurgePhaseNetworkUsers }

// Holds returns the id of a Front Door profile in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.profiles, in, "Microsoft.Cdn", "profiles", func(v *driver.AzureFrontDoorProfile) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}

// Purge deletes every Front Door profile in the resource group in.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	ctx = scope.Covering(ctx, in)

	all, err := m.ListProfiles(ctx, in.ResourceGroup)
	if err != nil || in.ResourceGroup == "" {
		return err
	}

	return containers.DeleteEach(all, func(v *driver.AzureFrontDoorProfile) error {
		return m.DeleteProfile(scope.WithSubscription(ctx, v.Subscription), v.ResourceGroup, v.Name)
	})
}
