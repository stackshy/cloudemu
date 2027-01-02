package compute

// Compute Engine's rules for new and changed resources. Each operation calls
// them itself, so the Go API gets the answers the REST API gets.

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// The request fields a label set comes from, as errors name them.
const (
	fieldResourceLabels = "resource.labels"
	fieldLabels         = "labels"
)

// internalTagPrefix starts the tags that hold what the portable driver has no
// field for. They are no labels.
const internalTagPrefix = "cloudemu:"

// Label keys and values allow international letters that have no upper case.
var (
	labelKeyRe   = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValueRe = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)
)

// checkTagLabels checks the labels among the tags of the portable API. Internal
// tags and the "Name" tag, which names a resource there, are no labels.
func checkTagLabels(field string, tags map[string]string) error {
	return checkLabels(field, userLabels(tags))
}

// userLabels returns the labels among tags.
func userLabels(tags map[string]string) map[string]string {
	labels := maps.Clone(tags)
	maps.DeleteFunc(labels, func(k, _ string) bool {
		return k == portableNameTag || strings.HasPrefix(k, internalTagPrefix)
	})

	return labels
}

// checkMergedLabels rejects a write of set that would leave a resource with more
// labels than it can have. tags are its tags after the write. A write that sets
// no label passes.
func checkMergedLabels(field string, set, tags map[string]string) error {
	if len(userLabels(set)) == 0 {
		return nil
	}

	return checkLabelCount(field, len(userLabels(tags)))
}

func checkLabelCount(field string, n int) error {
	if n <= driver.GCPMaxLabels {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field '%s': %d labels. A resource can have at most %d labels", field, n, driver.GCPMaxLabels)
}

// checkLabels checks a label map of a request: the number and the format of
// every entry. field is the request field it came from.
func checkLabels(field string, labels map[string]string) error {
	keys := slices.Sorted(maps.Keys(labels))

	if err := checkLabelCount(field, len(keys)); err != nil {
		return err
	}

	for _, k := range keys {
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

// minPersistentDiskGb is the smallest pd-standard, pd-balanced or pd-ssd disk.
// Google's disks.insert takes any size above 0 for them; only a disk made with
// its instance (initializeParams) starts at minInitialDiskGb.
const (
	diskTypeStandard    = "pd-standard"
	diskTypeLocalSSD    = "local-ssd"
	minPersistentDiskGb = 1
	minInitialDiskGb    = 10
)

// diskSizeRange is the sizes a disk of diskType can have. ok is false for a
// type that is not in the catalog. An empty type is pd-standard.
func diskSizeRange(diskType string) (minGb, maxGb int, ok bool) {
	t, ok := driver.FindGCPDiskType(diskType)
	if !ok {
		return 0, 0, false
	}

	if _, err := fmt.Sscanf(t.ValidSize, "%dGB-%dGB", &minGb, &maxGb); err != nil {
		return 0, 0, false
	}

	switch t.Name {
	case diskTypeStandard, "pd-balanced", "pd-ssd":
		minGb = minPersistentDiskGb
	}

	return minGb, maxGb, true
}

// checkDiskSize refuses a disk size its type does not allow. No disk is smaller
// than 1 GB, whatever its type.
func checkDiskSize(field, diskType string, sizeGb int) error {
	minGb, maxGb, ok := diskSizeRange(diskType)
	if !ok {
		minGb, maxGb = minPersistentDiskGb, sizeGb
	}

	if sizeGb >= minGb && sizeGb <= maxGb {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field '%s': '%d'. The size of a %s disk must be between %d GB and %d GB.",
		field, sizeGb, diskType, minGb, maxGb)
}

// checkInitialDiskSize is checkDiskSize for the disk a new instance is made
// with.
func checkInitialDiskSize(diskType, raw string) error {
	const field = "resource.disks.initializeParams.diskSizeGb"

	if raw == "" {
		return nil
	}

	size, err := strconv.Atoi(raw)
	if err != nil {
		return invalidField(field, raw, "Must be a number.")
	}

	minGb, maxGb, ok := diskSizeRange(diskType)
	if !ok {
		return nil
	}

	// Local SSD sizes depend on the machine type and are not checked.
	if diskType == diskTypeLocalSSD {
		return nil
	}

	minGb = max(minGb, minInitialDiskGb)
	if size >= minGb && size <= maxGb {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field '%s': '%d'. The disk size must be between %d GB and %d GB.", field, size, minGb, maxGb)
}

// checkOneAccessConfig refuses a second access config on an interface.
func checkOneAccessConfig(count int, field, value string) error {
	if count <= 1 {
		return nil
	}

	return invalidField(field, value, "At most one access config currently supported per network interface.")
}

const (
	minSerialPort = 1
	maxSerialPort = 4
)

// ListInstancesGCP implements driver.GCPResources. An instance with no
// recorded zone is in every zone.
//
//cloudemu:name DescribeInstances
func (m *Mock) ListInstancesGCP(ctx context.Context, zone string) ([]driver.Instance, error) {
	if err := m.checkZone(ctx, zone); err != nil {
		return nil, err
	}

	instances, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(instances, func(i driver.Instance) bool {
		stored := i.Tags[driver.GCPZoneTag]

		return stored != "" && stored != zone
	}), nil
}

// GetSerialPortOutputGCP implements driver.GCPResources.
//
//cloudemu:name GetConsoleOutput
func (m *Mock) GetSerialPortOutputGCP(ctx context.Context, instanceID, port string) ([]byte, error) {
	if err := checkSerialPort(port); err != nil {
		return nil, err
	}

	return m.GetConsoleOutput(ctx, instanceID)
}

func checkSerialPort(port string) error {
	if port == "" {
		return nil
	}

	n, err := strconv.Atoi(port)
	if err != nil || n < minSerialPort || n > maxSerialPort {
		return invalidField("port", port, "Valid serial port numbers are 1 through 4.")
	}

	return nil
}

// checkScope returns NotFound when location is not the zone or region it is
// given as.
func (m *Mock) checkScope(ctx context.Context, zone, region string) error {
	if zone != "" {
		return m.checkZone(ctx, zone)
	}

	_, err := m.GetRegionGCP(ctx, region)

	return err
}
