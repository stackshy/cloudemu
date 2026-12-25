package compute

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstanceGroupManagerCRUD(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(InstanceGroupManager{
		Name: "web-mig", Zone: "us-central1-a", TargetSize: 3, BaseInstanceName: "web",
	}))

	got, ok := m.GetInstanceGroupManagerGCP("", "us-central1-a", "web-mig")
	require.True(t, ok)
	assert.Equal(t, 3, got.TargetSize)
	assert.Equal(t, "web", got.BaseInstanceName)
	assert.NotEmpty(t, got.CreatedAt)

	list := m.ListInstanceGroupManagersGCP("", "us-central1-a")
	require.Len(t, list, 1)
	assert.Equal(t, "web-mig", list[0].Name)

	// A different zone is a distinct scope.
	assert.Empty(t, m.ListInstanceGroupManagersGCP("", "us-central1-b"))

	require.NoError(t, m.DeleteInstanceGroupManagerGCP("", "us-central1-a", "web-mig"))

	_, ok = m.GetInstanceGroupManagerGCP("", "us-central1-a", "web-mig")
	assert.False(t, ok)
}

func TestInstanceGroupManagerDuplicateAndValidation(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Name: "a", Zone: "z1", TargetSize: 1}))

	err := m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Name: "a", Zone: "z1"})
	require.Error(t, err)
	assert.True(t, cerrors.IsAlreadyExists(err))

	// Same name in another zone is allowed.
	require.NoError(t, m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Name: "a", Zone: "z2", TargetSize: 1}))

	assert.True(t, cerrors.IsInvalidArgument(m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Zone: "z1"})))
	assert.True(t, cerrors.IsInvalidArgument(m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Name: "x"})))
}

func TestInstanceGroupManagerResize(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Name: "g", Zone: "z1", TargetSize: 1}))

	require.NoError(t, m.ResizeInstanceGroupManagerGCP("", "z1", "g", 5))

	got, ok := m.GetInstanceGroupManagerGCP("", "z1", "g")
	require.True(t, ok)
	assert.Equal(t, 5, got.TargetSize)

	assert.True(t, cerrors.IsNotFound(m.ResizeInstanceGroupManagerGCP("", "z1", "missing", 2)))
	assert.True(t, cerrors.IsInvalidArgument(m.ResizeInstanceGroupManagerGCP("", "z1", "g", -1)))
}

func TestInstanceGroupManagerUpsertPreservesCreatedAt(t *testing.T) {
	m := newTestMock()

	m.UpsertInstanceGroupManagerGCP(InstanceGroupManager{Name: "u", Zone: "z1", TargetSize: 2})
	first, ok := m.GetInstanceGroupManagerGCP("", "z1", "u")
	require.True(t, ok)

	// A second upsert (e.g. a node-pool resize reconcile) updates targetSize but
	// keeps the original creation timestamp.
	m.UpsertInstanceGroupManagerGCP(InstanceGroupManager{Name: "u", Zone: "z1", TargetSize: 7})
	second, ok := m.GetInstanceGroupManagerGCP("", "z1", "u")
	require.True(t, ok)

	assert.Equal(t, 7, second.TargetSize)
	assert.Equal(t, first.CreatedAt, second.CreatedAt)
}

func TestAllInstanceGroupManagers(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Name: "a", Zone: "z1", TargetSize: 1}))
	require.NoError(t, m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Name: "b", Zone: "z2", TargetSize: 1}))

	assert.Len(t, m.AllInstanceGroupManagersGCP(""), 2)
}

// TestInstanceGroupManagerSharesGroupNames checks that a managed group and the
// load balancer's unmanaged groups and backend services see each other, also after
// a restore from a snapshot whose load balancer section has no managed groups.
func TestInstanceGroupManagerSharesGroupNames(t *testing.T) {
	const zone, group = "us-central1-a", "zones/us-central1-a/instanceGroups/web"

	ctx := context.Background()
	web := InstanceGroupManager{Name: "web", Zone: zone, TargetSize: 1}
	unmanaged := func(name string) lbdriver.GCPResource {
		return lbdriver.GCPResource{Collection: lbdriver.GCPInstanceGroupCollection, Scope: zone, Name: name}
	}

	src := newTestMock()
	src.SetInstanceGroups(loadbalancer.New(src.opts))
	require.NoError(t, src.CreateInstanceGroupManagerGCP(web))

	data, err := src.Snapshot(ctx, false)
	require.NoError(t, err)

	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	m.SetInstanceGroups(lb)
	require.NoError(t, m.Restore(ctx, data))

	assert.True(t, cerrors.IsAlreadyExists(lb.PutGCPResource(ctx, unmanaged("web"))))
	require.NoError(t, lb.PutGCPResource(ctx, unmanaged("plain")))
	assert.True(t, cerrors.IsAlreadyExists(m.CreateInstanceGroupManagerGCP(InstanceGroupManager{Name: "plain", Zone: zone})))

	bs := lbdriver.TargetGroupConfig{Name: "bs", Tags: map[string]string{
		lbdriver.GCPBackendServiceBackendsTag: `[{"group":"` + group + `"}]`,
	}}
	_, err = lb.CreateTargetGroup(ctx, bs)
	require.NoError(t, err)
	assert.True(t, cerrors.IsFailedPrecondition(m.DeleteUnusedInstanceGroupManagerGCP("", zone, "web")))

	// GKE removes the group of a deleted node pool even when it is in use.
	require.NoError(t, m.DeleteInstanceGroupManagerGCP("", zone, "web"))
	assert.True(t, cerrors.IsNotFound(m.DeleteUnusedInstanceGroupManagerGCP("", zone, "web")))
	require.NoError(t, m.CreateInstanceGroupManagerGCP(web))

	m.UpsertInstanceGroupManagerGCP(InstanceGroupManager{Name: "pool", Zone: zone})
	assert.True(t, cerrors.IsAlreadyExists(lb.PutGCPResource(ctx, unmanaged("pool"))))
	require.NoError(t, m.DeleteUnusedInstanceGroupManagerGCP("", zone, "pool"))
	require.NoError(t, lb.PutGCPResource(ctx, unmanaged("pool")))
}
