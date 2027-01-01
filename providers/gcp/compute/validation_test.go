package compute

import (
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
