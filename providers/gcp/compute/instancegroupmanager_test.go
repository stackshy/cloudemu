package compute

import (
	"context"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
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

	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "a", Zone: "us-central1-a", TargetSize: 1}))

	err := m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "a", Zone: "us-central1-a"})
	require.Error(t, err)
	assert.True(t, cerrors.IsAlreadyExists(err))

	// Same name in another zone is allowed.
	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "a", Zone: "us-central1-b", TargetSize: 1}))

	assert.True(t, cerrors.IsInvalidArgument(m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Zone: "us-central1-a"})))
	assert.True(t, cerrors.IsInvalidArgument(m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "x"})))
}

func TestInstanceGroupManagerResize(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "g", Zone: "us-central1-a", TargetSize: 1}))

	require.NoError(t, m.ResizeInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "g", 5))

	got, err := m.GetInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "g")
	require.NoError(t, err)
	assert.Equal(t, 5, got.TargetSize)

	assert.True(t, cerrors.IsNotFound(m.ResizeInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "missing", 2)))
	assert.True(t, cerrors.IsInvalidArgument(m.ResizeInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "g", -1)))
}

func TestInstanceGroupManagerUpsertPreservesCreatedAt(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.UpsertInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "u", Zone: "us-central1-a", TargetSize: 2}))
	first, err := m.GetInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "u")
	require.NoError(t, err)

	// A second upsert (e.g. a node-pool resize reconcile) updates targetSize but
	// keeps the original creation timestamp.
	require.NoError(t, m.UpsertInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "u", Zone: "us-central1-a", TargetSize: 7}))
	second, err := m.GetInstanceGroupManagerGCP(t.Context(), "", "us-central1-a", "u")
	require.NoError(t, err)

	assert.Equal(t, 7, second.TargetSize)
	assert.Equal(t, first.CreatedAt, second.CreatedAt)
}

func TestAllInstanceGroupManagers(t *testing.T) {
	m := newTestMock()

	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "a", Zone: "us-central1-a", TargetSize: 1}))
	require.NoError(t, m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{Name: "b", Zone: "us-central1-b", TargetSize: 1}))

	all, err := m.AllInstanceGroupManagersGCP(t.Context(), "")
	require.NoError(t, err)
	assert.Len(t, all, 2)
}

// TestInstanceGroupManagerSharesGroupNames checks that a managed group and the
// load balancer's unmanaged groups and backend services see each other, also after
// a restore of both from their snapshots.
func TestInstanceGroupManagerSharesGroupNames(t *testing.T) {
	const zone, group = "us-central1-a", "zones/us-central1-a/instanceGroups/web"

	ctx := context.Background()
	web := driver.GCPInstanceGroupManager{Name: "web", Zone: zone, TargetSize: 1}
	unmanaged := func(name string) lbdriver.GCPResource {
		return lbdriver.GCPResource{Collection: lbdriver.GCPInstanceGroupCollection, Scope: zone, Name: name}
	}

	src := newTestMock()
	srcLB := loadbalancer.New(src.opts)
	src.SetInstanceGroups(srcLB)
	require.NoError(t, src.UpsertInstanceGroupManagerGCP(ctx, web))

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	lbData, err := snapshottest.Take(ctx, srcLB, snapshot.Options{})
	require.NoError(t, err)

	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	m.SetInstanceGroups(lb)
	require.NoError(t, m.Restore(ctx, data))
	require.NoError(t, lb.Restore(ctx, lbData))

	assert.True(t, cerrors.IsAlreadyExists(lb.PutGCPResource(ctx, unmanaged("web"))))
	require.NoError(t, lb.PutGCPResource(ctx, unmanaged("plain")))
	assert.True(t, cerrors.IsAlreadyExists(m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "plain", Zone: zone})))

	bs := lbdriver.TargetGroupConfig{Name: "bs", Tags: map[string]string{
		lbdriver.GCPBackendServiceBackendsTag: `[{"group":"` + group + `"}]`,
	}}
	_, err = lb.CreateTargetGroup(ctx, bs)
	require.NoError(t, err)
	assert.True(t, cerrors.IsFailedPrecondition(m.DeleteInstanceGroupManagerGCP(ctx, "", zone, "web")))

	// GKE removes the group of a deleted node pool even when it is in use.
	require.NoError(t, m.DeleteNodeGroupGCP(ctx, "", zone, "web"))
	assert.True(t, cerrors.IsNotFound(m.DeleteInstanceGroupManagerGCP(ctx, "", zone, "web")))
	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, web))

	require.NoError(t, m.UpsertInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "pool", Zone: zone}))
	assert.True(t, cerrors.IsAlreadyExists(lb.PutGCPResource(ctx, unmanaged("pool"))))
	require.NoError(t, m.DeleteInstanceGroupManagerGCP(ctx, "", zone, "pool"))
	require.NoError(t, lb.PutGCPResource(ctx, unmanaged("pool")))
}

// claimHook runs afterClaim once a managed group has claimed its name, between
// the claim and the store of its manager, afterRegister between the two steps of
// an upsert, and beforeFree and afterFree once around the free of a name.
type claimHook struct {
	*loadbalancer.Mock
	afterClaim    func()
	afterRegister func()
	beforeFree    func()
	afterFree     func()
}

func (h *claimHook) RegisterGCPManagedInstanceGroup(project, scope, name string) error {
	err := h.Mock.RegisterGCPManagedInstanceGroup(project, scope, name)
	if run := h.afterRegister; err == nil && run != nil {
		h.afterRegister = nil
		run()
	}

	return err
}

func (h *claimHook) SetGCPManagedInstanceGroup(project, scope, name string, exists bool) {
	if run := h.beforeFree; !exists && run != nil {
		h.beforeFree = nil
		run()
	}

	h.Mock.SetGCPManagedInstanceGroup(project, scope, name, exists)

	if run := h.afterFree; !exists && run != nil {
		h.afterFree = nil
		run()
	}
}

// racing starts call while another call is half done. It gives a call that
// nothing holds back the time to finish inside that window. done must have room
// for the result.
func racing(done chan error, call func() error) {
	go func() { done <- call() }()

	select {
	case err := <-done:
		done <- err
	case <-time.After(50 * time.Millisecond):
	}
}

// A MIG is stored exactly while its name is registered, whatever runs during an
// upsert or a delete.
func TestInstanceGroupManagerUpsertAndDeleteKeepTheName(t *testing.T) {
	const zone = "us-central1-a"

	ctx := context.Background()
	pool := driver.GCPInstanceGroupManager{Name: "pool", Zone: zone, TargetSize: 1}

	for name, tc := range map[string]struct {
		run    func(*testing.T, *Mock, *claimHook, chan error)
		stored bool
	}{
		"delete during an upsert": {run: func(t *testing.T, m *Mock, hook *claimHook, done chan error) {
			hook.afterRegister = func() {
				racing(done, func() error { return m.DeleteNodeGroupGCP(ctx, "", zone, "pool") })
			}
			require.NoError(t, m.UpsertInstanceGroupManagerGCP(ctx, pool))
			require.NoError(t, <-done)
		}},
		"upsert between the removal and the free": {stored: true, run: func(t *testing.T, m *Mock, hook *claimHook, done chan error) {
			hook.beforeFree = func() {
				racing(done, func() error { return m.UpsertInstanceGroupManagerGCP(ctx, pool) })
			}
			require.NoError(t, m.DeleteNodeGroupGCP(ctx, "", zone, "pool"))
			require.NoError(t, <-done)
		}},
		"unmanaged group takes the freed name before the upsert": {run: func(t *testing.T, m *Mock, hook *claimHook, done chan error) {
			hook.beforeFree = func() {
				racing(done, func() error { return m.UpsertInstanceGroupManagerGCP(ctx, pool) })
			}
			hook.afterFree = func() {
				require.NoError(t, hook.PutGCPResource(ctx, lbdriver.GCPResource{
					Collection: lbdriver.GCPInstanceGroupCollection, Scope: zone, Name: "pool",
				}))
			}
			require.NoError(t, m.DeleteNodeGroupGCP(ctx, "", zone, "pool"))

			// The upsert may win the name or lose it, but never stores a MIG without it.
			if err := <-done; err != nil {
				assert.True(t, cerrors.IsAlreadyExists(err), "upsert: %v", err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			lb := loadbalancer.New(m.opts)
			hook := &claimHook{Mock: lb}
			m.SetInstanceGroups(hook)
			require.NoError(t, m.UpsertInstanceGroupManagerGCP(ctx, pool))

			tc.run(t, m, hook, make(chan error, 1))

			_, err := m.GetInstanceGroupManagerGCP(ctx, "", zone, "pool")
			assert.Equal(t, tc.stored, err == nil, "manager: %v", err)
			assert.Equal(t, err == nil, lb.HasGCPManagedInstanceGroup(m.orDefault(""), zone, "pool"), "registered name")
			require.NoError(t, m.ValidateRestored(ctx))
		})
	}
}

// A create whose name an unmanaged group took since its claim stores no MIG.
func TestInstanceGroupManagerCreateThatLostItsName(t *testing.T) {
	const zone = "us-central1-a"

	ctx := context.Background()
	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	hook := &claimHook{Mock: lb}
	m.SetInstanceGroups(hook)

	web := driver.GCPInstanceGroupManager{Name: "web", Zone: zone, TargetSize: 1}
	hook.afterClaim = func() {
		require.NoError(t, m.UpsertInstanceGroupManagerGCP(ctx, web))
		require.NoError(t, m.DeleteNodeGroupGCP(ctx, "", zone, "web"))
		require.NoError(t, lb.PutGCPResource(ctx, lbdriver.GCPResource{
			Collection: lbdriver.GCPInstanceGroupCollection, Scope: zone, Name: "web",
		}))
	}

	err := m.CreateInstanceGroupManagerGCP(ctx, web)
	assert.True(t, cerrors.IsAlreadyExists(err), "create: %v", err)

	_, err = m.GetInstanceGroupManagerGCP(ctx, "", zone, "web")
	assert.True(t, cerrors.IsNotFound(err), "manager: %v", err)
}

func TestInstanceGroupManagerUpsertRefusesRetiringGroup(t *testing.T) {
	const zone = "us-central1-a"

	ctx := context.Background()
	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	m.SetInstanceGroups(lb)

	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: zone, TargetSize: 1}))
	require.NoError(t, lb.RetireGCPManagedInstanceGroup(m.orDefault(""), zone, "web"))

	err := m.UpsertInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: zone, TargetSize: 5})
	assert.Equal(t, cerrors.Aborted, cerrors.GetCode(err), "upsert: %v", err)

	got, err := m.GetInstanceGroupManagerGCP(ctx, "", zone, "web")
	require.NoError(t, err)
	assert.Equal(t, 1, got.TargetSize)

	_, err = lb.CreateTargetGroup(ctx, backendOf("zones/"+zone+"/instanceGroups/web"))
	assert.True(t, cerrors.IsInvalidArgument(err), "backend service: %v", err)
}

func (h *claimHook) ClaimGCPManagedInstanceGroup(project, scope, name string) error {
	err := h.Mock.ClaimGCPManagedInstanceGroup(project, scope, name)
	if err == nil && h.afterClaim != nil {
		h.afterClaim()
	}

	return err
}

func backendOf(group string) lbdriver.TargetGroupConfig {
	return lbdriver.TargetGroupConfig{Name: "bs", Tags: map[string]string{
		lbdriver.GCPBackendServiceBackendsTag: `[{"group":"` + group + `"}]`,
	}}
}

func TestInstanceGroupManagerClaimIsNotUsableBeforeStore(t *testing.T) {
	const zone = "us-central1-a"

	ctx := context.Background()
	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	hook := &claimHook{Mock: lb}
	m.SetInstanceGroups(hook)

	require.NoError(t, m.CreateInstanceTemplateGCP(ctx, driver.GCPInstanceTemplate{Name: "it"}))

	var during error

	hook.afterClaim = func() {
		require.NoError(t, m.DeleteInstanceTemplateGCP(ctx, "", "", "it"))
		_, during = lb.CreateTargetGroup(ctx, backendOf("zones/"+zone+"/instanceGroups/web"))
	}

	err := m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{
		Name: "web", Zone: zone, InstanceTemplate: "global/instanceTemplates/it",
	})
	assert.True(t, cerrors.IsNotFound(err), "create: %v", err)
	assert.True(t, cerrors.IsInvalidArgument(during), "backend service during the create: %v", during)
}

func TestInstanceGroupManagerCleanupKeepsAnotherClaim(t *testing.T) {
	const zone = "us-central1-a"

	ctx := context.Background()
	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	hook := &claimHook{Mock: lb}
	m.SetInstanceGroups(hook)

	hook.afterClaim = func() {
		require.NoError(t, m.DeleteNodeGroupGCP(ctx, "", zone, "web"))
	}

	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: zone}))
	require.NoError(t, m.DeleteInstanceGroupManagerGCP(ctx, "", zone, "web"))
}

func TestInstanceGroupManagerUpsertKeepsUnmanagedName(t *testing.T) {
	const zone = "us-central1-a"

	ctx := context.Background()
	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	m.SetInstanceGroups(lb)
	lb.SetInstanceGroupManagers(m)

	require.NoError(t, lb.PutGCPResource(ctx, lbdriver.GCPResource{
		Collection: lbdriver.GCPInstanceGroupCollection, Scope: zone, Name: "web",
	}))
	err := m.UpsertInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: zone, TargetSize: 1})
	assert.True(t, cerrors.IsAlreadyExists(err), "upsert: %v", err)

	groups, err := lb.ListGCPResources(ctx, lbdriver.GCPInstanceGroupCollection, zone)
	require.NoError(t, err)
	assert.Len(t, groups, 1)
}

// A node pool's upsert leaves a MIG no node pool made.
func TestNodePoolUpsertKeepsAnotherCallersGroup(t *testing.T) {
	const zone = "us-central1-a"

	ctx := context.Background()
	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	m.SetInstanceGroups(lb)

	mine := driver.GCPInstanceGroupManager{Name: "web", Zone: zone, TargetSize: 3, NodePool: true}
	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, mine))

	err := m.UpsertInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: zone, TargetSize: 5})
	assert.True(t, cerrors.IsAlreadyExists(err), "upsert: %v", err)

	got, err := m.GetInstanceGroupManagerGCP(ctx, "", zone, "web")
	require.NoError(t, err)
	assert.Equal(t, 3, got.TargetSize)
	assert.False(t, got.NodePool, "a caller cannot mark its group as a node pool's")
}

func TestNodeGroupCleanupKeepsComputeReplacement(t *testing.T) {
	ctx, m := t.Context(), newTestMock()
	lb := loadbalancer.New(m.opts)
	m.SetInstanceGroups(lb)

	group := driver.GCPInstanceGroupManager{Name: "pool", Zone: testZone}
	require.NoError(t, m.UpsertInstanceGroupManagerGCP(ctx, group))
	require.NoError(t, m.DeleteInstanceGroupManagerGCP(ctx, "", testZone, group.Name))
	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, group))

	require.NoError(t, m.DeleteNodeGroupGCP(ctx, "", testZone, group.Name))
	got, err := m.GetInstanceGroupManagerGCP(ctx, "", testZone, group.Name)
	require.NoError(t, err)
	assert.False(t, got.NodePool)
	assert.True(t, lb.HasGCPManagedInstanceGroup(m.opts.ProjectID, testZone, group.Name))
}

func TestManagedInstanceGroupUpdateAndHealth(t *testing.T) {
	const zone, ref = "us-central1-a", "zones/us-central1-a/instanceGroups/web"

	ctx := context.Background()
	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	m.SetInstanceGroups(lb)
	lb.SetInstanceGroupManagers(m)

	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: zone, TargetSize: 2}))

	var size int

	err := lb.UpdateGCPResource(ctx, lbdriver.GCPInstanceGroupCollection, zone, "web", func(res *lbdriver.GCPResource) {
		size, _ = res.Body["size"].(int)
		res.Body[lbdriver.GCPInstanceGroupMembersKey] = []string{"i"}
	})
	assert.True(t, cerrors.IsInvalidArgument(err), "update: %v", err)
	assert.Equal(t, 2, size, "the callback gets the group as it reads")

	healthy, err := lb.GetGCPGroupHealth(ctx, ref)
	require.NoError(t, err)
	assert.Equal(t, []string{ref}, healthy)

	require.NoError(t, m.ResizeInstanceGroupManagerGCP(ctx, "", zone, "web", 0))

	healthy, err = lb.GetGCPGroupHealth(ctx, ref)
	require.NoError(t, err)
	assert.Empty(t, healthy)
}

func TestRestoreRefusesManagedGroupWithoutItsName(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	lb := loadbalancer.New(m.opts)
	m.SetInstanceGroups(lb)

	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: "us-central1-a"}))
	require.NoError(t, m.ValidateRestored(ctx))

	m.SetInstanceGroups(loadbalancer.New(m.opts))
	assert.True(t, cerrors.IsFailedPrecondition(m.ValidateRestored(ctx)))
}

// An update runs edit with no lock held, so edit can call methods that take the
// template lock.
func TestInstanceGroupManagerUpdateEditHoldsNoTemplateLock(t *testing.T) {
	const zone = "us-central1-a"

	ctx := context.Background()
	m := newTestMock()
	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: zone}))

	done := make(chan error, 1)

	go func() {
		done <- m.UpdateInstanceGroupManagerGCP(ctx, "", zone, "web",
			func(cur driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error) {
				cur.TargetSize = 2

				return cur, m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "other", Zone: zone})
			})
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("update deadlocked in edit")
	}
}

func TestInstanceGroupManagerEditRetriesAfterTemplateReplacement(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	for _, name := range []string{"old", "new"} {
		require.NoError(t, m.CreateInstanceTemplateGCP(ctx, driver.GCPInstanceTemplate{Name: name}))
	}
	require.NoError(t, m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{
		Name: "web", Zone: testZone, InstanceTemplate: "old",
	}))

	edits := 0
	err := m.UpdateInstanceGroupManagerGCP(ctx, "", testZone, "web",
		func(cur driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error) {
			edits++
			if edits == 1 {
				require.NoError(t, m.UpdateInstanceGroupManagerGCP(ctx, "", testZone, "web",
					func(other driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error) {
						other.InstanceTemplate = "new"
						return other, nil
					}))
				require.NoError(t, m.DeleteInstanceTemplateGCP(ctx, "", "", "old"))
			}

			cur.BaseInstanceName = "vm"
			return cur, nil
		})
	require.NoError(t, err)
	assert.Equal(t, 2, edits)
	got, err := m.GetInstanceGroupManagerGCP(ctx, "", testZone, "web")
	require.NoError(t, err)
	assert.Equal(t, "new", got.InstanceTemplate)
	assert.Equal(t, "vm", got.BaseInstanceName)
}

func TestBundleRestoresManagedGroupNames(t *testing.T) {
	ctx := t.Context()
	src := newTestMock()
	srcLB := loadbalancer.New(src.opts)
	// The two services saved their state independently, without a registration.
	require.NoError(t, src.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "web", Zone: testZone}))

	for _, conflict := range []bool{false, true} {
		if conflict {
			require.NoError(t, srcLB.PutGCPResource(ctx, lbdriver.GCPResource{
				Collection: lbdriver.GCPInstanceGroupCollection, Scope: testZone, Name: "web",
			}))
		}
		bundle, err := persisttest.Save(ctx, persist.Services{"gce": src, "lb": srcLB}, persist.Options{})
		require.NoError(t, err)

		dst := newTestMock()
		lb := loadbalancer.New(dst.opts)
		dst.SetInstanceGroups(lb)
		lb.SetInstanceGroupManagers(dst)
		err = persisttest.Load(ctx, persist.Services{"gce": dst, "lb": lb}, bundle)
		if conflict {
			require.Error(t, err)
			assert.True(t, cerrors.IsAlreadyExists(err), "restore: %v", err)
			continue
		}
		require.NoError(t, err)
		require.NoError(t, dst.ValidateRestored(ctx))
		_, err = lb.GetGCPResource(ctx, lbdriver.GCPInstanceGroupCollection, testZone, "web")
		require.NoError(t, err)
		require.NoError(t, dst.DeleteInstanceGroupManagerGCP(ctx, "", testZone, "web"))
	}
}
