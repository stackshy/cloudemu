package firewall

import (
	"cmp"
	"context"
	"errors"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/azurefirewall/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// PurgePhase implements scope.PurgePhaser.
func (*Mock) PurgePhase() int { return scope.PurgePhaseNetworkUsers }

// Holds returns the id of a firewall or firewall policy in the resource group
// in, or "".
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	return cmp.Or(
		containers.HeldValue(m.firewalls, in, "Microsoft.Network", "azureFirewalls", func(v *driver.AzureFirewall) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
		containers.HeldValue(m.policies, in, "Microsoft.Network", "firewallPolicies", func(v *driver.FirewallPolicy) (scope.Scope, string) {
			return scope.Scope{Subscription: v.Subscription, ResourceGroup: v.ResourceGroup}, v.Name
		}),
	), nil
}

// Purge deletes every firewall of the resource group in, then the policies they
// use.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	ctx = scope.Covering(ctx, in)

	if in.ResourceGroup == "" {
		return nil
	}

	firewalls, err := m.ListAzureFirewalls(ctx, in.ResourceGroup)
	if err != nil {
		return err
	}

	policies, err := m.ListFirewallPolicies(ctx, in.ResourceGroup)
	if err != nil {
		return err
	}

	return errors.Join(
		containers.DeleteEach(firewalls, func(v *driver.AzureFirewall) error {
			return m.DeleteAzureFirewall(scope.WithSubscription(ctx, v.Subscription), v.ResourceGroup, v.Name)
		}),
		containers.DeleteEach(policies, func(v *driver.FirewallPolicy) error {
			return m.DeleteFirewallPolicy(scope.WithSubscription(ctx, v.Subscription), v.ResourceGroup, v.Name)
		}),
	)
}
