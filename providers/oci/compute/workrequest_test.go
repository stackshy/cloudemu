package compute

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestVolumeOperations: a work request is listed in the volume's compartment
// while it exists, and in the compartment of the call once it is deleted.
func TestVolumeOperations(t *testing.T) {
	const theirs = "ocid1.compartment.oc1..theirs"

	m := New(config.NewOptions())
	ctx := scope.WithCompartment(t.Context(), theirs)

	v, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 50})
	require.NoError(t, err)

	created, ok := m.createVolumeOperation(t.Context(), driver.VolumeConfig{}, v)
	assert.True(t, ok)
	assert.Equal(t, "CREATE_VOLUME", created.Type)
	assert.Equal(t, theirs, created.Parent)
	assert.Equal(t, []opdriver.Resource{{Type: "volume", ID: v.ID, Action: ociwork.Created}}, created.Resources)

	moved, ok := m.changeCompartmentOperation(t.Context(), v.ID, theirs)
	assert.True(t, ok)
	assert.Equal(t, "CHANGE_VOLUME_COMPARTMENT", moved.Type)

	require.NoError(t, m.DeleteVolume(ctx, v.ID))

	deleted, ok := m.deleteVolumeOperation(ctx, v.ID)
	assert.True(t, ok)
	assert.Equal(t, "DELETE_VOLUME", deleted.Type)
	assert.Equal(t, theirs, deleted.Parent)
	assert.Equal(t, ociwork.Deleted, deleted.Resources[0].Action)
}

// TestInstanceOperations: a call on no instance records nothing, and each
// power action has its own operation type.
func TestInstanceOperations(t *testing.T) {
	const id = "ocid1.instance.oc1.iad.i"

	m := New(config.NewOptions())
	ctx := t.Context()

	_, ok := m.startInstancesOperation(ctx, nil)
	assert.False(t, ok)

	_, ok = m.terminateInstancesOperation(ctx, nil)
	assert.False(t, ok)

	for want, describe := range map[string]func() (opdriver.Start, bool){
		"INSTANCE_ACTION_START":     func() (opdriver.Start, bool) { return m.startInstancesOperation(ctx, []string{id}) },
		"INSTANCE_ACTION_STOP":      func() (opdriver.Start, bool) { return m.stopInstancesOperation(ctx, []string{id}) },
		"INSTANCE_ACTION_RESET":     func() (opdriver.Start, bool) { return m.rebootInstancesOperation(ctx, []string{id}) },
		"INSTANCE_ACTION_SOFTSTOP":  func() (opdriver.Start, bool) { return m.softStopInstanceOperation(ctx, id) },
		"INSTANCE_ACTION_SOFTRESET": func() (opdriver.Start, bool) { return m.softResetInstanceOperation(ctx, id) },
		"TERMINATE_INSTANCE":        func() (opdriver.Start, bool) { return m.terminateInstanceOperation(ctx, id, false) },
		"INSTANCE_POOL_SOFTSTOP": func() (opdriver.Start, bool) {
			return m.instancePoolActionOperation(ctx, id, driver.OCIPoolActionSoftStop, nil)
		},
	} {
		got, ok := describe()
		assert.True(t, ok, want)
		assert.Equal(t, want, got.Type)
		assert.Equal(t, id, got.Target, want)
	}
}
