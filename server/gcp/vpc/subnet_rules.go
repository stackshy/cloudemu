package vpc

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	subnetGenTag  = "cloudemu:gcpSubnetGen"
	subnetRoleTag = "cloudemu:gcpSubnetRole"

	roleActive = "ACTIVE"
	roleBackup = "BACKUP"

	purposeRegionalManagedProxy = "REGIONAL_MANAGED_PROXY"
	purposeGlobalManagedProxy   = "GLOBAL_MANAGED_PROXY"
	purposeInternalHTTPSLB      = "INTERNAL_HTTPS_LOAD_BALANCER"
	purposePrivateRFC1918       = "PRIVATE_RFC_1918"
	purposePrivateNAT           = "PRIVATE_NAT"
	purposePeerMigration        = "PEER_MIGRATION"

	ipv6OnlyStackType = "IPV6_ONLY"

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

// subnetGeneration returns the mutation counter of a subnetwork: it starts at
// zero and moves up on every change, so the fingerprint changes with it.
func subnetGeneration(tags map[string]string) int {
	n, _ := strconv.Atoi(tags[subnetGenTag])

	return n
}

// nextGeneration is the generation tag value after one more mutation.
func nextGeneration(tags map[string]string) string {
	return strconv.Itoa(subnetGeneration(tags) + 1)
}

// subnetFingerprint is the optimistic-concurrency token of a subnetwork. It
// covers the name, primary range and mutation counter, so any patch, PGA flip
// or range expansion produces a new value.
func subnetFingerprint(info *netdriver.SubnetInfo) string {
	return fingerprintOf(tagOr(info.Tags, subnetNameTag, info.ID), info.CIDRBlock, strconv.Itoa(subnetGeneration(info.Tags)))
}

// isProxyPurpose reports whether a subnetwork purpose carries a role.
func isProxyPurpose(purpose string) bool {
	switch purpose {
	case purposeRegionalManagedProxy, purposeGlobalManagedProxy, purposeInternalHTTPSLB:
		return true
	}

	return false
}

// subnetRole is the role a subnetwork reads back: only proxy-only purposes
// have one, defaulting to ACTIVE.
func subnetRole(tags map[string]string) string {
	if !isProxyPurpose(tags[subnetPurposeTag]) {
		return ""
	}

	return tagOr(tags, subnetRoleTag, roleActive)
}

// checkSubnetBody validates the fields of a subnetwork insert that do not
// depend on other resources: range syntax, purpose, stack type, role
// and flow log settings.
func checkSubnetBody(w http.ResponseWriter, req *subnetworkRequest) bool {
	if req.IPCIDRRange != "" {
		n, ok := parseCIDR(req.IPCIDRRange)
		if !ok {
			writeInvalidField(w, "resource.ipCidrRange", req.IPCIDRRange, "Invalid CIDR range.")
			return false
		}

		if !validSubnetMask(n) {
			writeInvalidField(w, "resource.ipCidrRange", req.IPCIDRRange, subnetMaskDetail)
			return false
		}
	}

	return checkSubnetEnums(w, req) && checkSubnetRole(w, req.Role, req.Purpose) &&
		checkFlowLogs(w, req, nil, req.Purpose)
}

// validSubnetMask reports whether n is an IPv4 range of a size a subnetwork may
// have. It is the whole rule for a primary range.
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

// checkSubnetEnums rejects a purpose or stackType that the compute API does not
// define.
func checkSubnetEnums(w http.ResponseWriter, req *subnetworkRequest) bool {
	switch req.Purpose {
	case "", defaultSubnetPurpose, purposePrivateRFC1918, purposePrivateNAT, purposePSC, purposePeerMigration:
	default:
		if !isProxyPurpose(req.Purpose) {
			writeInvalidField(w, "resource.purpose", req.Purpose,
				"Must be PRIVATE, PRIVATE_RFC_1918, PRIVATE_NAT, PRIVATE_SERVICE_CONNECT, PEER_MIGRATION, "+
					"REGIONAL_MANAGED_PROXY, GLOBAL_MANAGED_PROXY or INTERNAL_HTTPS_LOAD_BALANCER.")

			return false
		}
	}

	switch req.StackType {
	case "", defaultStackType, dualStackType, ipv6OnlyStackType:
	default:
		writeInvalidField(w, "resource.stackType", req.StackType, "Must be IPV4_ONLY, IPV4_IPV6 or IPV6_ONLY.")
		return false
	}

	return true
}

// checkSubnetRole rejects an unknown role, or any role on a subnetwork that is
// not proxy-only. An empty purpose is the default one, PRIVATE.
func checkSubnetRole(w http.ResponseWriter, role, purpose string) bool {
	if role == "" {
		return true
	}

	if role != roleActive && role != roleBackup {
		writeInvalidField(w, "resource.role", role, "Must be ACTIVE or BACKUP.")
		return false
	}

	if !isProxyPurpose(purpose) {
		writeInvalidField(w, "resource.role", role, "Role is only valid for proxy-only subnetworks.")
		return false
	}

	return true
}

// candidate is a range under check together with whether it is primary.
type candidate struct {
	n      *net.IPNet
	cidr   string
	isPrim bool
}

// checkSubnetRanges rejects a primary or secondary range that is malformed or
// overlaps a range of another subnetwork of the same network or of a network it
// is peered with. selfID is the subnetwork being updated (excluded from the
// comparison), or "" on insert. The caller holds peeringMu until the new range
// is stored.
func (h *Handler) checkSubnetRanges(ctx context.Context, vpcID, selfID, primary string, secondary []secondaryRange) error {
	mine, err := ownCandidates(primary, secondary)
	if err != nil {
		return err
	}

	err = h.checkNetworkRanges(ctx, vpcID, selfID, "", mine)
	if err != nil {
		return err
	}

	nets, err := h.net.DescribeVPCs(ctx, []string{vpcID})
	if err != nil || len(nets) == 0 {
		return err
	}

	if err := h.checkPeerSubnets(ctx, &nets[0], mine); err != nil {
		return err
	}

	return h.checkPeeringRanges(ctx, &nets[0], mine)
}

// checkNetworkRanges rejects a range overlapping a subnetwork of the network
// vpcID other than selfID. peer is the path of that network when it is a peered
// one, or "" for the subnetwork's own network.
func (h *Handler) checkNetworkRanges(ctx context.Context, vpcID, selfID, peer string, mine []candidate) error {
	subnets, err := h.net.DescribeSubnets(ctx, nil)
	if err != nil {
		return err
	}

	for i := range subnets {
		s := &subnets[i]
		if s.VPCID != vpcID || s.ID == selfID {
			continue
		}

		if err := conflictWith(s, mine, peer); err != nil {
			return err
		}
	}

	return nil
}

// checkPeerSubnets rejects a range overlapping a subnetwork of an actively
// peered network, or of another network actively peered with that one: both
// subnet routes would meet in the network in between.
func (h *Handler) checkPeerSubnets(ctx context.Context, self *netdriver.VPCInfo, mine []candidate) error {
	for _, peer := range h.activePeers(ctx, self) {
		for _, n := range append([]peerNetwork{peer}, h.activePeers(peer.ctx, peer.info)...) {
			if n.info.ID == self.ID {
				continue
			}

			if err := h.checkNetworkRanges(n.ctx, n.info.ID, "", n.path, mine); err != nil {
				return err
			}
		}
	}

	return nil
}

// checkPeeringRanges rejects a range overlapping a VPC_PEERING range reserved
// on the same network.
func (h *Handler) checkPeeringRanges(ctx context.Context, self *netdriver.VPCInfo, mine []candidate) error {
	network := self.Tags[netNameTag]

	for _, raw := range h.addresses.list(ctx, projectctx.ProjectOr(ctx, ""), gcprest.ScopeGlobal) {
		var a struct {
			Name         string `json:"name"`
			Address      string `json:"address"`
			PrefixLength int    `json:"prefixLength"`
			Purpose      string `json:"purpose"`
			Network      string `json:"network"`
		}

		if json.Unmarshal(raw, &a) != nil || a.Purpose != purposeVPCPeering || lastSegment(a.Network) != network {
			continue
		}

		reserved, ok := parseCIDR(a.Address + "/" + strconv.Itoa(a.PrefixLength))
		if !ok {
			continue
		}

		for _, c := range mine {
			if cidrsOverlap(c.n, reserved) {
				return cerrors.Newf(cerrors.InvalidArgument,
					"Invalid IPCidrRange: %s conflicts with the allocated IP range '%s'.", c.cidr, a.Name)
			}
		}
	}

	return nil
}

// ownCandidates parses a subnetwork's own ranges and rejects a malformed
// or wrongly sized secondary range, a duplicate or empty range name, or ranges overlapping each
// other.
func ownCandidates(primary string, secondary []secondaryRange) ([]candidate, error) {
	var mine []candidate

	if n, ok := parseCIDR(primary); ok {
		mine = append(mine, candidate{n, primary, true})
	}

	names := map[string]bool{}

	for i, s := range secondary {
		n, ok := parseCIDR(s.IPCIDRRange)
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid secondary IpCidrRange: %s.", s.IPCIDRRange)
		}

		if !validSecondaryMask(n) {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field 'resource.secondaryIpRanges[%d].ipCidrRange': '%s'. %s", i, s.IPCIDRRange, secondaryMaskDetail)
		}

		if s.RangeName == "" || names[s.RangeName] {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid secondary range name: '%s'.", s.RangeName)
		}

		names[s.RangeName] = true

		mine = append(mine, candidate{n, s.IPCIDRRange, false})
	}

	for i := range mine {
		for j := i + 1; j < len(mine); j++ {
			if cidrsOverlap(mine[i].n, mine[j].n) {
				return nil, cerrors.Newf(cerrors.InvalidArgument,
					"Invalid IPCidrRange: %s conflicts with %s of the same subnetwork.", mine[j].cidr, mine[i].cidr)
			}
		}
	}

	return mine, nil
}

// conflictWith reports the first candidate range overlapping a range of the
// existing subnetwork s. peer is the path of the network s is in when that is a
// peered network, or "".
func conflictWith(s *netdriver.SubnetInfo, cands []candidate, peer string) error {
	name := tagOr(s.Tags, subnetNameTag, s.ID)

	existing := []string{s.CIDRBlock}

	var sec []secondaryRange

	if raw := s.Tags[subnetSecondaryTag]; raw != "" && json.Unmarshal([]byte(raw), &sec) == nil {
		for _, r := range sec {
			existing = append(existing, r.IPCIDRRange)
		}
	}

	for _, c := range cands {
		for _, e := range existing {
			if n, ok := parseCIDR(e); ok && cidrsOverlap(c.n, n) {
				kind := "IPCidrRange"
				if !c.isPrim {
					kind = "secondary IpCidrRange"
				}

				where := ""
				if peer != "" {
					where = " of peered network '" + peer + "'"
				}

				return cerrors.Newf(cerrors.InvalidArgument,
					"Invalid %s: %s conflicts with existing subnetwork '%s' in region '%s'%s.",
					kind, c.cidr, name, s.AvailabilityZone, where)
			}
		}
	}

	return nil
}

// usableSubnetwork is one entry of subnetworks.listUsable.
type usableSubnetwork struct {
	Subnetwork        string           `json:"subnetwork"`
	Network           string           `json:"network"`
	IPCIDRRange       string           `json:"ipCidrRange"`
	SecondaryIPRanges []secondaryRange `json:"secondaryIpRanges,omitempty"`
	StackType         string           `json:"stackType,omitempty"`
	Purpose           string           `json:"purpose,omitempty"`
	Role              string           `json:"role,omitempty"`
}

type usableSubnetworksList struct {
	Kind          string             `json:"kind"`
	ID            string             `json:"id"`
	Items         []usableSubnetwork `json:"items"`
	SelfLink      string             `json:"selfLink"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
}

// listUsableSubnetworks serves aggregated/subnetworks/listUsable: every
// subnetwork of the project the caller may use, as a flat list.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listUsableSubnetworks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	infos, err := h.net.DescribeSubnets(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	items := make([]usableSubnetwork, 0, len(infos))

	for i := range infos {
		s := &infos[i]
		scope := rp
		scope.ScopeName = s.AvailabilityZone
		resp := toSubnetworkResponse(s, scope, host)

		items = append(items, usableSubnetwork{
			Subnetwork:        resp.SelfLink,
			Network:           resp.Network,
			IPCIDRRange:       resp.IPCIDRRange,
			SecondaryIPRanges: resp.SecondaryIPRanges,
			StackType:         resp.StackType,
			Purpose:           resp.Purpose,
			Role:              resp.Role,
		})
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(u usableSubnetwork) string {
		// Page by region and name: a name alone is unique only within a region.
		_, key, _ := strings.Cut(u.Subnetwork, "/"+gcprest.ScopeRegions+"/")

		return key
	})
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, usableSubnetworksList{
		Kind:          "compute#usableSubnetworksAggregatedList",
		ID:            "projects/" + rp.Project + "/aggregated/subnetworks/listUsable",
		Items:         page,
		SelfLink:      host + "/compute/v1/projects/" + rp.Project + "/aggregated/subnetworks/listUsable",
		NextPageToken: next,
	})
}
