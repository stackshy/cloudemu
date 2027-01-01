package loadbalancer

import (
	"context"
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements the optional Azure LB surface.
var _ driver.AzureLoadBalancers = (*Mock)(nil)

// azureLBKey keys the native store by (subscription, resourceGroup, name), matching ARM's
// addressing. ARM resource-group and resource names are case-insensitive, so
// the key is lower-cased to resolve differently-cased GET/DELETE/sub-resource
// requests to the same load balancer and keep re-PUT an in-place update rather
// than a duplicate. Only the internal map key is normalized; the stored body's
// id/name casing is preserved verbatim.
func azureLBKey(sub, rg, name string) string {
	return scope.ARMKey(sub, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// sub is the subscription of the call about (rg, name), see scope.SubscriptionHolding.
func (m *Mock) sub(ctx context.Context, rg, name string) string {
	return scope.SubscriptionHolding(ctx, m.azureLBs, m.opts.AccountID, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// CreateOrUpdateAzureLoadBalancer stores the ARM load balancer as a full
// replace: the payload becomes the complete state, so any child (pool, rule,
// probe, frontend) omitted from it is dropped.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: value carries slices copied defensively below.
func (m *Mock) CreateOrUpdateAzureLoadBalancer(ctx context.Context, rg, name string,
	lb driver.AzureLoadBalancer,
) (*driver.AzureLoadBalancer, error) {
	sub := m.sub(ctx, rg, name)
	if name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "load balancer name is required")
	}

	if err := validateAzureLB(&lb); err != nil {
		return nil, err
	}

	stored := cloneAzureLB(lb)
	fillAzureLB(&stored)
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Subscription = sub
	stored.ProvisioningState = "Succeeded"

	m.azureLBs.Set(azureLBKey(sub, rg, name), stored)

	return m.readAzureLB(ctx, stored), nil
}

// GetAzureLoadBalancer returns the stored ARM load balancer.
func (m *Mock) GetAzureLoadBalancer(ctx context.Context, rg, name string) (*driver.AzureLoadBalancer, error) {
	sub := m.sub(ctx, rg, name)
	lb, ok := m.azureLBs.Get(azureLBKey(sub, rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "load balancer %q not found", name)
	}

	return m.readAzureLB(ctx, lb), nil
}

// readAzureLB returns a copy of lb with its backend pool members.
//
//nolint:gocritic // hugeParam: a stored value, copied by the clone.
func (m *Mock) readAzureLB(ctx context.Context, lb driver.AzureLoadBalancer) *driver.AzureLoadBalancer {
	out := cloneAzureLB(lb)
	m.withMembers(&out, m.attachments(ctx))

	return &out
}

// DeleteAzureLoadBalancer removes the stored ARM load balancer, unless a
// network interface still references it.
func (m *Mock) DeleteAzureLoadBalancer(ctx context.Context, rg, name string) error {
	sub := m.sub(ctx, rg, name)
	if m.azureLBs.Has(azureLBKey(sub, rg, name)) {
		if err := m.checkNotInUse(ctx, sub, rg, name); err != nil {
			return err
		}
	}

	return m.PurgeAzureLoadBalancer(ctx, rg, name)
}

// PurgeAzureLoadBalancer removes the stored ARM load balancer whether or not a
// network interface references it.
func (m *Mock) PurgeAzureLoadBalancer(ctx context.Context, rg, name string) (err error) {
	sub := m.sub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/loadBalancers", name)

	if !m.azureLBs.Delete(azureLBKey(sub, rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "load balancer %q not found", name)
	}

	return nil
}

// ListAzureLoadBalancers returns the stored ARM load balancers in rg, or all
// when rg is empty (subscription-wide list).
func (m *Mock) ListAzureLoadBalancers(ctx context.Context, rg string) ([]driver.AzureLoadBalancer, error) {
	all := m.azureLBs.SortedValues()

	refs := m.attachments(ctx)

	out := make([]driver.AzureLoadBalancer, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) || !scope.Lists(ctx, all[i].Subscription) {
			continue
		}

		lb := cloneAzureLB(all[i])
		m.withMembers(&lb, refs)

		out = append(out, lb)
	}

	return out, nil
}

// cloneAzureLB deep-copies the nested slices so stored and returned values
// never alias a caller's slices. The members of the pools are left out: they
// are computed on read.
//
//nolint:gocritic // hugeParam: clone by value is the intent.
func cloneAzureLB(lb driver.AzureLoadBalancer) driver.AzureLoadBalancer {
	out := lb
	out.PoolMembers = nil
	out.Frontends = append([]driver.AzureLBFrontend(nil), lb.Frontends...)
	out.BackendPools = append([]string(nil), lb.BackendPools...)
	out.Rules = append([]driver.AzureLBRule(nil), lb.Rules...)
	out.Probes = append([]driver.AzureLBProbe(nil), lb.Probes...)
	out.NatRules = append([]driver.AzureLBNatRule(nil), lb.NatRules...)
	out.NatPools = append([]driver.AzureLBNatPool(nil), lb.NatPools...)
	out.OutboundRules = append([]driver.AzureLBOutboundRule(nil), lb.OutboundRules...)

	if len(lb.Tags) > 0 {
		out.Tags = make(map[string]string, len(lb.Tags))
		for k, v := range lb.Tags {
			out.Tags[k] = v
		}
	}

	return out
}

// UpsertAzureLBBackendPool adds poolName to the load balancer's backend pools
// if absent, leaving every other child untouched.
//
//cloudemu:operation arm
func (m *Mock) UpsertAzureLBBackendPool(ctx context.Context, rg, name, poolName string) (*driver.AzureLoadBalancer, error) {
	sub := m.sub(ctx, rg, name)
	if poolName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "backend address pool name is required")
	}

	var updated driver.AzureLoadBalancer

	ok := m.azureLBs.Update(azureLBKey(sub, rg, name), func(lb driver.AzureLoadBalancer) driver.AzureLoadBalancer {
		if !containsString(lb.BackendPools, poolName) {
			lb.BackendPools = append(append([]string(nil), lb.BackendPools...), poolName)
		}

		updated = lb

		return lb
	})
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "load balancer %q not found", name)
	}

	return m.readAzureLB(ctx, updated), nil
}

// DeleteAzureLBBackendPool removes a single backend pool by name, leaving
// every other child untouched. Returns FailedPrecondition (ARM
// InUseDeleteCannotProceed, surfaced as 409) if a load balancing rule or
// outbound rule on the same load balancer still references the pool: a
// standalone child DELETE bypasses the whole-LB reference validation a
// full-replace PUT goes through (validateAzureLB), so this is the only guard
// stopping a rule from being left pointing at a pool that no longer exists.
func (m *Mock) DeleteAzureLBBackendPool(ctx context.Context, rg, name, poolName string) (err error) {
	sub := m.sub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/loadBalancers/backendAddressPools", name, poolName)

	var (
		poolMissing bool
		inUse       error
	)

	ok := m.azureLBs.Update(azureLBKey(sub, rg, name), func(lb driver.AzureLoadBalancer) driver.AzureLoadBalancer {
		idx := indexOfString(lb.BackendPools, poolName)
		if idx == -1 {
			poolMissing = true

			return lb
		}

		if ref := poolReferencedBy(&lb, poolName); ref != "" {
			inUse = cerrors.Newf(cerrors.FailedPrecondition,
				"backend address pool %q is in use by %s and cannot be deleted", poolName, ref)

			return lb
		}

		lb.BackendPools = removeStringAt(lb.BackendPools, idx)

		return lb
	})
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "load balancer %q not found", name)
	}

	if poolMissing {
		return cerrors.Newf(cerrors.NotFound, "backend address pool %q not found", poolName)
	}

	if inUse != nil {
		return inUse
	}

	return nil
}

// poolReferencedBy returns a description of the first sibling load balancing
// rule or outbound rule that references poolName, or "" if none does.
func poolReferencedBy(lb *driver.AzureLoadBalancer, poolName string) string {
	for i := range lb.Rules {
		if strings.EqualFold(lb.Rules[i].BackendPoolName, poolName) {
			return fmt.Sprintf("load balancing rule %q", lb.Rules[i].Name)
		}
	}

	for i := range lb.OutboundRules {
		if strings.EqualFold(lb.OutboundRules[i].BackendPoolName, poolName) {
			return fmt.Sprintf("outbound rule %q", lb.OutboundRules[i].Name)
		}
	}

	return ""
}

// UpsertAzureLBNatRule creates or replaces a single inbound NAT rule by name,
// leaving every other child untouched.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpsertAzureLBNatRule(
	ctx context.Context, rg, name, natRuleName string, rule driver.AzureLBNatRule,
) (*driver.AzureLoadBalancer, error) {
	sub := m.sub(ctx, rg, name)
	if natRuleName == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "inbound NAT rule name is required")
	}

	rule.Name = natRuleName
	fillNatRule(&rule)

	var (
		updated driver.AzureLoadBalancer
		valErr  error
	)

	ok := m.azureLBs.Update(azureLBKey(sub, rg, name), func(lb driver.AzureLoadBalancer) driver.AzureLoadBalancer {
		if rule.FrontendName != "" && !hasFrontend(lb.Frontends, rule.FrontendName) {
			valErr = cerrors.Newf(cerrors.InvalidArgument,
				"inbound NAT rule %q references frontend IP configuration %q that does not exist",
				natRuleName, rule.FrontendName)

			return lb
		}

		rules := append([]driver.AzureLBNatRule(nil), lb.NatRules...)

		replaced := false

		for i := range rules {
			if strings.EqualFold(rules[i].Name, natRuleName) {
				rules[i] = rule
				replaced = true

				break
			}
		}

		if !replaced {
			rules = append(rules, rule)
		}

		lb.NatRules = rules
		updated = lb

		return lb
	})
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "load balancer %q not found", name)
	}

	if valErr != nil {
		return nil, valErr
	}

	return m.readAzureLB(ctx, updated), nil
}

// DeleteAzureLBNatRule removes a single inbound NAT rule by name, leaving
// every other child untouched.
func (m *Mock) DeleteAzureLBNatRule(ctx context.Context, rg, name, natRuleName string) (err error) {
	sub := m.sub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/loadBalancers/inboundNatRules", name, natRuleName)

	ruleMissing := false

	ok := m.azureLBs.Update(azureLBKey(sub, rg, name), func(lb driver.AzureLoadBalancer) driver.AzureLoadBalancer {
		idx := -1

		for i := range lb.NatRules {
			if strings.EqualFold(lb.NatRules[i].Name, natRuleName) {
				idx = i
				break
			}
		}

		if idx == -1 {
			ruleMissing = true

			return lb
		}

		lb.NatRules = append(append([]driver.AzureLBNatRule(nil), lb.NatRules[:idx]...), lb.NatRules[idx+1:]...)

		return lb
	})
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "load balancer %q not found", name)
	}

	if ruleMissing {
		return cerrors.Newf(cerrors.NotFound, "inbound NAT rule %q not found", natRuleName)
	}

	return nil
}

// hasFrontend reports whether name matches a frontend IP configuration in in.
func hasFrontend(in []driver.AzureLBFrontend, name string) bool {
	for i := range in {
		if strings.EqualFold(in[i].Name, name) {
			return true
		}
	}

	return false
}

// containsString reports whether s is present in in.
func containsString(in []string, s string) bool {
	return indexOfString(in, s) != -1
}

// indexOfString returns the index of s in in, or -1 if absent. Matching is
// case-insensitive because ARM child names are case-insensitive.
func indexOfString(in []string, s string) int {
	for i, v := range in {
		if strings.EqualFold(v, s) {
			return i
		}
	}

	return -1
}

// removeStringAt returns a copy of in with the element at idx removed.
func removeStringAt(in []string, idx int) []string {
	out := make([]string, 0, len(in)-1)
	out = append(out, in[:idx]...)
	out = append(out, in[idx+1:]...)

	return out
}
