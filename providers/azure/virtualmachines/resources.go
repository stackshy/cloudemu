package virtualmachines

import (
	"cmp"
	"context"
	"maps"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var (
	_ driver.AzureNamedStorage = (*Mock)(nil)
	_ driver.AzureNamedVMs     = (*Mock)(nil)
)

const (
	// defaultLocation is the region of a disk created without one.
	defaultLocation = "eastus"

	createOptionEmpty = "Empty"
	createOptionTag   = "cloudemu:createOption"
	sourceIDTag       = "cloudemu:sourceResourceId"

	disksSegment     = "/disks/"
	snapshotsSegment = "/snapshots/"
	vmsSegment       = "/virtualMachines/"

	// imageDiskSizeGB is the disk size of an image whose source has none.
	imageDiskSizeGB = 30
)

// named reports whether tags record the ARM name. A group is compared too,
// unless it is empty.
func named(tags map[string]string, nameTag, resourceGroup, name string) bool {
	return tags[nameTag] == name && (resourceGroup == "" || tags[rgTag] == resourceGroup)
}

// FindDisk returns the disk of that name in the resource group.
func (m *Mock) FindDisk(_ context.Context, resourceGroup, name string) (*driver.VolumeInfo, error) {
	for _, v := range m.volumes.SortedValues() {
		if named(v.Tags, diskNameTag, resourceGroup, name) {
			return v.Clone(), nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "disk %s not found", name)
}

// FindSnapshot returns the snapshot of that name in the resource group.
func (m *Mock) FindSnapshot(_ context.Context, resourceGroup, name string) (*driver.SnapshotInfo, error) {
	for _, s := range m.snapshots.SortedValues() {
		if named(s.Tags, snapshotNameTag, resourceGroup, name) {
			return s.Clone(), nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "snapshot %s not found", name)
}

// FindImage returns the image of that name in the resource group.
func (m *Mock) FindImage(_ context.Context, resourceGroup, name string) (*driver.ImageInfo, error) {
	for _, img := range m.images.SortedValues() {
		_, tagged := img.Tags[imageNameTag]
		if named(img.Tags, imageNameTag, resourceGroup, name) || (!tagged && resourceGroup == "" && img.Name == name) {
			return img.Clone(), nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "image %s not found", name)
}

// DiskByID returns the managed disk an ARM id names.
func (m *Mock) DiskByID(ctx context.Context, id string) (*driver.VolumeInfo, error) {
	ref, ok := parseARMRef(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "malformed managed disk id %q", id)
	}

	disk, err := m.FindDisk(ctx, ref.ResourceGroup, ref.Name)
	if err != nil {
		return nil, cerrors.Newf(cerrors.NotFound, "managed disk %q not found", ref.Name)
	}

	return disk, nil
}

// FindVM implements driver.AzureNamedVMs. The driver keeps the record of a
// terminated instance, while ARM deletes the machine, so one never matches.
func (m *Mock) FindVM(ctx context.Context, resourceGroup, name string) (*driver.Instance, error) {
	instances, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil {
		return nil, err
	}

	for i := range instances {
		inst := &instances[i]
		if inst.State != driver.StateTerminated && strings.EqualFold(inst.Tags[armNameTag], name) &&
			(resourceGroup == "" || strings.EqualFold(inst.ResourceGroup, resourceGroup)) {
			return inst, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "virtualMachine %s not found", name)
}

// SnapshotSource returns the volume a snapshot is taken from.
func (m *Mock) SnapshotSource(ctx context.Context, sourceID string) (string, error) {
	if sourceID == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "creationData.sourceResourceId is required")
	}

	name, ok := nameAfter(sourceID, disksSegment)
	if !ok {
		return sourceID, nil
	}

	vol, err := m.FindDisk(ctx, "", name)
	if err != nil {
		return "", cerrors.Newf(cerrors.NotFound, "source disk %s not found", name)
	}

	return vol.ID, nil
}

// ImageSource resolves what an image is made from, and refuses a disk-sourced
// request whose OS fields are bad. It runs before any stored image is replaced,
// so a refused request leaves the existing image as it was.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ImageSource(ctx context.Context, src driver.AzureImageSource) (driver.ImageConfig, error) {
	switch {
	case src.VirtualMachineID != "":
		id, err := m.imageSourceVM(src.VirtualMachineID)

		return driver.ImageConfig{InstanceID: id}, err
	case src.SnapshotID != "":
		return m.imageFromSnapshot(ctx, &src)
	case src.DiskID != "":
		return m.imageFromDisk(ctx, &src)
	}

	return driver.ImageConfig{}, cerrors.New(cerrors.InvalidArgument,
		"sourceVirtualMachine.id or storageProfile.osDisk.managedDisk.id is required")
}

// imageSourceVM returns the instance an ARM id names. Another id is returned as
// it is.
func (m *Mock) imageSourceVM(id string) (string, error) {
	name, ok := nameAfter(id, vmsSegment)
	if !ok {
		return id, nil
	}

	for _, inst := range m.instances.SortedValues() {
		if inst.Tags[armNameTag] == name {
			return inst.ID, nil
		}
	}

	return "", cerrors.Newf(cerrors.NotFound, "source VM %s not found", name)
}

func (m *Mock) imageFromSnapshot(ctx context.Context, src *driver.AzureImageSource) (driver.ImageConfig, error) {
	name, _ := nameAfter(src.SnapshotID, snapshotsSegment)
	if name == "" {
		return driver.ImageConfig{}, cerrors.New(cerrors.InvalidArgument, "storageProfile.osDisk.snapshot.id is malformed")
	}

	snap, err := m.FindSnapshot(ctx, "", name)
	if err != nil {
		return driver.ImageConfig{}, cerrors.Newf(cerrors.NotFound, "source snapshot %s not found", name)
	}

	if err := validateImageOSDisk(src.OSType, src.OSState); err != nil {
		return driver.ImageConfig{}, err
	}

	return imageOfDisk(snap.ID, snap.Size, src), nil
}

func (m *Mock) imageFromDisk(ctx context.Context, src *driver.AzureImageSource) (driver.ImageConfig, error) {
	name, _ := nameAfter(src.DiskID, disksSegment)
	if name == "" {
		return driver.ImageConfig{}, cerrors.New(cerrors.InvalidArgument, "storageProfile.osDisk.managedDisk.id is malformed")
	}

	vol, err := m.FindDisk(ctx, src.ResourceGroup, name)
	if err != nil {
		return driver.ImageConfig{}, cerrors.Newf(cerrors.NotFound, "source disk %s not found", name)
	}

	if err := validateImageOSDisk(src.OSType, src.OSState); err != nil {
		return driver.ImageConfig{}, err
	}

	return imageOfDisk(src.DiskID, vol.Size, src), nil
}

func imageOfDisk(id string, size int, src *driver.AzureImageSource) driver.ImageConfig {
	return driver.ImageConfig{
		OSDiskID: id, OSType: src.OSType, OSState: src.OSState,
		DiskSizeGB: cmp.Or(max(size, 0), max(src.DiskSizeGB, 0), imageDiskSizeGB),
	}
}

// requireLocation refuses a resource without a region.
func requireLocation(location string) error {
	if location != "" {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonLocationRequired,
		"The location property is required for this definition.")
}

// nameAfter returns the name that follows segment in an ARM id. ok is false
// when the id has no such segment.
func nameAfter(id, segment string) (name string, ok bool) {
	i := strings.LastIndex(id, segment)
	if i < 0 {
		return "", false
	}

	name, _, _ = strings.Cut(id[i+len(segment):], "/")

	return name, true
}

// applyCreation fills in what the creationData of a disk decides: its size and
// the tags that record it. It refuses an empty disk without a size.
func (m *Mock) applyCreation(cfg *driver.VolumeConfig) error {
	c := cfg.AzureCreation
	if c == nil {
		return nil
	}

	if cfg.Size == 0 {
		cfg.Size = m.sourceSize(c.SourceID)
	}

	option := cmp.Or(c.CreateOption, createOptionEmpty)
	if option == createOptionEmpty && cfg.Size == 0 {
		return cerrors.New(cerrors.InvalidArgument,
			"Required parameter 'diskSizeGB' is missing (null). It is required when creationData.createOption is 'Empty'.")
	}

	tags := map[string]string{createOptionTag: option}
	if c.SourceID != "" {
		tags[sourceIDTag] = c.SourceID
	}

	all := maps.Clone(cfg.Tags)
	if all == nil {
		all = tags
	} else {
		maps.Copy(all, tags)
	}

	cfg.Tags = all

	return nil
}

// keepCreation returns the tags of a disk after a PUT: the new ones, with the
// creation data the disk was made with. It refuses a PUT that changes that data.
func keepCreation(stored map[string]string, cfg *driver.VolumeConfig) (map[string]string, error) {
	if c := cfg.AzureCreation; c != nil && *c != (driver.AzureDiskCreation{}) {
		option := cmp.Or(stored[createOptionTag], createOptionEmpty)
		if !strings.EqualFold(cmp.Or(c.CreateOption, createOptionEmpty), option) || !strings.EqualFold(c.SourceID, stored[sourceIDTag]) {
			return nil, cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureReasonPropertyChangeNotAllowed,
				errPropertyChangeNotAllowed, "creationData")
		}
	}

	tags := map[string]string{}
	maps.Copy(tags, cfg.Tags)

	for _, key := range []string{createOptionTag, sourceIDTag} {
		if value, ok := stored[key]; ok {
			tags[key] = value
		}
	}

	return tags, nil
}

// sourceSize is the size of the snapshot or disk an ARM id names, or 0.
func (m *Mock) sourceSize(id string) int {
	if name, _ := nameAfter(id, snapshotsSegment); name != "" {
		for _, s := range m.snapshots.SortedValues() {
			if named(s.Tags, snapshotNameTag, "", name) {
				return s.Size
			}
		}
	}

	if name, _ := nameAfter(id, disksSegment); name != "" {
		for _, v := range m.volumes.SortedValues() {
			if named(v.Tags, diskNameTag, "", name) {
				return v.Size
			}
		}
	}

	return 0
}

// fillStorageDefaults gives restored disks and images the values that a create
// fills in.
func (m *Mock) fillStorageDefaults() {
	for _, id := range m.volumes.Keys() {
		_, _ = m.volumes.Mutate(id, func(v **driver.VolumeInfo) error {
			(*v).Location = cmp.Or((*v).Location, defaultLocation)

			return nil
		})
	}

	for _, id := range m.images.Keys() {
		_, _ = m.images.Mutate(id, func(img **driver.ImageInfo) error {
			fillImageDisk(*img)

			return nil
		})
	}
}

// fillGalleryDefaults gives restored image versions the values that a create
// fills in now and older states can miss.
func (m *Mock) fillGalleryDefaults() {
	for _, key := range m.galleryImageVersions.Keys() {
		m.galleryImageVersions.Update(key, func(v *driver.AzureGalleryImageVersion) *driver.AzureGalleryImageVersion {
			out := cloneGalleryImageVersion(v)
			out.OSDiskHostCaching = cmp.Or(out.OSDiskHostCaching, hostCachingDefault)

			return &out
		})
	}
}

// fillImageDisk gives the operating system disk of an image its defaults. The
// one of a captured virtual machine is not recorded.
func fillImageDisk(img *driver.ImageInfo) {
	if img.OSDiskID == "" {
		return
	}

	img.OSType = cmp.Or(img.OSType, osTypeLinux)
	img.OSState = cmp.Or(img.OSState, osStateGeneralized)
}
