package loadbalancer

import (
	"context"
	"strconv"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	groupProject = "group-project"
	groupZone    = "us-central1-a"
	groupRegion  = "us-central1"
)

func groupCtx() context.Context {
	return scope.WithProject(context.Background(), groupProject)
}

// backendService is a backend service named name with one backend.
func backendService(name, group string) driver.TargetGroupConfig {
	return driver.TargetGroupConfig{Name: "global-" + name, Tags: map[string]string{
		driver.GCPBackendServiceNameTag:     name,
		driver.GCPBackendServiceBackendsTag: `[{"group":"` + group + `"}]`,
	}}
}

func TestManagedInstanceGroupNameIsUnique(t *testing.T) {
	m := newTestMock()
	ctx := groupCtx()

	require.NoError(t, m.PutGCPResource(ctx, driver.GCPResource{Collection: collInstanceGroups, Scope: groupZone, Name: "web"}))
	require.NoError(t, m.PutGCPResource(ctx, driver.GCPResource{Collection: collRegionGroups, Scope: groupRegion, Name: "web"}))
	require.NoError(t, m.PutGCPResource(ctx, driver.GCPResource{Collection: collInstanceGroups, Scope: groupRegion, Name: "alt"}))

	for _, taken := range [][2]string{{groupZone, "web"}, {groupRegion, "web"}, {groupRegion, "alt"}} {
		err := m.ClaimGCPManagedInstanceGroup(groupProject, taken[0], taken[1])
		assert.True(t, cerrors.IsAlreadyExists(err), "claim %v = %v, want AlreadyExists", taken, err)
	}

	// Another zone and another project are other names.
	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, "us-central1-b", "web"))
	require.NoError(t, m.ClaimGCPManagedInstanceGroup("other-project", groupZone, "web"))

	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig"))
	err := m.PutGCPResource(ctx, driver.GCPResource{Collection: collInstanceGroups, Scope: groupZone, Name: "mig"})
	assert.True(t, cerrors.IsAlreadyExists(err), "unmanaged insert over a managed group = %v", err)
	assert.True(t, cerrors.IsInvalidArgument(m.DeleteGCPResource(ctx, collInstanceGroups, groupZone, "mig")))
}

func TestManagedInstanceGroupRetire(t *testing.T) {
	m := newTestMock()
	ctx := groupCtx()
	group := "projects/" + groupProject + "/zones/" + groupZone + "/instanceGroups/mig"

	assert.True(t, cerrors.IsNotFound(m.RetireGCPManagedInstanceGroup(groupProject, groupZone, "mig")))
	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig"))
	m.SetGCPManagedInstanceGroup(groupProject, groupZone, "mig", true)

	bs, err := m.CreateTargetGroup(ctx, backendService("bs", group))
	require.NoError(t, err)

	err = m.RetireGCPManagedInstanceGroup(groupProject, groupZone, "mig")
	require.True(t, cerrors.IsFailedPrecondition(err), "retire a used group = %v", err)
	assert.Equal(t, "The instance_group_manager resource 'mig' is already being used by 'bs'", cerrors.Message(err))

	require.NoError(t, m.DeleteTargetGroup(ctx, bs.ARN))
	require.NoError(t, m.RetireGCPManagedInstanceGroup(groupProject, groupZone, "mig"))

	// The name stays taken and the group unusable until the delete is recorded.
	assert.True(t, cerrors.IsNotFound(m.RetireGCPManagedInstanceGroup(groupProject, groupZone, "mig")))
	assert.True(t, cerrors.IsAlreadyExists(m.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig")))

	_, err = m.CreateTargetGroup(ctx, backendService("late", group))
	assert.True(t, cerrors.IsInvalidArgument(err), "backend on a retiring group = %v", err)

	m.SetGCPManagedInstanceGroup(groupProject, groupZone, "mig", false)
	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig"))
	m.SetGCPManagedInstanceGroup(groupProject, groupZone, "mig", true)
}

func TestBackendServicePatchChecksNewGroups(t *testing.T) {
	m := newTestMock()
	ctx := groupCtx()
	group := "projects/" + groupProject + "/zones/" + groupZone + "/instanceGroups/mig"

	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig"))
	m.SetGCPManagedInstanceGroup(groupProject, groupZone, "mig", true)
	bs, err := m.CreateTargetGroup(ctx, backendService("bs", group))
	require.NoError(t, err)

	setBackend := func(ref string) error {
		return m.PatchGCPBackendService(ctx, bs.Name, func(tg *driver.TargetGroupInfo) {
			tg.Tags[driver.GCPBackendServiceBackendsTag] = `[{"group":"` + ref + `"}]`
		})
	}

	for _, ref := range []string{group + "-gone", "projects/other-project/zones/" + groupZone + "/instanceGroups/mig"} {
		assert.True(t, cerrors.IsInvalidArgument(setBackend(ref)), "patch to %s", ref)
	}

	// A refused patch leaves the backends as they were.
	assert.True(t, cerrors.IsFailedPrecondition(m.RetireGCPManagedInstanceGroup(groupProject, groupZone, "mig")))

	// A patch of another field is not held up by a group GKE has removed.
	m.SetGCPManagedInstanceGroup(groupProject, groupZone, "mig", false)
	require.NoError(t, m.PatchGCPBackendService(ctx, bs.Name, func(tg *driver.TargetGroupInfo) { tg.Port = 81 }))
}

// TestInstanceGroupConcurrentWrites races each check of the group names and of
// their users against the write it guards.
func TestInstanceGroupConcurrentWrites(t *testing.T) {
	m := newTestMock()
	ctx := groupCtx()

	race := func(a, b func() error) (errA, errB error) {
		var wg sync.WaitGroup

		wg.Add(2)

		go func() { defer wg.Done(); errA = a() }()
		go func() { defer wg.Done(); errB = b() }()

		wg.Wait()

		return errA, errB
	}

	for i := range 200 {
		name := "g" + strconv.Itoa(i)
		group := "projects/" + groupProject + "/zones/" + groupZone + "/instanceGroups/" + name
		unmanaged := driver.GCPResource{Collection: collInstanceGroups, Scope: groupZone, Name: name}

		claimErr, putErr := race(
			func() error { return m.ClaimGCPManagedInstanceGroup(groupProject, groupZone, name) },
			func() error { return m.PutGCPResource(ctx, unmanaged) })
		require.NotEqual(t, claimErr == nil, putErr == nil, "%s: claim = %v, unmanaged insert = %v, want one winner", name, claimErr, putErr)

		remove := func() error { return m.DeleteGCPResource(ctx, collInstanceGroups, groupZone, name) }
		if claimErr == nil {
			remove = func() error { return m.RetireGCPManagedInstanceGroup(groupProject, groupZone, name) }
		}

		removeErr, useErr := race(remove, func() error {
			_, err := m.CreateTargetGroup(ctx, backendService("bs-"+name, group))
			return err
		})
		require.NotEqual(t, removeErr == nil, useErr == nil, "%s: delete = %v, backend service = %v, want one winner", name, removeErr, useErr)
	}
}

// anyManager reads a manager for every managed instance group.
type anyManager struct{}

func (anyManager) GetInstanceGroupManagerGCP(_ context.Context, _, _, name string) (*computedriver.GCPInstanceGroupManager, error) {
	return &computedriver.GCPInstanceGroupManager{Name: name}, nil
}

func TestManagedInstanceGroupCollections(t *testing.T) {
	m := newTestMock()
	ctx := groupCtx()
	m.SetInstanceGroupManagers(anyManager{})
	require.NoError(t, m.RegisterGCPManagedInstanceGroup(groupProject, groupZone, "zonal"))
	require.NoError(t, m.RegisterGCPManagedInstanceGroup(groupProject, groupRegion, "regional"))

	_, err := m.GetGCPResource(ctx, collRegionGroups, groupZone, "zonal")
	assert.True(t, cerrors.IsNotFound(err))

	groups, err := m.ListGCPResources(ctx, collRegionGroups, groupZone)
	require.NoError(t, err)
	assert.Empty(t, groups)

	for _, tc := range []struct{ collection, location, name string }{
		{collInstanceGroups, groupZone, "zonal"},
		{collInstanceGroups, groupRegion, "regional"},
		{collRegionGroups, groupRegion, "regional"},
	} {
		group, err := m.GetGCPResource(ctx, tc.collection, tc.location, tc.name)
		require.NoError(t, err)
		assert.Equal(t, tc.name, group.Name)

		list, err := m.ListGCPResources(ctx, tc.collection, tc.location)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, *group, list[0])
	}
}

func TestManagedInstanceGroupMembersAreFixed(t *testing.T) {
	m := newTestMock()
	ctx := groupCtx()
	m.SetInstanceGroupManagers(anyManager{})

	require.NoError(t, m.PutGCPResource(ctx, driver.GCPResource{Collection: collInstanceGroups, Scope: groupZone, Name: "web"}))
	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig"))
	m.SetGCPManagedInstanceGroup(groupProject, groupZone, "mig", true)
	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, groupRegion, "rmig"))
	m.SetGCPManagedInstanceGroup(groupProject, groupRegion, "rmig", true)

	update := func(collection, location, name string) error {
		return m.UpdateGCPResource(ctx, collection, location, name, func(res *driver.GCPResource) {
			res.Body = map[string]any{driver.GCPInstanceGroupMembersKey: []any{}}
		})
	}

	require.NoError(t, update(collInstanceGroups, groupZone, "web"))

	err := update(collInstanceGroups, groupZone, "mig")
	require.True(t, cerrors.IsInvalidArgument(err), "managed zonal group = %v", err)
	assert.Equal(t, "Cannot modify instances in instance group 'mig' because it is managed by an instance group manager.",
		cerrors.Message(err))
	assert.True(t, cerrors.IsInvalidArgument(update(collRegionGroups, groupRegion, "rmig")))
	assert.True(t, cerrors.IsNotFound(update(collInstanceGroups, groupZone, "gone")))
}

func TestCheckBackendGroup(t *testing.T) {
	m := newTestMock()
	ctx := groupCtx()
	project := "projects/" + groupProject

	require.NoError(t, m.PutGCPResource(ctx, driver.GCPResource{Collection: collInstanceGroups, Scope: groupZone, Name: "web"}))
	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig"))
	m.SetGCPManagedInstanceGroup(groupProject, groupZone, "mig", true)
	require.NoError(t, m.ClaimGCPManagedInstanceGroup(groupProject, groupRegion, "rmig"))
	m.SetGCPManagedInstanceGroup(groupProject, groupRegion, "rmig", true)

	for _, ref := range []string{
		"", "not-a-group", "zones/" + groupZone + "/instanceGroups/web", project + "/zones/" + groupZone + "/instanceGroups/mig",
		project + "/regions/" + groupRegion + "/instanceGroups/rmig",
	} {
		assert.NoError(t, m.checkBackendGroup(ctx, 0, ref), ref)
	}

	for ref, noun := range map[string]string{
		project + "/zones/" + groupZone + "/instanceGroups/gone":       "instance_group",
		project + "/zones/" + groupRegion + "/instanceGroups/rmig":     "instance_group",
		"projects/other/zones/" + groupZone + "/instanceGroups/web":    "instance_group",
		project + "/zones/" + groupZone + "/networkEndpointGroups/mig": "network_endpoint_group",
	} {
		err := m.checkBackendGroup(ctx, 2, ref)
		require.True(t, cerrors.IsInvalidArgument(err), "%s = %v", ref, err)
		assert.Equal(t, "Invalid value for field 'resource.backends[2].group': '"+ref+"'. The referenced "+noun+
			" resource cannot be found.", cerrors.Message(err))
	}
}

func TestManagedInstanceGroupSnapshot(t *testing.T) {
	ctx := context.Background()
	src, dst := newTestMock(), newTestMock()

	require.NoError(t, src.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig"))

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)
	require.NoError(t, dst.Restore(ctx, data))

	assert.True(t, cerrors.IsAlreadyExists(dst.ClaimGCPManagedInstanceGroup(groupProject, groupZone, "mig")))
}

type oneManager struct{}

func (oneManager) GetInstanceGroupManagerGCP(
	_ context.Context, _, scope, name string,
) (*computedriver.GCPInstanceGroupManager, error) {
	return &computedriver.GCPInstanceGroupManager{Name: name, Zone: scope}, nil
}

// The update callback of a managed group runs under the group lock, as the
// callback of a stored group runs under its store's.
func TestManagedGroupUpdateCallbackIsLocked(t *testing.T) {
	const zone = "us-central1-a"

	m := newTestMock()
	m.SetInstanceGroupManagers(oneManager{})
	require.NoError(t, m.RegisterGCPManagedInstanceGroup(m.project(context.Background()), zone, "web"))

	var called bool

	_ = m.UpdateGCPResource(context.Background(), collInstanceGroups, zone, "web", func(*driver.GCPResource) {
		called = true

		if m.groupMu.TryLock() {
			m.groupMu.Unlock()
			t.Error("the callback ran without the group lock")
		}
	})
	assert.True(t, called)
}
