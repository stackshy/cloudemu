package loadbalancer

// Cloud Armor security policy rules (compute.securityPolicies). Every policy
// has a default rule at the lowest priority, and priorities are unique.

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	defaultRulePriority = 2147483647
	fieldRules          = "rules"
	fieldPriority       = "priority"
	kindSecurityRule    = "compute#securityPolicyRule"
)

const (
	ruleAllow = "allow"

	armorBackend  = "CLOUD_ARMOR"
	armorNetwork  = "CLOUD_ARMOR_NETWORK"
	armorInternal = "CLOUD_ARMOR_INTERNAL_SERVICE"

	fieldMatch        = "match"
	fieldNetworkMatch = "networkMatch"
	fieldSrcRanges    = "srcIpRanges"

	actionThrottle = "throttle"
	actionRateBan  = "rate_based_ban"
)

// ruleActions lists the actions a policy of the given type accepts. A network
// policy drops packets, so it also takes a deny without a status.
func ruleActions(policyType string) []string {
	actions := []string{ruleAllow, "deny(403)", "deny(404)", "deny(502)", actionThrottle, actionRateBan}

	switch policyType {
	case armorBackend:
		return append(actions, "redirect")
	case armorNetwork:
		return append(actions, "deny")
	case armorInternal:
		return append(actions, "fairshare")
	}

	return actions
}

func prepareSecurityPolicy(res *driver.GCPResource) error {
	setDefault(res.Body, fieldType, armorBackend)

	policyType := str(res.Body, fieldType)

	err := checkEnum(fieldType, policyType, []string{armorBackend, "CLOUD_ARMOR_EDGE", armorNetwork, armorInternal})
	if err != nil {
		return err
	}

	rules := rulesOf(res.Body)
	seen := make(map[int]bool, len(rules))

	for _, rule := range rules {
		priority, err := checkRule(rule, policyType)
		if err != nil {
			return err
		}

		if seen[priority] {
			return cerrors.New(cerrors.InvalidArgument, "Cannot have rules with the same priorities.")
		}

		seen[priority] = true
	}

	if !seen[defaultRulePriority] {
		rules = append(rules, defaultRule(policyType))
	}

	storeRules(res.Body, rules)

	return nil
}

// defaultRule is the allow-all rule every policy has. A network policy matches
// packets through networkMatch.
func defaultRule(policyType string) map[string]any {
	rule := map[string]any{
		"kind": kindSecurityRule, fieldPriority: defaultRulePriority, "action": ruleAllow, "preview": false,
		"description": "default rule",
	}

	if policyType == armorNetwork {
		rule[fieldNetworkMatch] = map[string]any{fieldSrcRanges: []any{"*"}}
	} else {
		rule[fieldMatch] = map[string]any{
			"versionedExpr": "SRC_IPS_V1",
			"config":        map[string]any{fieldSrcRanges: []any{"*"}},
		}
	}

	return rule
}

// checkRule validates one rule, fills its server fields and returns its priority.
func checkRule(rule map[string]any, policyType string) (int, error) {
	priority, ok := intOf(rule[fieldPriority])
	if !ok || priority < 0 {
		return 0, invalidField("rules.priority", rule[fieldPriority])
	}

	action := str(rule, "action")
	if !slices.Contains(ruleActions(policyType), action) {
		return 0, invalidField("rules.action", action)
	}

	if (action == actionThrottle || action == actionRateBan) && rule["rateLimitOptions"] == nil {
		return 0, requiredField("rules.rateLimitOptions")
	}

	want, other := fieldMatch, fieldNetworkMatch
	if policyType == armorNetwork {
		want, other = other, want
	}

	if rule[want] == nil {
		return 0, requiredField("rules." + want)
	}

	if rule[other] != nil {
		return 0, invalidField("rules."+other, "not allowed in a "+policyType+" policy")
	}

	rule["kind"] = kindSecurityRule
	setDefault(rule, "preview", false)

	return priority, nil
}

func rulesOf(body map[string]any) []map[string]any {
	raw, _ := body[fieldRules].([]any)
	out := make([]map[string]any, 0, len(raw))

	for _, r := range raw {
		if rule, ok := r.(map[string]any); ok {
			out = append(out, rule)
		}
	}

	return out
}

// storeRules keeps rules ordered by priority, as real GCP returns them.
func storeRules(body map[string]any, rules []map[string]any) {
	slices.SortStableFunc(rules, func(a, b map[string]any) int {
		x, _ := intOf(a[fieldPriority])
		y, _ := intOf(b[fieldPriority])

		return x - y
	})

	out := make([]any, len(rules))
	for i := range rules {
		out[i] = rules[i]
	}

	body[fieldRules] = out
}

func ruleIndex(rules []map[string]any, priority int) int {
	return slices.IndexFunc(rules, func(r map[string]any) bool {
		p, ok := intOf(r[fieldPriority])
		return ok && p == priority
	})
}

func noSuchRule(policy string, priority int) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'priority': '%d'. Security policy '%s' has no rule at that priority.", priority, policy)
}

// editRules runs edit over the policy's rules and stores the validated result.
func (m *Mock) editRules(ctx context.Context, scope, policy string,
	edit func([]map[string]any) ([]map[string]any, error),
) error {
	return m.editResource(ctx, collSecurityPolicies, scope, policy, func(res *driver.GCPResource) error {
		rules, err := edit(rulesOf(res.Body))
		if err != nil {
			return err
		}

		storeRules(res.Body, rules)

		return m.prepareUpdate(res)
	})
}

// AddGCPSecurityPolicyRule adds a rule at an unused priority.
//
//cloudemu:operation compute
func (m *Mock) AddGCPSecurityPolicyRule(ctx context.Context, scope, policy string, rule map[string]any) error {
	return m.editRules(ctx, scope, policy, func(rules []map[string]any) ([]map[string]any, error) {
		return append(rules, cloneBody(rule)), nil
	})
}

// PatchGCPSecurityPolicyRule merges rule onto the rule at priority.
//
//cloudemu:operation compute
func (m *Mock) PatchGCPSecurityPolicyRule(ctx context.Context, scope, policy string, priority int, rule map[string]any) error {
	return m.editRules(ctx, scope, policy, func(rules []map[string]any) ([]map[string]any, error) {
		i := ruleIndex(rules, priority)
		if i < 0 {
			return nil, noSuchRule(policy, priority)
		}

		for k, v := range rule {
			rules[i][k] = cloneValue(v)
		}

		return rules, nil
	})
}

// RemoveGCPSecurityPolicyRule removes the rule at priority. The default rule
// cannot be removed.
//
//cloudemu:operation compute
func (m *Mock) RemoveGCPSecurityPolicyRule(ctx context.Context, scope, policy string, priority int) error {
	return m.editRules(ctx, scope, policy, func(rules []map[string]any) ([]map[string]any, error) {
		i := ruleIndex(rules, priority)

		switch {
		case i < 0:
			return nil, noSuchRule(policy, priority)
		case priority == defaultRulePriority:
			return nil, cerrors.New(cerrors.InvalidArgument, "Cannot remove the default rule.")
		}

		return slices.Delete(rules, i, i+1), nil
	})
}

// GetGCPSecurityPolicyRule returns the rule at priority.
func (m *Mock) GetGCPSecurityPolicyRule(ctx context.Context, scope, policy string, priority int) (map[string]any, error) {
	res, err := m.GetGCPResource(ctx, collSecurityPolicies, scope, policy)
	if err != nil {
		return nil, err
	}

	rules := rulesOf(res.Body)

	i := ruleIndex(rules, priority)
	if i < 0 {
		return nil, noSuchRule(policy, priority)
	}

	return rules[i], nil
}
