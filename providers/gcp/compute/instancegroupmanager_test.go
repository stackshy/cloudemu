package compute

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstanceGroupManagerCRUD(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{
		Name: "web-mig", Zone: "us-central1-a", TargetSize: 3, BaseInstanceName: "web",
	}))

	got, err := m.GetInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "web-mig")
	require.NoError(t, err)
	assert.Equal(t, 3, got.TargetSize)
	assert.Equal(t, "web", got.BaseInstanceName)
	assert.NotEmpty(t, got.CreatedAt)

	list, err := m.ListInstanceGroupManagersGCP(t.Context(), "", "us-central1-a")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "web-mig", list[0].Name)

	// A different zone is a distinct scope.
	other, err := m.ListInstanceGroupManagersGCP(t.Context(), "", "us-central1-b")
	require.NoError(t, err)
	assert.Empty(t, other)

	require.NoError(t, m.DeleteInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "web-mig"))

	_, err = m.GetInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "web-mig")
	assert.True(t, cerrors.IsNotFound(err))
}

func TestInstanceGroupManagerDuplicateAndValidation(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "a", Zone: "z1", TargetSize: 1}))

	err := m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "a", Zone: "z1"})
	require.Error(t, err)
	assert.True(t, cerrors.IsAlreadyExists(err))

	// Same name in another zone is allowed.
	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "a", Zone: "z2", TargetSize: 1}))

	assert.True(t, cerrors.IsInvalidArgument(m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Zone: "z1"})))
	assert.True(t, cerrors.IsInvalidArgument(m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "x"})))
}

func TestInstanceGroupManagerResize(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "g", Zone: "z1", TargetSize: 1}))

	require.NoError(t, m.ResizeInstanceGroupManagerGCP(t.Context(), "", "z1", "g", 5))

	got, err := m.GetInstanceGroupManagerGCP(t.Context(), "", "z1", "g")
	require.NoError(t, err)
	assert.Equal(t, 5, got.TargetSize)

	assert.True(t, cerrors.IsNotFound(m.ResizeInstanceGroupManagerGCP(t.Context(), "", "z1", "missing", 2)))
	assert.True(t, cerrors.IsInvalidArgument(m.ResizeInstanceGroupManagerGCP(t.Context(), "", "z1", "g", -1)))
}

func TestInstanceGroupManagerUpsertPreservesCreatedAt(t *testing.T) {
	m := newTestMock()

	m.UpsertInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "u", Zone: "z1", TargetSize: 2})
	first, err := m.GetInstanceGroupManagerGCP(t.Context(), "", "z1", "u")
	require.NoError(t, err)

	// A second upsert (e.g. a node-pool resize reconcile) updates targetSize but
	// keeps the original creation timestamp.
	m.UpsertInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "u", Zone: "z1", TargetSize: 7})
	second, err := m.GetInstanceGroupManagerGCP(t.Context(), "", "z1", "u")
	require.NoError(t, err)

	assert.Equal(t, 7, second.TargetSize)
	assert.Equal(t, first.CreatedAt, second.CreatedAt)
}

func TestAllInstanceGroupManagers(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "a", Zone: "z1", TargetSize: 1}))
	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "b", Zone: "z2", TargetSize: 1}))

	all, err := m.AllInstanceGroupManagersGCP(t.Context(), "")
	require.NoError(t, err)
	assert.Len(t, all, 2)
}
