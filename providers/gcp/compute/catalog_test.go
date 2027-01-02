package compute

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestGetZonalMachineTypeGCP(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	for _, name := range []string{"e2-medium", "none"} {
		_, err := m.GetZonalMachineTypeGCP(ctx, "moon1-a", name)
		require.True(t, cerrors.IsNotFound(err))
		assert.Contains(t, cerrors.Message(err), "projects/test-project/zones/moon1-a")
	}

	machine, err := m.GetZonalMachineTypeGCP(ctx, testZone, "e2-medium")
	require.NoError(t, err)
	assert.Equal(t, "e2-medium", machine.Name)
}

func TestCatalog(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()

	zone, err := m.GetZoneGCP(ctx, "us-central1-a")
	require.NoError(t, err)
	assert.Equal(t, "us-central1", zone.Region)

	_, err = m.GetRegionGCP(ctx, "us-central1")
	require.NoError(t, err)

	machine, err := m.GetMachineTypeGCP(ctx, "e2-medium")
	require.NoError(t, err)
	assert.Equal(t, int64(4096), machine.MemoryMb)

	for scope, location := range map[string]string{"zones": "us-central1-a", "regions": "us-central1"} {
		types, err := m.ListDiskTypesGCP(ctx, scope, location)
		require.NoError(t, err)
		assert.NotEmpty(t, types)
	}

	latest, err := m.PublicImageFromFamilyGCP(ctx, "debian-cloud", "debian-12")
	require.NoError(t, err)

	named, err := m.GetPublicImageGCP(ctx, "debian-cloud", latest.Name)
	require.NoError(t, err)
	assert.Equal(t, latest, named)

	for want, call := range map[string]func() error{
		"The resource 'projects/test-project/zones/us-central1' was not found": func() error { _, err := m.GetZoneGCP(ctx, "us-central1"); return err },
		"The resource 'projects/test-project/regions/moon1' was not found":     func() error { _, err := m.GetRegionGCP(ctx, "moon1"); return err },
		"The resource 'projects/test-project/zones/moon1-a' was not found":     func() error { _, err := m.ListDiskTypesGCP(ctx, "zones", "moon1-a"); return err },
		"The resource 'projects/test-project/regions/moon2' was not found":     func() error { _, err := m.ListDiskTypesGCP(ctx, "regions", "moon2"); return err },
		"The resource 'projects/test-project/global/' was not found":           func() error { _, err := m.ListDiskTypesGCP(ctx, "global", ""); return err },
		"unknown machine type: none":                                           func() error { _, err := m.GetMachineTypeGCP(ctx, "none"); return err },
		"The resource 'projects/debian-cloud/global/images/none' was not found": func() error {
			_, err := m.GetPublicImageGCP(ctx, "debian-cloud", "none")
			return err
		},
		"The resource 'projects/debian-cloud/global/images/family/none' was not found": func() error {
			_, err := m.PublicImageFromFamilyGCP(ctx, "debian-cloud", "none")
			return err
		},
	} {
		err := call()
		assert.True(t, cerrors.IsNotFound(err), want)
		assert.Equal(t, want, cerrors.Message(err))
	}
}
