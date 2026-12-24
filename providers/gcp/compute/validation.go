package compute

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// resourceNamePattern is the RFC 1035 label rule Compute Engine applies to
// instance, disk and image names.
const resourceNamePattern = `[a-z]([-a-z0-9]{0,61}[a-z0-9])?`

// maxHostnameLen is the longest fully qualified hostname an instance accepts.
const maxHostnameLen = 253

// MaxLabels is the most labels a Compute Engine resource can carry.
const MaxLabels = 64

var (
	resourceNameRe = regexp.MustCompile(`^` + resourceNamePattern + `$`)

	// Label keys and values allow international letters that have no upper case.
	labelKeyRe   = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValueRe = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)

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

// ValidateResourceName checks a new resource's name against RFC 1035.
func ValidateResourceName(name string) error {
	if resourceNameRe.MatchString(name) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.name': '%s'. Must be a match of regex '(?:%s)'", name, resourceNamePattern)
}

// ValidateLabels checks the number and the format of a resource's labels. field
// is the request field they came from, as the error names it.
func ValidateLabels(field string, labels map[string]string) error {
	if len(labels) > MaxLabels {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field '%s': %d labels. A resource can have at most %d labels", field, len(labels), MaxLabels)
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if !labelKeyRe.MatchString(k) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field '%s': '%s'. Label keys must start with a lowercase letter, contain only lowercase letters, "+
					"numeric characters, underscores and dashes, and be 1 to 63 characters long. International characters are allowed.",
				field, k)
		}

		if v := labels[k]; !labelValueRe.MatchString(v) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for field '%s': '%s'. The value of label '%s' can contain only lowercase letters, numeric characters, "+
					"underscores and dashes, and be at most 63 characters long. International characters are allowed.",
				field, v, k)
		}
	}

	return nil
}

// ValidateHostname checks a custom instance hostname: an RFC 1035 fully
// qualified domain name.
func ValidateHostname(hostname string) error {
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

// KnownMachineType reports whether name has the shape of a Compute Engine
// machine type.
func KnownMachineType(name string) bool {
	return machineTypeRe.MatchString(name)
}

// CPUPlatformAutomatic clears a minimum CPU platform.
const CPUPlatformAutomatic = "Automatic"

func cpuPlatforms() []string {
	return []string{
		"AMD Genoa", "AMD Milan", "AMD Rome", "AMD Turin", "Intel Broadwell", "Intel Cascade Lake",
		"Intel Emerald Rapids", "Intel Granite Rapids", "Intel Haswell", "Intel Ice Lake", "Intel Ivy Bridge",
		"Intel Sandy Bridge", "Intel Sapphire Rapids", "Intel Skylake",
	}
}

// ValidateMinCPUPlatform rejects a minimum CPU platform Compute Engine does not
// offer. Empty and "Automatic" mean no minimum.
func ValidateMinCPUPlatform(platform string) error {
	if platform == "" || platform == CPUPlatformAutomatic {
		return nil
	}

	all := cpuPlatforms()
	if i := sort.SearchStrings(all, platform); i < len(all) && all[i] == platform {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.minCpuPlatform': '%s'. Unknown CPU platform.", platform)
}

// DiskType is one entry of the read-only zonal disk type catalog.
type DiskType struct {
	Name          string
	Description   string
	MinSizeGb     int
	MaxSizeGb     int
	DefaultSizeGb int
}

// ValidSize is the size range as diskTypes reports it, e.g. "10GB-65536GB".
func (t DiskType) ValidSize() string {
	return fmt.Sprintf("%dGB-%dGB", t.MinSizeGb, t.MaxSizeGb)
}

const (
	minStandardDiskGb = 10
	maxDiskGb         = 65536
	diskTypeStandard  = "pd-standard"
)

// DiskTypeLocalSSD is the disk type of the SSDs physically attached to a VM.
const DiskTypeLocalSSD = "local-ssd"

// ZonalDiskTypes is the disk type catalog of a zone.
func ZonalDiskTypes() []DiskType {
	return []DiskType{
		{"hyperdisk-balanced", "Hyperdisk Balanced Persistent Disk", 4, maxDiskGb, 100},
		{"hyperdisk-extreme", "Hyperdisk Extreme Persistent Disk", 64, maxDiskGb, 1000},
		{"hyperdisk-throughput", "Hyperdisk Throughput Persistent Disk", 2048, 32768, 2048},
		{DiskTypeLocalSSD, "Local SSD", 375, 375, 375},
		{"pd-balanced", "Balanced Persistent Disk", minStandardDiskGb, maxDiskGb, 100},
		{"pd-extreme", "Extreme Persistent Disk", 500, maxDiskGb, 1000},
		{"pd-ssd", "SSD Persistent Disk", minStandardDiskGb, maxDiskGb, 100},
		{diskTypeStandard, "Standard Persistent Disk", minStandardDiskGb, maxDiskGb, 500},
	}
}

// ValidateDiskSize rejects a disk size outside the range of its type. An empty
// diskType is pd-standard; a type missing from the catalog is not checked.
func ValidateDiskSize(field, diskType string, sizeGb int) error {
	t, ok := FindDiskType(diskType)
	if !ok || (sizeGb >= t.MinSizeGb && sizeGb <= t.MaxSizeGb) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field '%s': '%d'. The size of a %s disk must be between %d GB and %d GB.",
		field, sizeGb, t.Name, t.MinSizeGb, t.MaxSizeGb)
}

// FindDiskType looks up a zonal disk type; an empty name is pd-standard.
func FindDiskType(name string) (DiskType, bool) {
	if name == "" {
		name = diskTypeStandard
	}

	for _, t := range ZonalDiskTypes() {
		if t.Name == name {
			return t, true
		}
	}

	return DiskType{}, false
}
