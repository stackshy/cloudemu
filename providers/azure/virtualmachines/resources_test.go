package virtualmachines

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const computeID = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Compute"

// newStorage has the disk d of 64 GB, the snapshot s and the image i in rg.
func newStorage(t *testing.T) *Mock {
	t.Helper()

	ctx := context.Background()
	m := newTestMock()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 64, Tags: map[string]string{diskNameTag: "d", rgTag: "rg"}})
	require.NoError(t, err)

	_, err = m.CreateSnapshot(ctx, driver.SnapshotConfig{
		VolumeID: vol.ID, Tags: map[string]string{snapshotNameTag: "s", rgTag: "rg"},
	})
	require.NoError(t, err)

	_, err = m.CreateImage(ctx, driver.ImageConfig{
		Name: "i", OSDiskID: vol.ID, OSType: "Linux", OSState: "Generalized", Tags: map[string]string{imageNameTag: "i", rgTag: "rg"},
	})
	require.NoError(t, err)

	return m
}

func TestFindByName(t *testing.T) {
	ctx := context.Background()
	m := newStorage(t)

	for _, tc := range []struct{ group, name string }{{"rg", "ghost"}, {"other", "d"}, {"other", "s"}, {"other", "i"}} {
		_, err := m.FindDisk(ctx, tc.group, tc.name)
		assert.True(t, cerrors.IsNotFound(err), "disk %v", tc)

		_, err = m.FindSnapshot(ctx, tc.group, tc.name)
		assert.True(t, cerrors.IsNotFound(err), "snapshot %v", tc)

		_, err = m.FindImage(ctx, tc.group, tc.name)
		assert.True(t, cerrors.IsNotFound(err), "image %v", tc)
	}

	_, err := m.FindDisk(ctx, "rg", "d")
	require.NoError(t, err)

	_, err = m.FindSnapshot(ctx, "rg", "s")
	require.NoError(t, err)

	img, err := m.FindImage(ctx, "rg", "i")
	require.NoError(t, err)
	assert.Equal(t, []string{"Linux", "Generalized"}, []string{img.OSType, img.OSState})
}

func TestDiskCreation(t *testing.T) {
	ctx := context.Background()
	m := newStorage(t)

	_, err := m.CreateVolume(ctx, driver.VolumeConfig{Location: "eastus", AzureCreation: &driver.AzureDiskCreation{}})
	assert.True(t, cerrors.IsInvalidArgument(err), "an empty disk without a size: %v", err)

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Location: "eastus", AzureCreation: &driver.AzureDiskCreation{
		CreateOption: "Copy", SourceID: computeID + "/snapshots/s",
	}})
	require.NoError(t, err)
	assert.Equal(t, 64, vol.Size)
	assert.Equal(t, "eastus", vol.Location)
	assert.Equal(t, "Copy", vol.Tags[createOptionTag])
}

func TestDiskCreationRefusals(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	config := func(location, option string) driver.VolumeConfig {
		return driver.VolumeConfig{Size: 8, Location: location, AzureCreation: &driver.AzureDiskCreation{CreateOption: option}}
	}

	refused := func(write func(driver.VolumeConfig) error) {
		t.Helper()

		err := write(config("", "Empty"))
		assert.True(t, cerrors.IsInvalidArgument(err), "no location: %v", err)
		assert.Equal(t, driver.AzureReasonLocationRequired, cerrors.ReasonOf(err))

		err = write(config("westus", "Bogus"))
		assert.True(t, cerrors.IsInvalidArgument(err), "unknown createOption: %v", err)
		assert.ErrorContains(t, err, "'Bogus'")
	}

	refused(func(cfg driver.VolumeConfig) error {
		_, err := m.CreateVolume(ctx, cfg)
		return err
	})

	vols, err := m.DescribeVolumes(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, vols, "a refused disk was stored")

	vol, err := m.CreateVolume(ctx, config("westus", ""))
	require.NoError(t, err)
	assert.Equal(t, "Empty", vol.Tags[createOptionTag])

	refused(func(cfg driver.VolumeConfig) error {
		cfg.Size = 16
		_, err := m.UpdateVolume(ctx, vol.ID, cfg)

		return err
	})

	vols, err = m.DescribeVolumes(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, []driver.VolumeInfo{*vol}, vols, "a refused update changed the disk")
}

func TestDiskCreateOptions(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, want := range []string{
		"Attach", "Copy", "CopyFromSanSnapshot", "CopyStart", "Empty", "FromImage",
		"Import", "ImportSecure", "Restore", "Upload", "UploadPreparedSecure",
	} {
		for _, option := range []string{want, strings.ToLower(want)} {
			vol, err := m.CreateVolume(ctx, driver.VolumeConfig{
				Size: 8, Location: "eastus", AzureCreation: &driver.AzureDiskCreation{CreateOption: option},
			})
			require.NoError(t, err, option)
			assert.Equal(t, want, vol.Tags[createOptionTag])
		}
	}
}

func TestSnapshotSource(t *testing.T) {
	ctx := context.Background()
	m := newStorage(t)

	_, err := m.SnapshotSource(ctx, "")
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, err = m.SnapshotSource(ctx, computeID+"/disks/ghost")
	assert.True(t, cerrors.IsNotFound(err))

	id, err := m.SnapshotSource(ctx, computeID+"/disks/d")
	require.NoError(t, err)
	assert.NotEmpty(t, id)
}

func TestImageSource(t *testing.T) {
	ctx := context.Background()
	m := newStorage(t)

	for name, src := range map[string]driver.AzureImageSource{
		"no source":          {},
		"malformed snapshot": {SnapshotID: "s"},
		"malformed disk":     {DiskID: "d"},
	} {
		_, err := m.ImageSource(ctx, src)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}

	for name, src := range map[string]driver.AzureImageSource{
		"machine":               {VirtualMachineID: computeID + "/virtualMachines/ghost"},
		"snapshot":              {SnapshotID: computeID + "/snapshots/ghost"},
		"disk":                  {DiskID: computeID + "/disks/ghost"},
		"disk of another group": {DiskID: computeID + "/disks/d", ResourceGroup: "other"},
	} {
		_, err := m.ImageSource(ctx, src)
		assert.True(t, cerrors.IsNotFound(err), "%s: %v", name, err)
	}

	// Refused before any stored image is touched: a disk-sourced image must
	// carry the two OS fields Azure requires, with no default for either.
	for name, src := range map[string]driver.AzureImageSource{
		"disk without osType":  {DiskID: computeID + "/disks/d", ResourceGroup: "rg", OSState: "Generalized"},
		"disk without osState": {DiskID: computeID + "/disks/d", ResourceGroup: "rg", OSType: "Linux"},
	} {
		_, err := m.ImageSource(ctx, src)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}

	cfg, err := m.ImageSource(ctx, driver.AzureImageSource{DiskID: computeID + "/disks/d", ResourceGroup: "rg", OSType: "Linux", OSState: "Generalized"})
	require.NoError(t, err)
	assert.Equal(t, 64, cfg.DiskSizeGB)
}

func TestDiskAccessDefaults(t *testing.T) {
	m := newTestMock()

	assert.Equal(t, m.issueSAS("vol", "Read", 3600), m.issueSAS("vol", "", -1))
}

func TestResourcesNeedALocation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	put := map[string]func() error{
		"host group": func() error {
			_, err := m.PutDedicatedHostGroup(ctx, driver.AzureDedicatedHostGroup{Name: "n", PlatformFaultDomainCount: 1})
			return err
		},
		"host": func() error {
			_, err := m.PutDedicatedHost(ctx, driver.AzureDedicatedHost{Name: "n"})
			return err
		},
		"reservation group": func() error {
			_, err := m.PutCapacityReservationGroup(ctx, driver.AzureCapacityReservationGroup{Name: "n"})
			return err
		},
		"reservation": func() error {
			_, err := m.PutCapacityReservation(ctx, driver.AzureCapacityReservation{Name: "n"})
			return err
		},
		"encryption set": func() error {
			_, err := m.PutDiskEncryptionSet(ctx, driver.AzureDiskEncryptionSet{Name: "n"})
			return err
		},
		"gallery": func() error {
			_, err := m.PutGallery(ctx, driver.AzureGallery{Name: "n"})
			return err
		},
		"gallery image": func() error {
			_, err := m.PutGalleryImage(ctx, driver.AzureGalleryImage{Name: "n"})
			return err
		},
		"gallery image version": func() error {
			_, err := m.PutGalleryImageVersion(ctx, driver.AzureGalleryImageVersion{Name: "1.0.0"})
			return err
		},
		"placement group": func() error {
			_, err := m.PutProximityPlacementGroup(ctx, driver.AzureProximityPlacementGroup{Name: "n"})
			return err
		},
	}

	for name, fn := range put {
		assert.Equal(t, driver.AzureReasonLocationRequired, cerrors.ReasonOf(fn()), name)
	}

	_, err := m.PutDiskEncryptionSet(ctx, driver.AzureDiskEncryptionSet{Name: "n", Location: "eastus"})
	assert.True(t, cerrors.IsInvalidArgument(err), "an encryption set without a key: %v", err)
}
