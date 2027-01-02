package compute

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestGoAPIRefusesBadValues checks that each operation applies Compute Engine's
// rules itself, not only the REST handler.
func TestGoAPIRefusesBadValues(t *testing.T) {
	ctx := t.Context()
	bad := map[string]string{"Env": "prod"}

	tests := map[string]func(m *Mock) error{
		"disk labels": func(m *Mock) error {
			_, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10, Tags: bad})
			return err
		},
		"image labels": func(m *Mock) error {
			_, err := m.CreateImage(ctx, driver.ImageConfig{Name: "img", Tags: bad})
			return err
		},
		"instance labels": func(m *Mock) error {
			_, err := m.RunInstances(ctx, driver.InstanceConfig{Tags: bad}, 1)
			return err
		},
		"snapshot labels": func(m *Mock) error {
			_, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{VolumeID: newZoneDisk(t, m), Tags: bad})
			return err
		},
		"snapshot name": func(m *Mock) error {
			_, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{
				VolumeID: newZoneDisk(t, m), Tags: map[string]string{driver.GCPSnapshotNameTag: "Bad_Name"},
			})
			return err
		},
		"machine type": func(m *Mock) error {
			_, err := m.RunInstances(ctx, driver.InstanceConfig{InstanceType: "n2-custom-3-1024"}, 1)
			return err
		},
		"machine type path": func(m *Mock) error {
			_, err := m.RunInstances(ctx, driver.InstanceConfig{InstanceType: "zones/us-central1-a/machineTypes/n2-custom-3-1024"}, 1)
			return err
		},
		"disk size 0": func(m *Mock) error {
			_, err := m.CreateVolume(ctx, driver.VolumeConfig{})
			return err
		},
		"disk size below the type's": func(m *Mock) error {
			_, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10, VolumeType: "pd-extreme"})
			return err
		},
		"resize above the type's": func(m *Mock) error {
			return m.ResizeVolumeGCP(ctx, newZoneDisk(t, m), 65537)
		},
		"group zone": func(m *Mock) error {
			return m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "g", Zone: "us-ghost9-z"})
		},
		"template region": func(m *Mock) error {
			return m.CreateInstanceTemplateGCP(ctx, driver.GCPInstanceTemplate{
				Name: "t", Region: "us-ghost9", Spec: []byte(`{"properties":{"machineType":"e2-micro"}}`),
			})
		},
	}

	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			err := call(newTestMock())

			require.Error(t, err)
			assert.Truef(t, cerrors.IsInvalidArgument(err) || cerrors.IsNotFound(err), "%v", err)
		})
	}
}

func newZoneDisk(t *testing.T, m *Mock) string {
	t.Helper()

	vol, err := m.CreateVolume(t.Context(), driver.VolumeConfig{Size: 10, AvailabilityZone: testZone})
	require.NoError(t, err)

	return vol.ID
}

func TestSmallPersistentDisks(t *testing.T) {
	m := newTestMock()

	for _, diskType := range []string{"pd-standard", "pd-balanced", "pd-ssd"} {
		vol, err := m.CreateVolume(t.Context(), driver.VolumeConfig{Size: 5, VolumeType: diskType})
		require.NoError(t, err, diskType)
		require.NoError(t, m.ResizeVolumeGCP(t.Context(), vol.ID, 6), diskType)
	}
}

func TestAttachDiskFromAnotherZone(t *testing.T) {
	m := newTestMock()

	vms, err := m.RunInstances(t.Context(), driver.InstanceConfig{
		Tags: map[string]string{driver.GCPZoneTag: "us-east1-b"},
	}, 1)
	require.NoError(t, err)

	err = m.AttachVolume(t.Context(), newZoneDisk(t, m), vms[0].ID, "d1")
	assert.Truef(t, cerrors.IsInvalidArgument(err), "%v", err)
}

// TestSourceIDs checks that a disk and an image record the ids of their sources
// when the Go API creates them.
func TestSourceIDs(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	disk, err := m.CreateVolume(ctx, driver.VolumeConfig{
		Size: 10, AvailabilityZone: testZone, Tags: map[string]string{driver.GCPDiskNameTag: "src"},
	})
	require.NoError(t, err)

	img, err := m.CreateImage(ctx, driver.ImageConfig{
		Name: "img", Tags: map[string]string{
			driver.GCPImageNameTag: "img", driver.GCPImageSourceDiskTag: "zones/" + testZone + "/disks/src",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, disk.ID, img.SourceDiskID)

	snap, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{
		VolumeID: disk.ID, Tags: map[string]string{driver.GCPSnapshotNameTag: "snap"},
	})
	require.NoError(t, err)

	from := func(tag, ref string) *driver.VolumeInfo {
		vol, volErr := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10, Tags: map[string]string{tag: ref}})
		require.NoError(t, volErr)

		return vol
	}

	assert.Equal(t, img.ID, from(driver.GCPDiskSourceImageTag, "global/images/img").SourceImageID)
	assert.Equal(t, snap.ID, from(driver.GCPDiskSourceSnapshotTag, "global/snapshots/snap").SourceSnapshotID)
	assert.Empty(t, from(driver.GCPDiskSourceImageTag, "global/images/gone").SourceImageID)
}

// TestRawLabelsAreAllChecked: a label map of a request has no exempt keys.
func TestRawLabelsAreAllChecked(t *testing.T) {
	ctx := t.Context()
	full := map[string]string{"Name": "x"}

	for i := range driver.GCPMaxLabels {
		full["k"+strconv.Itoa(i)] = "v"
	}

	for name, labels := range map[string]map[string]string{
		"65 with Name": full, "Name key": {"Name": "x"}, "internal prefix": {"cloudemu:x": "y"},
	} {
		m := newTestMock()
		_, err := m.NewDiskGCP(ctx, &driver.GCPNewDisk{Name: "d", Zone: "us-central1-a", Labels: labels})
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}
}

// TestSettersCheckRawLabels: the label setters and images.patch check every
// label sent, the ones the portable tags would skip included.
func TestSettersCheckRawLabels(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()

	for _, labels := range []map[string]string{{"Name": "x"}, {driver.GCPImageSourceTypeTag: "y"}} {
		for name, err := range map[string]error{
			"instance": m.SetInstanceLabelsGCP(ctx, "i", labels, nil),
			"image":    m.SetImageLabelsGCP(ctx, "img", labels, nil),
			"patch":    m.PatchImageGCP(ctx, "img", &driver.GCPImagePatch{Labels: labels}),
		} {
			assert.True(t, cerrors.IsInvalidArgument(err), "%s %v: %v", name, labels, err)
		}
	}
}

// TestLocationAndDefaultRules: the rules of the list, get and setting
// operations hold for Go callers too.
func TestLocationAndDefaultRules(t *testing.T) {
	const zone = "us-central1-a"

	ctx := t.Context()
	m := newTestMock()

	_, err := m.ListDisksGCP(ctx, "regions", "us-central1")
	require.NoError(t, err)

	_, err = m.ListDisksGCP(ctx, "regions", "nowhere")
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.ListDisksGCP(ctx, "zones", "nowhere-a")
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.ListInstancesGCP(ctx, "nowhere-a")
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.ListMachineTypesGCP(ctx, "nowhere-a")
	assert.True(t, cerrors.IsNotFound(err))

	_, err = m.ListAutoscalersGCP(ctx, "regions", "nowhere")
	assert.True(t, cerrors.IsNotFound(err))

	ran, err := m.RunInstances(ctx, driver.InstanceConfig{}, 1)
	require.NoError(t, err)

	id := ran[0].ID

	_, err = m.GetSerialPortOutputGCP(ctx, id, "9")
	assert.True(t, cerrors.IsInvalidArgument(err))

	require.NoError(t, m.SetDeletionProtectionGCP(ctx, id, nil))
	assert.Error(t, m.RemoveInstance(ctx, id))

	off := false
	require.NoError(t, m.SetDeletionProtectionGCP(ctx, id, &off))
	require.NoError(t, m.RemoveInstance(ctx, id))

	img, err := m.CreateImage(ctx, driver.ImageConfig{Name: "img"})
	require.NoError(t, err)
	assert.Equal(t, driver.GCPImageSourceTypeRaw, img.Tags[driver.GCPImageSourceTypeTag])

	public, err := m.PublicImageFromFamilyGCP(ctx, "debian-cloud", "debian-12")
	require.NoError(t, err)
	assert.Equal(t, driver.GCPImageSourceTypeRaw, public.SourceType)
	assert.Equal(t, "X86_64", public.Architecture)
}

// An incremental label write counts the labels already stored, and a refused one
// changes nothing.
func TestLabelWritesCountStoredLabels(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	full := map[string]string{}
	for i := range driver.GCPMaxLabels {
		full[fmt.Sprintf("k%d", i)] = "v"
	}

	img, err := m.CreateImage(ctx, driver.ImageConfig{Name: "img", Tags: full})
	require.NoError(t, err)

	extra := map[string]string{"extra": "v"}

	for name, write := range map[string]func() error{
		"patch":     func() error { return m.PatchImageGCP(ctx, img.ID, &driver.GCPImagePatch{Labels: extra}) },
		"setLabels": func() error { return m.SetImageLabelsGCP(ctx, img.ID, extra, nil) },
	} {
		assert.True(t, cerrors.IsInvalidArgument(write()), name)
	}

	images, err := m.DescribeImages(ctx, []string{img.ID})
	require.NoError(t, err)
	require.Len(t, images, 1)
	assert.NotContains(t, images[0].Tags, "extra")

	// Replacing a label at the limit is no new label.
	require.NoError(t, m.SetImageLabelsGCP(ctx, img.ID, extra, []string{"k0"}))

	vms, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img", InstanceType: "e2-medium", Tags: full}, 1)
	require.NoError(t, err)
	assert.True(t, cerrors.IsInvalidArgument(m.SetInstanceLabelsGCP(ctx, vms[0].ID, extra, nil)), "instance")
}

func TestInstanceUpdatesCountStoredLabels(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	full := map[string]string{}

	for i := range driver.GCPMaxLabels {
		full[fmt.Sprintf("k%d", i)] = "v"
	}

	id := newVM(t, m, &driver.GCPNewInstance{Name: "vm", Labels: full})
	update := &driver.GCPInstanceUpdate{Set: map[string]string{"extra": "v"}, MachineType: "e2-small"}
	before := describeOne(t, ctx, m, id)
	require.True(t, cerrors.IsInvalidArgument(m.UpdateInstanceGCP(ctx, id, update)))
	assert.Equal(t, before, describeOne(t, ctx, m, id))

	require.NoError(t, m.StopInstances(ctx, []string{id}))

	before = describeOne(t, ctx, m, id)
	require.True(t, cerrors.IsInvalidArgument(m.UpdateStoppedInstanceGCP(ctx, id, "machine type", update)))
	assert.Equal(t, before, describeOne(t, ctx, m, id))

	update.Remove = []string{"k0"}
	require.NoError(t, m.UpdateStoppedInstanceGCP(ctx, id, "machine type", update))
	require.NoError(t, m.UpdateInstanceGCP(ctx, id, &driver.GCPInstanceUpdate{
		Set: map[string]string{driver.GCPDeletionProtectionTag: tagTrue},
	}))

	got := describeOne(t, ctx, m, id)
	assert.Len(t, userLabels(got.Tags), driver.GCPMaxLabels)
	assert.NotContains(t, got.Tags, "k0")
	assert.Equal(t, "v", got.Tags["extra"])
	assert.Equal(t, tagTrue, got.Tags[driver.GCPDeletionProtectionTag])
	assert.Equal(t, "e2-small", got.InstanceType)
}
