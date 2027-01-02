package privatedns

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// PurgePhase implements scope.PurgePhaser.
func (*Mock) PurgePhase() int { return scope.PurgePhaseNetwork }

// Holds returns the id of a private DNS zone in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.zones, in, "Microsoft.Network", "privateDnsZones", func(v *driver.PrivateZone) (scope.Scope, string) {
		return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
	}), nil
}

// Purge deletes every private DNS zone in the resource group in,
// links included: the whole group goes away, so the refusal a plain
// zone delete applies to linked zones does not hold here.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	ctx = scope.Covering(ctx, in)

	all, err := m.ListPrivateZones(ctx, in.ResourceGroup)
	if err != nil || in.ResourceGroup == "" {
		return err
	}

	return containers.DeleteEach(all, func(v *driver.PrivateZone) error {
		return m.deletePrivateZone(scope.WithSubscription(ctx, v.Subscription), v.ResourceGroup, v.Name, true)
	})
}
