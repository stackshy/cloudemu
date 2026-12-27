package gke

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"regexp"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// masterCIDRBits is the prefix length GKE requires of the control plane's range.
const masterCIDRBits = 28

// maxClusterNameLen is GKE's cluster and node pool name length limit.
const maxClusterNameLen = 40

// nameRE is the pattern GKE enforces on cluster and node pool names: a lowercase
// letter, then lowercase letters, digits or hyphens, ending alphanumeric.
var nameRE = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

var zoneRE = regexp.MustCompile(`^[a-z]+-[a-z]+\d+-[a-z]$`)

// defaultZoneSuffixes are the zones a regional cluster spans by default.
var defaultZoneSuffixes = []string{"a", "b", "c"} //nolint:gochecknoglobals // read-only table.

// validateName checks a cluster or node pool name the way GKE does.
func validateName(field, name string) error {
	if len(name) <= maxClusterNameLen && nameRE.MatchString(name) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field '%s': %q. Must be a match of regex '(?:[a-z](?:[-a-z0-9]{0,38}[a-z0-9])?)' "+
			"(only lowercase alphanumerics and '-' allowed, must start with a letter and end with an alphanumeric, "+
			"at most %d characters).", field, name, maxClusterNameLen)
}

// validateNodeCount rejects a negative requested node count.
func validateNodeCount(field string, n *int64) error {
	if n != nil && *n < 0 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field '%s': %d. Node count must be non-negative.", field, *n)
	}

	return nil
}

// parseMasterCIDR parses a control plane range, which must be an IPv4 /28.
func parseMasterCIDR(cidr string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() != masterCIDRBits {
		return netip.Prefix{}, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid masterIpv4CidrBlock %q: must be an IPv4 CIDR block of size /%d.", cidr, masterCIDRBits)
	}

	return prefix, nil
}

// validateControlPlaneAccess checks the authorized networks a request sends, both
// the top-level block and the one nested in the raw controlPlaneEndpointsConfig.
func validateControlPlaneAccess(top *MasterAuthorizedNetworksConfig, endpoints json.RawMessage) error {
	if err := validateAuthorizedNetworks("master_authorized_networks_config", top); err != nil {
		return err
	}

	return validateAuthorizedNetworks("control_plane_endpoints_config.ip_endpoints_config.authorized_networks_config",
		endpointAuthorizedNetworks(endpoints))
}

// validateAuthorizedNetworks checks that every authorized network is a CIDR block.
func validateAuthorizedNetworks(field string, cfg *MasterAuthorizedNetworksConfig) error {
	if cfg == nil {
		return nil
	}

	for i, b := range cfg.CIDRBlocks {
		if _, err := netip.ParsePrefix(b.CIDRBlock); err != nil {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field '%s.cidr_blocks[%d].cidr_block': %q. Must be specified in CIDR notation.",
				field, i, b.CIDRBlock)
		}
	}

	return nil
}

// validateMasterCIDRPatch checks the control plane range an update's patches set.
func validateMasterCIDRPatch(patches []FieldPatch) error {
	for _, p := range patches {
		if !slices.Equal(p.Path, []string{privateClusterConfigKey, "masterIpv4CidrBlock"}) {
			continue
		}

		var cidr string
		if json.Unmarshal(p.Value, &cidr) != nil || cidr == "" {
			continue
		}

		if _, err := parseMasterCIDR(cidr); err != nil {
			return err
		}
	}

	return nil
}

// IsZone reports whether location names a zone (us-central1-a) rather than a
// region (us-central1).
func IsZone(location string) bool { return zoneRE.MatchString(location) }

// regionOf returns the region a zone or region location belongs to.
func regionOf(location string) string {
	if IsZone(location) {
		return location[:len(location)-2]
	}

	return location
}

// DefaultLocations returns the zones a cluster or pool in location spans when
// the request names none: the zone itself for a zonal cluster, three zones of
// the region for a regional one.
func DefaultLocations(location string) []string {
	if IsZone(location) {
		return []string{location}
	}

	out := make([]string, 0, len(defaultZoneSuffixes))
	for _, s := range defaultZoneSuffixes {
		out = append(out, location+"-"+s)
	}

	return out
}

// validateLocations checks that every requested location is a zone of the
// cluster's region.
func validateLocations(clusterLocation string, locations []string) error {
	region := regionOf(clusterLocation)
	seen := make(map[string]bool, len(locations))

	for _, l := range locations {
		if seen[l] {
			return cerrors.Newf(cerrors.InvalidArgument, "Location %q is listed more than once.", l)
		}

		seen[l] = true

		if !IsZone(l) || regionOf(l) != region {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Location %q is invalid. Locations must be zones in region %q.", l, region)
		}
	}

	return nil
}

// Zones returns the zones the pool runs in: its own locations, or the
// location-derived default when none are stored.
func (np *NodePool) Zones() []string {
	if len(np.Locations) > 0 {
		return append([]string(nil), np.Locations...)
	}

	return DefaultLocations(np.Location)
}

// newClusterID derives GKE's 64-hex cluster id from the cluster's identity.
func newClusterID(key string) string {
	sum := sha256.Sum256([]byte("gke-cluster/" + key))

	return hex.EncodeToString(sum[:])
}

// etagFor derives the cluster etag for a revision; every mutation moves it.
func etagFor(id string, revision int64) string {
	sum := sha256.Sum256([]byte(id + "/" + strconv.FormatInt(revision, 10)))

	return hex.EncodeToString(sum[:8])
}

// bumpEtag advances the cluster revision and its etag.
func bumpEtag(c *Cluster) {
	c.Revision++
	c.Etag = etagFor(c.ID, c.Revision)
}
