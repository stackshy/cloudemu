package virtualmachines

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestDiskSKUValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, sku := range append([]string{""}, validDiskSKUs...) {
		_, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 8, VolumeType: sku})
		require.NoError(t, err, "sku %q", sku)
	}

	_, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 8, VolumeType: "Bogus"})
	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err))
	assert.Contains(t, err.Error(), "Bogus")

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 8, VolumeType: "standard_lrs"})
	require.NoError(t, err)
	assert.Equal(t, "Standard_LRS", vol.VolumeType, "sku name is normalized to canonical case")

	_, err = m.UpdateVolume(ctx, vol.ID, driver.VolumeConfig{VolumeType: "Bogus"})
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestDiskShrinkRejected(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 16, VolumeType: "Premium_LRS"})
	require.NoError(t, err)

	_, err = m.UpdateVolume(ctx, vol.ID, driver.VolumeConfig{Size: 8})
	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err))

	got, err := m.UpdateVolume(ctx, vol.ID, driver.VolumeConfig{Size: 16})
	require.NoError(t, err, "same size is a no-op")
	assert.Equal(t, 16, got.Size)

	got, err = m.UpdateVolume(ctx, vol.ID, driver.VolumeConfig{Size: 32})
	require.NoError(t, err)
	assert.Equal(t, 32, got.Size)

	got, err = m.UpdateVolume(ctx, vol.ID, driver.VolumeConfig{})
	require.NoError(t, err, "zero size leaves the size unchanged")
	assert.Equal(t, 32, got.Size)
}

func TestSnapshotControllerOps(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 16, VolumeType: "Premium_LRS"})
	require.NoError(t, err)

	snap, err := m.CreateSnapshot(ctx, driver.SnapshotConfig{VolumeID: vol.ID, Tags: map[string]string{"a": "1"}})
	require.NoError(t, err)

	upd, err := m.UpdateSnapshot(ctx, snap.ID, map[string]string{"b": "2"}, 32)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"b": "2"}, upd.Tags, "tags replace, not merge")
	assert.Equal(t, 32, upd.Size)

	upd, err = m.UpdateSnapshot(ctx, snap.ID, nil, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"b": "2"}, upd.Tags, "nil tags leave tags untouched")

	_, err = m.UpdateSnapshot(ctx, snap.ID, nil, 8)
	assert.True(t, cerrors.IsInvalidArgument(err))

	_, err = m.UpdateSnapshot(ctx, "missing", nil, 0)
	assert.True(t, cerrors.IsNotFound(err))

	sas, err := m.GrantSnapshotAccess(ctx, snap.ID, "Read", 300)
	require.NoError(t, err)
	assert.Contains(t, sas, "sp=r")

	require.NoError(t, m.RevokeSnapshotAccess(ctx, snap.ID))

	_, err = m.GrantSnapshotAccess(ctx, "missing", "Read", 300)
	assert.True(t, cerrors.IsNotFound(err))
	assert.True(t, cerrors.IsNotFound(m.RevokeSnapshotAccess(ctx, "missing")))
}
