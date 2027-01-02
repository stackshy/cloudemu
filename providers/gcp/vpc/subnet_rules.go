package vpc

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	purposePrivate              = "PRIVATE"
	purposePrivateRFC1918       = "PRIVATE_RFC_1918"
	purposePrivateNAT           = "PRIVATE_NAT"
	purposePSC                  = "PRIVATE_SERVICE_CONNECT"
	purposePeerMigration        = "PEER_MIGRATION"
	purposeRegionalManagedProxy = "REGIONAL_MANAGED_PROXY"
	purposeGlobalManagedProxy   = "GLOBAL_MANAGED_PROXY"
	purposeInternalHTTPSLB      = "INTERNAL_HTTPS_LOAD_BALANCER"

	stackIPv4Only = "IPV4_ONLY"
	stackDual     = "IPV4_IPV6"
	stackIPv6Only = "IPV6_ONLY"

	ipv4Bits = 32
	ipv6Bits = 128

	// The shortest and longest mask of a subnetwork's IPv4 range
	// (cloud.google.com/vpc/docs/subnets#ipv4-ranges).
	minSubnetPrefixLen = 4
	maxSubnetPrefixLen = 29
	subnetMaskDetail   = "Must be an IPv4 range with a mask from /4 to /29."

	// The only mask of an IPv6 secondary range (subnetworks reference,
	// secondaryIpRanges[].ipCidrRange). A primary range is IPv4 only.
	ipv6SecondaryPrefixLen = 64
	secondaryMaskDetail    = "Must be an IPv4 range with a mask from /4 to /29 or an IPv6 range with a /64 mask."
)

// Compile-time check that Mock patches GCP subnetworks.
var _ driver.GCPSubnetPatcher = (*Mock)(nil)

// PatchGCPSubnet checks and applies a change to a subnetwork and moves its
// generation up by one, all in one step, so a change checked against one
// generation can never land on another.
//
//cloudemu:operation compute
func (m *Mock) PatchGCPSubnet(ctx context.Context, id string, p driver.GCPSubnetPatch) error {
	m.peeringMu.Lock()
	defer m.peeringMu.Unlock()

	cur, ok := m.subnets.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "subnetwork %q not found", id)
	}

	if err := checkGeneration(cur, &p); err != nil {
		return err
	}

	set, remove, logs, err := m.checkSubnetPatch(ctx, cur, &p)
	if err != nil {
		return err
	}

	if !m.subnets.Update(id, func(s *subnetData) *subnetData {
		gen, _ := strconv.Atoi(s.Tags[driver.GCPSubnetGenerationTag])
		tags := removeTagMapKeys(mergeTagMap(s.Tags, set), remove)
		tags[driver.GCPSubnetGenerationTag] = strconv.Itoa(gen + 1)

		next := *s
		next.Tags = tags

		if logs != nil {
			next.FlowLogs = rawOrNil(*logs)
		}

		if p.CIDRBlock != "" {
			next.CIDRBlock = p.CIDRBlock
		}

		return &next
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnetwork %q not found", id)
	}

	return nil
}

// checkGeneration refuses a change made against another state of s.
func checkGeneration(s *subnetData, p *driver.GCPSubnetPatch) error {
	if p.IfGeneration == nil {
		if p.Request != nil && p.Request.RequireGeneration {
			return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCPReasonConditionNotMet,
				"Invalid value for field 'resource.fingerprint': ''. Fingerprint is required.")
		}

		return nil
	}

	if gen, _ := strconv.Atoi(s.Tags[driver.GCPSubnetGenerationTag]); *p.IfGeneration != gen {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCPReasonConditionNotMet, "Precondition Failed")
	}

	return nil
}

// checkSubnetPatch checks what p changes on cur, and returns the tags to set and
// to remove, and the new flow log settings, nil when they stay. The caller holds
// peeringMu.
func (m *Mock) checkSubnetPatch(ctx context.Context, cur *subnetData, p *driver.GCPSubnetPatch,
) (set map[string]string, remove []string, logs *string, err error) {
	set, remove, logs, err = patchedSubnetSettings(cur, p)
	if err != nil {
		return nil, nil, nil, err
	}

	next := *cur
	next.Tags = removeTagMapKeys(mergeTagMap(cur.Tags, set), remove)

	if p.CIDRBlock != "" && p.CIDRBlock != cur.CIDRBlock {
		if err := checkExpansion(cur.CIDRBlock, p.CIDRBlock); err != nil {
			return nil, nil, nil, err
		}

		next.CIDRBlock = p.CIDRBlock
	}

	if next.CIDRBlock == cur.CIDRBlock && next.Tags[driver.GCPSubnetSecondaryTag] == cur.Tags[driver.GCPSubnetSecondaryTag] {
		return set, remove, logs, nil
	}

	return set, remove, logs, m.checkSubnetRanges(ctx, &next, secondaryRanges(&next))
}

// patchedSubnetSettings checks the settings of p and returns the tags it sets and
// removes, and the merged flow log settings, nil when p has none.
func patchedSubnetSettings(cur *subnetData, p *driver.GCPSubnetPatch,
) (set map[string]string, remove []string, logs *string, err error) {
	set, remove = copyTags(p.SetTags), slices.Clone(p.RemoveTags)
	if set == nil {
		set = map[string]string{}
	}

	var req driver.GCPSubnetPatchRequest
	if p.Request != nil {
		req = *p.Request
	}

	purpose := cur.Tags[driver.GCPSubnetPurposeTag]

	for _, check := range []error{
		checkPurpose(req.Purpose), checkStackType(req.StackType), checkSubnetRole(set[driver.GCPSubnetRoleTag], purpose),
	} {
		if check != nil {
			return nil, nil, nil, check
		}
	}

	if req.EnableFlowLogs == nil && len(req.LogConfig) == 0 {
		return set, remove, nil, nil
	}

	merged, err := mergeFlowLogs(req.EnableFlowLogs, req.LogConfig, string(cur.FlowLogs), purpose)
	if err != nil {
		return nil, nil, nil, err
	}

	return set, remove, &merged, nil
}

// rawOrNil is the JSON s, or nil when s is empty.
func rawOrNil(s string) json.RawMessage {
	if s == "" {
		return nil
	}

	return json.RawMessage(s)
}

// checkExpansion checks the new primary range of an expansion: it strictly
// contains the current one and is a range a subnetwork may have.
func checkExpansion(current, expanded string) error {
	if err := checkWider(current, expanded); err != nil {
		return err
	}

	return checkPrimaryRange("ipCidrRange", expanded)
}

// checkPrimaryRange requires an IPv4 range of a subnetwork's size that starts at
// its network address.
func checkPrimaryRange(field, cidr string) error {
	n, ok := parseCIDR(cidr)
	if !ok {
		return invalidField(field, cidr, "Invalid CIDR range.")
	}

	if !validSubnetMask(n) {
		return invalidField(field, cidr, subnetMaskDetail)
	}

	return nil
}

// validSubnetMask reports whether n is an IPv4 range of a size a subnetwork may
// have.
func validSubnetMask(n *net.IPNet) bool {
	ones, bits := n.Mask.Size()

	return bits == ipv4Bits && ones >= minSubnetPrefixLen && ones <= maxSubnetPrefixLen
}

// validSecondaryMask reports whether n may be a secondary range: an IPv4 range
// of a subnetwork's size, or an IPv6 /64.
func validSecondaryMask(n *net.IPNet) bool {
	ones, bits := n.Mask.Size()

	return validSubnetMask(n) || (bits == ipv6Bits && ones == ipv6SecondaryPrefixLen)
}

// checkSubnetSettings checks the primary range, purpose, stack type and role of
// a new subnetwork.
func checkSubnetSettings(cidr, purpose, stack, role string) error {
	if cidr != "" {
		if err := checkPrimaryRange("resource.ipCidrRange", cidr); err != nil {
			return err
		}
	}

	if err := checkPurpose(purpose); err != nil {
		return err
	}

	if err := checkStackType(stack); err != nil {
		return err
	}

	return checkSubnetRole(role, purpose)
}

func checkPurpose(purpose string) error {
	switch purpose {
	case "", purposePrivate, purposePrivateRFC1918, purposePrivateNAT, purposePSC, purposePeerMigration:
		return nil
	}

	if driver.GCPProxyOnlyPurpose(purpose) {
		return nil
	}

	return invalidField("resource.purpose", purpose,
		"Must be PRIVATE, PRIVATE_RFC_1918, PRIVATE_NAT, PRIVATE_SERVICE_CONNECT, PEER_MIGRATION, "+
			"REGIONAL_MANAGED_PROXY, GLOBAL_MANAGED_PROXY or INTERNAL_HTTPS_LOAD_BALANCER.")
}

func checkStackType(stack string) error {
	switch stack {
	case "", stackIPv4Only, stackDual, stackIPv6Only:
		return nil
	}

	return invalidField("resource.stackType", stack, "Must be IPV4_ONLY, IPV4_IPV6 or IPV6_ONLY.")
}

// checkNewSubnet runs the checks CreateSubnet makes on a subnetwork about to be
// stored. The caller holds peeringMu.
func (m *Mock) checkNewSubnet(ctx context.Context, s *subnetData) error {
	if name, ok := s.Tags[subnetNameTag]; ok {
		if err := checkNewName(name); err != nil {
			return err
		}
	}

	purpose := s.Tags[driver.GCPSubnetPurposeTag]

	if err := checkSubnetSettings(s.CIDRBlock, purpose, s.Tags[driver.GCPSubnetStackTag],
		s.Tags[driver.GCPSubnetRoleTag]); err != nil {
		return err
	}

	if len(s.FlowLogs) > 0 {
		logs, err := mergeFlowLogs(nil, s.FlowLogs, "", purpose)
		if err != nil {
			return err
		}

		s.FlowLogs = rawOrNil(logs)
	}

	return m.checkSubnetRanges(ctx, s, secondaryRanges(s))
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

	if err := checkSubnetSettings(s.IPCIDRRange, s.Purpose, s.StackType, s.Role); err != nil {
		return nil, err
	}

	if _, err := m.FindSubnetworkGCP(ctx, s.Name, s.Region); err == nil {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "subnetwork %s already exists", s.Name)
	}

	logs, err := mergeFlowLogs(s.EnableFlowLogs, s.LogConfig, "", s.Purpose)
	if err != nil {
		return nil, err
	}

	tags, err := subnetTags(s)
	if err != nil {
		return nil, err
	}

	cfg := driver.SubnetConfig{
		CIDRBlock: s.IPCIDRRange, AvailabilityZone: s.Region, Tags: tags, GCPLogConfig: rawOrNil(logs),
	}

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

	if s.StackType != "" {
		tags[driver.GCPSubnetStackTag] = s.StackType
	}

	if s.Role != "" {
		tags[driver.GCPSubnetRoleTag] = s.Role
	}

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
	case !driver.GCPProxyOnlyPurpose(purpose): // an empty purpose is PRIVATE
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

	if err := checkExpansion(s.CIDRBlock, cidr); err != nil {
		return err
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

	if err := m.checkPeerSubnets(s.VPCID, mine); err != nil {
		return err
	}

	return m.checkReservedRanges(ctx, s.VPCID, mine)
}

// checkPeerSubnets refuses a range that overlaps a subnetwork of an actively
// peered network, or of another network actively peered with that one: both
// subnet routes would meet in the network in between.
func (m *Mock) checkPeerSubnets(vpcID string, mine []subnetRange) error {
	self, ok := m.vpcs.Get(vpcID)
	if !ok {
		return nil
	}

	for _, peer := range m.activePeers(self) {
		for _, n := range append([]peerNetwork{peer}, m.activePeers(peer.data)...) {
			if n.data.ID == self.ID {
				continue
			}

			for _, other := range m.subnets.SortedValues() {
				if other.VPCID != n.data.ID {
					continue
				}

				if err := conflictWith(other, mine, n.path); err != nil {
					return err
				}
			}
		}
	}

	return nil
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
			if err := conflictWith(o, mine, ""); err != nil {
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

	for i, s := range secondary {
		n, ok := parseCIDR(s.IPCIDRRange)
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid secondary IpCidrRange: %s.", s.IPCIDRRange)
		}

		if !validSecondaryMask(n) {
			return nil, invalidField("resource.secondaryIpRanges["+strconv.Itoa(i)+"].ipCidrRange", s.IPCIDRRange, secondaryMaskDetail)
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

// conflictWith reports the first of mine that overlaps a range of other. peer is
// the path of the network of other when that is a peered one, or "".
func conflictWith(other *subnetData, mine []subnetRange, peer string) error {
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
				where := ""
				if peer != "" {
					where = " of peered network '" + peer + "'"
				}

				return cerrors.Newf(cerrors.InvalidArgument, "Invalid %s: %s conflicts with existing subnetwork '%s' in region '%s'%s.",
					r.kind, r.cidr, name, other.AvailabilityZone, where)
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
