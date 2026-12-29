package driver

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ICMP type and code bounds. EC2 uses -1 to mean "any type" or "any code".
const (
	minICMPValue = -1
	maxICMPValue = 255
)

// ValidateAWSSecurityRule checks a rule's ports the way EC2 does. TCP and UDP
// use the 0..65535 range check. For ICMP the ports hold the type and code,
// each in -1..255. The all-protocols rule and other protocol numbers ignore
// ports. The AWS provider and the EC2 wire layer both call it.
func ValidateAWSSecurityRule(rule *SecurityRule) error {
	switch strings.ToLower(rule.Protocol) {
	case "tcp", "udp", "6", "17":
		return validatePortRange(rule)
	case protoICMP, protoICMPv6, protoICMPNum, protoICMPv6Num:
		for _, v := range []int{rule.FromPort, rule.ToPort} {
			if v < minICMPValue || v > maxICMPValue {
				return cerrors.Newf(cerrors.InvalidArgument,
					"Invalid value '%d' for ICMP type or code. Must be between %d and %d.", v, minICMPValue, maxICMPValue)
			}
		}
	}

	return nil
}

// SecurityGroupRuleModifier is an OPTIONAL capability, discovered by type
// assertion: AWS names a rule by its "sgr-" id.
type SecurityGroupRuleModifier interface {
	SecurityGroupRuleLookup
	ModifySecurityGroupRule(ctx context.Context, groupID, ruleID string, updated SecurityRule) error
	SetSecurityGroupRuleDescription(ctx context.Context, groupID, ruleID string, egress bool, description string) error
}

// ValidateAWSSecurityRuleUpdate checks a rule of ModifySecurityGroupRules, which
// replaces a whole rule and so names exactly one target.
func ValidateAWSSecurityRuleUpdate(rule *SecurityRule) error {
	targets := 0

	for _, t := range []string{rule.CIDR, rule.IPv6CIDR, rule.PrefixListID, rule.ReferencedGroupID} {
		if t != "" {
			targets++
		}
	}

	if targets != 1 {
		return cerrors.New(cerrors.InvalidArgument,
			"exactly one of CidrIpv4, CidrIpv6, PrefixListId or ReferencedGroupId must be specified")
	}

	return ValidateAWSSecurityRule(rule)
}

// SecurityGroupRuleSide selects the rules of a security group.
type SecurityGroupRuleSide int

// The sides of a security group.
const (
	AnyRules SecurityGroupRuleSide = iota
	IngressRules
	EgressRules
)

// SecurityGroupRuleLookup is an OPTIONAL capability, discovered by type
// assertion: it checks the rules a request names against those AWS EC2 holds.
type SecurityGroupRuleLookup interface {
	// CheckNewSecurityGroupRules checks rules to add to one side of a group: each
	// on its own, and that the side does not have it yet.
	CheckNewSecurityGroupRules(ctx context.Context, groupID string, side SecurityGroupRuleSide, rules []SecurityRule) error
	// SecurityGroupRulesByID returns the rules with the ids, in their order. An
	// unknown id is NotFound.
	SecurityGroupRulesByID(ctx context.Context, groupID string, side SecurityGroupRuleSide, ids []string) ([]SecurityRule, error)
	// MatchingSecurityGroupRule returns the stored rule with the protocol, ports
	// and target of rule, or NotFound.
	MatchingSecurityGroupRule(ctx context.Context, groupID string, side SecurityGroupRuleSide, rule *SecurityRule) (*SecurityRule, error)
}
