package topology

import (
	"context"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// EvaluateSecurityGroups checks whether traffic from srcSG to dstSG is allowed
// on the given port and protocol. Both egress on src and ingress on dst must match.
func (e *Engine) EvaluateSecurityGroups(
	ctx context.Context,
	srcSGID, dstSGID string,
	port int,
	protocol string,
) (*TrafficVerdict, error) {
	srcGroups, err := e.networking.DescribeSecurityGroups(ctx, []string{srcSGID})
	if err != nil {
		return nil, err
	}

	if len(srcGroups) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "security group %s not found", srcSGID)
	}

	dstGroups, err := e.networking.DescribeSecurityGroups(ctx, []string{dstSGID})
	if err != nil {
		return nil, err
	}

	if len(dstGroups) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "security group %s not found", dstSGID)
	}

	return evaluateSGPair(&srcGroups[0], &dstGroups[0], port, protocol), nil
}

func evaluateSGPair(
	src, dst *netdriver.SecurityGroupInfo,
	port int,
	protocol string,
) *TrafficVerdict {
	// The peer is any member of the other group, at any address: a rule matches
	// it by the group or by the range of all addresses.
	member := func(id string) *netdriver.Attachment {
		return &netdriver.Attachment{PrivateIP: anyAddress, SecurityGroupIDs: []string{id}}
	}

	out := traffic{egress: true, port: port, protocol: protocol, peer: member(dst.ID)}

	egress := out.firstMatch(netdriver.SecurityGroupRules(src, nil))
	if egress == nil {
		return &TrafficVerdict{Reason: fmt.Sprintf("no egress rule on %s allows %s:%d", src.ID, protocol, port)}
	}

	in := traffic{port: port, protocol: protocol, peer: member(src.ID)}

	ingress := in.firstMatch(netdriver.SecurityGroupRules(dst, nil))
	if ingress == nil {
		return &TrafficVerdict{Reason: fmt.Sprintf("no ingress rule on %s allows %s:%d", dst.ID, protocol, port)}
	}

	return &TrafficVerdict{
		Allowed:      true,
		EgressMatch:  out.match(egress),
		IngressMatch: in.match(ingress),
		Reason:       "allowed by security group rules",
	}
}

// EvaluateNetworkACL evaluates a network ACL's rules against the given traffic.
// Rules are evaluated in order by rule number; the first matching rule wins.
// If no rule matches, traffic is implicitly denied.
func (e *Engine) EvaluateNetworkACL(
	ctx context.Context,
	aclID string,
	srcIP, dstIP string,
	port int,
	protocol string,
	ingress bool,
) (*ACLVerdict, error) {
	acls, err := e.networking.DescribeNetworkACLs(ctx, []string{aclID})
	if err != nil {
		return nil, err
	}

	if len(acls) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "network ACL %s not found", aclID)
	}

	peer := srcIP
	if !ingress {
		peer = dstIP
	}

	t := traffic{egress: !ingress, port: port, protocol: protocol, peer: &netdriver.Attachment{PrivateIP: peer}}

	return aclVerdict(t.firstMatch(netdriver.NetworkACLRules(&acls[0]))), nil
}

// aclVerdict is the verdict of a network ACL whose first match is rule.
func aclVerdict(rule *netdriver.PacketRule) *ACLVerdict {
	if rule == nil {
		return &ACLVerdict{RuleNumber: -1, Action: "deny", Reason: "implicit deny (no matching ACL rule)"}
	}

	return &ACLVerdict{
		Allowed:    rule.Action == netdriver.PacketAllow,
		RuleNumber: rule.Priority,
		Action:     string(rule.Action),
		Reason:     fmt.Sprintf("matched ACL rule %d: %s", rule.Priority, rule.Action),
	}
}
