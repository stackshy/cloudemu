// Package azurefirewall provides an in-memory implementation of the Azure
// Firewall (Microsoft.Network/azureFirewalls) and Firewall Policy
// (Microsoft.Network/firewallPolicies) stores. Both ARM bodies are stored
// natively (their nested shape has no cross-cloud equivalent), keyed by
// (resourceGroup, name).
package firewall

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/azurefirewall/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements the Azure Firewall store.
var _ driver.AzureFirewalls = (*Mock)(nil)

// Mock is an in-memory Azure Firewall + Firewall Policy store.
type Mock struct {
	containers.Reporter

	firewalls *memstore.Store[driver.AzureFirewall]
	policies  *memstore.Store[driver.FirewallPolicy]
	groups    *memstore.Store[driver.RuleCollectionGroup]
	opts      *config.Options
	// subscriptionExists is the configuration until the factory wires the store.
	subscriptionExists func(subscription string) bool

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Azure Firewall mock with the given options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:    writes,
		firewalls: memstore.New[driver.AzureFirewall](counted),
		policies:  memstore.New[driver.FirewallPolicy](counted),
		groups:    memstore.New[driver.RuleCollectionGroup](counted),
		opts:      opts,

		subscriptionExists: scope.OneOf(opts.AccountID, opts.AzureSubscriptions),
	}
}

// key keys a store by (resourceGroup, name). ARM names are case-insensitive, so
// the key is lower-cased to resolve differently-cased GET/DELETE requests to the
// same resource and keep a re-PUT an in-place update rather than a duplicate.
// Only the map key is normalized; the stored body preserves the original casing.
func key(sub, rg, name string) string {
	return scope.ARMKey(sub, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// sub is the subscription of the call about (rg, name), see scope.SubscriptionHolding.
func (m *Mock) sub(ctx context.Context, rg, name string) string {
	return scope.SubscriptionHolding(ctx, m.firewalls, m.opts.AccountID, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// CreateOrUpdateAzureFirewall stores fw as a full replace and reports whether it
// did not previously exist.
//
//nolint:gocritic,dupl // hugeParam: value copied defensively; firewall/policy CRUD are structurally parallel over distinct types.
func (m *Mock) CreateOrUpdateAzureFirewall(
	ctx context.Context, rg, name string, fw driver.AzureFirewall,
) (*driver.AzureFirewall, bool, error) {
	sub := m.sub(ctx, rg, name)
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "azure firewall name is required")
	}

	_, existed := m.firewalls.Get(key(sub, rg, name))

	stored := cloneFirewall(fw)
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Subscription = sub

	m.firewalls.Set(key(sub, rg, name), stored)

	out := cloneFirewall(stored)

	return &out, !existed, nil
}

// GetAzureFirewall returns the stored firewall.
func (m *Mock) GetAzureFirewall(ctx context.Context, rg, name string) (*driver.AzureFirewall, error) {
	sub := m.sub(ctx, rg, name)
	fw, ok := m.firewalls.Get(key(sub, rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "azure firewall %q not found", name)
	}

	out := cloneFirewall(fw)

	return &out, nil
}

// DeleteAzureFirewall removes the stored firewall.
func (m *Mock) DeleteAzureFirewall(ctx context.Context, rg, name string) (err error) {
	sub := m.sub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/azureFirewalls", name)

	if !m.firewalls.Delete(key(sub, rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "azure firewall %q not found", name)
	}

	return nil
}

// ListAzureFirewalls returns the firewalls in rg, or all when rg is empty
// (subscription-wide list).
func (m *Mock) ListAzureFirewalls(ctx context.Context, rg string) ([]driver.AzureFirewall, error) {
	all := m.firewalls.SortedValues()

	out := make([]driver.AzureFirewall, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) || !scope.Lists(ctx, all[i].Subscription) {
			continue
		}

		out = append(out, cloneFirewall(all[i]))
	}

	return out, nil
}

// CreateOrUpdateFirewallPolicy stores pol as a full replace and reports whether
// it did not previously exist.
//
//nolint:gocritic,dupl // hugeParam: value copied defensively; firewall/policy CRUD are structurally parallel over distinct types.
func (m *Mock) CreateOrUpdateFirewallPolicy(
	ctx context.Context, rg, name string, pol driver.FirewallPolicy,
) (*driver.FirewallPolicy, bool, error) {
	sub := m.policySub(ctx, rg, name)
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "firewall policy name is required")
	}

	_, existed := m.policies.Get(key(sub, rg, name))

	stored := clonePolicy(pol)
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Subscription = sub

	m.policies.Set(key(sub, rg, name), stored)

	out := clonePolicy(stored)

	return &out, !existed, nil
}

// GetFirewallPolicy returns the stored policy.
func (m *Mock) GetFirewallPolicy(ctx context.Context, rg, name string) (*driver.FirewallPolicy, error) {
	sub := m.policySub(ctx, rg, name)
	pol, ok := m.policies.Get(key(sub, rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "firewall policy %q not found", name)
	}

	out := clonePolicy(pol)

	return &out, nil
}

// DeleteFirewallPolicy removes the stored policy.
func (m *Mock) DeleteFirewallPolicy(ctx context.Context, rg, name string) (err error) {
	sub := m.policySub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/firewallPolicies", name)

	if user := m.firewallUsing(sub, rg, name); user != "" {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.ReasonPolicyInUse,
			"Firewall policy %s is referenced by Azure Firewall %s and cannot be deleted. Remove the association first.", name, user)
	}

	if !m.policies.Delete(key(sub, rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "firewall policy %q not found", name)
	}

	m.dropGroups(sub, rg, name)

	return nil
}

// SetSubscriptions wires the store of the subscriptions that exist, for the
// references between them. Without it only the configured ones exist.
func (m *Mock) SetSubscriptions(exists func(subscription string) bool) { m.subscriptionExists = exists }

// firewallUsing returns the name of a firewall that points at the policy, or "".
func (m *Mock) firewallUsing(sub, rg, policy string) string {
	want := "resourceGroups/" + rg + "/providers/Microsoft.Network/firewallPolicies/" + policy

	all := m.firewalls.SortedValues()
	for i := range all {
		rest, _ := strings.CutPrefix(strings.ToLower(all[i].FirewallPolicyID), "/subscriptions/")

		named, local, _ := strings.Cut(rest, "/")
		if strings.EqualFold(local, want) &&
			strings.EqualFold(scope.Means(named, all[i].Subscription, m.opts.AccountID, m.subscriptionExists), sub) {
			return all[i].Name
		}
	}

	return ""
}

// ListFirewallPolicies returns the policies in rg, or all when rg is empty
// (subscription-wide list).
func (m *Mock) ListFirewallPolicies(ctx context.Context, rg string) ([]driver.FirewallPolicy, error) {
	all := m.policies.SortedValues()

	out := make([]driver.FirewallPolicy, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) || !scope.Lists(ctx, all[i].Subscription) {
			continue
		}

		out = append(out, clonePolicy(all[i]))
	}

	return out, nil
}

// cloneFirewall deep-copies a firewall so stored and returned values never alias
// a caller's maps or slices.
//
//nolint:gocritic // hugeParam: clone by value is the intent.
func cloneFirewall(fw driver.AzureFirewall) driver.AzureFirewall {
	out := fw
	out.Zones = append([]string(nil), fw.Zones...)
	out.Tags = cloneStringMap(fw.Tags)
	out.OtherProps = cloneAnyMap(fw.OtherProps)
	out.IPConfigurations = append([]driver.AzureFirewallIPConfig(nil), fw.IPConfigurations...)

	return out
}

// clonePolicy deep-copies a policy so stored and returned values never alias a
// caller's maps.
//
//nolint:gocritic // hugeParam: clone by value is the intent.
func clonePolicy(pol driver.FirewallPolicy) driver.FirewallPolicy {
	out := pol
	out.Tags = cloneStringMap(pol.Tags)
	out.OtherProps = cloneAnyMap(pol.OtherProps)

	return out
}

// cloneAnyMap deep-copies a generic JSON map so no request-owned map or slice is
// aliased into the store.
func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}

	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}

	return out
}

// cloneAnyValue recursively deep-copies a decoded JSON value.
func cloneAnyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneAnyMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = cloneAnyValue(t[i])
		}

		return out
	default:
		return v
	}
}

// cloneStringMap copies a string map, or returns nil for an empty one.
func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}
