package vpc

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var _ driver.SecurityGroupRuleLookup = (*Mock)(nil)

// CheckNewSecurityGroupRules implements driver.SecurityGroupRuleLookup. A group
// that does not exist has no rule yet: adding to it is what fails.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (m *Mock) CheckNewSecurityGroupRules(
	_ context.Context, groupID string, side driver.SecurityGroupRuleSide, rules []driver.SecurityRule,
) error {
	for i := range rules {
		if err := driver.ValidateAWSSecurityRule(&rules[i]); err != nil {
			return err
		}
	}

	current, err := m.rulesOnSide(groupID, side)
	if err != nil {
		return nil //nolint:nilerr // see above
	}

	for i := range rules {
		if findRule(current, &rules[i]) != nil {
			return errors.NewReason(errors.AlreadyExists, "InvalidPermission.Duplicate", "the specified rule already exists")
		}
	}

	return nil
}

// SecurityGroupRulesByID implements driver.SecurityGroupRuleLookup.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (m *Mock) SecurityGroupRulesByID(
	_ context.Context, groupID string, side driver.SecurityGroupRuleSide, ids []string,
) ([]driver.SecurityRule, error) {
	current, err := m.rulesOnSide(groupID, side)
	if err != nil {
		return nil, err
	}

	out := make([]driver.SecurityRule, 0, len(ids))

	for _, id := range ids {
		at := slices.IndexFunc(current, func(r driver.SecurityRule) bool { return r.RuleID == id })
		if at < 0 {
			return nil, errors.Newf(errors.NotFound, "security group rule %q not found", id)
		}

		out = append(out, current[at])
	}

	return out, nil
}

// MatchingSecurityGroupRule implements driver.SecurityGroupRuleLookup.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (m *Mock) MatchingSecurityGroupRule(
	_ context.Context, groupID string, side driver.SecurityGroupRuleSide, rule *driver.SecurityRule,
) (*driver.SecurityRule, error) {
	current, err := m.rulesOnSide(groupID, side)
	if err != nil {
		return nil, err
	}

	found := findRule(current, rule)
	if found == nil {
		return nil, errors.New(errors.NotFound, "the specified security group rule does not exist")
	}

	return found, nil
}

func findRule(rules []driver.SecurityRule, want *driver.SecurityRule) *driver.SecurityRule {
	for i := range rules {
		if rules[i].Matches(want) {
			return &rules[i]
		}
	}

	return nil
}

// rulesOnSide returns a copy of the rules on one or both sides of a group.
func (m *Mock) rulesOnSide(groupID string, side driver.SecurityGroupRuleSide) ([]driver.SecurityRule, error) {
	sg, ok := m.securityGroups.Get(groupID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "security group %q not found", groupID)
	}

	info := toSGInfo(sg)

	switch side {
	case driver.IngressRules:
		return info.IngressRules, nil
	case driver.EgressRules:
		return info.EgressRules, nil
	default:
		return append(info.IngressRules, info.EgressRules...), nil
	}
}
