package driver

import (
	"regexp"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// resourceNamePattern is the RFC 1035 label rule Compute Engine applies to
// instance, disk and image names.
const resourceNamePattern = `[a-z]([-a-z0-9]{0,61}[a-z0-9])?`

// maxHostnameLen is the longest fully qualified hostname an instance accepts.
const maxHostnameLen = 253

// GCPMaxLabels is the most labels a Compute Engine resource can carry.
const GCPMaxLabels = 64

var (
	resourceNameRe = regexp.MustCompile(`^` + resourceNamePattern + `$`)

	// machineTypeRe covers the predefined shapes ({series}-{class}-{size}) of
	// the published machine families (TPU VMs included), the shared-core and
	// bare metal types and custom shapes.
	machineTypeRe = regexp.MustCompile(`^(` +
		`f1-micro|g1-small|e2-(micro|small|medium)|x4-[0-9]+-[0-9]+t-metal|` +
		`(e2|n1|n2|n2d|n4|n4a|n4d|c2|c2d|c3|c3d|c4|c4a|c4d|c4n|t2a|t2d|h3|h4d|z3|` +
		`m1|m2|m3|m4|x4|a2|a3|a4|a4x|g2|g4|ct3|ct3p|ct4p|ct5e|ct5l|ct5lp|ct5p|ct6e)-` +
		`(standard|highmem|highcpu|megamem|ultramem|hypermem|highgpu|megagpu|ultragpu|edgegpu|maxgpu|hightpu)` +
		`(-[0-9]+[a-z]*)+(-(lssd|metal|standardlssd|highlssd|nolssd))*|` +
		`((e2|n1|n2|n2d|n4|n4a|n4d|g2)-)?custom(-(micro|small|medium))?(-[0-9]+)+(-ext)?` +
		`)$`)
)

// ValidateGCPResourceName checks a new resource's name against RFC 1035.
func ValidateGCPResourceName(name string) error {
	if resourceNameRe.MatchString(name) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.name': '%s'. Must be a match of regex '(?:%s)'", name, resourceNamePattern)
}

// ValidateGCPLabelCount rejects a resource with more than GCPMaxLabels labels.
func ValidateGCPLabelCount(n int) error {
	if n <= GCPMaxLabels {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.labels': %d labels. A resource can have at most %d labels", n, GCPMaxLabels)
}

// ValidateGCPHostname checks a custom instance hostname: an RFC 1035 fully
// qualified domain name.
func ValidateGCPHostname(hostname string) error {
	if hostname == "" {
		return nil
	}

	labels := strings.Split(hostname, ".")
	valid := len(labels) > 1 && len(hostname) <= maxHostnameLen

	for _, l := range labels {
		valid = valid && resourceNameRe.MatchString(l)
	}

	if !valid {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.hostname': '%s'. Hostname must be a fully qualified domain name.", hostname)
	}

	return nil
}

// KnownGCPMachineType reports whether name has the shape of a Compute Engine
// machine type.
func KnownGCPMachineType(name string) bool {
	return machineTypeRe.MatchString(name)
}

// GCPCPUPlatformAutomatic clears a minimum CPU platform.
const GCPCPUPlatformAutomatic = "Automatic"

func cpuPlatforms() []string {
	return []string{
		"AMD Genoa", "AMD Milan", "AMD Rome", "AMD Turin", "Intel Broadwell", "Intel Cascade Lake",
		"Intel Emerald Rapids", "Intel Granite Rapids", "Intel Haswell", "Intel Ice Lake", "Intel Ivy Bridge",
		"Intel Sandy Bridge", "Intel Sapphire Rapids", "Intel Skylake",
	}
}

// ValidateGCPMinCPUPlatform rejects a minimum CPU platform Compute Engine does not
// offer. Empty and "Automatic" mean no minimum.
func ValidateGCPMinCPUPlatform(platform string) error {
	if platform == "" || platform == GCPCPUPlatformAutomatic {
		return nil
	}

	all := cpuPlatforms()
	if i := sort.SearchStrings(all, platform); i < len(all) && all[i] == platform {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.minCpuPlatform': '%s'. Unknown CPU platform.", platform)
}

// GCPDiskType is one entry of the read-only zonal disk type catalog.
type GCPDiskType struct {
	Name          string
	Description   string
	ValidSize     string
	DefaultSizeGb int
}

const (
	standardDiskRange = "10GB-65536GB"
	diskTypeStandard  = "pd-standard"
	diskTypeBalanced  = "pd-balanced"
	diskTypeSSD       = "pd-ssd"
)

// GCPRegionalDiskTypes is the disk type catalog of a region.
func GCPRegionalDiskTypes() []GCPDiskType {
	return []GCPDiskType{
		{diskTypeBalanced, "Balanced Regional Persistent Disk", standardDiskRange, 100},
		{diskTypeSSD, "SSD Regional Persistent Disk", standardDiskRange, 100},
		{diskTypeStandard, "Standard Regional Persistent Disk", "200GB-65536GB", 500},
	}
}

// GCPZonalDiskTypes is the disk type catalog of a zone.
func GCPZonalDiskTypes() []GCPDiskType {
	return []GCPDiskType{
		{"hyperdisk-balanced", "Hyperdisk Balanced Persistent Disk", "4GB-65536GB", 100},
		{"hyperdisk-extreme", "Hyperdisk Extreme Persistent Disk", "64GB-65536GB", 1000},
		{"hyperdisk-throughput", "Hyperdisk Throughput Persistent Disk", "2048GB-32768GB", 2048},
		{"local-ssd", "Local SSD", "375GB-375GB", 375},
		{diskTypeBalanced, "Balanced Persistent Disk", standardDiskRange, 100},
		{"pd-extreme", "Extreme Persistent Disk", "500GB-65536GB", 1000},
		{diskTypeSSD, "SSD Persistent Disk", standardDiskRange, 100},
		{diskTypeStandard, "Standard Persistent Disk", standardDiskRange, 500},
	}
}

// FindGCPDiskType looks up a zonal disk type; an empty name is pd-standard.
func FindGCPDiskType(name string) (GCPDiskType, bool) {
	if name == "" {
		name = diskTypeStandard
	}

	for _, t := range GCPZonalDiskTypes() {
		if t.Name == name {
			return t, true
		}
	}

	return GCPDiskType{}, false
}
