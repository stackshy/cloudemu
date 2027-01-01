package vpc

import (
	"context"
	"encoding/json"
	"net"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Compile-time check that Mock patches GCP subnetworks.
var _ driver.GCPSubnetPatcher = (*Mock)(nil)

// PatchGCPSubnet applies a change to a subnetwork and moves its generation up
// by one, all under the store lock, so a change checked against one
// generation can never land on another.
//
//cloudemu:operation compute
func (m *Mock) PatchGCPSubnet(_ context.Context, id string, p driver.GCPSubnetPatch) error {
	stale := false

	if !m.subnets.Update(id, func(s *subnetData) *subnetData {
		gen, _ := strconv.Atoi(s.Tags[driver.GCPSubnetGenerationTag])
		if p.IfGeneration != nil && *p.IfGeneration != gen {
			stale = true
			return s
		}

		tags := removeTagMapKeys(mergeTagMap(s.Tags, p.SetTags), p.RemoveTags)
		tags[driver.GCPSubnetGenerationTag] = strconv.Itoa(gen + 1)

		next := *s
		next.Tags = tags

		if p.CIDRBlock != "" {
			next.CIDRBlock = p.CIDRBlock
		}

		return &next
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnetwork %q not found", id)
	}

	if stale {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCPReasonConditionNotMet, "Precondition Failed")
	}

	return nil
}

// FindSubnetworkGCP implements driver.GCPNetworks.
func (m *Mock) FindSubnetworkGCP(ctx context.Context, name, region string) (*driver.SubnetInfo, error) {
	infos, err := m.DescribeSubnets(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range infos {
		if infos[i].Tags[subnetNameTag] == name && (region == "" || infos[i].AvailabilityZone == region) {
			return &infos[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "subnetwork %s not found", name)
}

// NewSubnetworkGCP implements driver.GCPNetworks.
func (m *Mock) NewSubnetworkGCP(ctx context.Context, s *driver.GCPNewSubnetwork) (*driver.SubnetConfig, error) {
	if err := checkNewName(s.Name); err != nil {
		return nil, err
	}

	if _, ok := parseCIDR(s.IPCIDRRange); !ok && s.IPCIDRRange != "" {
		return nil, invalidField("resource.ipCidrRange", s.IPCIDRRange, "Invalid CIDR range.")
	}

	if err := checkSubnetRole(s.Role, s.Purpose); err != nil {
		return nil, err
	}

	if _, err := m.FindSubnetworkGCP(ctx, s.Name, s.Region); err == nil {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "subnetwork %s already exists", s.Name)
	}

	tags, err := subnetTags(s)
	if err != nil {
		return nil, err
	}

	cfg := driver.SubnetConfig{CIDRBlock: s.IPCIDRRange, AvailabilityZone: s.Region, Tags: tags}

	if s.Network == "" {
		return &cfg, nil // CreateSubnet asks for the network
	}

	network, err := m.networkOfRef(ctx, s.Network)
	if err != nil {
		return nil, err
	}

	cfg.VPCID = network.ID

	return &cfg, m.checkSubnetRanges(ctx, &subnetData{VPCID: network.ID, CIDRBlock: s.IPCIDRRange}, s.Secondary)
}

// subnetTags returns the tags a new subnetwork is stored with.
func subnetTags(s *driver.GCPNewSubnetwork) (map[string]string, error) {
	tags := copyTags(s.Tags)
	if tags == nil {
		tags = map[string]string{}
	}

	tags[subnetNameTag] = s.Name

	if s.Purpose != "" {
		tags[driver.GCPSubnetPurposeTag] = s.Purpose
	}

	if len(s.Secondary) > 0 {
		b, err := json.Marshal(s.Secondary)
		if err != nil {
			return nil, err
		}

		tags[driver.GCPSubnetSecondaryTag] = string(b)
	}

	return tags, nil
}

func checkSubnetRole(role, purpose string) error {
	switch {
	case role == "":
		return nil
	case role != driver.GCPSubnetRoleActive && role != driver.GCPSubnetRoleBackup:
		return invalidField("resource.role", role, "Must be ACTIVE or BACKUP.")
	case purpose != "" && !driver.GCPProxyOnlyPurpose(purpose):
		return invalidField("resource.role", role, "Role is only valid for proxy-only subnetworks.")
	}

	return nil
}

// CheckSubnetworkPatchGCP implements driver.GCPNetworks.
func (m *Mock) CheckSubnetworkPatchGCP(ctx context.Context, id, role string, secondary []driver.GCPSecondaryRange) error {
	s, ok := m.subnets.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "subnetwork %q not found", id)
	}

	if err := checkSubnetRole(role, s.Tags[driver.GCPSubnetPurposeTag]); err != nil {
		return err
	}

	if len(secondary) == 0 {
		return nil
	}

	return m.checkSubnetRanges(ctx, s, secondary)
}

// CheckSubnetworkExpansionGCP implements driver.GCPNetworks. The new range must
// contain the current one and overlap no other range of the network.
func (m *Mock) CheckSubnetworkExpansionGCP(ctx context.Context, id, cidr string) error {
	if cidr == "" {
		return cerrors.New(cerrors.InvalidArgument, "ipCidrRange required")
	}

	s, ok := m.subnets.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "subnetwork %q not found", id)
	}

	if err := checkWider(s.CIDRBlock, cidr); err != nil {
		return err
	}

	if _, ok := parseCIDR(cidr); !ok {
		return invalidField("ipCidrRange", cidr, "Invalid CIDR range.")
	}

	next := *s
	next.CIDRBlock = cidr

	return m.checkSubnetRanges(ctx, &next, secondaryRanges(s))
}

func checkWider(current, wider string) error {
	_, cur, err := net.ParseCIDR(current)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "current range %q is not a valid CIDR", current)
	}

	_, next, err := net.ParseCIDR(wider)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "range %q is not a valid CIDR", wider)
	}

	curOnes, _ := cur.Mask.Size()
	if ones, _ := next.Mask.Size(); ones >= curOnes || !next.Contains(cur.IP) {
		return cerrors.Newf(cerrors.InvalidArgument, "range %q must be a superset of the current range %q", wider, current)
	}

	return nil
}

func secondaryRanges(s *subnetData) []driver.GCPSecondaryRange {
	var out []driver.GCPSecondaryRange

	_ = json.Unmarshal([]byte(s.Tags[driver.GCPSubnetSecondaryTag]), &out)

	return out
}

// parseCIDR parses a range that starts at its network address, as compute
// wants for every range field.
func parseCIDR(s string) (*net.IPNet, bool) {
	ip, n, err := net.ParseCIDR(s)
	if err != nil || !ip.Equal(n.IP) {
		return nil, false
	}

	return n, true
}

func overlap(a, b *net.IPNet) bool { return a.Contains(b.IP) || b.Contains(a.IP) }

// subnetRange is a range under check.
type subnetRange struct {
	net  *net.IPNet
	cidr string
	kind string
}

// checkSubnetRanges refuses a range of s that is malformed or overlaps another
// one of its network.
func (m *Mock) checkSubnetRanges(ctx context.Context, s *subnetData, secondary []driver.GCPSecondaryRange) error {
	mine, err := rangesOf(s.CIDRBlock, secondary)
	if err != nil {
		return err
	}

	if err := m.checkSiblings(ctx, s, mine); err != nil {
		return err
	}

	return m.checkReservedRanges(ctx, s.VPCID, mine)
}

// checkSiblings refuses a range that overlaps another subnetwork of the network
// of s.
func (m *Mock) checkSiblings(ctx context.Context, s *subnetData, mine []subnetRange) error {
	others, err := m.DescribeSubnets(ctx, nil)
	if err != nil {
		return err
	}

	for i := range others {
		if o, ok := m.subnets.Get(others[i].ID); ok && o.VPCID == s.VPCID && o.ID != s.ID {
			if err := conflictWith(o, mine); err != nil {
				return err
			}
		}
	}

	return nil
}

// checkReservedRanges refuses a range that overlaps a VPC_PEERING range of the
// same network.
func (m *Mock) checkReservedRanges(ctx context.Context, vpcID string, mine []subnetRange) error {
	v, ok := m.vpcs.Get(vpcID)
	if !ok {
		return nil
	}

	reserved, err := m.ListGCPAddresses(ctx, m.project(ctx), driver.GCPScopeGlobal)
	if err != nil {
		return err
	}

	for i := range reserved {
		obj, err := addressObject(reserved[i].Body)
		if err != nil || str(obj, "purpose") != purposeVPCPeering || lastSegment(str(obj, fieldNetwork)) != v.Tags[NetworkNameTag] {
			continue
		}

		prefix, _ := num(obj, fieldPrefixLength)

		n, ok := parseCIDR(str(obj, fieldAddress) + "/" + strconv.Itoa(int(prefix)))
		if !ok {
			continue
		}

		for _, r := range mine {
			if overlap(r.net, n) {
				return cerrors.Newf(cerrors.InvalidArgument,
					"Invalid IPCidrRange: %s conflicts with the allocated IP range '%s'.", r.cidr, reserved[i].Name)
			}
		}
	}

	return nil
}

// primaryRange is what Compute Engine calls the primary range in a message.
const primaryRange = "IPCidrRange"

// rangesOf parses the ranges of one subnetwork, which may not overlap each
// other. The primary one was checked before.
func rangesOf(primary string, secondary []driver.GCPSecondaryRange) ([]subnetRange, error) {
	var out []subnetRange

	if n, ok := parseCIDR(primary); ok {
		out = append(out, subnetRange{n, primary, primaryRange})
	}

	names := map[string]bool{"": true}

	for _, s := range secondary {
		n, ok := parseCIDR(s.IPCIDRRange)
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid secondary IpCidrRange: %s.", s.IPCIDRRange)
		}

		if names[s.RangeName] {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid secondary range name: '%s'.", s.RangeName)
		}

		names[s.RangeName] = true

		out = append(out, subnetRange{n, s.IPCIDRRange, "secondary IpCidrRange"})
	}

	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if overlap(out[i].net, out[j].net) {
				return nil, cerrors.Newf(cerrors.InvalidArgument,
					"Invalid IPCidrRange: %s conflicts with %s of the same subnetwork.", out[j].cidr, out[i].cidr)
			}
		}
	}

	return out, nil
}

// conflictWith reports the first of mine that overlaps a range of other.
func conflictWith(other *subnetData, mine []subnetRange) error {
	secondary := secondaryRanges(other)
	theirs := append(make([]string, 0, len(secondary)+1), other.CIDRBlock)

	for _, r := range secondary {
		theirs = append(theirs, r.IPCIDRRange)
	}

	name := other.Tags[subnetNameTag]
	if name == "" {
		name = other.ID
	}

	for _, r := range mine {
		for _, t := range theirs {
			if n, ok := parseCIDR(t); ok && overlap(r.net, n) {
				return cerrors.Newf(cerrors.InvalidArgument, "Invalid %s: %s conflicts with existing subnetwork '%s' in region '%s'.",
					r.kind, r.cidr, name, other.AvailabilityZone)
			}
		}
	}

	return nil
}

// CheckConnectorRangeGCP implements driver.GCPNetworks.
func (m *Mock) CheckConnectorRangeGCP(ctx context.Context, network, cidr string) error {
	v, err := m.FindNetworkGCP(ctx, lastSegment(network))
	if err != nil {
		return cerrors.Newf(cerrors.NotFound, "network %q was not found", network)
	}

	n, ok := parseCIDR(cidr)
	if !ok {
		return nil
	}

	return m.checkSiblings(ctx, &subnetData{VPCID: v.ID}, []subnetRange{{n, cidr, primaryRange}})
}
