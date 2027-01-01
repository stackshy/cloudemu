package compute

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func putIfSet(tags map[string]string, key, value string) {
	if value != "" {
		tags[key] = value
	}
}

func withLabels(labels map[string]string) map[string]string {
	if labels == nil {
		return map[string]string{}
	}

	return maps.Clone(labels)
}

// nameIsFree turns the result of a search for name into the error of a create.
func nameIsFree(found error, kind, name string) error {
	switch {
	case found == nil:
		return cerrors.Newf(cerrors.AlreadyExists, "%s %s already exists", kind, name)
	case cerrors.IsNotFound(found):
		return nil
	default:
		return found
	}
}

func (m *Mock) checkZone(ctx context.Context, zone string) error {
	if driver.KnownGCPZone(zone) {
		return nil
	}

	return notFoundAt("projects/" + m.project(ctx) + "/zones/" + zone)
}

func (m *Mock) checkDiskType(ctx context.Context, zone, diskType string) error {
	name := lastSegment(diskType)
	if _, ok := driver.FindGCPDiskType(name); ok {
		return nil
	}

	return notFoundAt("projects/" + m.project(ctx) + "/zones/" + zone + "/diskTypes/" + name)
}

// ListDisksGCP implements driver.GCPDisks. A disk with no recorded zone is in
// every location.
//
//cloudemu:name DescribeVolumes
func (m *Mock) ListDisksGCP(ctx context.Context, scopeType, location string) ([]driver.VolumeInfo, error) {
	if err := m.checkLocation(ctx, scopeType, location); err != nil {
		return nil, err
	}

	vols, err := m.DescribeVolumes(ctx, nil)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(vols, func(v driver.VolumeInfo) bool {
		return v.AvailabilityZone != "" && v.AvailabilityZone != location
	}), nil
}

// NewDiskGCP checks a new disk and picks its size.
func (m *Mock) NewDiskGCP(ctx context.Context, d *driver.GCPNewDisk) (*driver.VolumeConfig, error) {
	if err := m.checkZone(ctx, d.Zone); err != nil {
		return nil, err
	}

	if d.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "disk name required")
	}

	_, found := m.FindDiskGCP(ctx, d.Name, d.Zone)
	if err := nameIsFree(found, "disk", d.Name); err != nil {
		return nil, err
	}

	if err := driver.ValidateGCPResourceName(d.Name); err != nil {
		return nil, err
	}

	if err := m.checkDiskType(ctx, d.Zone, d.Type); err != nil {
		return nil, err
	}

	if err := checkLabels(fieldResourceLabels, d.Labels); err != nil {
		return nil, err
	}

	if d.HasSizeGb {
		if err := checkDiskSize("resource.sizeGb", lastSegment(d.Type), d.SizeGb); err != nil {
			return nil, err
		}
	}

	size, err := m.sizeOfNewDisk(ctx, d)
	if err != nil {
		return nil, err
	}

	if err := checkDiskSize("resource.sizeGb", lastSegment(d.Type), size); err != nil {
		return nil, err
	}

	tags := withLabels(d.Labels)
	tags[driver.GCPDiskNameTag] = d.Name
	putIfSet(tags, driver.GCPDiskSourceImageTag, canonicalSourceImage(d.SourceImage))
	putIfSet(tags, driver.GCPDiskSourceSnapshotTag, d.SourceSnapshot)
	putIfSet(tags, driver.GCPDiskDescriptionTag, d.Description)

	return &driver.VolumeConfig{Size: size, VolumeType: lastSegment(d.Type), AvailabilityZone: d.Zone, Tags: tags}, nil
}

func (m *Mock) sizeOfNewDisk(ctx context.Context, d *driver.GCPNewDisk) (int, error) {
	sourceGb, err := m.imageSizeGb(ctx, d.SourceImage)
	if err != nil {
		return 0, err
	}

	if d.SourceSnapshot != "" {
		if sourceGb, err = m.snapshotSizeGb(ctx, d.SourceSnapshot); err != nil {
			return 0, err
		}
	}

	return diskSizeGb(d.SizeGb, sourceGb, d.SourceImage != "" || d.SourceSnapshot != "", lastSegment(d.Type))
}

// diskSizeGb picks the size of a new disk. A requested size may not be smaller
// than the source. Without one the disk takes the size of the source, or the
// default of the disk type when it is blank.
func diskSizeGb(requested, sourceGb int, hasSource bool, diskType string) (int, error) {
	switch {
	case requested > 0 && requested < sourceGb:
		return 0, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.sizeGb': '%d'. Requested disk size cannot be smaller than the source size (%d GB).",
			requested, sourceGb)
	case requested > 0:
		return requested, nil
	case sourceGb > 0:
		return sourceGb, nil
	case hasSource:
		return unknownImageSizeGb, nil
	}

	t, ok := driver.FindGCPDiskType(diskType)
	if !ok {
		return unknownImageSizeGb, nil
	}

	return t.DefaultSizeGb, nil
}

// refScope resolves the project a source names, or the one ctx addresses, and
// returns a context that looks there.
func (m *Mock) refScope(ctx context.Context, ref string) (scoped context.Context, project string) {
	project = scope.FromPath(ref)
	if id, ok := m.idOfProject(project); ok {
		project = id
	}

	if project == "" {
		project = m.project(ctx)
	}

	return scope.WithProject(ctx, project), project
}

func atoiOrZero(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// zoneInPath returns the zone in a path or URL, "" when it has none.
func zoneInPath(ref string) string {
	segments := strings.Split(ref, "/")
	for i := 0; i+1 < len(segments); i++ {
		if segments[i] == "zones" {
			return segments[i+1]
		}
	}

	return ""
}

// FindDiskGCP returns the disk called name in zone.
func (m *Mock) FindDiskGCP(ctx context.Context, name, zone string) (*driver.VolumeInfo, error) {
	for _, vol := range m.volumes.All() {
		if name != "" && vol.Tags[driver.GCPDiskNameTag] == name && inZone(vol.AvailabilityZone, zone) && m.visible(ctx, vol.Tags) {
			return vol.Clone(), nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "disk %s not found", name)
}

// sourceDiskID returns the id of the disk ref names, or "" when there is none.
func (m *Mock) sourceDiskID(ctx context.Context, ref string) string {
	if ref == "" {
		return ""
	}

	ctx, _ = m.refScope(ctx, ref)

	vol, err := m.FindDiskGCP(ctx, lastSegment(ref), zoneInPath(ref))
	if err != nil {
		return ""
	}

	return vol.ID
}
