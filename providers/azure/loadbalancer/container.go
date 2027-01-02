package loadbalancer

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// PurgePhase implements scope.PurgePhaser.
func (*Mock) PurgePhase() int { return scope.PurgePhaseNetworkUsers }

// Holds returns the id of a load balancer in the resource group in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return containers.HeldValue(m.azureLBs, in, "Microsoft.Network", "loadBalancers",
		func(v *driver.AzureLoadBalancer) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}), nil
}

// Purge deletes every load balancer in the resource group in, also one a NIC
// still refers to, with the portable record of the same name and resource group.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	ctx = scope.Covering(ctx, in)

	if in.ResourceGroup == "" {
		return nil
	}

	all, err := m.ListAzureLoadBalancers(ctx, in.ResourceGroup)
	if err != nil {
		return err
	}

	return containers.DeleteEach(all, func(v *driver.AzureLoadBalancer) error {
		own := scope.WithSubscription(ctx, v.Subscription)

		for arn, lb := range m.lbs.All() { //nolint:gocritic // rangeValCopy: a map of a few load balancers
			// /subscriptions/{sub}/resourceGroups/{group}/providers/Microsoft.Network/loadBalancers/{name}
			parts := strings.Split(strings.Trim(arn, "/"), "/")

			const resourceGroupAt = 3
			if len(parts) > resourceGroupAt &&
				strings.EqualFold(parts[resourceGroupAt-1], "resourceGroups") &&
				strings.EqualFold(parts[resourceGroupAt], v.ResourceGroup) &&
				strings.EqualFold(parts[1], v.Subscription) && strings.EqualFold(lb.Name, v.Name) {
				_ = m.DeleteLoadBalancer(own, arn)
			}
		}

		return m.PurgeAzureLoadBalancer(own, v.ResourceGroup, v.Name)
	})
}
