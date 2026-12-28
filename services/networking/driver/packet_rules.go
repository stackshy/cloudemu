package driver

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// Attachment is what the packet rules of an instance depend on.
type Attachment struct {
	InstanceID string
	PrivateIP  string
	// VPCID, SubnetID and PeeredVPCIDs, the networks that exchange traffic with
	// VPCID, are filled by the networking provider in Attach.
	VPCID        string
	SubnetID     string
	PeeredVPCIDs []string
	// NetworkInterfaceIDs are the interfaces of the instance (Azure).
	NetworkInterfaceIDs []string
	// SecurityGroupIDs also holds the security lists of the subnet (OCI).
	SecurityGroupIDs            []string
	ApplicationSecurityGroupIDs []string
	NetworkTags                 []string
	ServiceAccounts             []string
}

// Peer is the other side of the traffic a rule matches. One field is set, and
// VPCIDs may narrow it.
type Peer struct {
	CIDR                       string
	SecurityGroupID            string
	ApplicationSecurityGroupID string
	NetworkTag                 string
	ServiceAccount             string
	// Outside names senders or receivers that are no instance, or that the
	// emulator cannot resolve: a service tag, a geolocation, a threat list.
	Outside string
	// VPCIDs are the networks the instance must be in, any one when it is empty.
	VPCIDs []string
}

// PacketAction is what a rule does with traffic it matches.
type PacketAction string

// The actions of a packet rule. PacketNext leaves the decision to the next
// layer.
const (
	PacketAllow PacketAction = "allow"
	PacketDeny  PacketAction = "deny"
	PacketNext  PacketAction = "next"
)

// Protocols of a packet rule. Any other is its IANA number.
const (
	PacketProtocolAll  = "all"
	PacketProtocolTCP  = "tcp"
	PacketProtocolUDP  = "udp"
	PacketProtocolICMP = "icmp"

	maxPacketPort = 65535
)

// PacketRule is one rule that applies to an attachment. The conditions on the
// attachment itself are already met.
type PacketRule struct {
	// SourceID is the group, list or policy the rule is from.
	SourceID string
	Priority int
	Egress   bool
	Action   PacketAction
	Protocol string
	// FromPort and ToPort are 0 for every port.
	FromPort, ToPort int
	// Peers matches when one of them does.
	Peers []Peer
}

// RuleLayer is a set of rules that decide together: the first rule that matches,
// in order.
type RuleLayer struct {
	Name string
	// Final makes a matching rule the decision for all layers. Traffic no rule
	// of a final layer matches goes to the next layer; in any other layer it is
	// denied, and what the layer allows still has to pass the next ones.
	Final bool
	// Stateful layers let the answer to allowed traffic through.
	Stateful bool
	// SubnetBoundary layers do not see traffic inside one subnet.
	SubnetBoundary bool
	Rules          []PacketRule
}

// PacketRules is implemented by a networking provider that says which packet
// rules apply to an instance. Traffic passes an attachment without layers.
type PacketRules interface {
	// Attach fills the fields of a that networking owns.
	Attach(ctx context.Context, a *Attachment) error
	// PacketRules returns the layers of an attachment that Attach has filled, the
	// cloud's default rules included.
	PacketRules(ctx context.Context, a *Attachment) ([]RuleLayer, error)
}

// SecurityGroupRules returns the rules of a security group. prefixList returns
// the CIDRs of a managed prefix list; nil when the cloud has none.
func SecurityGroupRules(g *SecurityGroupInfo, prefixList func(id string) []string) []PacketRule {
	out := make([]PacketRule, 0, len(g.IngressRules)+len(g.EgressRules))

	add := func(rules []SecurityRule, egress bool) {
		for i := range rules {
			r := &rules[i]
			out = append(out, PacketRule{
				SourceID: g.ID, Egress: egress, Action: PacketAllow, Protocol: PacketProtocol(r.Protocol),
				FromPort: r.FromPort, ToPort: r.ToPort, Peers: securityRulePeers(r, prefixList),
			})
		}
	}

	add(g.IngressRules, false)
	add(g.EgressRules, true)

	return out
}

func securityRulePeers(r *SecurityRule, prefixList func(id string) []string) []Peer {
	var out []Peer

	for _, cidr := range []string{r.CIDR, r.IPv6CIDR} {
		if cidr != "" {
			out = append(out, Peer{CIDR: cidr})
		}
	}

	if r.ReferencedGroupID != "" {
		out = append(out, Peer{SecurityGroupID: r.ReferencedGroupID})
	}

	if r.PrefixListID != "" && prefixList != nil {
		for _, cidr := range prefixList(r.PrefixListID) {
			out = append(out, Peer{CIDR: cidr})
		}
	}

	return out
}

// NetworkACLRules returns the rules of a network ACL in the order they apply.
func NetworkACLRules(acl *NetworkACL) []PacketRule {
	out := make([]PacketRule, 0, len(acl.Rules))

	for i := range acl.Rules {
		r := &acl.Rules[i]

		action := PacketDeny
		if r.Action == string(PacketAllow) {
			action = PacketAllow
		}

		out = append(out, PacketRule{
			SourceID: acl.ID, Priority: r.RuleNumber, Egress: r.Egress, Action: action,
			Protocol: PacketProtocol(r.Protocol), FromPort: r.FromPort, ToPort: r.ToPort, Peers: []Peer{{CIDR: r.CIDR}},
		})
	}

	SortPacketRules(out)

	return out
}

// SortPacketRules orders rules by priority, lowest first; at the same one a deny
// comes first.
func SortPacketRules(rules []PacketRule) {
	slices.SortStableFunc(rules, func(a, b PacketRule) int {
		if a.Priority != b.Priority {
			return a.Priority - b.Priority
		}

		return denyFirst(a.Action) - denyFirst(b.Action)
	})
}

func denyFirst(a PacketAction) int {
	if a == PacketDeny {
		return 0
	}

	return 1
}

// PacketProtocol is the protocol of a packet rule for the name or number a cloud
// uses.
func PacketProtocol(p string) string {
	switch p = strings.ToLower(p); p {
	case "", "-1", "*", PacketProtocolAll:
		return PacketProtocolAll
	case "6":
		return PacketProtocolTCP
	case "17":
		return PacketProtocolUDP
	case "1":
		return PacketProtocolICMP
	}

	return p
}

// ParsePortRange reads "80", "8000-9000", "*" or "". ok is false for anything
// else.
func ParsePortRange(s string) (from, to int, ok bool) {
	if s == "" || s == "*" {
		return 0, 0, true
	}

	lo, hi, isRange := strings.Cut(s, "-")
	if !isRange {
		hi = lo
	}

	from, err := strconv.Atoi(strings.TrimSpace(lo))
	if err != nil {
		return 0, 0, false
	}

	to, err = strconv.Atoi(strings.TrimSpace(hi))
	if err != nil || from < 0 || to < from || to > maxPacketPort {
		return 0, 0, false
	}

	return from, to, true
}
