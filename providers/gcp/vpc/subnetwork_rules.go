package vpc

import (
	"context"
	"net"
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

// CheckGCPSubnetworkInsert checks the fields of a new subnetwork that do not
// depend on other resources: name, range syntax, purpose, stack type, role and
// flow log settings. It returns the flow log settings to store.
func (*Mock) CheckGCPSubnetworkInsert(_ context.Context, spec *driver.GCPSubnetworkSpec) (string, error) {
	if err := checkName(spec.Name); err != nil {
		return "", err
	}

	if spec.IPCIDRRange != "" {
		n, ok := networkCIDR(spec.IPCIDRRange)
		if !ok {
			return "", invalidField("resource.ipCidrRange", spec.IPCIDRRange, "Invalid CIDR range.")
		}

		if !validSubnetMask(n) {
			return "", invalidField("resource.ipCidrRange", spec.IPCIDRRange, subnetMaskDetail)
		}
	}

	return checkSubnetSettings(spec, "", spec.Purpose)
}

// CheckGCPSubnetworkPatch checks a patch of the subnetwork cur: the fingerprint
// must be current, the purpose and stack type known, the role valid for the
// purpose and the flow log settings valid. It returns the flow log settings to
// store.
func (*Mock) CheckGCPSubnetworkPatch(_ context.Context, cur *driver.GCPSubnetworkState, spec *driver.GCPSubnetworkSpec,
) (string, error) {
	if spec.Fingerprint == "" {
		return "", cerrors.New(cerrors.FailedPrecondition,
			"Invalid value for field 'resource.fingerprint': ''. Fingerprint is required.")
	}

	if !driver.GCPSameFingerprint(spec.Fingerprint, cur.Fingerprint) {
		return "", cerrors.New(cerrors.FailedPrecondition, "Precondition Failed")
	}

	return checkSubnetSettings(spec, cur.LogConfig, cur.Purpose)
}

// checkSubnetSettings validates the settings shared by insert and patch, and
// returns the flow log settings to store. stored holds the flow log settings the
// subnetwork has, and purpose is its purpose.
func checkSubnetSettings(spec *driver.GCPSubnetworkSpec, stored, purpose string) (string, error) {
	if err := checkSubnetEnums(spec); err != nil {
		return "", err
	}

	if err := checkSubnetRole(spec.Role, purpose); err != nil {
		return "", err
	}

	return mergeFlowLogs(spec, stored, purpose)
}

// checkSubnetEnums rejects a purpose or stackType that the compute API does not
// define.
func checkSubnetEnums(spec *driver.GCPSubnetworkSpec) error {
	switch spec.Purpose {
	case "", purposePrivate, purposePrivateRFC1918, purposePrivateNAT, purposePSC, purposePeerMigration:
	default:
		if !isProxyPurpose(spec.Purpose) {
			return invalidField("resource.purpose", spec.Purpose,
				"Must be PRIVATE, PRIVATE_RFC_1918, PRIVATE_NAT, PRIVATE_SERVICE_CONNECT, PEER_MIGRATION, "+
					"REGIONAL_MANAGED_PROXY, GLOBAL_MANAGED_PROXY or INTERNAL_HTTPS_LOAD_BALANCER.")
		}
	}

	switch spec.StackType {
	case "", stackIPv4Only, stackDual, stackIPv6Only:
	default:
		return invalidField("resource.stackType", spec.StackType, "Must be IPV4_ONLY, IPV4_IPV6 or IPV6_ONLY.")
	}

	return nil
}

// checkSubnetRole rejects an unknown role, or any role on a subnetwork that is
// not proxy-only. An empty purpose is the default one, PRIVATE.
func checkSubnetRole(role, purpose string) error {
	switch role {
	case "":
		return nil
	case "ACTIVE", "BACKUP":
	default:
		return invalidField("resource.role", role, "Must be ACTIVE or BACKUP.")
	}

	if !isProxyPurpose(purpose) {
		return invalidField("resource.role", role, "Role is only valid for proxy-only subnetworks.")
	}

	return nil
}

// isProxyPurpose reports whether a subnetwork purpose carries a role.
func isProxyPurpose(purpose string) bool {
	switch purpose {
	case purposeRegionalManagedProxy, purposeGlobalManagedProxy, purposeInternalHTTPSLB:
		return true
	}

	return false
}

// networkCIDR parses an IPv4 or IPv6 range and requires the address to be the
// network address of its prefix, as compute does for every range field.
func networkCIDR(s string) (*net.IPNet, bool) {
	ip, n, err := net.ParseCIDR(s)
	if err != nil || !ip.Equal(n.IP) {
		return nil, false
	}

	return n, true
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

// CheckGCPSubnetworkRanges checks a subnetwork's own ranges: it rejects a
// malformed or wrongly sized secondary range, a duplicate or empty range name,
// and ranges overlapping each other.
func (*Mock) CheckGCPSubnetworkRanges(_ context.Context, primary string, secondary []driver.GCPSecondaryRange) error {
	type ownRange struct {
		n    *net.IPNet
		cidr string
	}

	var mine []ownRange

	if n, ok := networkCIDR(primary); ok {
		mine = append(mine, ownRange{n, primary})
	}

	names := map[string]bool{}

	for i, s := range secondary {
		n, err := secondaryCIDR(i, s, names)
		if err != nil {
			return err
		}

		names[s.RangeName] = true

		mine = append(mine, ownRange{n, s.IPCIDRRange})
	}

	for i := range mine {
		for j := i + 1; j < len(mine); j++ {
			if mine[i].n.Contains(mine[j].n.IP) || mine[j].n.Contains(mine[i].n.IP) {
				return cerrors.Newf(cerrors.InvalidArgument,
					"Invalid IPCidrRange: %s conflicts with %s of the same subnetwork.", mine[j].cidr, mine[i].cidr)
			}
		}
	}

	return nil
}

// secondaryCIDR parses the secondary range at index i and rejects one that is
// malformed or wrongly sized, or whose name is empty or in taken.
func secondaryCIDR(i int, s driver.GCPSecondaryRange, taken map[string]bool) (*net.IPNet, error) {
	n, ok := networkCIDR(s.IPCIDRRange)
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid secondary IpCidrRange: %s.", s.IPCIDRRange)
	}

	if !validSecondaryMask(n) {
		return nil, invalidField("resource.secondaryIpRanges["+strconv.Itoa(i)+"].ipCidrRange", s.IPCIDRRange, secondaryMaskDetail)
	}

	if s.RangeName == "" || taken[s.RangeName] {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid secondary range name: '%s'.", s.RangeName)
	}

	return n, nil
}

// CheckGCPSubnetworkExpansion checks the new primary range of an expansion: it
// must strictly contain the current one (expandIpCidrRange only grows a range)
// and be a network-aligned range of a valid size.
func (*Mock) CheckGCPSubnetworkExpansion(_ context.Context, current, expanded string) error {
	if err := validateSuperset(current, expanded); err != nil {
		return err
	}

	n, ok := networkCIDR(expanded)
	if !ok {
		return invalidField("ipCidrRange", expanded, "Invalid CIDR range.")
	}

	if !validSubnetMask(n) {
		return invalidField("ipCidrRange", expanded, subnetMaskDetail)
	}

	return nil
}

// validateSuperset reports whether expanded strictly contains current: the
// same-base, broader-prefix relationship GCP requires of expandIpCidrRange.
func validateSuperset(current, expanded string) error {
	_, curNet, err := net.ParseCIDR(current)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "current range %q is not a valid CIDR", current)
	}

	_, newNet, err := net.ParseCIDR(expanded)
	if err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "range %q is not a valid CIDR", expanded)
	}

	curOnes, _ := curNet.Mask.Size()
	newOnes, _ := newNet.Mask.Size()

	if newOnes >= curOnes || !newNet.Contains(curNet.IP) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"range %q must be a superset of the current range %q", expanded, current)
	}

	return nil
}
