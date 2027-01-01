package vnet

import (
	"context"
	"encoding/binary"
	"net"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var (
	_ driver.AzureSubnetRules      = (*Mock)(nil)
	_ driver.AzureVNetPuts         = (*Mock)(nil)
	_ driver.AzureIPAvailabilities = (*Mock)(nil)
)

const (
	typeVirtualNetworks = "virtualNetworks"
	typeSubnets         = "subnets"

	armSubnetNATTag = "cloudemu:azureSubnetNATGateway"

	// maxSubnetPrefixLen is the mask of the smallest IPv4 subnet.
	maxSubnetPrefixLen = 29
)

// The checks below read one store and the delete after them writes another, so
// a resource that takes a reference in the same moment can slip through. Azure
// has that window too.

// checkVNetUnused refuses a virtual network with a subnet an interface uses.
func (m *Mock) checkVNetUnused(vnetID string) error {
	vnet, ok := m.vpcs.Get(vnetID)
	if !ok || vnet.Tags[armVNetNameTag] == "" {
		return nil
	}

	name := vnet.Tags[armVNetNameTag]

	for _, nic := range m.nics.SortedValues() {
		for i := range nic.IPConfigs {
			if ref, ok := driver.ParseAzureResourceID(nic.IPConfigs[i].SubnetID); ok && m.namesVNet(&ref, vnet) {
				return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodeInUseSubnetCannotBeDeleted,
					"virtual network %s has a subnet in use by a network interface", name)
			}
		}
	}

	return nil
}

// CheckSubnetUnused refuses a subnet that a network interface still uses.
func (m *Mock) CheckSubnetUnused(ctx context.Context, subnetID string) error {
	subnet, ok := m.subnets.Get(subnetID)
	if !ok || subnet.Tags[armSubnetNameTag] == "" {
		return nil
	}

	name := subnet.Tags[armSubnetNameTag]

	for _, nic := range m.nics.SortedValues() {
		for i := range nic.IPConfigs {
			if !m.namesSubnet(nic.IPConfigs[i].SubnetID, subnet) {
				continue
			}

			id := containers.ChildID(m.resourceID(ctx, nic.ResourceGroup, "networkInterfaces", nic.Name),
				"ipConfigurations", nic.IPConfigs[i].Name)

			return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodeInUseSubnetCannotBeDeleted,
				"Subnet %s is in use by %s and cannot be deleted. In order to delete the subnet, "+
					"delete all the resources within the subnet. See aka.ms/deletesubnet.", name, id)
		}
	}

	return nil
}

// namesSubnet reports whether an ARM subnet id names the subnet.
func (m *Mock) namesSubnet(armID string, subnet *subnetData) bool {
	ref, ok := driver.ParseAzureResourceID(armID)
	if !ok || ref.Type != typeVirtualNetworks || ref.Child != typeSubnets || ref.ChildName != subnet.Tags[armSubnetNameTag] {
		return false
	}

	for _, vnet := range m.vpcs.SortedValues() {
		if m.namesVNet(&ref, vnet) {
			return vnet.ID == subnet.VPCID
		}
	}

	return false
}

// namesVNet reports whether an ARM id names the virtual network or a child
// of it. The same group and name in another subscription is another network.
func (m *Mock) namesVNet(ref *driver.AzureResourceID, vnet *vpcData) bool {
	return ref.Type == typeVirtualNetworks && ref.Name == vnet.Tags[armVNetNameTag] &&
		strings.EqualFold(ref.ResourceGroup, vnet.Tags[armVNetRGTag]) && m.reaches(ref.Subscription, vnet.Subscription)
}

// inUseMessage tells what still uses the resource id.
func inUseMessage(kind, id string, refs []string) string {
	return kind + " " + id[strings.LastIndex(id, "/")+1:] + " cannot be deleted because it is in use by the following resources: " +
		strings.Join(refs, ", ") + ". In order to delete the resource, remove the association with the listed resource(s)."
}

// subnetsNaming returns the ids of the subnets whose reference is id. They are
// named in the resource group of id.
func (m *Mock) subnetsNaming(ctx context.Context, id string, refOf func(*subnetData) string) []string {
	target, ok := driver.ParseAzureResourceID(id)
	if !ok {
		return nil
	}

	var out []string

	for _, subnet := range m.subnets.SortedValues() {
		vnet, ok := m.vpcs.Get(subnet.VPCID)
		if !ok || !strings.EqualFold(refOf(subnet), id) {
			continue
		}

		out = append(out, containers.ChildID(
			m.resourceID(ctx, target.ResourceGroup, typeVirtualNetworks, vnet.Tags[armVNetNameTag]), typeSubnets, subnet.Tags[armSubnetNameTag]))
	}

	return out
}

func (m *Mock) checkNSGUnused(ctx context.Context, nsgID string) error {
	id := m.nsgID(ctx, nsgID)
	if id == "" {
		return nil
	}

	refs := m.subnetsNaming(ctx, id, func(s *subnetData) string { return s.NetworkSecurityGroupID })

	for _, nic := range m.nics.SortedValues() {
		if strings.EqualFold(nic.NetworkSecurityGroupID, id) {
			refs = append(refs, m.resourceID(ctx, nic.ResourceGroup, "networkInterfaces", nic.Name))
		}
	}

	if len(refs) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureCodeInUseNetworkSecurityGroupCannotBeDeleted,
		inUseMessage("Network security group", id, refs))
}

func (m *Mock) checkRouteTableUnused(ctx context.Context, routeTableID string) error {
	id := m.routeTableID(ctx, routeTableID)
	refs := m.subnetsNaming(ctx, id, func(s *subnetData) string { return s.Tags[armSubnetRouteTableTag] })

	if len(refs) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureCodeInUseRouteTableCannotBeDeleted,
		inUseMessage("Route table", id, refs))
}

func (m *Mock) checkNATGatewayUnused(ctx context.Context, natGatewayID string) error {
	id := m.natGatewayID(ctx, natGatewayID)
	refs := m.subnetsNaming(ctx, id, func(s *subnetData) string { return s.Tags[armSubnetNATTag] })

	if len(refs) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureCodeInUseNatGatewayCannotBeDeleted,
		inUseMessage("Nat gateway", id, refs))
}

func (m *Mock) checkPublicIPUnused(ctx context.Context, allocationID string) error {
	id := m.publicIPID(ctx, allocationID)
	if id == "" {
		return nil
	}

	for _, nic := range m.nics.SortedValues() {
		for i := range nic.IPConfigs {
			if strings.EqualFold(nic.IPConfigs[i].PublicIPID, id) {
				return publicIPInUse(id, "a network interface ipConfiguration")
			}
		}
	}

	return nil
}

func publicIPInUse(id, user string) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureCodePublicIPAddressCannotBeDeleted,
		"Public IP address %s can not be deleted since it is still allocated to %s.", id, user)
}

// checkNamedSubnet checks the range of a subnet made through ARM, which has a
// name. A subnet without one is not held to the ARM rules.
func (m *Mock) checkNamedSubnet(ctx context.Context, vpcID string, tags map[string]string, cidr string) error {
	name := tags[armSubnetNameTag]
	if name == "" {
		return nil
	}

	return m.CheckSubnetRanges(ctx, vpcID, name, []string{cidr})
}

// CheckSubnetRanges checks the prefixes of the subnet name against its virtual
// network and the other subnets in it.
func (m *Mock) CheckSubnetRanges(ctx context.Context, vpcID, name string, prefixes []string) error {
	var space []string
	if vnet, ok := m.vpcs.Get(vpcID); ok {
		space = m.addressSpace(ctx, vnet)
	}

	for _, cidr := range prefixes {
		candidate, err := parseSubnetPrefix(name, cidr)
		if err != nil {
			return err
		}

		if !cidrWithinAny(candidate, space) {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeNetcfgSubnetRangeOutsideVnet,
				"Subnet '%s' is not valid because its IP address range is outside the IP address range of the virtual network.", name)
		}

		if m.overlapsSibling(candidate, vpcID, name) {
			return subnetOverlaps(name)
		}
	}

	return nil
}

// parseSubnetPrefix returns the range of a subnet. It refuses a prefix that is
// no CIDR block, carries host bits or is an IPv4 range smaller than /29.
func parseSubnetPrefix(name, cidr string) (*net.IPNet, error) {
	ip, block, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid address prefix %q", cidr)
	}

	if !ip.Equal(block.IP) {
		return nil, cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeInvalidCIDRNotation,
			"The address prefix %s in subnet %s is not valid. For the given prefix length, the address prefix should be %s.",
			cidr, name, block)
	}

	if ones, _ := block.Mask.Size(); block.IP.To4() != nil && ones > maxSubnetPrefixLen {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"The address prefix %s in subnet %s is not valid. The smallest IPv4 subnet is /%d.", cidr, name, maxSubnetPrefixLen)
	}

	return block, nil
}

// checkAddressSpace refuses a prefix that is no CIDR block, carries host bits, is
// in a reserved range or overlaps another prefix of the same address space.
func checkAddressSpace(vnetName string, space []string) error {
	for i, p := range space {
		ip, block, err := net.ParseCIDR(p)
		if err != nil {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeInvalidCIDRNotation,
				"The address prefix %s in virtual network %s is not a valid CIDR notation.", p, vnetName)
		}

		if !ip.Equal(block.IP) {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeInvalidCIDRNotation,
				"The address prefix %s in virtual network %s is not valid. For the given prefix length, the address prefix should be %s.",
				p, vnetName, block)
		}

		if cidrWithinAny(block, reservedAddressRanges()) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"The address prefix %s in virtual network %s is in a range that virtual networks cannot use.", p, vnetName)
		}

		for _, other := range space[:i] {
			if cidrsOverlap(p, other) {
				return cerrors.Newf(cerrors.InvalidArgument,
					"The address prefix %s in virtual network %s overlaps with the address prefix %s.", p, vnetName, other)
			}
		}
	}

	return nil
}

// reservedAddressRanges returns the ranges Azure does not allow in an address
// space: https://learn.microsoft.com/en-us/azure/virtual-network/virtual-networks-faq
func reservedAddressRanges() []string {
	return []string{
		"224.0.0.0/4",        // multicast
		"255.255.255.255/32", // broadcast
		"127.0.0.0/8",        // loopback
		"169.254.0.0/16",     // link-local
		"168.63.129.16/32",   // internal DNS
	}
}

// AzureRangesAfterPut implements driver.AzureVNetPuts.
func (m *Mock) AzureRangesAfterPut(ctx context.Context, put *driver.AzureVNetPut) (*driver.AzureVNetRanges, error) {
	space := put.AddressPrefixes

	var stored []driver.AzureSubnetRange

	// A network that does not exist yet has no address space and no subnets.
	if existing, err := m.FindAzureVNet(ctx, put.ResourceGroup, put.Name); err == nil {
		stored = m.storedRanges(existing.ID)

		if vnet, ok := m.vpcs.Get(existing.ID); ok && len(space) == 0 {
			space = m.addressSpace(ctx, vnet)
		}
	}

	return &driver.AzureVNetRanges{AddressPrefixes: space, Subnets: subnetsAfterPut(put.Subnets, stored)}, nil
}

// storedRanges lists the subnets the virtual network has.
func (m *Mock) storedRanges(vnetID string) []driver.AzureSubnetRange {
	var stored []driver.AzureSubnetRange

	for _, subnet := range m.subnets.SortedValues() {
		if subnet.VPCID == vnetID {
			stored = append(stored, driver.AzureSubnetRange{Name: subnet.Tags[armSubnetNameTag], CIDR: subnet.CIDRBlock, Stored: true})
		}
	}

	return stored
}

// subnetsAfterPut lists the ranges a virtual network PUT leaves the network with:
// those of its subnets, or the stored ones when it has none. A subnet without a
// prefix is listed with the one it has stored, or with an empty one.
func subnetsAfterPut(subnets []driver.AzureVNetPutSubnet, stored []driver.AzureSubnetRange) []driver.AzureSubnetRange {
	if subnets == nil {
		return stored
	}

	var ranges []driver.AzureSubnetRange

	for _, subnet := range subnets {
		prefixes := subnet.Prefixes

		if len(prefixes) == 0 && subnet.Name != "" {
			at := slices.IndexFunc(stored, func(s driver.AzureSubnetRange) bool { return s.Name == subnet.Name })
			if at >= 0 {
				ranges = append(ranges, stored[at])
				continue
			}

			prefixes = []string{""}
		}

		for _, prefix := range prefixes {
			ranges = append(ranges, driver.AzureSubnetRange{Name: subnet.Name, CIDR: prefix})
		}
	}

	return ranges
}

// CheckSubnetsInSpace refuses an address space that is not valid or leaves out
// a subnet, and a subnet prefix that is not valid or overlaps another subnet. It
// runs before a virtual network PUT stores anything. A stored subnet is held to
// the space only, so one saved before a rule existed does not block an update
// that leaves it alone.
func (*Mock) CheckSubnetsInSpace(_ context.Context, vnetName string, space []string, subnets []driver.AzureSubnetRange) error {
	if err := checkAddressSpace(vnetName, space); err != nil {
		return err
	}

	for _, subnet := range subnets {
		if !subnet.Stored {
			if _, err := parseSubnetPrefix(subnet.Name, subnet.CIDR); err != nil {
				return err
			}
		}

		_, candidate, err := net.ParseCIDR(subnet.CIDR)
		if err != nil || len(space) == 0 || cidrWithinAny(candidate, space) {
			continue
		}

		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeNetcfgSubnetRangeOutsideVnet,
			"Subnet '%s' is not valid because its IP address range is outside the IP address range of virtual network '%s'.",
			subnet.Name, vnetName)
	}

	return checkSubnetsApart(subnets)
}

// checkSubnetsApart refuses a subnet that overlaps a stored one or one listed
// before it.
func checkSubnetsApart(subnets []driver.AzureSubnetRange) error {
	for i, subnet := range subnets {
		if subnet.Stored {
			continue
		}

		for j, other := range subnets {
			if other.Name == subnet.Name || (j > i && !other.Stored) || !cidrsOverlap(subnet.CIDR, other.CIDR) {
				continue
			}

			return subnetOverlaps(subnet.Name)
		}
	}

	return nil
}

func subnetOverlaps(name string) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureCodeNetcfgSubnetRangesOverlap,
		"Subnet '%s' is not valid because its IP address range overlaps with that of an existing subnet in the virtual network.", name)
}

// overlapsSibling reports whether candidate overlaps a subnet of the virtual
// network other than name.
func (m *Mock) overlapsSibling(candidate *net.IPNet, vpcID, name string) bool {
	for _, subnet := range m.subnets.SortedValues() {
		if subnet.VPCID != vpcID || subnet.Tags[armSubnetNameTag] == name {
			continue
		}

		_, sibling, err := net.ParseCIDR(subnet.CIDRBlock)
		if err == nil && (sibling.Contains(candidate.IP) || candidate.Contains(sibling.IP)) {
			return true
		}
	}

	return false
}

// cidrWithinAny reports whether candidate falls entirely within at least one
// of the given address-space prefix strings.
func cidrWithinAny(candidate *net.IPNet, prefixes []string) bool {
	for _, p := range prefixes {
		_, parent, err := net.ParseCIDR(p)
		if err != nil {
			continue
		}

		if cidrWithin(candidate, parent) {
			return true
		}
	}

	return false
}

// cidrWithin reports whether candidate's entire address range falls inside
// parent: same IP family, a mask at least as specific, and both the network
// and broadcast addresses of candidate contained in parent.
func cidrWithin(candidate, parent *net.IPNet) bool {
	cOnes, cBits := candidate.Mask.Size()
	pOnes, pBits := parent.Mask.Size()

	if cBits != pBits {
		return false
	}

	if cOnes < pOnes {
		return false
	}

	return parent.Contains(candidate.IP) && parent.Contains(lastAddr(candidate))
}

// lastAddr returns the broadcast (highest) address of an IPv4 CIDR block.
func lastAddr(n *net.IPNet) net.IP {
	ip := n.IP.To4()
	if ip == nil {
		ip = n.IP
	}

	mask := n.Mask
	last := make(net.IP, len(ip))

	for i := range ip {
		last[i] = ip[i] | ^mask[i]
	}

	return last
}

const (
	// maxIPSuggestions is how many free addresses Azure suggests for a taken one.
	maxIPSuggestions = 5

	// reservedSubnetHosts are the first addresses of a subnet, which Azure keeps:
	// the network, the default gateway and two for Azure DNS.
	reservedSubnetHosts = 4
)

// CheckAzureIPAddress implements driver.AzureIPAvailabilities.
func (m *Mock) CheckAzureIPAddress(ctx context.Context, vnetName, ipAddress string) (driver.AzureIPAvailability, error) {
	vnet, err := m.FindAzureVNet(ctx, "", vnetName)
	if err != nil {
		return driver.AzureIPAvailability{}, err
	}

	ip := net.ParseIP(ipAddress).To4()
	if ip == nil {
		return driver.AzureIPAvailability{}, cerrors.New(cerrors.InvalidArgument, "invalid ipAddress query parameter")
	}

	subnet := m.subnetWith(vnet.ID, ip)
	if subnet == nil {
		return driver.AzureIPAvailability{Available: true}, nil
	}

	used := m.usedSubnetIPs(subnet)
	if !used[ipAddress] {
		return driver.AzureIPAvailability{Available: true}, nil
	}

	return driver.AzureIPAvailability{Suggestions: freeSubnetIPs(subnet.CIDRBlock, used)}, nil
}

// subnetWith returns the subnet of the virtual network that holds ip, or nil.
func (m *Mock) subnetWith(vnetID string, ip net.IP) *subnetData {
	for _, s := range m.subnets.SortedValues() {
		if s.VPCID != vnetID {
			continue
		}

		if _, cidr, err := net.ParseCIDR(s.CIDRBlock); err == nil && cidr.Contains(ip) {
			return s
		}
	}

	return nil
}

// usedSubnetIPs returns the private addresses the network interfaces hold in
// the subnet.
func (m *Mock) usedSubnetIPs(subnet *subnetData) map[string]bool {
	used := make(map[string]bool)

	for _, nic := range m.nics.SortedValues() {
		for i := range nic.IPConfigs {
			if c := &nic.IPConfigs[i]; c.PrivateIP != "" && m.namesSubnet(c.SubnetID, subnet) {
				used[c.PrivateIP] = true
			}
		}
	}

	return used
}

// freeSubnetIPs returns the first addresses of cidr after the reserved ones
// that are not used.
func freeSubnetIPs(cidr string, used map[string]bool) []string {
	base, ipNet, err := net.ParseCIDR(cidr)
	if err != nil || base.To4() == nil {
		return nil
	}

	first := binary.BigEndian.Uint32(base.To4())
	out := make([]string, 0, maxIPSuggestions)

	for host := uint32(reservedSubnetHosts); len(out) < maxIPSuggestions; host++ {
		ip := make(net.IP, net.IPv4len)
		binary.BigEndian.PutUint32(ip, first+host)

		if !ipNet.Contains(ip) {
			break
		}

		if s := ip.String(); !used[s] {
			out = append(out, s)
		}
	}

	return out
}
