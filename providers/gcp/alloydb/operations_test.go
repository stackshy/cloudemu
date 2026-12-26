package alloydb

import (
	"encoding/json"
	"strings"
	"testing"

	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const euParent = "projects/mock-project/locations/europe-west4"

func checkStart(t *testing.T, start *opdriver.Start, ok bool, parent, verb, target string) {
	t.Helper()

	if !ok || start.Service != rdsdriver.AlloyDBOperationService || start.Parent != parent || start.Type != verb ||
		start.Target != parent+target || !strings.HasPrefix(start.Name, parent+"/operations/") {
		t.Errorf("start = %+v, %v; want verb %s on %s%s", start, ok, verb, parent, target)
	}
}

func euCluster(t *testing.T, m *Mock) *rdsdriver.Cluster {
	t.Helper()

	c, err := m.CreateAlloyDBCluster(t.Context(), rdsdriver.AlloyDBClusterConfig{
		ID: "c1", Location: "europe-west4", InitialUser: "postgres", InitialPassword: "hunter2",
	})
	requireNoError(t, err)

	return c
}

func TestClusterOperations(t *testing.T) {
	m, ctx := newTestMock(), t.Context()
	c := euCluster(t, m)

	created, ok := m.createAlloyDBClusterOperation(ctx, rdsdriver.AlloyDBClusterConfig{}, c)
	checkStart(t, &created, ok, euParent, "create", "/clusters/c1")

	var got rdsdriver.AlloyDBClusterResult
	if err := json.Unmarshal(created.Result, &got); err != nil || got.Cluster.ID != "c1" || got.Info.UID == "" {
		t.Errorf("result = %s, %v; want the cluster and its info", created.Result, err)
	}

	if strings.Contains(string(created.Result), "hunter2") {
		t.Errorf("result = %s holds the initial password", created.Result)
	}

	for _, tc := range []struct {
		verb     string
		describe func() (opdriver.Start, bool)
	}{
		{"create", func() (opdriver.Start, bool) { return m.createClusterOperation(ctx, rdsdriver.ClusterConfig{}, c) }},
		{"create", func() (opdriver.Start, bool) {
			return m.createSecondaryClusterOperation(ctx, rdsdriver.SecondaryClusterConfig{}, c)
		}},
		{"promote", func() (opdriver.Start, bool) { return m.promoteClusterOperation(ctx, "c1", c) }},
		{"update", func() (opdriver.Start, bool) {
			return m.modifyClusterOperation(ctx, "c1", rdsdriver.ModifyInstanceInput{}, c)
		}},
		{"restore", func() (opdriver.Start, bool) {
			return m.restoreClusterFromSnapshotOperation(ctx, rdsdriver.RestoreClusterInput{}, c)
		}},
	} {
		start, ok := tc.describe()
		checkStart(t, &start, ok, euParent, tc.verb, "/clusters/c1")
	}
}

func TestInstanceOperations(t *testing.T) {
	m, ctx := newTestMock(), t.Context()
	euCluster(t, m)

	inst, err := m.CreateAlloyDBInstance(ctx, rdsdriver.AlloyDBInstanceConfig{
		ClusterID: "c1", ID: "i1", InstanceType: "PRIMARY", CPUCount: 2,
	})
	requireNoError(t, err)

	for _, tc := range []struct {
		verb     string
		describe func() (opdriver.Start, bool)
	}{
		{"create", func() (opdriver.Start, bool) {
			return m.createAlloyDBInstanceOperation(ctx, rdsdriver.AlloyDBInstanceConfig{}, inst)
		}},
		{"create", func() (opdriver.Start, bool) { return m.createInstanceOperation(ctx, rdsdriver.InstanceConfig{}, inst) }},
		{"update", func() (opdriver.Start, bool) {
			return m.modifyInstanceOperation(ctx, "c1/i1", rdsdriver.ModifyInstanceInput{}, inst)
		}},
		{"failover", func() (opdriver.Start, bool) { return m.failoverInstanceOperation(ctx, "c1", "i1", inst) }},
		{"restart", func() (opdriver.Start, bool) { return m.restartInstanceOperation(ctx, "c1", "i1", inst) }},
		{"restart", func() (opdriver.Start, bool) { return m.rebootInstanceOperation(ctx, "c1/i1") }},
		{"delete", func() (opdriver.Start, bool) { return m.deleteInstanceOperation(ctx, "c1/i1") }},
	} {
		start, ok := tc.describe()
		checkStart(t, &start, ok, euParent, tc.verb, "/clusters/c1/instances/i1")

		if hasResult := start.Result != nil; hasResult == (tc.verb == "delete") {
			t.Errorf("%s: result = %s", tc.verb, start.Result)
		}
	}

	if start, ok := m.deleteInstanceOperation(ctx, "i1"); ok {
		t.Errorf("a delete by bare name left %+v", start)
	}

	if start, ok := m.rebootInstanceOperation(ctx, "c1/missing"); ok {
		t.Errorf("a reboot of no instance left %+v", start)
	}
}

// TestDeleteOperationLocation: a deleted cluster or backup took its location
// with it, so the operation is where the request was addressed, or in the
// default region.
func TestDeleteOperationLocation(t *testing.T) {
	m := newTestMock()

	for _, at := range []struct {
		location string
		request  bool
	}{{"us-central1", false}, {"europe-west4", true}} {
		reqCtx := t.Context()
		if at.request {
			reqCtx = scope.WithRegion(scope.WithProject(reqCtx, "mock-project"), at.location)
		}

		parent := "projects/mock-project/locations/" + at.location

		start, ok := m.deleteClusterOperation(reqCtx, "c1")
		checkStart(t, &start, ok, parent, "delete", "/clusters/c1")

		start, ok = m.deleteAlloyDBClusterOperation(reqCtx, "c1", true)
		checkStart(t, &start, ok, parent, "delete", "/clusters/c1")

		start, ok = m.deleteClusterSnapshotOperation(reqCtx, "b1")
		checkStart(t, &start, ok, parent, "delete", "/backups/b1")
	}
}

func TestBackupOperation(t *testing.T) {
	m, ctx := newTestMock(), t.Context()
	euCluster(t, m)

	snap, err := m.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{ID: "b1", ClusterID: "c1"})
	requireNoError(t, err)

	start, ok := m.createClusterSnapshotOperation(ctx, rdsdriver.ClusterSnapshotConfig{}, snap)
	checkStart(t, &start, ok, euParent, "create", "/backups/b1")

	var got rdsdriver.ClusterSnapshot
	if err := json.Unmarshal(start.Result, &got); err != nil || got.ClusterID != "c1" {
		t.Errorf("result = %s, %v; want the backup", start.Result, err)
	}
}
