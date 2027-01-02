package driver

import (
	"context"
	"net/netip"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ICMP type and code bounds. EC2 uses -1 to mean "any type" or "any code".
const (
	minICMPValue = -1
	maxICMPValue = 255
)

// ValidateAWSSecurityRule checks a rule's CIDR ranges and ports the way EC2
// does. CIDR and IPv6CIDR must be valid prefixes of the matching address
// family; rules that reference a group or prefix list have no CIDR to check.
// TCP and UDP use the 0..65535 range check. For ICMP the ports hold the type
// and code, each in -1..255. The all-protocols rule and other protocol numbers
// ignore ports. The AWS provider and the EC2 wire layer both call it.
func ValidateAWSSecurityRule(rule *SecurityRule) error {
	if err := validateSecurityRuleCIDR(rule.CIDR, "CidrIpv4", false); err != nil {
		return err
	}

	if err := validateSecurityRuleCIDR(rule.IPv6CIDR, "CidrIpv6", true); err != nil {
		return err
	}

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

func validateSecurityRuleCIDR(cidr, field string, ipv6 bool) error {
	if cidr == "" {
		return nil
	}

	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || prefix.Addr().Is4() == ipv6 {
		family := "IPv4"
		if ipv6 {
			family = "IPv6"
		}

		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value '%s' for %s. The value must be a valid %s CIDR.", cidr, field, family)
	}

	return nil
}

// SecurityGroupRuleModifier is an OPTIONAL capability, discovered by type
// assertion: AWS names a rule by its "sgr-" id.
type SecurityGroupRuleModifier interface {
	// AuthorizeSecurityGroupRules adds rules to one side of a group, all of them or
	// none. A rule the side has already is InvalidPermission.Duplicate.
	AuthorizeSecurityGroupRules(ctx context.Context, groupID string, egress bool, rules []SecurityRule) error
	// CheckSecurityGroupRuleIDs refuses an id that no rule of the group has. A
	// request checks all its ids before ModifySecurityGroupRule changes one.
	CheckSecurityGroupRuleIDs(ctx context.Context, groupID string, ids []string) error
	ModifySecurityGroupRule(ctx context.Context, groupID, ruleID string, updated SecurityRule) error
	SetSecurityGroupRuleDescription(ctx context.Context, groupID, ruleID string, egress bool, description string) error
	// SetMatchingRuleDescriptions gives each stored rule with the protocol, ports
	// and target of one of rules its description. All rules must exist.
	SetMatchingRuleDescriptions(ctx context.Context, groupID string, egress bool, rules []SecurityRule) error
	// RevokeSecurityGroupRulesByID is SecurityGroupRuleRevoker for rules by id.
	RevokeSecurityGroupRulesByID(ctx context.Context, groupID string, egress bool, ids []string) (unknown []SecurityRule, err error)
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
