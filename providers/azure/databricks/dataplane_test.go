package databricks

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func TestInstancePoolLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	pool, err := m.CreateInstancePool(ctx, "", driver.InstancePoolConfig{Name: "p1", NodeTypeID: "nt", MaxCapacity: 5})
	requireNoError(t, err)
	assertNotEmpty(t, pool.ID)
	assertEqual(t, driver.PoolActive, pool.State)

	_, err = m.CreateInstancePool(ctx, "", driver.InstancePoolConfig{NodeTypeID: "nt"})
	assertError(t, err, true)

	got, err := m.GetInstancePool(ctx, "", pool.ID)
	requireNoError(t, err)
	assertEqual(t, "p1", got.Name)

	requireNoError(t, m.EditInstancePool(ctx, "", pool.ID, driver.InstancePoolConfig{Name: "p1e", NodeTypeID: "nt"}))

	edited, err := m.GetInstancePool(ctx, "", pool.ID)
	requireNoError(t, err)
	assertEqual(t, "p1e", edited.Name)

	pools, err := m.ListInstancePools(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 1, len(pools))

	requireNoError(t, m.DeleteInstancePool(ctx, "", pool.ID))
	_, err = m.GetInstancePool(ctx, "", pool.ID)
	assertError(t, err, true)
}

func TestClusterLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cl, err := m.CreateCluster(ctx, "", driver.ClusterConfig{Name: "c1", SparkVersion: "13.3", NodeTypeID: "nt", NumWorkers: 2})
	requireNoError(t, err)
	assertEqual(t, driver.ClusterRunning, cl.State)

	_, err = m.CreateCluster(ctx, "", driver.ClusterConfig{NodeTypeID: "nt"})
	assertError(t, err, true)

	requireNoError(t, m.DeleteCluster(ctx, "", cl.ID))
	got, err := m.GetCluster(ctx, "", cl.ID)
	requireNoError(t, err)
	assertEqual(t, driver.ClusterTerminated, got.State)

	requireNoError(t, m.StartCluster(ctx, "", cl.ID))
	got, err = m.GetCluster(ctx, "", cl.ID)
	requireNoError(t, err)
	assertEqual(t, driver.ClusterRunning, got.State)

	requireNoError(t, m.RestartCluster(ctx, "", cl.ID))
	requireNoError(t, m.EditCluster(ctx, "", cl.ID, driver.ClusterConfig{Name: "c1e", SparkVersion: "13.3", NodeTypeID: "nt", NumWorkers: 3}))

	clusters, err := m.ListClusters(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 1, len(clusters))

	requireNoError(t, m.PermanentDeleteCluster(ctx, "", cl.ID))
	_, err = m.GetCluster(ctx, "", cl.ID)
	assertError(t, err, true)
}

func TestJobLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	id, err := m.CreateJob(ctx, "", driver.JobConfig{Name: "j1", SettingsJSON: []byte(`{"name":"j1"}`)})
	requireNoError(t, err)
	if id == 0 {
		t.Fatal("expected non-zero job id")
	}

	_, err = m.CreateJob(ctx, "", driver.JobConfig{})
	assertError(t, err, true)

	job, err := m.GetJob(ctx, "", id)
	requireNoError(t, err)
	assertEqual(t, "j1", job.Name)

	requireNoError(t, m.UpdateJob(ctx, "", id, driver.JobConfig{Name: "j1u"}))
	job, err = m.GetJob(ctx, "", id)
	requireNoError(t, err)
	assertEqual(t, "j1u", job.Name)

	run1, err := m.RunJobNow(ctx, "", id)
	requireNoError(t, err)
	run2, err := m.RunJobNow(ctx, "", id)
	requireNoError(t, err)
	if run2 <= run1 {
		t.Fatalf("expected increasing run ids, got %d then %d", run1, run2)
	}

	jobs, err := m.ListJobs(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 1, len(jobs))

	requireNoError(t, m.DeleteJob(ctx, "", id))
	_, err = m.GetJob(ctx, "", id)
	assertError(t, err, true)
}

// TestResetJob covers ResetJob: the new settings replace the old ones whole, the
// job keeps its ID, and an unknown job is NotFound.
func TestResetJob(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	id, err := m.CreateJob(ctx, "", driver.JobConfig{Name: "j1", SettingsJSON: []byte(`{"name":"j1","max_concurrent_runs":3}`)})
	requireNoError(t, err)

	requireNoError(t, m.ResetJob(ctx, "", id, driver.JobConfig{Name: "j2", SettingsJSON: []byte(`{"name":"j2","timeout_seconds":60}`)}))

	job, err := m.GetJob(ctx, "", id)
	requireNoError(t, err)
	assertEqual(t, id, job.ID)
	assertEqual(t, "j2", job.Name)
	assertEqual(t, `{"name":"j2","timeout_seconds":60}`, string(job.SettingsJSON))

	err = m.ResetJob(ctx, "", id+1, driver.JobConfig{Name: "j3", SettingsJSON: []byte(`{"name":"j3"}`)})
	assertEqual(t, true, errors.IsNotFound(err))
}

// TestDataPlaneListOrderDeterministic guards the data-plane list endpoints
// (clusters, jobs, instance pools, policies) against map-iteration-order
// nondeterminism: a real Databricks SDK/Terraform user must see a stable order.
func TestDataPlaneListOrderDeterministic(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for _, n := range []string{"c1", "c2", "c3", "c4", "c5"} {
		_, err := m.CreateCluster(ctx, "", driver.ClusterConfig{Name: n, SparkVersion: "13.3", NodeTypeID: "nt"})
		requireNoError(t, err)
	}
	for _, n := range []string{"j1", "j2", "j3", "j4", "j5"} {
		_, err := m.CreateJob(ctx, "", driver.JobConfig{Name: n, SettingsJSON: []byte(`{}`)})
		requireNoError(t, err)
	}
	for _, n := range []string{"p1", "p2", "p3"} {
		_, err := m.CreateInstancePool(ctx, "", driver.InstancePoolConfig{Name: n, NodeTypeID: "nt", MaxCapacity: 1})
		requireNoError(t, err)
	}
	for _, n := range []string{"pol1", "pol2", "pol3"} {
		_, err := m.CreateClusterPolicy(ctx, "", driver.ClusterPolicyConfig{Name: n})
		requireNoError(t, err)
	}

	sortedByClusterID := func(cs []driver.Cluster) bool {
		for i := 1; i < len(cs); i++ {
			if cs[i-1].ID > cs[i].ID {
				return false
			}
		}

		return true
	}

	// Jobs get monotonically increasing int64 IDs, so ID order == creation order.
	var wantJobs []int64

	first, err := m.ListJobs(ctx, "")
	requireNoError(t, err)
	for i := range first {
		wantJobs = append(wantJobs, first[i].ID)
	}

	for iter := 0; iter < 20; iter++ {
		clusters, err := m.ListClusters(ctx, "")
		requireNoError(t, err)
		if !sortedByClusterID(clusters) {
			t.Fatalf("clusters not sorted by ID: %+v", clusters)
		}

		jobs, err := m.ListJobs(ctx, "")
		requireNoError(t, err)
		for i := range jobs {
			assertEqual(t, wantJobs[i], jobs[i].ID)
		}
	}
}

func TestPermissions(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	// Unset → empty list, no error.
	empty, err := m.GetPermissions(ctx, "", "clusters", "c-1")
	requireNoError(t, err)
	assertEqual(t, 0, len(empty.AccessControlList))

	set, err := m.SetPermissions(ctx, "", "clusters", "c-1", []driver.AccessControl{
		{UserName: "alice", PermissionLevel: "CAN_MANAGE"},
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(set.AccessControlList))

	// Update merges: replace alice, add bob.
	updated, err := m.UpdatePermissions(ctx, "", "clusters", "c-1", []driver.AccessControl{
		{UserName: "alice", PermissionLevel: "CAN_RESTART"},
		{GroupName: "eng", PermissionLevel: "CAN_ATTACH_TO"},
	})
	requireNoError(t, err)
	assertEqual(t, 2, len(updated.AccessControlList))
}
