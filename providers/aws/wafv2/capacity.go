package wafv2

import (
	"context"
	"encoding/json"
)

const (
	// maxWebACLCapacity is the hard per-web-ACL WCU ceiling. Above 1500 WCU is
	// allowed but billed extra, so only 5000 is enforced.
	maxWebACLCapacity = 5000
	// maxRuleGroupCapacity is the hard WCU ceiling for a rule group.
	maxRuleGroupCapacity = 5000
)

// CheckCapacity computes the WCU capacity required by a set of rules in a
// scope using the AWS WAF cost table (see wcu.go). An empty rule set reports
// zero capacity. A rule group reference counts the referenced group's declared
// capacity.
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
		return 0, nil
	}

	var parsed []struct {
		Statement *wcuStatement `json:"Statement"`
	}

	if err := json.Unmarshal(rules, &parsed); err != nil {
		return 0, invalidParameter("Rules must be a JSON array: %v", err)
	}

	var total int64

	for i := range parsed {
		if parsed[i].Statement == nil {
			continue
		}

		cost, err := m.statementWCU(scope, parsed[i].Statement)
		if err != nil {
			return 0, err
		}

		total += cost
	}

	return total, nil
}

// webACLCapacity computes a web ACL's WCU and rejects it above the web ACL quota.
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
