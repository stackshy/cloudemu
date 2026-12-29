package vpc

import (
	"cmp"
	"context"
	"net/netip"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var _ driver.PacketRules = (*Mock)(nil)

const (
	// firewallOrderTag holds the networkFirewallPolicyEnforcementOrder of a
	// network, "" for the default, after the classic firewall rules.
	firewallOrderTag    = "cloudemu:gcpNetFwOrder"
	policyBeforeClassic = "BEFORE_CLASSIC_FIREWALL"
	protocolAll         = "all"

	// sideSource starts the names of the source fields of a policy rule.
	sideSource = "src"
)

// Attach implements driver.PacketRules: it fills the networks peered with that
// of the instance.
func (m *Mock) Attach(_ context.Context, a *driver.Attachment) error {
	v, ok := m.vpcs.Get(a.VPCID)
	if !ok {
		return nil
	}

	project := m.ownerOf(v.Tags)

	peerings := peeringsOf(v.Tags)
	for i := range peerings {
		peerProject, name := peerOf(peerings[i].Network, project)

		peer, found := m.findNetwork(peerProject, name)
		if found && peersBack(peer, v.Tags[NetworkNameTag], project, peerProject) {
			a.PeeredVPCIDs = append(a.PeeredVPCIDs, peer.ID)
		}
	}

	return nil
}

// PacketRules returns the VPC firewall rules and the network firewall policies
// of the instance's network in enforcement order, then the implied rules.
func (m *Mock) PacketRules(ctx context.Context, a *driver.Attachment) ([]driver.RuleLayer, error) {
	v, ok := m.vpcs.Get(a.VPCID)
	if !ok {
		return nil, nil
	}

	classic := driver.RuleLayer{Name: "firewall rule", Final: true, Stateful: true, Rules: m.classicRules(a)}

	policies, err := m.policyLayers(ctx, a)
	if err != nil {
		return nil, err
	}

	layers := slices.Concat([]driver.RuleLayer{classic}, policies)
	if v.Tags[firewallOrderTag] == policyBeforeClassic {
		layers = slices.Concat(policies, []driver.RuleLayer{classic})
	}

	everywhere := []driver.Peer{{CIDR: anySource}, {CIDR: anyIPv6}}

	return append(layers, driver.RuleLayer{Name: "implied rule", Final: true, Stateful: true, Rules: []driver.PacketRule{
		{SourceID: "implied-deny-ingress", Priority: maxFirewallPriority, Action: driver.PacketDeny, Protocol: protocolAll, Peers: everywhere},
		{
			SourceID: "implied-allow-egress", Priority: maxFirewallPriority, Egress: true, Action: driver.PacketAllow,
			Protocol: protocolAll, Peers: everywhere,
		},
	}}), nil
}

// ruleTarget is the part of a rule that selects the instances it applies to.
type ruleTarget struct {
	tags, accounts []string
	// ranges are the addresses the instance's side of the traffic must be in.
	ranges []string
}

func (t *ruleTarget) selects(a *driver.Attachment) bool {
	if len(t.tags)+len(t.accounts) > 0 && !overlaps(t.tags, a.NetworkTags) && !overlaps(t.accounts, a.ServiceAccounts) {
		return false
	}

	return len(t.ranges) == 0 || slices.ContainsFunc(t.ranges, func(cidr string) bool { return cidrHolds(cidr, a.PrivateIP) })
}

func overlaps(a, b []string) bool {
	return slices.ContainsFunc(a, func(s string) bool { return slices.Contains(b, s) })
}

func cidrHolds(cidr, ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}

	if p, err := netip.ParsePrefix(cidr); err == nil {
		return p.Contains(addr)
	}

	return cidr == ip
}

// classicRules returns the VPC firewall rules that apply to a.
func (m *Mock) classicRules(a *driver.Attachment) []driver.PacketRule {
	var out []driver.PacketRule

	for _, f := range m.firewalls.SortedValues() {
		if f.NetworkID != a.VPCID || (f.Disabled != nil && *f.Disabled) {
			continue
		}

		egress := f.Direction == driver.GCPFirewallEgress
		target := ruleTarget{tags: f.TargetTags, accounts: f.TargetServiceAccounts, ranges: f.DestinationRanges}
		peers := peersFrom(f.SourceRanges, f.SourceTags, f.SourceServiceAccounts)

		if egress {
			target.ranges, peers = f.SourceRanges, peersFrom(f.DestinationRanges, nil, nil)
		}

		if !target.selects(a) {
			continue
		}

		rule := driver.PacketRule{SourceID: f.Name, Priority: f.Priority, Egress: egress, Peers: peers}
		out = append(out, firewallRules(rule, driver.PacketAllow, f.Allowed)...)
		out = append(out, firewallRules(rule, driver.PacketDeny, f.Denied)...)
	}

	driver.SortPacketRules(out)

	return out
}

func peersFrom(ranges, tags, accounts []string) []driver.Peer {
	out := slices.Concat(
		peersOf(ranges, func(r string) driver.Peer { return driver.Peer{CIDR: r} }),
		peersOf(tags, func(t string) driver.Peer { return driver.Peer{NetworkTag: t} }),
		peersOf(accounts, func(sa string) driver.Peer { return driver.Peer{ServiceAccount: sa} }),
	)

	if len(out) == 0 {
		out = []driver.Peer{{CIDR: anySource}, {CIDR: anyIPv6}}
	}

	return out
}

func peersOf(names []string, peer func(string) driver.Peer) []driver.Peer {
	out := make([]driver.Peer, 0, len(names))
	for _, n := range names {
		out = append(out, peer(n))
	}

	return out
}

// firewallRules returns one rule like base for each protocol and port range.
//
//nolint:gocritic // base is copied for every rule
func firewallRules(base driver.PacketRule, action driver.PacketAction, matches []driver.GCPFirewallRule) []driver.PacketRule {
	var out []driver.PacketRule

	base.Action = action

	for _, match := range matches {
		base.Protocol = driver.PacketProtocol(match.Protocol)

		ports := match.Ports
		if len(ports) == 0 {
			ports = []string{""}
		}

		for _, p := range ports {
			if from, to, ok := driver.ParsePortRange(p); ok {
				base.FromPort, base.ToPort = from, to
				out = append(out, base)
			}
		}
	}

	return out
}

// policyLayers returns one layer for each network firewall policy of a's
// network, the global one first.
func (m *Mock) policyLayers(ctx context.Context, a *driver.Attachment) ([]driver.RuleLayer, error) {
	network := m.networkPathOf(a.VPCID)

	region := ""
	if key, ok := parseRef(a.SubnetID); ok {
		region = key.Scope
	}

	var out []driver.RuleLayer

	for _, scope := range slices.Compact([]string{driver.GCPScopeGlobal, region}) {
		policies, err := m.networkPolicies(ctx, network, scope)
		if err != nil {
			return nil, err
		}

		for _, p := range policies {
			layer := driver.RuleLayer{Name: "firewall policy", Final: true, Stateful: true}

			for _, r := range list(p, fieldRules) {
				rule, _ := r.(map[string]any)
				layer.Rules = append(layer.Rules, m.policyRules(str(p, fieldName), network, rule, a)...)
			}

			driver.SortPacketRules(layer.Rules)
			out = append(out, layer)
		}
	}

	return out, nil
}

// networkPolicies returns the decoded policies of scope with an association to
// network.
func (m *Mock) networkPolicies(ctx context.Context, network, scope string) ([]map[string]any, error) {
	key, ok := parseRef(network)
	if !ok || scope == "" {
		return nil, nil
	}

	stored, err := m.ListGCPNetResources(ctx, ColFirewallPolicies, key.Project, scope)
	if err != nil {
		return nil, err
	}

	var out []map[string]any

	for i := range stored {
		obj, err := decodeObject(stored[i].Body)
		if err != nil {
			return nil, err
		}

		if stored[i].Scope == scope && indexOfTarget(list(obj, fieldAssociations), network) >= 0 {
			setDefault(obj, fieldName, stored[i].Name)
			out = append(out, obj)
		}
	}

	return out, nil
}

// policyRules returns the packet rules of one policy rule, none when it does not
// apply to a.
func (m *Mock) policyRules(policy, network string, rule map[string]any, a *driver.Attachment) []driver.PacketRule {
	disabled, _ := rule["disabled"].(bool)
	targets := texts(list(rule, "targetResources"))

	// Instances have no secure tags in the emulator.
	if disabled || (len(targets) > 0 && !slices.Contains(targets, network)) || len(list(rule, "targetSecureTags")) > 0 {
		return nil
	}

	match := object(rule, fieldMatch)
	src, dst := texts(list(match, fieldSrcRanges)), texts(list(match, fieldDestRanges))
	egress := str(rule, fieldDirection) == directionOut
	target := ruleTarget{accounts: texts(list(rule, "targetServiceAccounts")), ranges: dst}
	side, ranges := sideSource, src

	if egress {
		target.ranges, side, ranges = src, "dest", dst
	}

	if !target.selects(a) {
		return nil
	}

	priority, _ := rulePriority(rule)

	base := driver.PacketRule{
		SourceID: policy, Priority: int(priority), Egress: egress, Peers: m.policyPeers(a, match, side, ranges),
	}

	configs := list(match, "layer4Configs")
	matches := make([]driver.GCPFirewallRule, 0, len(configs))

	for _, c := range configs {
		cfg, _ := c.(map[string]any)
		matches = append(matches, driver.GCPFirewallRule{Protocol: str(cfg, "ipProtocol"), Ports: texts(list(cfg, "ports"))})
	}

	return firewallRules(base, policyAction(str(rule, fieldAction)), matches)
}

// policyPeers returns the peers of a policy rule. side is sideSource or
// "dest". Every peer is an instance, so traffic from or to the internet has none.
func (m *Mock) policyPeers(a *driver.Attachment, match map[string]any, side string, ranges []string) []driver.Peer {
	var vpcs []string

	const field = "NetworkContext"

	switch cmp.Or(str(match, side+field), str(match, side+"NetworkType")) {
	case "INTERNET":
		return []driver.Peer{{Outside: side + field}}
	case "INTRA_VPC":
		vpcs = []string{a.VPCID}
	case "VPC_NETWORKS":
		if vpcs = m.networkIDs(a.VPCID, texts(list(match, side+"Networks"))); len(vpcs) == 0 {
			return []driver.Peer{{Outside: side + field}}
		}
	}

	out := addressPeers(match, side, ranges)
	for i := range out {
		out[i].VPCIDs = vpcs
	}

	return out
}

// networkIDs returns the ids of the networks that refs name, full or relative to
// the project of the network vpcID.
func (m *Mock) networkIDs(vpcID string, refs []string) []string {
	own, _ := parseRef(m.networkPathOf(vpcID))

	paths := make([]string, 0, len(refs))
	for _, ref := range refs {
		paths = append(paths, relativeRef(ref, own.Project, driver.GCPScopeGlobal, "networks"))
	}

	return slices.DeleteFunc(m.vpcs.Keys(), func(id string) bool { return !slices.Contains(paths, m.networkPathOf(id)) })
}

func addressPeers(match map[string]any, side string, ranges []string) []driver.Peer {
	var out []driver.Peer

	for _, field := range []string{"SecureTags", "Fqdns", "RegionCodes", "ThreatIntelligences", "AddressGroups"} {
		if len(list(match, side+field)) > 0 {
			out = append(out, driver.Peer{Outside: side + field})
		}
	}

	if len(out) > 0 && len(ranges) == 0 {
		return out
	}

	return append(out, peersFrom(ranges, nil, nil)...)
}

func policyAction(action string) driver.PacketAction {
	switch action {
	case "deny":
		return driver.PacketDeny
	case actionGotoNext:
		return driver.PacketNext
	}

	// An inspected packet passes when the profile finds nothing.
	return driver.PacketAllow
}

func texts(values []any) []string {
	out := make([]string, 0, len(values))

	for _, v := range values {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}

	return out
}
