package wafv2

import (
	"context"
	"encoding/json"
)

// Web ACL Capacity Units (WCU) heuristics. Real WAF derives WCU from the exact
// statement types in each rule; the emulator does not model the full WCU cost
// table, so it computes a deterministic, self-consistent estimate: a base cost
// per rule plus a per-statement increment for rate-based/managed statements
// that WAF charges more for. This gives stable, plausible values for tooling
// that reads CheckCapacity without pretending to be the authoritative table.
const (
	wcuPerRule           = 1
	wcuRateBasedStmt     = 2
	wcuManagedGroupStmt  = 10
	wcuMinReported       = 1
	wcuEmptyRulesReports = 0

	// maxWebACLCapacity and maxRuleGroupCapacity are the hard WCU ceilings AWS
	// documents. The default web ACL limit of 1500 can be exceeded up to 5000 at
	// extra cost, so only the hard ceiling is enforced.
	maxWebACLCapacity    = 5000
	maxRuleGroupCapacity = 5000
)

// checkCapacityRule is the minimal shape of a Rule needed to estimate WCU.
type checkCapacityRule struct {
	Statement json.RawMessage `json:"Statement"`
}

// CheckCapacity estimates the WCU capacity required by a set of rules in a
// scope. See the WCU heuristic constants for the (documented, non-authoritative)
// cost model. An empty rule set reports zero capacity. A rule group reference
// counts the referenced group's declared capacity.
func (m *Mock) CheckCapacity(_ context.Context, scope string, rules json.RawMessage) (int64, error) {
	if scope == "" {
		return 0, invalidParameter("Scope is required")
	}

	return m.rulesCapacity(scope, rules)
}

// rulesCapacity is the single WCU computation shared by CheckCapacity, web ACL
// and rule group create/update, so all of them agree.
func (m *Mock) rulesCapacity(scope string, rules json.RawMessage) (int64, error) {
	if len(rules) == 0 {
		return wcuEmptyRulesReports, nil
	}

	var parsed []checkCapacityRule
	if err := json.Unmarshal(rules, &parsed); err != nil {
		return 0, invalidParameter("Rules must be a JSON array: %v", err)
	}

	var total int64
	for i := range parsed {
		cost, err := m.ruleCost(scope, parsed[i].Statement)
		if err != nil {
			return 0, err
		}

		total += cost
	}

	if total < wcuMinReported && len(parsed) > 0 {
		total = wcuMinReported
	}

	return total, nil
}

// ruleCost is the WCU of one rule: a rule group reference costs the group's
// declared capacity, anything else the base-plus-statement heuristic.
func (m *Mock) ruleCost(scope string, stmt json.RawMessage) (int64, error) {
	var probe struct {
		Ref *struct {
			ARN string `json:"ARN"`
		} `json:"RuleGroupReferenceStatement"`
	}

	if len(stmt) > 0 && json.Unmarshal(stmt, &probe) == nil && probe.Ref != nil {
		gd, ok := m.ruleGroupByARN(probe.Ref.ARN)
		if !ok {
			return 0, nonexistent("rule group %q not found", probe.Ref.ARN)
		}

		gd.mu.RLock()
		defer gd.mu.RUnlock()

		if gd.grp.Scope != scope {
			return 0, invalidParameter("rule group %q is not in scope %s", probe.Ref.ARN, scope)
		}

		return gd.grp.Capacity, nil
	}

	return wcuPerRule + statementCost(stmt), nil
}

// webACLCapacity computes a web ACL's WCU and rejects it above the hard ceiling.
func (m *Mock) webACLCapacity(scope string, rules json.RawMessage) (int64, error) {
	total, err := m.rulesCapacity(scope, rules)
	if err != nil {
		return 0, err
	}

	if total > maxWebACLCapacity {
		return 0, limitsExceeded("web ACL capacity %d exceeds the maximum of %d WCU", total, maxWebACLCapacity)
	}

	return total, nil
}

// checkRuleGroupFits rejects rules whose WCU exceeds the group's fixed capacity.
func (m *Mock) checkRuleGroupFits(scope string, capacity int64, rules json.RawMessage) error {
	total, err := m.rulesCapacity(scope, rules)
	if err != nil {
		return err
	}

	if total > capacity {
		return limitsExceeded("rules need %d WCU but the rule group capacity is %d", total, capacity)
	}

	return nil
}

// statementCost adds extra WCU for statement kinds WAF charges more for.
func statementCost(stmt json.RawMessage) int64 {
	if len(stmt) == 0 {
		return 0
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(stmt, &probe); err != nil {
		return 0
	}

	var extra int64

	if _, ok := probe["RateBasedStatement"]; ok {
		extra += wcuRateBasedStmt
	}

	if _, ok := probe["ManagedRuleGroupStatement"]; ok {
		extra += wcuManagedGroupStmt
	}

	return extra
}
