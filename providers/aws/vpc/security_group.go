package vpc

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// ModifySecurityGroupRule replaces the permission fields (protocol, port range,
// single target, and description) of the ingress/egress rule identified by
// ruleID within groupID, preserving the rule's RuleID, egress side, and Tags.
// It backs the AWS-only ec2:ModifySecurityGroupRules action and is exposed via
// the wire layer's optional sgRuleMutator interface. Azure/GCP/OCI have no
// concept of an sgr- rule id, so this is deliberately not on the shared driver.
//
// A missing group is NotFound (mapped to InvalidGroup.NotFound); an absent
// ruleID is a NotFound naming the rule (mapped to
// InvalidSecurityGroupRuleId.NotFound).
//
//nolint:gocritic // hugeParam: updated mirrors the driver's by-value SecurityRule shape.
func (m *Mock) ModifySecurityGroupRule(_ context.Context, groupID, ruleID string, updated driver.SecurityRule) error {
	if err := driver.ValidateAWSSecurityRule(&updated); err != nil {
		return err
	}

	if !m.securityGroups.Has(groupID) {
		return errors.Newf(errors.NotFound, "security group %q not found", groupID)
	}

	found := false

	m.securityGroups.Update(groupID, func(sg *sgData) *sgData {
		if applyRuleUpdate(sg.IngressRules, ruleID, updated) || applyRuleUpdate(sg.EgressRules, ruleID, updated) {
			found = true
		}

		return sg
	})

	if !found {
		return errors.Newf(errors.NotFound, "security group rule %q not found", ruleID)
	}

	return nil
}

// applyRuleUpdate overwrites the permission fields of the rule in rules whose
// RuleID equals ruleID, keeping its RuleID and Tags. It reports whether a
// matching rule was found.
//
//nolint:gocritic // hugeParam: updated mirrors the driver's by-value SecurityRule shape.
func applyRuleUpdate(rules []driver.SecurityRule, ruleID string, updated driver.SecurityRule) bool {
	for i := range rules {
		if rules[i].RuleID != ruleID {
			continue
		}

		rules[i].Protocol = updated.Protocol
		rules[i].FromPort = updated.FromPort
		rules[i].ToPort = updated.ToPort
		rules[i].CIDR = updated.CIDR
		rules[i].IPv6CIDR = updated.IPv6CIDR
		rules[i].PrefixListID = updated.PrefixListID
		rules[i].ReferencedGroupID = updated.ReferencedGroupID
		rules[i].ReferencedGroupOwnerID = updated.ReferencedGroupOwnerID
		rules[i].Description = updated.Description

		return true
	}

	return false
}

// SetSecurityGroupRuleDescription sets (or clears, when description is empty)
// the free-text description of the rule identified by ruleID on the ingress or
// egress list of groupID, per egress. It backs
// ec2:UpdateSecurityGroupRuleDescriptions{Ingress,Egress} and, like
// ModifySecurityGroupRule, is exposed only through the AWS-only optional
// interface. Direction is honored: an egress rule id passed with egress=false
// misses and yields a rule-not-found error.
func (m *Mock) SetSecurityGroupRuleDescription(_ context.Context, groupID, ruleID string, egress bool, description string) error {
	if !m.securityGroups.Has(groupID) {
		return errors.Newf(errors.NotFound, "security group %q not found", groupID)
	}

	found := false

	m.securityGroups.Update(groupID, func(sg *sgData) *sgData {
		rules := sg.IngressRules
		if egress {
			rules = sg.EgressRules
		}

		for i := range rules {
			if rules[i].RuleID == ruleID {
				rules[i].Description = description
				found = true
			}
		}

		return sg
	})

	if !found {
		return errors.Newf(errors.NotFound, "security group rule %q not found", ruleID)
	}

	return nil
}

var _ driver.PacketRules = (*Mock)(nil)

// Attach implements driver.PacketRules. EC2 knows the VPC, subnet and security
// groups of its instances.
func (*Mock) Attach(_ context.Context, _ *driver.Attachment) error { return nil }

// PacketRules returns the security groups of the attachment, then the network
// ACL of its subnet.
func (m *Mock) PacketRules(_ context.Context, a *driver.Attachment) ([]driver.RuleLayer, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	groups := driver.RuleLayer{Name: "security group", Stateful: true}

	for _, id := range a.SecurityGroupIDs {
		if sg, ok := m.securityGroups.Get(id); ok {
			info := toSGInfo(sg)
			groups.Rules = append(groups.Rules, driver.SecurityGroupRules(&info, m.prefixListCIDRs)...)
		}
	}

	out := []driver.RuleLayer{groups}

	for _, assoc := range m.aclAssocs.SortedValues() {
		if assoc.SubnetID != a.SubnetID {
			continue
		}

		if acl, ok := m.networkACLs.Get(assoc.NetworkACLID); ok {
			info := toNetworkACLInfo(acl)
			out = append(out, driver.RuleLayer{Name: "network ACL", SubnetBoundary: true, Rules: driver.NetworkACLRules(&info)})
		}
	}

	return out, nil
}

func (m *Mock) prefixListCIDRs(id string) []string {
	pl, ok := m.prefixLists.Get(id)
	if !ok {
		return nil
	}

	out := make([]string, 0, len(pl.Entries))
	for _, e := range pl.Entries {
		out = append(out, e.CIDR)
	}

	return out
}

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
	case driver.AnyRules:
	}

	return append(info.IngressRules, info.EgressRules...), nil
}
