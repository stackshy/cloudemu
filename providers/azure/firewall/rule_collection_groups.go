package firewall

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azurefirewall/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Real Azure accepts rule collection group and rule collection priorities in
// this range.
const (
	minRulePriority = 100
	maxRulePriority = 65000
)

// policySub is the subscription of the call about the policy, see scope.SubscriptionHolding.
func (m *Mock) policySub(ctx context.Context, rg, policy string) string {
	return scope.SubscriptionHolding(ctx, m.policies, m.opts.AccountID, strings.ToLower(rg)+"/"+strings.ToLower(policy))
}

// groupKey keys a rule collection group under its policy.
func groupKey(sub, rg, policy, name string) string {
	return key(sub, rg, policy) + "/" + strings.ToLower(name)
}

// CreateOrUpdateRuleCollectionGroup stores g under the policy as a full
// replace.
func (m *Mock) CreateOrUpdateRuleCollectionGroup(
	ctx context.Context, rg, policy, name string, g driver.RuleCollectionGroup,
) (*driver.RuleCollectionGroup, bool, error) {
	sub := m.policySub(ctx, rg, policy)
	if _, ok := m.policies.Get(key(sub, rg, policy)); !ok {
		return nil, false, cerrors.Newf(cerrors.NotFound, "firewall policy %q not found", policy)
	}

	if err := validateGroupPriorities(&g); err != nil {
		return nil, false, err
	}

	k := groupKey(sub, rg, policy, name)
	_, existed := m.groups.Get(k)

	stored := cloneGroup(g)
	stored.Name = name
	m.groups.Set(k, stored)

	out := cloneGroup(stored)

	return &out, !existed, nil
}

func validateGroupPriorities(g *driver.RuleCollectionGroup) error {
	if g.Priority < minRulePriority || g.Priority > maxRulePriority {
		return cerrors.Newf(cerrors.InvalidArgument,
			"rule collection group priority %d must be between %d and %d", g.Priority, minRulePriority, maxRulePriority)
	}

	names := map[string]bool{}

	for _, rc := range g.RuleCollections {
		obj, _ := rc.(map[string]any)
		name, _ := obj["name"].(string)

		if names[strings.ToLower(name)] {
			return cerrors.Newf(cerrors.InvalidArgument, "rule collection name %q is not unique in the group", name)
		}

		names[strings.ToLower(name)] = true

		p, ok := obj["priority"].(float64)
		if !ok || p < minRulePriority || p > maxRulePriority {
			return cerrors.Newf(cerrors.InvalidArgument,
				"rule collection %q priority must be between %d and %d", name, minRulePriority, maxRulePriority)
		}

		if err := validateCollectionRuleTypes(name, obj); err != nil {
			return err
		}
	}

	return nil
}

// Rule collection and rule types of FirewallPolicyRuleCollectionGroup.
const (
	natRuleCollection    = "FirewallPolicyNatRuleCollection"
	filterRuleCollection = "FirewallPolicyFilterRuleCollection"
	natRule              = "NatRule"
	applicationRule      = "ApplicationRule"
	networkRule          = "NetworkRule"
	dnatAction           = "DNAT"
)

// validateCollectionRuleTypes enforces the pairing of a rule collection's type
// with its rules: a NAT collection holds only NatRule items and its action is
// DNAT; a filter collection holds only ApplicationRule and NetworkRule items.
func validateCollectionRuleTypes(name string, obj map[string]any) error {
	collType, _ := obj["ruleCollectionType"].(string)

	allowed := map[string]bool{}

	switch collType {
	case natRuleCollection:
		allowed[natRule] = true

		action, _ := obj["action"].(map[string]any)
		if t, _ := action["type"].(string); t != "" && !strings.EqualFold(t, dnatAction) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"rule collection %q of type %s must use action DNAT, not %s", name, natRuleCollection, t)
		}
	case filterRuleCollection:
		allowed[applicationRule] = true
		allowed[networkRule] = true
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "rule collection %q has unsupported ruleCollectionType %q", name, collType)
	}

	rules, _ := obj["rules"].([]any)
	for _, raw := range rules {
		rule, _ := raw.(map[string]any)
		ruleType, _ := rule["ruleType"].(string)

		if !allowed[ruleType] {
			ruleName, _ := rule["name"].(string)

			return cerrors.Newf(cerrors.InvalidArgument,
				"rule %q of type %q is not allowed in rule collection %q of type %s", ruleName, ruleType, name, collType)
		}
	}

	return nil
}

// GetRuleCollectionGroup returns one group of a policy.
func (m *Mock) GetRuleCollectionGroup(ctx context.Context, rg, policy, name string) (*driver.RuleCollectionGroup, error) {
	sub := m.policySub(ctx, rg, policy)
	g, ok := m.groups.Get(groupKey(sub, rg, policy, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "rule collection group %q not found", name)
	}

	out := cloneGroup(g)

	return &out, nil
}

// DeleteRuleCollectionGroup removes one group of a policy.
func (m *Mock) DeleteRuleCollectionGroup(ctx context.Context, rg, policy, name string) (err error) {
	sub := m.policySub(ctx, rg, policy)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Network/firewallPolicies/ruleCollectionGroups", policy, name)

	if !m.groups.Delete(groupKey(sub, rg, policy, name)) {
		return cerrors.Newf(cerrors.NotFound, "rule collection group %q not found", name)
	}

	return nil
}

// ListRuleCollectionGroups returns a policy's groups sorted by name.
func (m *Mock) ListRuleCollectionGroups(ctx context.Context, rg, policy string) ([]driver.RuleCollectionGroup, error) {
	sub := m.policySub(ctx, rg, policy)
	if _, ok := m.policies.Get(key(sub, rg, policy)); !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "firewall policy %q not found", policy)
	}

	prefix := key(sub, rg, policy) + "/"
	out := []driver.RuleCollectionGroup{}

	keys := m.groups.Keys()
	slices.Sort(keys)

	for _, k := range keys {
		if g, ok := m.groups.Get(k); ok && strings.HasPrefix(k, prefix) {
			out = append(out, cloneGroup(g))
		}
	}

	return out, nil
}

// dropGroups removes every rule collection group of a deleted policy.
func (m *Mock) dropGroups(sub, rg, policy string) {
	prefix := key(sub, rg, policy) + "/"

	for _, k := range m.groups.Keys() {
		if strings.HasPrefix(k, prefix) {
			m.groups.Delete(k)
		}
	}
}

func cloneGroup(g driver.RuleCollectionGroup) driver.RuleCollectionGroup {
	out := g
	out.RuleCollections = make([]any, len(g.RuleCollections))

	for i, rc := range g.RuleCollections {
		out.RuleCollections[i] = cloneAnyValue(rc)
	}

	return out
}
