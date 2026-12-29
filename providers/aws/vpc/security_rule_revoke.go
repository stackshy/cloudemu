package vpc

import (
	"context"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var _ driver.SecurityGroupRuleRevoker = (*Mock)(nil)

// RevokeSecurityGroupRules implements driver.SecurityGroupRuleRevoker.
func (m *Mock) RevokeSecurityGroupRules(
	_ context.Context, groupID string, egress bool, rules []driver.SecurityRule,
) ([]driver.SecurityRule, error) {
	for i := range rules {
		if err := driver.ValidateAWSSecurityRule(&rules[i]); err != nil {
			return nil, err
		}
	}

	inDefaultVPC := false

	if sg, ok := m.securityGroups.Get(groupID); ok {
		if vpc, found := m.vpcs.Get(sg.VPCID); found {
			inDefaultVPC = vpc.IsDefault
		}
	}

	var unknown []driver.SecurityRule

	err := m.editSecurityGroup(groupID, func(sg *sgData) error {
		side := &sg.IngressRules
		if egress {
			side = &sg.EgressRules
		}

		for i := range rules {
			at := slices.IndexFunc(*side, func(r driver.SecurityRule) bool { return sameSecurityRule(r, rules[i]) })

			switch {
			case at >= 0:
				*side = slices.Delete(*side, at, at+1)
			case inDefaultVPC:
				unknown = append(unknown, rules[i])
			default:
				return errors.NewReason(errors.NotFound, "InvalidPermission.NotFound",
					"The specified rule does not exist in this security group.")
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return unknown, nil
}

const protocolTCP = "tcp"

// sameSecurityRule reports whether a and b are the same rule for EC2, which
// takes a protocol by name or number and ignores the ports of all traffic.
//
//nolint:gocritic // hugeParam: both are copies that are normalized here.
func sameSecurityRule(a, b driver.SecurityRule) bool {
	for _, r := range []*driver.SecurityRule{&a, &b} {
		switch r.Protocol = strings.ToLower(r.Protocol); r.Protocol {
		case "6":
			r.Protocol = protocolTCP
		case "17":
			r.Protocol = "udp"
		case "1":
			r.Protocol = "icmp"
		case "58":
			r.Protocol = "icmpv6"
		case allTrafficProtocol, "all":
			r.Protocol, r.FromPort, r.ToPort = allTrafficProtocol, 0, 0
		}
	}

	return a.Matches(&b)
}
