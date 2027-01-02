package gke

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stretchr/testify/require"
)

func int64Ptr(v int64) *int64 { return &v }

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(
		config.WithClock(fc),
		config.WithRegion("us-central1"),
		config.WithProjectID("mock-project"),
	)

	return New(opts, operations.New(opts.Clock, operations.Limits{}))
}

func TestCreateCluster(t *testing.T) {
	tests := []struct {
		name      string
		input     gkedriver.CreateClusterInput
		expectErr bool
	}{
		{
			name: "minimal",
			input: gkedriver.CreateClusterInput{
				Name:     "prod",
				Location: "us-central1",
			},
		},
		{
			name: "with explicit node pool",
			input: gkedriver.CreateClusterInput{
				Name:     "with-np",
				Location: "us-central1",
				NodePools: []gkedriver.NodePoolSpec{
					{Name: "primary", InitialNodeCount: int64Ptr(3), MachineType: "e2-standard-4"},
				},
			},
		},
		{
			name:      "missing name",
			input:     gkedriver.CreateClusterInput{Location: "us-central1"},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			c, op, err := m.CreateCluster(context.Background(), &tc.input)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertEqual(t, tc.input.Name, c.Name)
			assertEqual(t, "RUNNING", c.Status)
			assertEqual(t, "DONE", op.Status)

			if len(c.NodePoolNames) == 0 {
				t.Fatal("expected at least one node pool")
			}
		})
	}
}

func TestClusterDuplicateRejected(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "p1", Location: "us-central1"})
	requireNoError(t, err)

	if _, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "p1", Location: "us-central1"}); err == nil {
		t.Fatal("expected AlreadyExists error on duplicate cluster")
	}
}

func TestGetListUpdateDeleteCluster(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "alpha", Location: "us-central1"})
	requireNoError(t, err)

	got, err := m.GetCluster(ctx, "us-central1", "alpha")
	requireNoError(t, err)
	assertEqual(t, "alpha", got.Name)

	if _, err := m.GetCluster(ctx, "us-central1", "missing"); err == nil {
		t.Fatal("expected NotFound for missing cluster")
	}

	clusters, err := m.ListClusters(ctx, "-")
	requireNoError(t, err)
	assertEqual(t, 1, len(clusters))

	_, err = m.UpdateCluster(ctx, "us-central1", "alpha", &gkedriver.UpdateClusterInput{
		LoggingService: "none",
		ResourceLabels: map[string]string{"env": "prod"},
	})
	requireNoError(t, err)

	got, _ = m.GetCluster(ctx, "us-central1", "alpha")
	assertEqual(t, "none", got.LoggingService)
	assertEqual(t, "prod", got.ResourceLabels["env"])

	_, err = m.DeleteCluster(ctx, "us-central1", "alpha")
	requireNoError(t, err)

	if _, err := m.GetCluster(ctx, "us-central1", "alpha"); err == nil {
		t.Fatal("expected NotFound after delete")
	}
}

func TestClusterSetters(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	loc, name := "us-central1", "tweaks"

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: name, Location: loc})
	requireNoError(t, err)

	if _, err := m.SetClusterLogging(ctx, loc, name, "logging.googleapis.com/kubernetes"); err != nil {
		t.Fatalf("SetClusterLogging: %v", err)
	}

	if _, err := m.SetClusterMonitoring(ctx, loc, name, "monitoring.googleapis.com/kubernetes"); err != nil {
		t.Fatalf("SetClusterMonitoring: %v", err)
	}

	if _, err := m.SetMasterAuth(ctx, loc, name, "admin"); err != nil {
		t.Fatalf("SetMasterAuth: %v", err)
	}

	if _, err := m.SetLegacyAbac(ctx, loc, name, true); err != nil {
		t.Fatalf("SetLegacyAbac: %v", err)
	}

	if _, err := m.SetNetworkPolicy(ctx, loc, name, gkedriver.NetworkPolicy{Provider: "CALICO", Enabled: true}); err != nil {
		t.Fatalf("SetNetworkPolicy: %v", err)
	}

	if _, err := m.SetMaintenancePolicy(ctx, loc, name, json.RawMessage(`{"window":{"dailyMaintenanceWindow":{"startTime":"03:00"}}}`)); err != nil {
		t.Fatalf("SetMaintenancePolicy: %v", err)
	}

	if _, err := m.SetResourceLabels(ctx, loc, name, map[string]string{"team": "core"}, labelFingerprint(nil)); err != nil {
		t.Fatalf("SetResourceLabels: %v", err)
	}

	if _, err := m.StartIPRotation(ctx, loc, name); err != nil {
		t.Fatalf("StartIPRotation: %v", err)
	}

	got, _ := m.GetCluster(ctx, loc, name)
	assertEqual(t, true, got.LegacyAbacEnabled)
	assertEqual(t, `{"enabled":true,"provider":"CALICO"}`, normalizeJSON(t, got.Extra["networkPolicy"]))
	assertEqual(t, `{"resourceVersion":"e3b0c442","window":{"dailyMaintenanceWindow":{"startTime":"03:00"}}}`,
		normalizeJSON(t, got.Extra["maintenancePolicy"]))
	assertEqual(t, "admin", got.MasterUsername)
	assertEqual(t, "core", got.ResourceLabels["team"])
	assertEqual(t, true, got.IPRotationActive)

	if _, err := m.CompleteIPRotation(ctx, loc, name); err != nil {
		t.Fatalf("CompleteIPRotation: %v", err)
	}

	got, _ = m.GetCluster(ctx, loc, name)
	assertEqual(t, false, got.IPRotationActive)
}

func TestNodePoolLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	loc, cName := "us-central1", "host"

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: cName, Location: loc})
	requireNoError(t, err)

	_, _, err = m.CreateNodePool(ctx, loc, cName, &gkedriver.NodePoolSpec{
		Name:             "extra",
		InitialNodeCount: int64Ptr(2),
		MachineType:      "e2-standard-4",
	})
	requireNoError(t, err)

	if _, _, err := m.CreateNodePool(ctx, loc, cName, &gkedriver.NodePoolSpec{Name: "extra"}); err == nil {
		t.Fatal("expected AlreadyExists on duplicate pool")
	}

	pool, err := m.GetNodePool(ctx, loc, cName, "extra")
	requireNoError(t, err)
	assertEqual(t, int64(2), pool.NodeCount)
	assertEqual(t, "e2-standard-4", pool.MachineType)

	pools, err := m.ListNodePools(ctx, loc, cName)
	requireNoError(t, err)

	if len(pools) != 2 {
		t.Fatalf("expected 2 pools (default + extra), got %d", len(pools))
	}

	if _, err := m.SetNodePoolSize(ctx, loc, cName, "extra", 5); err != nil {
		t.Fatalf("SetNodePoolSize: %v", err)
	}

	pool, _ = m.GetNodePool(ctx, loc, cName, "extra")
	assertEqual(t, int64(5), pool.NodeCount)

	if _, err := m.SetNodePoolAutoscaling(ctx, loc, cName, "extra", true, 1, 10); err != nil {
		t.Fatalf("SetNodePoolAutoscaling: %v", err)
	}

	pool, _ = m.GetNodePool(ctx, loc, cName, "extra")
	assertEqual(t, true, pool.AutoscalingOn)
	assertEqual(t, int64(1), pool.AutoscalingMin)
	assertEqual(t, int64(10), pool.AutoscalingMax)

	if _, err := m.SetNodePoolManagement(ctx, loc, cName, "extra", false, false); err != nil {
		t.Fatalf("SetNodePoolManagement: %v", err)
	}

	pool, _ = m.GetNodePool(ctx, loc, cName, "extra")
	assertEqual(t, false, pool.AutoUpgrade)
	assertEqual(t, false, pool.AutoRepair)

	if _, err := m.UpdateNodePool(ctx, loc, cName, "extra", &gkedriver.UpdateNodePoolInput{
		NodeVersion: "1.31.0-gke.0",
		MachineType: "e2-standard-8",
	}); err != nil {
		t.Fatalf("UpdateNodePool: %v", err)
	}

	pool, _ = m.GetNodePool(ctx, loc, cName, "extra")
	assertEqual(t, "1.31.0-gke.0", pool.Version)
	assertEqual(t, "e2-standard-8", pool.MachineType)

	if _, err := m.RollbackNodePool(ctx, loc, cName, "extra"); err != nil {
		t.Fatalf("RollbackNodePool: %v", err)
	}

	pool, _ = m.GetNodePool(ctx, loc, cName, "extra")
	assertEqual(t, true, pool.UpgradeRolledBack)

	if _, err := m.DeleteNodePool(ctx, loc, cName, "extra"); err != nil {
		t.Fatalf("DeleteNodePool: %v", err)
	}

	if _, err := m.GetNodePool(ctx, loc, cName, "extra"); err == nil {
		t.Fatal("expected NotFound after delete")
	}
}

func TestNodePoolErrorPaths(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, _, err := m.CreateNodePool(ctx, "us-central1", "missing", &gkedriver.NodePoolSpec{Name: "x"}); err == nil {
		t.Fatal("expected NotFound when cluster missing")
	}

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "host", Location: "us-central1"})
	requireNoError(t, err)

	if _, _, err := m.CreateNodePool(ctx, "us-central1", "host", &gkedriver.NodePoolSpec{}); err == nil {
		t.Fatal("expected InvalidArgument when name empty")
	}
}

// TestListNodePoolsMissingCluster covers a real-user e2e divergence found via
// black-box audit: ListNodePools on a cluster that doesn't exist used to
// answer an empty collection (200) instead of 404, unlike GetCluster,
// GetNodePool, CreateNodePool, and DeleteNodePool, which all correctly 404 on
// a missing cluster/pool. Real GKE 404s nodePools.list on a nonexistent
// cluster too.
func TestListNodePoolsMissingCluster(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.ListNodePools(ctx, "us-central1", "does-not-exist"); err == nil {
		t.Fatal("expected NotFound when listing node pools of a missing cluster")
	}

	// A real cluster's pools still list correctly once it exists.
	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "real", Location: "us-central1"})
	requireNoError(t, err)

	pools, err := m.ListNodePools(ctx, "us-central1", "real")
	requireNoError(t, err)

	if len(pools) != 1 {
		t.Fatalf("got %d pools, want 1 (default-pool)", len(pools))
	}
}

func TestOperations(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, op, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "p", Location: "us-central1"})
	requireNoError(t, err)

	got, err := m.GetOperation(ctx, "us-central1", op.Name)
	requireNoError(t, err)
	assertEqual(t, op.Name, got.Name)
	assertEqual(t, "DONE", got.Status)

	ops, err := m.ListOperations(ctx, "us-central1")
	requireNoError(t, err)

	if len(ops) == 0 {
		t.Fatal("expected at least one operation")
	}

	if err := m.CancelOperation(ctx, "us-central1", op.Name); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("CancelOperation of a completed operation = %v, want FailedPrecondition", err)
	}

	got, _ = m.GetOperation(ctx, "us-central1", op.Name)
	assertEqual(t, "DONE", got.Status)

	if err := m.CancelOperation(ctx, "us-central1", "missing"); err == nil {
		t.Fatal("expected NotFound on cancel of missing op")
	}
}

func TestCascadingDelete(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	loc, cName := "us-central1", "host"

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: cName, Location: loc})
	requireNoError(t, err)

	_, _, err = m.CreateNodePool(ctx, loc, cName, &gkedriver.NodePoolSpec{Name: "extra"})
	requireNoError(t, err)

	_, err = m.DeleteCluster(ctx, loc, cName)
	requireNoError(t, err)

	if _, err := m.GetNodePool(ctx, loc, cName, "extra"); err == nil {
		t.Fatal("expected node pools to be deleted along with cluster")
	}
}

func TestInitialNodeCountZeroHonoredAndNilDefaults(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	loc, cName := "us-central1", "host"

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: cName, Location: loc})
	requireNoError(t, err)

	// Explicit 0 survives (autoscale-from-zero).
	_, _, err = m.CreateNodePool(ctx, loc, cName, &gkedriver.NodePoolSpec{Name: "zero", InitialNodeCount: int64Ptr(0)})
	requireNoError(t, err)

	zero, err := m.GetNodePool(ctx, loc, cName, "zero")
	requireNoError(t, err)
	assertEqual(t, int64(0), zero.NodeCount)

	// A nil (absent) count defaults to the GKE default.
	_, _, err = m.CreateNodePool(ctx, loc, cName, &gkedriver.NodePoolSpec{Name: "unset"})
	requireNoError(t, err)

	unset, err := m.GetNodePool(ctx, loc, cName, "unset")
	requireNoError(t, err)
	assertEqual(t, int64(defaultNodeCount), unset.NodeCount)
}

func TestSetResourceLabelsFingerprintEnforcement(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	loc, cName := "us-central1", "host"

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: cName, Location: loc, ResourceLabels: map[string]string{"env": "prod"},
	})
	requireNoError(t, err)

	got, err := m.GetCluster(ctx, loc, cName)
	requireNoError(t, err)

	if got.LabelFingerprint == "" {
		t.Fatal("expected non-empty labelFingerprint on GetCluster")
	}

	// Stale fingerprint is rejected.
	_, err = m.SetResourceLabels(ctx, loc, cName, map[string]string{"env": "dev"}, "stale")
	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("stale fingerprint err = %v, want FailedPrecondition", err)
	}

	// So is a missing one.
	_, err = m.SetResourceLabels(ctx, loc, cName, map[string]string{"env": "dev"}, "")
	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("missing fingerprint err = %v, want FailedPrecondition", err)
	}

	// Current fingerprint is accepted and the fingerprint changes with labels.
	_, err = m.SetResourceLabels(ctx, loc, cName, map[string]string{"env": "dev"}, got.LabelFingerprint)
	requireNoError(t, err)

	cur, err := m.GetCluster(ctx, loc, cName)
	requireNoError(t, err)

	if cur.LabelFingerprint == got.LabelFingerprint {
		t.Fatal("fingerprint should change when labels change")
	}

	_, err = m.SetResourceLabels(ctx, loc, cName, map[string]string{"env": "qa"}, cur.LabelFingerprint)
	requireNoError(t, err)
}

func TestUpdateClusterNodeVersionPropagatesToPools(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	loc, cName := "us-central1", "host"

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: cName, Location: loc})
	requireNoError(t, err)

	_, _, err = m.CreateNodePool(ctx, loc, cName, &gkedriver.NodePoolSpec{Name: "extra"})
	requireNoError(t, err)

	// No NodePoolID rolls every pool.
	_, err = m.UpdateCluster(ctx, loc, cName, &gkedriver.UpdateClusterInput{NodeVersion: "1.29.0-gke.0"})
	requireNoError(t, err)

	for _, name := range []string{"default-pool", "extra"} {
		np, gerr := m.GetNodePool(ctx, loc, cName, name)
		requireNoError(t, gerr)
		assertEqual(t, "1.29.0-gke.0", np.Version)
	}

	// A NodePoolID scopes the roll to one pool.
	_, err = m.UpdateCluster(ctx, loc, cName, &gkedriver.UpdateClusterInput{NodeVersion: "1.28.0-gke.0", NodePoolID: "extra"})
	requireNoError(t, err)

	extra, err := m.GetNodePool(ctx, loc, cName, "extra")
	requireNoError(t, err)
	assertEqual(t, "1.28.0-gke.0", extra.Version)

	def, err := m.GetNodePool(ctx, loc, cName, "default-pool")
	requireNoError(t, err)
	assertEqual(t, "1.29.0-gke.0", def.Version)
}

// Hand-rolled helpers per CLAUDE.md (provider tests don't use testify).

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertError(t *testing.T, err error, expectErr bool) {
	t.Helper()

	switch {
	case expectErr && err == nil:
		t.Fatal("expected error, got nil")
	case !expectErr && err != nil:
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, expected, actual any) {
	t.Helper()

	if expected != actual {
		t.Errorf("expected %v, got %v", expected, actual)
	}
}

// normalizeJSON re-encodes raw with sorted keys so comparisons ignore key order.
func normalizeJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()

	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("unmarshal %q: %v", raw, err)
	}

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	return string(b)
}

// hookNodeGroups is a Compute Engine that runs onUpsert while a group is made.
type hookNodeGroups struct {
	*compute.Mock
	onUpsert func()
}

func (h *hookNodeGroups) SwapNodeGroupGCP(ctx context.Context, igm *computedriver.GCPInstanceGroupManager) (func(), error) {
	undo, err := h.Mock.SwapNodeGroupGCP(ctx, igm)
	if err == nil && h.onUpsert != nil {
		h.onUpsert()
	}

	return undo, err
}

// The instance groups are made with no lock held, so the cluster can be deleted
// meanwhile: the pool is then refused and its groups are removed.
func TestNodePoolOfAClusterDeletedDuringTheCreateLeavesNoGroup(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	groups := &hookNodeGroups{Mock: compute.New(m.opts)}
	m.SetNodeGroups(groups)

	const loc = "us-central1-a"

	if _, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "c", Location: loc}); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	groups.onUpsert = func() {
		groups.onUpsert = nil

		if _, err := m.DeleteCluster(ctx, loc, "c"); err != nil {
			t.Errorf("delete cluster: %v", err)
		}
	}

	_, _, err := m.CreateNodePool(ctx, loc, "c", &gkedriver.NodePoolSpec{Name: "extra"})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("create node pool: %v, want NotFound", err)
	}

	// The delete removed the default pool's group, the create the new pool's.
	if all, err := groups.AllInstanceGroupManagersGCP(ctx, ""); err != nil || len(all) != 0 {
		t.Fatalf("groups = %v, %v, want none", all, err)
	}
}

func TestRefusedPoolChangesKeepLocationsAndSize(t *testing.T) {
	const loc, a, b, c = "us-central1", "us-central1-a", "us-central1-b", "us-central1-c"
	ctx, m := t.Context(), newTestMock()
	gce := compute.New(m.opts)
	lb := loadbalancer.New(m.opts)
	gce.SetInstanceGroups(lb)
	m.SetNodeGroups(gce)

	zones := []string{a, b}
	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "host", Location: loc, Locations: zones,
		NodePools: []gkedriver.NodePoolSpec{{Name: "pool", InitialNodeCount: int64Ptr(2)}},
	})
	if err != nil {
		t.Fatal(err)
	}

	name := gkedriver.InstanceGroupName(loc, "host", "pool")
	claim := func(zone string) {
		t.Helper()
		if err := lb.PutGCPResource(ctx, lbdriver.GCPResource{
			Collection: lbdriver.GCPInstanceGroupCollection, Scope: zone, Name: name,
		}); err != nil {
			t.Fatal(err)
		}
	}
	checkPool := func() {
		t.Helper()
		cluster, err := m.GetCluster(ctx, loc, "host")
		if err != nil || !slices.Equal(cluster.Locations, zones) {
			t.Fatalf("cluster after refusal = %+v, %v", cluster, err)
		}
		pool, err := m.GetNodePool(ctx, loc, "host", "pool")
		if err != nil || !slices.Equal(pool.Locations, zones) || pool.NodeCount != 2 {
			t.Fatalf("pool after refusal = %+v, %v", pool, err)
		}
		ops, err := m.ListOperations(ctx, loc)
		if err != nil || len(ops) != 1 {
			t.Fatalf("operations = %+v, %v, want only the create", ops, err)
		}
	}

	claim(c)
	if _, err := m.SetLocations(ctx, loc, "host", []string{"us-central1-f", c}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("move: %v, want AlreadyExists", err)
	}
	checkPool()
	for _, zone := range zones {
		if !gce.HasNodeGroupGCP("", zone, name) {
			t.Fatalf("lost group in %s", zone)
		}
	}
	if gce.HasNodeGroupGCP("", "us-central1-f", name) {
		t.Fatal("left a group from the refused move")
	}

	// The resize reaches a before it encounters the other owner's group in b.
	if err := gce.DeleteInstanceGroupManagerGCP(ctx, "", b, name); err != nil {
		t.Fatal(err)
	}
	claim(b)
	if _, err := m.SetNodePoolSize(ctx, loc, "host", "pool", 5); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("resize: %v, want AlreadyExists", err)
	}
	checkPool()
	if group, err := gce.GetInstanceGroupManagerGCP(ctx, "", a, name); err != nil || group.TargetSize != 2 {
		t.Fatalf("first group after refused resize = %+v, %v, want size 2", group, err)
	}
}

func TestRefusedResizeKeepsLaterComputeWrites(t *testing.T) {
	const loc, a, b = "us-central1", "us-central1-a", "us-central1-b"
	name := gkedriver.InstanceGroupName(loc, "host", "pool")

	for _, change := range []string{"resize existing", "resize new", "replace new"} {
		t.Run(change, func(t *testing.T) {
			ctx, m := t.Context(), newTestMock()
			groups := &hookNodeGroups{Mock: compute.New(m.opts)}
			lb := loadbalancer.New(m.opts)
			groups.SetInstanceGroups(lb)
			m.SetNodeGroups(groups)

			_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
				Name: "host", Location: loc, Locations: []string{a, b},
				NodePools: []gkedriver.NodePoolSpec{{Name: "pool", InitialNodeCount: int64Ptr(2)}},
			})
			require.NoError(t, err)

			// The second zone will refuse the resize after the first one succeeds.
			require.NoError(t, groups.DeleteInstanceGroupManagerGCP(ctx, "", b, name))
			require.NoError(t, groups.CreateInstanceGroupManagerGCP(ctx, computedriver.GCPInstanceGroupManager{Name: name, Zone: b}))
			if change != "resize existing" {
				require.NoError(t, groups.DeleteInstanceGroupManagerGCP(ctx, "", a, name))
			}

			groups.onUpsert = func() {
				first, err := groups.GetInstanceGroupManagerGCP(ctx, "", a, name)
				require.NoError(t, err)
				require.Equal(t, 5, first.TargetSize)

				if change == "replace new" {
					require.NoError(t, groups.DeleteInstanceGroupManagerGCP(ctx, "", a, name))
					require.NoError(t, groups.CreateInstanceGroupManagerGCP(ctx, computedriver.GCPInstanceGroupManager{
						Name: name, Zone: a, TargetSize: 7,
					}))

					return
				}

				require.NoError(t, groups.ResizeInstanceGroupManagerGCP(ctx, "", a, name, 7))
			}

			_, err = m.SetNodePoolSize(ctx, loc, "host", "pool", 5)
			require.True(t, cerrors.IsAlreadyExists(err), "resize: %v", err)
			got, err := groups.GetInstanceGroupManagerGCP(ctx, "", a, name)
			require.NoError(t, err)
			require.Equal(t, 7, got.TargetSize)
			require.Equal(t, change != "replace new", got.NodePool)
			require.True(t, lb.HasGCPManagedInstanceGroup(m.opts.ProjectID, a, name))
		})
	}
}
