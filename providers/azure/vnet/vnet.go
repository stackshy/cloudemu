// Package vnet provides an in-memory mock implementation of Azure Virtual Network.
package vnet

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Time format and mock constants.
const (
	timeFormat                = time.RFC3339
	defaultFlowLogRecordLimit = 10
)

// Compile-time check that Mock implements driver.Networking.
var _ driver.Networking = (*Mock)(nil)

type vpcData struct {
	ID        string
	CIDRBlock string
	State     string
	Tags      map[string]string
}

type subnetData struct {
	ID               string
	VPCID            string
	CIDRBlock        string
	AvailabilityZone string
	State            string
	Tags             map[string]string
	// NetworkSecurityGroupID is the ARM id of the group on the subnet.
	NetworkSecurityGroupID string `json:",omitempty"`
}

type sgData struct {
	ID           string
	Name         string
	Description  string
	VPCID        string
	IngressRules []driver.SecurityRule
	EgressRules  []driver.SecurityRule
	Tags         map[string]string
}

// Mock is an in-memory mock implementation of the Azure Virtual Network service.
type Mock struct {
	containers.Reporter

	vpcs           *memstore.Store[*vpcData]
	subnets        *memstore.Store[*subnetData]
	securityGroups *memstore.Store[*sgData]
	peerings       *memstore.Store[*peeringData]
	natGateways    *memstore.Store[*natGatewayData]
	flowLogs       *memstore.Store[*flowLogData]
	routeTables    *memstore.Store[*routeTableData]
	networkACLs    *memstore.Store[*networkACLData]
	igws           *memstore.Store[*igwData]
	eips           *memstore.Store[*eipData]
	rtAssocs       *memstore.Store[*rtAssocData]
	endpoints      *memstore.Store[*driver.VPCEndpoint]
	nics           *memstore.Store[*nicData]
	// azureVNetMeta / azureNSGMeta hold the ARM-specific fields the cross-cloud
	// VPC / SecurityGroup model cannot represent (region, full address-prefix
	// list, Azure security rules), keyed by the driver resource id.
	azureVNetMeta *memstore.Store[driver.AzureVNetMetadata]
	azureNSGMeta  *memstore.Store[driver.AzureNSGMetadata]
	// azureRouteTableMeta holds the ARM-specific route-table fields (region,
	// routes, user tags) the cross-cloud RouteTable model cannot represent, keyed
	// by the driver route table id.
	azureRouteTableMeta *memstore.Store[driver.AzureRouteTableMetadata]
	// azureVNetPeerings holds the ARM-specific virtualNetworkPeerings
	// sub-resources for each VNet, keyed by the VNet's driver id, separately
	// from azureVNetMeta so a whole-VNet PUT's PutAzureVNetMetadata (which
	// replaces the vnet's metadata wholesale) never clobbers peerings created
	// through the dedicated peerings sub-resource CRUD.
	azureVNetPeerings *memstore.Store[[]driver.AzureVNetPeering]
	// azureASGs holds the Azure-only application security groups (tag-like
	// groupings with no cross-cloud equivalent), keyed by (resourceGroup, name).
	azureASGs *memstore.Store[driver.AzureApplicationSecurityGroup]
	// azurePrefixes holds the Azure-only public IP prefixes (a reserved CIDR range
	// with no cross-cloud equivalent), keyed by (resourceGroup, name).
	azurePrefixes *memstore.Store[driver.AzurePublicIPPrefix]
	// azureVNGateways / azureLNGateways / azureGWConnections hold the Azure-only
	// site-to-site VPN surface (virtual network gateways, local network gateways
	// and connections), each keyed by (resourceGroup, name). None has a
	// cross-cloud equivalent.
	azureVNGateways    *memstore.Store[driver.AzureVirtualNetworkGateway]
	azureLNGateways    *memstore.Store[driver.AzureLocalNetworkGateway]
	azureGWConnections *memstore.Store[driver.AzureVirtualNetworkGatewayConnection]
	// azurePrivateEndpoints / azurePrivateLinkServices hold the Azure-only
	// Private Link surface (Microsoft.Network/privateEndpoints and
	// privateLinkServices), each keyed by (resourceGroup, name). Neither has a
	// cross-cloud equivalent.
	azurePrivateEndpoints    *memstore.Store[driver.AzurePrivateEndpoint]
	azurePrivateLinkServices *memstore.Store[driver.AzurePrivateLinkService]
	// azureNetResources holds the verbatim Azure network resources (network
	// watchers, DDoS protection plans, virtual WANs, IP groups, service
	// endpoint policies), keyed by (type, resourceGroup, name); netResMu makes
	// a put's per-region network watcher check and its write atomic.
	azureNetResources *memstore.Store[driver.AzureNetworkResource]
	netResMu          sync.Mutex
	// peMu serializes private endpoint writes so a DNS zone group put and an
	// endpoint put never drop each other's change.
	peMu sync.Mutex
	// nicMu serializes network-interface create/update, whose private-IP
	// allocation is a read-modify-write across the nics store (memstore is
	// per-op safe but can't make that sequence atomic).
	nicMu sync.RWMutex
	// prefixMu serializes public-IP-prefix create/update: the CIDR allocation is a
	// read-modify-write across nextPrefixBlock and the azurePrefixes store that
	// memstore cannot make atomic on its own.
	prefixMu sync.Mutex
	// pipMu serializes public IP allocation: choosing a free address and storing
	// the new allocation must be one step, or two concurrent creates could pick
	// the same address.
	pipMu sync.Mutex
	// nextPrefixBlock is the monotonic /24 block index the CIDR allocator hands out.
	nextPrefixBlock uint32
	opts            *config.Options
	// The services the network rules in links.go read and write; nil until the
	// provider factory wires them. No lock is held while calling them.
	loadBalancers LoadBalancers
	privateDNS    PrivateDNS
	vmPower       VMPower
}

// New creates a new Azure Virtual Network mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		vpcs:                memstore.New[*vpcData](),
		subnets:             memstore.New[*subnetData](),
		securityGroups:      memstore.New[*sgData](),
		peerings:            memstore.New[*peeringData](),
		natGateways:         memstore.New[*natGatewayData](),
		flowLogs:            memstore.New[*flowLogData](),
		routeTables:         memstore.New[*routeTableData](),
		networkACLs:         memstore.New[*networkACLData](),
		igws:                memstore.New[*igwData](),
		eips:                memstore.New[*eipData](),
		rtAssocs:            memstore.New[*rtAssocData](),
		endpoints:           memstore.New[*driver.VPCEndpoint](),
		nics:                memstore.New[*nicData](),
		azureVNetMeta:       memstore.New[driver.AzureVNetMetadata](),
		azureNSGMeta:        memstore.New[driver.AzureNSGMetadata](),
		azureRouteTableMeta: memstore.New[driver.AzureRouteTableMetadata](),
		azureVNetPeerings:   memstore.New[[]driver.AzureVNetPeering](),
		azureASGs:           memstore.New[driver.AzureApplicationSecurityGroup](),
		azurePrefixes:       memstore.New[driver.AzurePublicIPPrefix](),
		azureVNGateways:     memstore.New[driver.AzureVirtualNetworkGateway](),
		azureLNGateways:     memstore.New[driver.AzureLocalNetworkGateway](),
		azureGWConnections:  memstore.New[driver.AzureVirtualNetworkGatewayConnection](),

		azurePrivateEndpoints:    memstore.New[driver.AzurePrivateEndpoint](),
		azurePrivateLinkServices: memstore.New[driver.AzurePrivateLinkService](),
		azureNetResources:        memstore.New[driver.AzureNetworkResource](),

		opts: opts,
	}
}

// describeResources is a generic helper for Describe* methods that list or filter by IDs.
func describeResources[T any, R any](store *memstore.Store[T], ids []string, toInfo func(T) R) []R {
	if len(ids) == 0 {
		// SortedValues (not All) so list ordering is deterministic across
		// identical calls: Go map iteration is random, and real ARM list
		// endpoints return a stable order. This mirrors ListNetworkInterfaces,
		// which already iterates SortedValues for the same reason.
		all := store.SortedValues()
		result := make([]R, 0, len(all))

		for _, item := range all {
			result = append(result, toInfo(item))
		}

		return result
	}

	result := make([]R, 0, len(ids))

	for _, id := range ids {
		item, ok := store.Get(id)
		if !ok {
			continue
		}

		result = append(result, toInfo(item))
	}

	return result
}

// CreateVPC creates a new virtual network with the given configuration.
//
//cloudemu:operation arm
func (m *Mock) CreateVPC(_ context.Context, cfg driver.VPCConfig) (*driver.VPCInfo, error) {
	if cfg.CIDRBlock == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "CIDR block is required")
	}

	id := idgen.GenerateID("vnet-")

	tags := copyTags(cfg.Tags)

	v := &vpcData{
		ID:        id,
		CIDRBlock: cfg.CIDRBlock,
		State:     "available",
		Tags:      tags,
	}
	m.vpcs.Set(id, v)

	info := toVPCInfo(v)

	return &info, nil
}

// DeleteVPC deletes the virtual network with the given ID, cascade-deleting its
// child subnets and the private DNS links that point at it. Real Azure removes
// a VNet's subnets along with it (they are child resources of the VNet), and
// removes its private DNS virtual network links with it too, so a caller that
// reaches the driver directly (the typed Go API or the in-process library)
// gets the same cascade the ARM wire performs, rather than leaving
// globally-addressable subnet rows (or links to a gone network) orphaned.
//
// The subnet scan reads the subnets store while the delete writes the vnets
// store: two independent memstores whose per-store locks cannot span both, so a
// subnet created against this vnet in the same instant may survive the cascade.
// Real Azure has the same eventual-consistency window; the emulator does not
// model a cross-store lock, so the narrow gap is accepted.
//
// The subnet-in-use-by-NIC guard is not enforced here: that association is an
// ARM-only concept the cross-cloud driver does not represent (a NIC stores an
// opaque ARM subnet id), so it stays in the wire layer where the ARM path is
// resolvable.
//
//cloudemu:operation arm
func (m *Mock) DeleteVPC(ctx context.Context, id string) error {
	if err := m.checkVNetUnused(id); err != nil {
		return err
	}

	return m.deleteVPC(ctx, id)
}

func (m *Mock) deleteVPC(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.vnetID(ctx, id))

	if !m.vpcs.Has(id) {
		return cerrors.Newf(cerrors.NotFound, "vnet %q not found", id)
	}

	// Resolve the network's identities while it still exists: private DNS
	// links point at it by ARM id (by the driver id when set directly),
	// and link creation accepts an id from any subscription, so the sweep
	// matches on resource group and name too (see removePrivateDNSLinks).
	armID := m.vnetID(ctx, id)

	rg, name := "", ""

	if v, ok := m.vpcs.Get(id); ok {
		rg, name = v.Tags[armVNetRGTag], v.Tags[armVNetNameTag]
	}

	for sid, s := range m.subnets.All() {
		if s.VPCID == id {
			m.subnets.Delete(sid)
		}
	}

	m.vpcs.Delete(id)

	m.removePrivateDNSLinks(ctx, rg, name, armID, id)

	return nil
}

// removePrivateDNSLinks removes every private DNS link that points at the
// deleted vnet, as Azure removes a deleted network's links with it: a later
// zone delete then sees only links to live networks instead of refusing
// over a dead one. It runs after the network itself is deleted, and a link
// create re-checks its network after storing it, outside the private DNS
// store locks, so a link created for this network either landed before the
// sweep (and is removed here) or is refused and taken back out.
//
// A link matches the way link creation accepts one (vnetByID): by driver id
// directly, by the ARM id resolved under the delete's context, or by any
// ARM id for the same virtualNetworks resource group and name — the
// subscription is not part of the identity. Removal is conditional on the
// link's current network still matching, checked atomically by the DNS
// store, so a link rewritten to a live network after the sweep listed it
// survives.
func (m *Mock) removePrivateDNSLinks(ctx context.Context, rg, name, armID, driverID string) {
	if m.privateDNS == nil {
		return
	}

	match := func(linkID string) bool {
		return linkPointsAtDeletedVNet(linkID, rg, name, armID, driverID)
	}

	zones, err := m.privateDNS.ListPrivateZones(ctx, "")
	if err != nil {
		return
	}

	for _, zone := range zones {
		links, err := m.privateDNS.ListVirtualNetworkLinks(ctx, zone.ResourceGroup, zone.Name)
		if err != nil {
			continue
		}

		for _, link := range links {
			if match(link.VirtualNetworkID) {
				m.privateDNS.DeleteVirtualNetworkLinkMatching(
					ctx, link.ResourceGroup, link.ZoneName, link.Name, match)
			}
		}
	}
}

// linkPointsAtDeletedVNet reports whether a stored link's virtual network
// id identifies the deleted vnet: by driver id, by the ARM id resolved
// under the delete's context, or by any ARM id for the same
// virtualNetworks resource group and name — the identity link creation
// accepts (vnetByID), subscription aside.
func linkPointsAtDeletedVNet(linkID, rg, name, armID, driverID string) bool {
	if linkID == "" {
		return false
	}

	for _, id := range []string{driverID, armID} {
		if id != "" && strings.EqualFold(linkID, id) {
			return true
		}
	}

	if rg == "" || name == "" {
		return false
	}

	ref, ok := driver.ParseAzureResourceID(linkID)

	return ok && strings.EqualFold(ref.Type, "virtualNetworks") &&
		strings.EqualFold(ref.ResourceGroup, rg) && ref.Name == name
}

// DescribeVPCs returns virtual networks matching the given IDs, or all if ids is empty.
func (m *Mock) DescribeVPCs(_ context.Context, ids []string) ([]driver.VPCInfo, error) {
	return describeResources(m.vpcs, ids, toVPCInfo), nil
}

// CreateSubnet creates a new subnet within a virtual network.
//
//cloudemu:operation arm
func (m *Mock) CreateSubnet(ctx context.Context, cfg driver.SubnetConfig) (*driver.SubnetInfo, error) {
	if cfg.VPCID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VNet ID is required")
	}

	if cfg.CIDRBlock == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "CIDR block is required")
	}

	if !m.vpcs.Has(cfg.VPCID) {
		return nil, cerrors.Newf(cerrors.NotFound, "vnet %q not found", cfg.VPCID)
	}

	if err := m.checkNamedSubnet(ctx, cfg.VPCID, cfg.Tags, cfg.CIDRBlock); err != nil {
		return nil, err
	}

	id := idgen.GenerateID("subnet-")

	tags := copyTags(cfg.Tags)

	s := &subnetData{
		ID:               id,
		VPCID:            cfg.VPCID,
		CIDRBlock:        cfg.CIDRBlock,
		AvailabilityZone: cfg.AvailabilityZone,
		State:            "available",
		Tags:             tags,

		NetworkSecurityGroupID: cfg.NetworkSecurityGroupID,
	}
	m.subnets.Set(id, s)
	info := toSubnetInfo(s)

	return &info, nil
}

// DeleteSubnet deletes the subnet with the given ID.
//
//cloudemu:operation arm
func (m *Mock) DeleteSubnet(ctx context.Context, id string) error {
	if err := m.CheckSubnetUnused(ctx, id); err != nil {
		return err
	}

	return m.deleteSubnet(ctx, id)
}

func (m *Mock) deleteSubnet(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.subnetID(ctx, id))

	if !m.subnets.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "subnet %q not found", id)
	}

	// A route-table association belongs to the subnet and must not outlive it.
	for assocID, a := range m.rtAssocs.All() {
		if a.SubnetID == id {
			m.rtAssocs.Delete(assocID)
		}
	}

	return nil
}

// DescribeSubnets returns subnets matching the given IDs, or all if ids is empty.
func (m *Mock) DescribeSubnets(_ context.Context, ids []string) ([]driver.SubnetInfo, error) {
	return describeResources(m.subnets, ids, toSubnetInfo), nil
}

// CreateSecurityGroup creates a new network security group.
//
//cloudemu:operation arm
func (m *Mock) CreateSecurityGroup(_ context.Context, cfg driver.SecurityGroupConfig) (*driver.SecurityGroupInfo, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "security group name is required")
	}

	if cfg.VPCID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "VNet ID is required")
	}

	if !m.vpcs.Has(cfg.VPCID) {
		return nil, cerrors.Newf(cerrors.NotFound, "vnet %q not found", cfg.VPCID)
	}

	id := idgen.GenerateID("nsg-")

	tags := copyTags(cfg.Tags)

	sg := &sgData{
		ID:           id,
		Name:         cfg.Name,
		Description:  cfg.Description,
		VPCID:        cfg.VPCID,
		IngressRules: []driver.SecurityRule{},
		EgressRules:  []driver.SecurityRule{},
		Tags:         tags,
	}
	m.securityGroups.Set(id, sg)

	info := toSGInfo(sg)

	return &info, nil
}

// DeleteSecurityGroup deletes the network security group with the given ID.
//
//cloudemu:operation arm
func (m *Mock) DeleteSecurityGroup(ctx context.Context, id string) error {
	if err := m.checkNSGUnused(ctx, id); err != nil {
		return err
	}

	return m.deleteSecurityGroup(ctx, id)
}

func (m *Mock) deleteSecurityGroup(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.nsgID(ctx, id))

	if !m.securityGroups.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "network security group %q not found", id)
	}

	return nil
}

// DescribeSecurityGroups returns security groups matching the given IDs, or all if ids is empty.
func (m *Mock) DescribeSecurityGroups(_ context.Context, ids []string) ([]driver.SecurityGroupInfo, error) {
	return describeResources(m.securityGroups, ids, toSGInfo), nil
}

// AddIngressRule adds an inbound security rule to the specified network security group.
//
//nolint:gocritic // hugeParam: rule is passed by value to satisfy the Networking driver interface.
func (m *Mock) AddIngressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	return m.addSecurityGroupRule(groupID, rule, false)
}

// AddEgressRule adds an outbound security rule to the specified network security group.
//
//nolint:gocritic // hugeParam: rule is passed by value to satisfy the Networking driver interface.
func (m *Mock) AddEgressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	return m.addSecurityGroupRule(groupID, rule, true)
}

// addSecurityGroupRule appends rule to the NSG's ingress or egress list
// copy-on-write: a fresh slice is built onto a copy of the NSG under the store
// lock, so a reader holding the prior snapshot never sees the growing slice.
//
//nolint:gocritic // hugeParam: rule mirrors the driver method signature.
func (m *Mock) addSecurityGroupRule(groupID string, rule driver.SecurityRule, egress bool) error {
	if err := driver.ValidateSecurityRule(&rule); err != nil {
		return err
	}

	if !m.securityGroups.Update(groupID, func(sg *sgData) *sgData {
		cp := *sg
		if egress {
			cp.EgressRules = append(append([]driver.SecurityRule(nil), sg.EgressRules...), rule)
		} else {
			cp.IngressRules = append(append([]driver.SecurityRule(nil), sg.IngressRules...), rule)
		}

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "network security group %q not found", groupID)
	}

	return nil
}

// RemoveIngressRule removes a matching inbound rule from the specified network security group.
//
//nolint:gocritic // hugeParam: rule is passed by value to satisfy the Networking driver interface.
func (m *Mock) RemoveIngressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	return m.removeSecurityGroupRule(groupID, rule, false)
}

// RemoveEgressRule removes a matching outbound rule from the specified network security group.
//
//nolint:gocritic // hugeParam: rule is passed by value to satisfy the Networking driver interface.
func (m *Mock) RemoveEgressRule(_ context.Context, groupID string, rule driver.SecurityRule) error {
	return m.removeSecurityGroupRule(groupID, rule, true)
}

// removeSecurityGroupRule removes the first ingress or egress rule matching rule
// copy-on-write, reporting NotFound for a missing group and a direction-specific
// NotFound when no rule matches.
//
//nolint:gocritic // hugeParam: rule mirrors the driver method signature.
func (m *Mock) removeSecurityGroupRule(groupID string, rule driver.SecurityRule, egress bool) error {
	removed := false

	if !m.securityGroups.Update(groupID, func(sg *sgData) *sgData {
		src := sg.IngressRules
		if egress {
			src = sg.EgressRules
		}

		next, ok := removeSecurityRule(src, &rule)
		if !ok {
			return sg
		}

		removed = true
		cp := *sg

		if egress {
			cp.EgressRules = next
		} else {
			cp.IngressRules = next
		}

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "network security group %q not found", groupID)
	}

	if !removed {
		direction := "ingress"
		if egress {
			direction = "egress"
		}

		return cerrors.Newf(cerrors.NotFound, "%s rule not found in network security group %q", direction, groupID)
	}

	return nil
}

// removeSecurityRule returns a fresh slice with the first rule matching target
// removed, and whether a match was found. The input slice is never mutated so a
// reader holding the prior snapshot is unaffected (copy-on-write).
func removeSecurityRule(rules []driver.SecurityRule, target *driver.SecurityRule) ([]driver.SecurityRule, bool) {
	for i := range rules {
		if rules[i].Equal(target) {
			out := make([]driver.SecurityRule, 0, len(rules)-1)
			out = append(out, rules[:i]...)
			out = append(out, rules[i+1:]...)

			return out, true
		}
	}

	return rules, false
}

// UpdateVPCTags merges the given tags into the virtual network's tag map.
// The mutation runs under memstore.Update's lock and swaps in a fresh *vpcData
// with a fresh tag map (copy-on-write): the stored pointer is never mutated in
// place, so a reader holding a prior snapshot sees an immutable value.
func (m *Mock) UpdateVPCTags(_ context.Context, id string, tags map[string]string) error {
	if !m.vpcs.Update(id, func(v *vpcData) *vpcData {
		cp := *v
		cp.Tags = mergeTagMap(v.Tags, tags)

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "virtual network %q not found", id)
	}

	return nil
}

// RemoveVPCTags removes the given tag keys from a virtual network.
func (m *Mock) RemoveVPCTags(_ context.Context, id string, keys []string) error {
	if !m.vpcs.Update(id, func(v *vpcData) *vpcData {
		cp := *v
		cp.Tags = removeTagMapKeys(v.Tags, keys)

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "virtual network %q not found", id)
	}

	return nil
}

// UpdateSubnetCIDR changes a subnet's address prefix, implementing the
// SubnetCIDRUpdater capability (the ARM Subnets.CreateOrUpdate re-PUT path).
// The change is applied copy-on-write onto a fresh *subnetData under the store
// lock, never mutating the shared pointer a reader may still hold.
//
//cloudemu:operation arm
func (m *Mock) UpdateSubnetCIDR(ctx context.Context, id, cidr string) error {
	if cidr == "" {
		return cerrors.New(cerrors.InvalidArgument, "CIDR block is required")
	}

	if subnet, ok := m.subnets.Get(id); ok {
		if err := m.checkNamedSubnet(ctx, subnet.VPCID, subnet.Tags, cidr); err != nil {
			return err
		}
	}

	if !m.subnets.Update(id, func(s *subnetData) *subnetData {
		cp := *s
		cp.CIDRBlock = cidr

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnet %q not found", id)
	}

	return nil
}

// UpdateSubnetTags merges tags into the subnet's tag map, copy-on-write.
func (m *Mock) UpdateSubnetTags(_ context.Context, id string, tags map[string]string) error {
	if !m.subnets.Update(id, func(s *subnetData) *subnetData {
		cp := *s
		cp.Tags = mergeTagMap(s.Tags, tags)

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnet %q not found", id)
	}

	return nil
}

// RemoveSubnetTags removes the given tag keys from a subnet, copy-on-write.
func (m *Mock) RemoveSubnetTags(_ context.Context, id string, keys []string) error {
	if !m.subnets.Update(id, func(s *subnetData) *subnetData {
		cp := *s
		cp.Tags = removeTagMapKeys(s.Tags, keys)

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnet %q not found", id)
	}

	return nil
}

// UpdateSecurityGroupTags merges tags into the NSG's tag map, copy-on-write.
func (m *Mock) UpdateSecurityGroupTags(_ context.Context, id string, tags map[string]string) error {
	if !m.securityGroups.Update(id, func(sg *sgData) *sgData {
		cp := *sg
		cp.Tags = mergeTagMap(sg.Tags, tags)

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "network security group %q not found", id)
	}

	return nil
}

// RemoveSecurityGroupTags removes the given tag keys from an NSG, copy-on-write.
func (m *Mock) RemoveSecurityGroupTags(_ context.Context, id string, keys []string) error {
	if !m.securityGroups.Update(id, func(sg *sgData) *sgData {
		cp := *sg
		cp.Tags = removeTagMapKeys(sg.Tags, keys)

		return &cp
	}) {
		return cerrors.Newf(cerrors.NotFound, "network security group %q not found", id)
	}

	return nil
}

// mergeTagMap returns a fresh map containing existing's keys plus tags's
// keys (tags wins on overlap). The original existing map is not modified
// so concurrent readers can keep iterating it safely.
func mergeTagMap(existing, tags map[string]string) map[string]string {
	// Size the hint from the existing map only; adding len(tags) risks an integer
	// overflow in the allocation size. The map grows to absorb tags as needed, so
	// the result is unchanged.
	out := make(map[string]string, len(existing))

	for k, v := range existing {
		out[k] = v
	}

	for k, v := range tags {
		out[k] = v
	}

	return out
}

// removeTagMapKeys returns a fresh map with the listed keys removed.
func removeTagMapKeys(existing map[string]string, keys []string) map[string]string {
	if len(existing) == 0 {
		return existing
	}

	drop := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		drop[k] = struct{}{}
	}

	out := make(map[string]string, len(existing))

	for k, v := range existing {
		if _, gone := drop[k]; gone {
			continue
		}

		out[k] = v
	}

	return out
}

// copyTags creates a shallow copy of a tags map.
func copyTags(tags map[string]string) map[string]string {
	if tags == nil {
		return make(map[string]string)
	}

	out := make(map[string]string, len(tags))

	for k, v := range tags {
		out[k] = v
	}

	return out
}

func toVPCInfo(v *vpcData) driver.VPCInfo {
	return driver.VPCInfo{
		ID:        v.ID,
		CIDRBlock: v.CIDRBlock,
		State:     v.State,
		Tags:      copyTags(v.Tags),
	}
}

func toSubnetInfo(s *subnetData) driver.SubnetInfo {
	return driver.SubnetInfo{
		ID:               s.ID,
		VPCID:            s.VPCID,
		CIDRBlock:        s.CIDRBlock,
		AvailabilityZone: s.AvailabilityZone,
		State:            s.State,
		Tags:             copyTags(s.Tags),

		NetworkSecurityGroupID: s.NetworkSecurityGroupID,
	}
}

func toSGInfo(sg *sgData) driver.SecurityGroupInfo {
	ingress := make([]driver.SecurityRule, len(sg.IngressRules))
	copy(ingress, sg.IngressRules)

	egress := make([]driver.SecurityRule, len(sg.EgressRules))
	copy(egress, sg.EgressRules)

	return driver.SecurityGroupInfo{
		ID:           sg.ID,
		Name:         sg.Name,
		Description:  sg.Description,
		VPCID:        sg.VPCID,
		IngressRules: ingress,
		EgressRules:  egress,
		Tags:         copyTags(sg.Tags),
	}
}
