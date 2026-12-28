package topology

import (
	"context"
	"fmt"
	"slices"

	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// ephemeralPort is a port a client picks for itself, which the answer to its
// packets goes to.
const ephemeralPort = 50000

// endpoint is an instance with the packet rules that apply to it.
type endpoint struct {
	at     netdriver.Attachment
	layers []netdriver.RuleLayer
}

func attach(ctx context.Context, rules netdriver.PacketRules, inst *computedriver.Instance) (*endpoint, error) {
	end := &endpoint{at: netdriver.Attachment{
		InstanceID:          inst.ID,
		PrivateIP:           inst.PrivateIP,
		VPCID:               inst.VPCID,
		SubnetID:            inst.SubnetID,
		NetworkInterfaceIDs: inst.NetworkInterfaceIDs,
		SecurityGroupIDs:    inst.SecurityGroups,
		NetworkTags:         inst.NetworkTags,
		ServiceAccounts:     inst.ServiceAccounts,
	}}

	if err := rules.Attach(ctx, &end.at); err != nil {
		return nil, err
	}

	layers, err := rules.PacketRules(ctx, &end.at)
	if err != nil {
		return nil, err
	}

	end.layers = layers

	return end, nil
}

// traffic is one packet as the rules of an endpoint see it.
type traffic struct {
	egress   bool
	port     int
	protocol string
	peer     *netdriver.Attachment
}

func (t *traffic) direction() string {
	if t.egress {
		return "egress"
	}

	return "ingress"
}

// String names the packet: "tcp:22 to 10.0.0.4".
func (t *traffic) String() string {
	word := "from"
	if t.egress {
		word = "to"
	}

	return fmt.Sprintf("%s:%d %s %s", t.protocol, t.port, word, t.peer.PrivateIP)
}

// firstMatch returns the first rule that matches the packet, nil when none does.
func (t *traffic) firstMatch(rules []netdriver.PacketRule) *netdriver.PacketRule {
	for i := range rules {
		r := &rules[i]
		if r.Egress == t.egress && t.portMatches(r) && t.matchedPeer(r) != nil {
			return r
		}
	}

	return nil
}

// portMatches checks the protocol and, for one that has ports, the port. The
// query protocol "-1" stands for any.
func (t *traffic) portMatches(r *netdriver.PacketRule) bool {
	protocol := netdriver.PacketProtocol(t.protocol)
	if r.Protocol != netdriver.PacketProtocolAll && protocol != netdriver.PacketProtocolAll && r.Protocol != protocol {
		return false
	}

	if r.Protocol == netdriver.PacketProtocolAll || r.Protocol == netdriver.PacketProtocolICMP || (r.FromPort == 0 && r.ToPort == 0) {
		return true
	}

	return t.port >= r.FromPort && t.port <= r.ToPort
}

// matchedPeer returns the peer of r that is the other side of the traffic.
func (t *traffic) matchedPeer(r *netdriver.PacketRule) *netdriver.Peer {
	for i := range r.Peers {
		if isPeer(&r.Peers[i], t.peer) {
			return &r.Peers[i]
		}
	}

	return nil
}

func isPeer(p *netdriver.Peer, a *netdriver.Attachment) bool {
	if len(p.VPCIDs) > 0 && !slices.Contains(p.VPCIDs, a.VPCID) {
		return false
	}

	switch {
	case p.CIDR != "":
		return ipInCIDR(a.PrivateIP, p.CIDR)
	case p.SecurityGroupID != "":
		return slices.Contains(a.SecurityGroupIDs, p.SecurityGroupID)
	case p.ApplicationSecurityGroupID != "":
		return slices.Contains(a.ApplicationSecurityGroupIDs, p.ApplicationSecurityGroupID)
	case p.NetworkTag != "":
		return slices.Contains(a.NetworkTags, p.NetworkTag)
	case p.ServiceAccount != "":
		return slices.Contains(a.ServiceAccounts, p.ServiceAccount)
	}

	return false
}

// match describes a rule that firstMatch returned.
func (t *traffic) match(r *netdriver.PacketRule) *RuleMatch {
	if r == nil {
		return nil
	}

	out := &RuleMatch{GroupID: r.SourceID, Protocol: r.Protocol, FromPort: r.FromPort, ToPort: r.ToPort}
	if r.Protocol == netdriver.PacketProtocolAll {
		out.Protocol = "-1"
	}

	if p := t.matchedPeer(r); p != nil {
		out.CIDR = p.CIDR
	}

	return out
}

// decision is what the layers of one endpoint say about a packet. rule is the
// rule that decided, nil when none matched, and layer the one that refused.
type decision struct {
	allowed bool
	rule    *netdriver.PacketRule
	layer   *netdriver.RuleLayer
}

// decide asks the layers in order. skip says which ones do not see the packet.
func (t *traffic) decide(layers []netdriver.RuleLayer, skip func(*netdriver.RuleLayer) bool) decision {
	var first *netdriver.PacketRule

	for i := range layers {
		layer := &layers[i]
		if skip(layer) {
			continue
		}

		rule := t.firstMatch(layer.Rules)

		switch {
		case rule == nil && !layer.Final, rule != nil && rule.Action == netdriver.PacketDeny:
			return decision{rule: rule, layer: layer}
		case rule == nil || rule.Action == netdriver.PacketNext:
			continue
		case first == nil:
			first = rule
		}

		if layer.Final {
			break
		}
	}

	return decision{allowed: true, rule: first}
}

func (t *traffic) refusal(d *decision) string {
	if d.rule == nil {
		return fmt.Sprintf("no %s rule allows %s", t.direction(), t)
	}

	return fmt.Sprintf("%s %s denies %s (%s, priority %d)", d.layer.Name, d.rule.SourceID, t, t.direction(), d.rule.Priority)
}

// evaluate decides whether a packet from src reaches dst and, through the layers
// that keep no state, whether the answer gets back.
func evaluate(src, dst *endpoint, port int, protocol string) (TrafficVerdict, *ACLVerdict) {
	sameSubnet := src.at.SubnetID == dst.at.SubnetID
	inside := func(l *netdriver.RuleLayer) bool { return l.SubnetBoundary && sameSubnet }
	stateful := func(l *netdriver.RuleLayer) bool { return l.Stateful || inside(l) }

	var verdict TrafficVerdict

	for _, step := range []struct {
		traffic traffic
		layers  []netdriver.RuleLayer
		skip    func(*netdriver.RuleLayer) bool
		match   **RuleMatch
	}{
		{traffic{egress: true, port: port, protocol: protocol, peer: &dst.at}, src.layers, inside, &verdict.EgressMatch},
		{traffic{port: port, protocol: protocol, peer: &src.at}, dst.layers, inside, &verdict.IngressMatch},
		{traffic{egress: true, port: ephemeralPort, protocol: protocol, peer: &src.at}, dst.layers, stateful, nil},
		{traffic{port: ephemeralPort, protocol: protocol, peer: &dst.at}, src.layers, stateful, nil},
	} {
		d := step.traffic.decide(step.layers, step.skip)
		if !d.allowed {
			return refused(&step.traffic, &d)
		}

		if step.match != nil {
			*step.match = step.traffic.match(d.rule)
		}
	}

	verdict.Allowed = true
	verdict.Reason = "allowed by the packet rules of both sides"

	return verdict, nil
}

func refused(t *traffic, d *decision) (TrafficVerdict, *ACLVerdict) {
	verdict := TrafficVerdict{Reason: t.refusal(d)}
	if d.layer.SubnetBoundary {
		return verdict, aclVerdict(d.rule)
	}

	return verdict, nil
}
