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
	if err := driver.ValidateAWSSecurityRuleUpdate(&updated); err != nil {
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

var _ driver.SecurityGroupRuleModifier = (*Mock)(nil)

// AuthorizeSecurityGroupRules implements driver.SecurityGroupRuleModifier. Every
// rule is checked on its own before any is compared.
func (m *Mock) AuthorizeSecurityGroupRules(_ context.Context, groupID string, egress bool, rules []driver.SecurityRule) error {
	for i := range rules {
		if err := driver.ValidateAWSSecurityRule(&rules[i]); err != nil {
			return err
		}
	}

	return m.editSecurityGroup(groupID, func(sg *sgData) error {
		side := sg.side(egress)

		for i := range rules {
			if matchingRule(*side, &rules[i]) != nil {
				return errors.NewReason(errors.AlreadyExists, "InvalidPermission.Duplicate", "the specified rule already exists")
			}
		}

		for i := range rules {
			rule := rules[i]
			rule.Tags = copyTags(rule.Tags)
			*side = append(*side, rule)
		}

		return nil
	})
}

// CheckSecurityGroupRuleIDs implements driver.SecurityGroupRuleModifier.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (m *Mock) CheckSecurityGroupRuleIDs(_ context.Context, groupID string, ids []string) error {
	sg, ok := m.securityGroups.Get(groupID)
	if !ok {
		return errors.Newf(errors.NotFound, "security group %q not found", groupID)
	}

	for _, id := range ids {
		if ruleIndex(sg.IngressRules, id) < 0 && ruleIndex(sg.EgressRules, id) < 0 {
			return errNoRuleID(id)
		}
	}

	return nil
}

func errNoRuleID(id string) error {
	return errors.Newf(errors.NotFound, "security group rule %q not found", id)
}

// SetMatchingRuleDescriptions implements driver.SecurityGroupRuleModifier.
//
//cloudemu:name SetSecurityGroupRuleDescription
func (m *Mock) SetMatchingRuleDescriptions(_ context.Context, groupID string, egress bool, rules []driver.SecurityRule) error {
	return m.editSecurityGroup(groupID, func(sg *sgData) error {
		for i := range rules {
			rule := matchingRule(*sg.side(egress), &rules[i])
			if rule == nil {
				return errors.New(errors.NotFound, "the specified security group rule does not exist")
			}

			rule.Description = rules[i].Description
		}

		return nil
	})
}

// side returns the rules of one side of the group.
func (sg *sgData) side(egress bool) *[]driver.SecurityRule {
	if egress {
		return &sg.EgressRules
	}

	return &sg.IngressRules
}

func ruleIndex(rules []driver.SecurityRule, id string) int {
	return slices.IndexFunc(rules, func(r driver.SecurityRule) bool { return r.RuleID == id })
}

func matchingRule(rules []driver.SecurityRule, want *driver.SecurityRule) *driver.SecurityRule {
	for i := range rules {
		if rules[i].Matches(want) {
			return &rules[i]
		}
	}

	return nil
}
