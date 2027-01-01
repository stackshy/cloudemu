package vnet

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var (
	_ driver.PacketRules             = (*Mock)(nil)
	_ driver.AzureSecurityGroupLinks = (*Mock)(nil)
)

const (
	anyAddress       = "0.0.0.0/0"
	nsgInbound       = "Inbound"
	nsgAllow         = "Allow"
	clientPort       = 50000 // a port a client picks for itself
	subnetNSGTag     = "cloudemu:azureSubnetNSG"
	resourceTypeNSG  = "networkSecurityGroups"
	resourceTypeNICs = "networkInterfaces"
)

// SetAzureSubnetNSG implements driver.AzureSecurityGroupLinks.
func (m *Mock) SetAzureSubnetNSG(_ context.Context, subnetID, nsgID string) error {
	if !m.subnets.Update(subnetID, func(s *subnetData) *subnetData {
		c := *s
		c.NetworkSecurityGroupID = nsgID

		return &c
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnet %q not found", subnetID)
	}

	return nil
}

// ListAzureEffectiveNSGs implements driver.AzureSecurityGroupLinks: the group of
// the interface, then that of its subnet.
func (m *Mock) ListAzureEffectiveNSGs(ctx context.Context, resourceGroup, name string) ([]driver.AzureEffectiveNSG, error) {
	nic, err := m.GetNetworkInterface(ctx, resourceGroup, name)
	if err != nil {
		return nil, err
	}

	var out []driver.AzureEffectiveNSG

	add := func(id, subnetID string) {
		if g, ok := m.nsgByID(id); ok {
			meta, _ := m.GetAzureNSGMetadata(ctx, g.ID)
			out = append(out, driver.AzureEffectiveNSG{ID: id, SubnetID: subnetID, Rules: meta.SecurityRules})
		}
	}

	add(nic.NetworkSecurityGroupID, "")

	subnetID := primarySubnetID(nic)
	if sub, _, ok := m.subnetByID(subnetID); ok {
		add(sub.NetworkSecurityGroupID, subnetID)
	}

	return out, nil
}

// nsgByID resolves a network security group from its ARM id.
func (m *Mock) nsgByID(id string) (*sgData, bool) {
	ref, ok := driver.ParseAzureResourceID(id)
	if !ok || !strings.EqualFold(ref.Type, resourceTypeNSG) {
		return nil, false
	}

	for _, g := range m.securityGroups.SortedValues() {
		if strings.EqualFold(g.Tags[tagNSGName], ref.Name) && strings.EqualFold(g.Tags[tagNSGGroup], ref.ResourceGroup) &&
			m.reaches(ref.Subscription, g.Subscription) {
			return g, true
		}
	}

	return nil, false
}

// Attach implements driver.PacketRules: a virtual machine is where its network
// interfaces are. One without an interface keeps what the compute service says.
func (m *Mock) Attach(ctx context.Context, a *driver.Attachment) error {
	nic, ok := m.attachedNIC(ctx, a.NetworkInterfaceIDs)
	if !ok {
		return nil
	}

	for i := range nic.IPConfigs {
		c := &nic.IPConfigs[i]
		a.ApplicationSecurityGroupIDs = append(a.ApplicationSecurityGroupIDs, lowerAll(c.ASGIDs)...)

		if c.Primary || i == 0 {
			a.PrivateIP = c.PrivateIP
		}
	}

	sub, vnet, ok := m.subnetByID(primarySubnetID(nic))
	if !ok {
		return nil
	}

	a.SubnetID, a.VPCID = sub.ID, vnet.ID

	for _, p := range m.connectedPeerings(ctx, vnet.ID) {
		if peer, found := m.vnetByID(p.RemoteVirtualNetworkID); found {
			a.PeeredVPCIDs = append(a.PeeredVPCIDs, peer.ID)
		}
	}

	return nil
}

// attachedNIC returns the first interface of ids that exists: a virtual machine
// lists its primary one first.
func (m *Mock) attachedNIC(ctx context.Context, ids []string) (*driver.AzureNIC, bool) {
	for _, id := range ids {
		ref, ok := driver.ParseAzureResourceID(id)
		if !ok || !strings.EqualFold(ref.Type, resourceTypeNICs) {
			continue
		}

		if nic, err := m.GetNetworkInterface(m.refCtx(ctx, &ref), ref.ResourceGroup, ref.Name); err == nil {
			return nic, true
		}
	}

	return nil, false
}

// connectedPeerings returns the peerings of a network that carry traffic.
func (m *Mock) connectedPeerings(ctx context.Context, vnetID string) []driver.AzureVNetPeering {
	return slices.DeleteFunc(m.ListAzureVNetPeerings(ctx, vnetID), func(p driver.AzureVNetPeering) bool {
		return p.PeeringState != driver.AzurePeeringStateConnected || !p.AllowVirtualNetworkAccess
	})
}

func (m *Mock) vnetByID(id string) (*vpcData, bool) {
	ref, ok := driver.ParseAzureResourceID(id)
	if !ok {
		return m.vpcs.Get(id)
	}

	for _, v := range m.vpcs.SortedValues() {
		if v.Tags[armVNetNameTag] == ref.Name && strings.EqualFold(v.Tags[armVNetRGTag], ref.ResourceGroup) &&
			m.reaches(ref.Subscription, v.Subscription) {
			return v, true
		}
	}

	return nil, false
}

// HasVirtualNetwork reports whether the network with the ARM id exists.
func (m *Mock) HasVirtualNetwork(id string) bool {
	ref, ok := driver.ParseAzureResourceID(id)
	if !ok || !strings.EqualFold(ref.Type, "virtualNetworks") {
		return false
	}

	_, ok = m.vnetByID(id)

	return ok
}

// PacketRules returns one layer for the network security group of the interface
// and one for that of its subnet. Traffic has to pass both.
func (m *Mock) PacketRules(ctx context.Context, a *driver.Attachment) ([]driver.RuleLayer, error) {
	nic, ok := m.attachedNIC(ctx, a.NetworkInterfaceIDs)
	if !ok {
		return nil, nil
	}

	groups, err := m.ListAzureEffectiveNSGs(scope.WithSubscription(ctx, nic.Subscription), nic.ResourceGroup, nic.Name)
	if err != nil {
		return nil, err
	}

	network := m.networkPrefixes(ctx, a.VPCID)
	out := make([]driver.RuleLayer, 0, len(groups))

	for i := range groups {
		layer := driver.RuleLayer{Name: "network security group", Stateful: true}

		rules := slices.Concat(groups[i].Rules, driver.AzureDefaultNSGRules())
		for j := range rules {
			layer.Rules = append(layer.Rules, nsgPacketRules(groups[i].ID, &rules[j], a, network)...)
		}

		driver.SortPacketRules(layer.Rules)
		out = append(out, layer)
	}

	return out, nil
}

// networkPrefixes returns what the VirtualNetwork service tag stands for in a
// network: its address space and that of its peers.
func (m *Mock) networkPrefixes(ctx context.Context, vnetID string) []string {
	vnet, ok := m.vpcs.Get(vnetID)
	if !ok {
		return nil
	}

	out := m.addressSpace(ctx, vnet)
	for _, p := range m.connectedPeerings(ctx, vnetID) {
		out = append(out, p.RemoteAddressSpace...)
	}

	return out
}

// addressSpace returns a copy of the address prefixes of a network.
func (m *Mock) addressSpace(ctx context.Context, vnet *vpcData) []string {
	if md, ok := m.GetAzureVNetMetadata(ctx, vnet.ID); ok && len(md.AddressPrefixes) > 0 {
		return slices.Clone(md.AddressPrefixes)
	}

	return []string{vnet.CIDRBlock}
}

// nsgPacketRules returns one packet rule for each destination port range of r,
// none when r does not apply to a.
func nsgPacketRules(nsgID string, r *driver.AzureNSGRule, a *driver.Attachment, network []string) []driver.PacketRule {
	src := nsgPeers(r.SourceAddressPrefix, r.SourceAddressPrefixes, r.SourceASGs, network)
	dst := nsgPeers(r.DestinationAddressPrefix, r.DestinationAddressPrefixes, r.DestinationASGs, network)

	own, peers, egress := src, dst, true
	if strings.EqualFold(r.Direction, nsgInbound) {
		own, peers, egress = dst, src, false
	}

	if !peersHold(own, a) || !portsHold(clientPort, r.SourcePortRange, r.SourcePortRanges) {
		return nil
	}

	action := driver.PacketDeny
	if strings.EqualFold(r.Access, nsgAllow) {
		action = driver.PacketAllow
	}

	var out []driver.PacketRule

	for _, ports := range either(r.DestinationPortRange, r.DestinationPortRanges) {
		if from, to, ok := driver.ParsePortRange(ports); ok {
			out = append(out, driver.PacketRule{
				SourceID: nsgID, Priority: r.Priority, Egress: egress, Action: action,
				Protocol: driver.PacketProtocol(r.Protocol), FromPort: from, ToPort: to, Peers: peers,
			})
		}
	}

	return out
}

// either returns the values of a field that ARM takes as one string or as a
// list.
func either(one string, many []string) []string {
	if len(many) > 0 {
		return many
	}

	return []string{one}
}

func nsgPeers(prefix string, prefixes, asgs, network []string) []driver.Peer {
	var out []driver.Peer

	for _, id := range lowerAll(asgs) {
		out = append(out, driver.Peer{ApplicationSecurityGroupID: id})
	}

	if len(out) > 0 {
		return out
	}

	for _, p := range either(prefix, prefixes) {
		switch _, err := netip.ParsePrefix(p); {
		case p == "*" || strings.EqualFold(p, "Any") || p == "":
			out = append(out, driver.Peer{CIDR: anyAddress})
		case strings.EqualFold(p, driver.AzureTagVirtualNetwork):
			for _, cidr := range network {
				out = append(out, driver.Peer{CIDR: cidr})
			}
		case err == nil:
			out = append(out, driver.Peer{CIDR: p})
		default:
			out = append(out, addressPeer(p))
		}
	}

	return out
}

// addressPeer is the peer of a single address or of a service tag.
func addressPeer(p string) driver.Peer {
	addr, err := netip.ParseAddr(p)
	if err != nil {
		return driver.Peer{Outside: p}
	}

	return driver.Peer{CIDR: netip.PrefixFrom(addr, addr.BitLen()).String()}
}

// peersHold reports whether the attachment is one of peers.
func peersHold(peers []driver.Peer, a *driver.Attachment) bool {
	addr, err := netip.ParseAddr(a.PrivateIP)

	return slices.ContainsFunc(peers, func(p driver.Peer) bool {
		if p.ApplicationSecurityGroupID != "" {
			return slices.Contains(a.ApplicationSecurityGroupIDs, p.ApplicationSecurityGroupID)
		}

		prefix, perr := netip.ParsePrefix(p.CIDR)

		return p.CIDR == anyAddress || (err == nil && perr == nil && prefix.Contains(addr))
	})
}

func portsHold(port int, one string, many []string) bool {
	return slices.ContainsFunc(either(one, many), func(s string) bool {
		from, to, ok := driver.ParsePortRange(s)

		return ok && (to == 0 || (port >= from && port <= to))
	})
}

// lowerAll returns ARM ids in one case, since ARM ignores it.
func lowerAll(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strings.ToLower(id))
	}

	return out
}
