package virtualmachines

import (
	"cmp"
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	computeNamespace   = "Microsoft.Compute"
	hostCachingDefault = "ReadWrite"
)

// armRef is a parsed ARM id of a compute resource. Rest holds the segments
// after the name.
type armRef struct {
	Subscription, ResourceGroup, Type, Name string
	Rest                                    []string
}

// parseARMRef splits an ARM id. The keywords in it may have any case.
func parseARMRef(id string) (armRef, bool) {
	const (
		groupKey, providersKey, namespaceAt = 2, 4, 5
		subscriptionAt, groupAt             = 1, 3
		typeAt, nameAt                      = 6, 7
	)

	p := strings.Split(strings.Trim(id, "/"), "/")
	if len(p) <= nameAt || !strings.EqualFold(p[0], "subscriptions") || !strings.EqualFold(p[groupKey], "resourceGroups") ||
		!strings.EqualFold(p[providersKey], "providers") || !strings.EqualFold(p[namespaceAt], computeNamespace) || p[nameAt] == "" {
		return armRef{}, false
	}

	return armRef{
		Subscription: p[subscriptionAt], ResourceGroup: p[groupAt], Type: p[typeAt], Name: p[nameAt], Rest: p[nameAt+1:],
	}, true
}

// tagged reports whether the ARM name, group and subscription in tags are
// those of the id. ARM ids do not depend on case.
func (id *armRef) tagged(tags map[string]string, nameTag string) bool {
	return strings.EqualFold(tags[nameTag], id.Name) && strings.EqualFold(tags[rgTag], id.ResourceGroup) &&
		strings.EqualFold(tags[subTag], id.Subscription)
}

// resolveVersionSource checks that the source of a new image version exists and
// takes over the size of its disk. A version without a source is refused later.
func (m *Mock) resolveVersionSource(ctx context.Context, v *driver.AzureGalleryImageVersion) error {
	src := cmp.Or(v.SourceID, v.OSDiskSourceID)

	v.OSDiskSizeGB = imageDiskSizeGB

	if src == "" {
		return nil
	}

	id, ok := parseARMRef(src)
	if ok {
		var size int
		if size, ok = m.versionSourceSize(ctx, &id); size > 0 {
			v.OSDiskSizeGB = size
		}
	}

	if !ok {
		return cerrors.New(cerrors.InvalidArgument, "The source resource '"+src+"' of the gallery image version was not found.")
	}

	return nil
}

// versionSourceSize returns the size in GB of a source, 0 when it has none, and
// whether it exists.
func (m *Mock) versionSourceSize(ctx context.Context, id *armRef) (int, bool) {
	switch strings.ToLower(id.Type) {
	case "images":
		return taggedSize(m.images, id, imageNameTag, func(v *driver.ImageInfo) (map[string]string, int) { return v.Tags, 0 })
	case "snapshots":
		return taggedSize(m.snapshots, id, snapshotNameTag, func(v *driver.SnapshotInfo) (map[string]string, int) { return v.Tags, v.Size })
	case "disks":
		return taggedSize(m.volumes, id, diskNameTag, func(v *driver.VolumeInfo) (map[string]string, int) { return v.Tags, v.Size })
	case "virtualmachines":
		vm, err := m.FindVM(ctx, id.ResourceGroup, id.Name)

		return 0, err == nil && strings.EqualFold(vm.Tags[subTag], id.Subscription)
	case "galleries":
		return m.versionDiskSize(ctx, id)
	}

	return 0, false
}

// taggedSize looks for the record that carries the name, group and subscription
// of id in its tags and returns its size.
func taggedSize[T any](
	store *memstore.Store[T], id *armRef, nameTag string, read func(T) (tags map[string]string, size int),
) (int, bool) {
	for _, v := range store.SortedValues() {
		if tags, size := read(v); id.tagged(tags, nameTag) {
			return size, true
		}
	}

	return 0, false
}

// versionDiskSize is the disk size of another image version, whose id ends in
// images/{image}/versions/{version}.
func (m *Mock) versionDiskSize(ctx context.Context, id *armRef) (int, bool) {
	const imageAt, versionsAt, versionAt = 1, 2, 3

	if len(id.Rest) != versionAt+1 || !strings.EqualFold(id.Rest[versionsAt], "versions") {
		return 0, false
	}

	v, err := m.GetGalleryImageVersion(ctx, id.Subscription, id.ResourceGroup, id.Name, id.Rest[imageAt], id.Rest[versionAt])
	if err != nil {
		return 0, false
	}

	return v.OSDiskSizeGB, true
}
