package rds

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(
		config.WithClock(fc),
		config.WithRegion("us-east-1"),
		config.WithAccountID("123456789012"),
	)

	return New(opts)
}

func TestCreateInstance(t *testing.T) {
	tests := []struct {
		name      string
		cfg       rdsdriver.InstanceConfig
		expectErr bool
	}{
		{
			name: "success",
			cfg: rdsdriver.InstanceConfig{
				ID:             "db1",
				Engine:         "mysql",
				MasterUsername: "admin",
			},
		},
		{
			name:      "missing identifier",
			cfg:       rdsdriver.InstanceConfig{Engine: "mysql"},
			expectErr: true,
		},
		{
			name:      "missing engine",
			cfg:       rdsdriver.InstanceConfig{ID: "db1"},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			inst, err := m.CreateInstance(context.Background(), tc.cfg)
			assertError(t, err, tc.expectErr)

			if tc.expectErr {
				return
			}

			assertEqual(t, tc.cfg.ID, inst.ID)
			assertEqual(t, "available", inst.State)
			assertNotEmpty(t, inst.ARN)
			assertNotEmpty(t, inst.Endpoint)

			if inst.Port == 0 {
				t.Errorf("expected default port to be set")
			}
		})
	}
}

func TestCreateInstanceIdentifier(t *testing.T) {
	tests := []struct {
		id    string
		valid bool
	}{
		{"a", true},
		{"My-DB-1", true},
		{strings.Repeat("a", 63), true},
		{strings.Repeat("a", 64), false},
		{"Bad_Name--", false},
		{"1db", false},
		{"-db", false},
		{"db-", false},
		{"my--db", false},
		{"my.db", false},
		{"db\n", false},
		{"dé", false},
	}

	for _, tc := range tests {
		t.Run(tc.id, func(t *testing.T) {
			// The format holds for a cluster engine as well.
			for _, engine := range []string{"mysql", "aurora-mysql"} {
				_, err := newTestMock().CreateInstance(context.Background(), rdsdriver.InstanceConfig{ID: tc.id, Engine: engine})
				if tc.valid {
					requireNoError(t, err)
				} else if !cerrors.IsInvalidArgument(err) {
					t.Errorf("%s: err = %v, want InvalidArgument", engine, err)
				}
			}
		})
	}
}

func TestCreateInstancePasswordAndStorage(t *testing.T) {
	tests := []struct {
		name  string
		cfg   rdsdriver.InstanceConfig
		valid bool
	}{
		{"no password", rdsdriver.InstanceConfig{Engine: "mysql"}, true},
		{"password of 1", rdsdriver.InstanceConfig{Engine: "mysql", MasterUserPassword: "p"}, false},
		{"password of 7", rdsdriver.InstanceConfig{Engine: "postgres", MasterUserPassword: strings.Repeat("p", 7)}, false},
		{"password of 8", rdsdriver.InstanceConfig{Engine: "mysql", MasterUserPassword: strings.Repeat("p", 8)}, true},
		{"mysql password of 41", rdsdriver.InstanceConfig{Engine: "mysql", MasterUserPassword: strings.Repeat("p", 41)}, true},
		{"mysql password of 42", rdsdriver.InstanceConfig{Engine: "mysql", MasterUserPassword: strings.Repeat("p", 42)}, false},
		{"mariadb password of 42", rdsdriver.InstanceConfig{Engine: "mariadb", MasterUserPassword: strings.Repeat("p", 42)}, false},
		{"postgres password of 128", rdsdriver.InstanceConfig{Engine: "postgres", MasterUserPassword: strings.Repeat("p", 128)}, true},
		{"sqlserver password of 129", rdsdriver.InstanceConfig{Engine: "sqlserver-ex", MasterUserPassword: strings.Repeat("p", 129)}, false},
		{"db2 password of 256", rdsdriver.InstanceConfig{Engine: "db2-se", MasterUserPassword: strings.Repeat("p", 256)}, false},
		{"oracle password of 31", rdsdriver.InstanceConfig{Engine: "oracle-ee", MasterUserPassword: strings.Repeat("p", 31)}, true},
		{"5 GiB of the default type", rdsdriver.InstanceConfig{Engine: "mysql", AllocatedStorage: 5}, false},
		{"19 GiB of gp2", rdsdriver.InstanceConfig{Engine: "mysql", StorageType: "gp2", AllocatedStorage: 19}, false},
		{"19 GiB of gp3", rdsdriver.InstanceConfig{Engine: "postgres", StorageType: "gp3", AllocatedStorage: 19}, false},
		{"20 GiB of gp3", rdsdriver.InstanceConfig{Engine: "mysql", StorageType: "gp3", AllocatedStorage: 20}, true},
		{"65536 GiB of gp3", rdsdriver.InstanceConfig{Engine: "mysql", StorageType: "gp3", AllocatedStorage: 65536}, true},
		{"65537 GiB of gp3", rdsdriver.InstanceConfig{Engine: "mysql", StorageType: "gp3", AllocatedStorage: 65537}, false},
		{"5 GiB of magnetic storage", rdsdriver.InstanceConfig{Engine: "mysql", StorageType: "standard", AllocatedStorage: 5}, true},
		{"aurora", rdsdriver.InstanceConfig{Engine: "aurora-mysql", MasterUserPassword: "p", AllocatedStorage: 1}, true},
		{"cluster member", rdsdriver.InstanceConfig{Engine: "mysql", ClusterID: "cl", MasterUserPassword: "p", AllocatedStorage: 1}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, m := context.Background(), newTestMock()
			_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "cl", Engine: "mysql"})
			requireNoError(t, err)

			tc.cfg.ID = "db1"
			_, err = m.CreateInstance(ctx, tc.cfg)

			if tc.valid {
				requireNoError(t, err)
				return
			}

			if !cerrors.IsInvalidArgument(err) {
				t.Fatalf("err = %v, want InvalidArgument", err)
			}

			if _, err = m.DescribeInstances(ctx, []string{"db1"}); !cerrors.IsNotFound(err) {
				t.Errorf("a refused create stored the instance: %v", err)
			}
		})
	}
}

func TestCreateInstance_DuplicateRejected(t *testing.T) {
	m := newTestMock()
	cfg := rdsdriver.InstanceConfig{ID: "db1", Engine: "mysql"}

	_, err := m.CreateInstance(context.Background(), cfg)
	requireNoError(t, err)

	_, err = m.CreateInstance(context.Background(), cfg)
	if err == nil {
		t.Fatal("expected duplicate error, got nil")
	}
}

func TestInstanceLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cfg := rdsdriver.InstanceConfig{ID: "db1", Engine: "postgres"}
	_, err := m.CreateInstance(ctx, cfg)
	requireNoError(t, err)

	requireNoError(t, m.StopInstance(ctx, "db1"))

	insts, err := m.DescribeInstances(ctx, []string{"db1"})
	requireNoError(t, err)
	assertEqual(t, "stopped", insts[0].State)

	// Idempotent stop on already-stopped.
	requireNoError(t, m.StopInstance(ctx, "db1"))

	requireNoError(t, m.StartInstance(ctx, "db1"))

	insts, err = m.DescribeInstances(ctx, []string{"db1"})
	requireNoError(t, err)
	assertEqual(t, "available", insts[0].State)

	requireNoError(t, m.RebootInstance(ctx, "db1"))

	requireNoError(t, m.DeleteInstance(ctx, "db1"))

	if _, err := m.DescribeInstances(ctx, []string{"db1"}); err == nil {
		t.Fatal("expected NotFound after delete")
	}
}

func TestModifyInstance(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:     "db1",
		Engine: "mysql",
	})
	requireNoError(t, err)

	multi := true
	updated, err := m.ModifyInstance(ctx, "db1", rdsdriver.ModifyInstanceInput{
		InstanceClass:    "db.t3.large",
		AllocatedStorage: 100,
		EngineVersion:    "8.0.36",
		MultiAZ:          &multi,
		Tags:             map[string]string{"env": "prod"},
		ApplyImmediately: true,
	})
	requireNoError(t, err)

	assertEqual(t, "db.t3.large", updated.InstanceClass)
	assertEqual(t, 100, updated.AllocatedStorage)
	assertEqual(t, "8.0.36", updated.EngineVersion)
	assertTrue(t, updated.MultiAZ, "MultiAZ flag should be set")
	assertEqual(t, "prod", updated.Tags["env"])
}

func TestClusterLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cluster, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:             "cluster1",
		Engine:         "aurora-postgresql",
		MasterUsername: "admin",
		DatabaseName:   "appdb",
	})
	requireNoError(t, err)

	assertEqual(t, "available", cluster.State)
	assertNotEmpty(t, cluster.Endpoint)
	assertNotEmpty(t, cluster.ReaderEndpoint)
	assertEqual(t, 5432, cluster.Port)

	// Add a member instance.
	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:        "cluster1-instance-1",
		Engine:    "aurora-postgresql",
		ClusterID: "cluster1",
	})
	requireNoError(t, err)

	clusters, err := m.DescribeClusters(ctx, []string{"cluster1"})
	requireNoError(t, err)
	assertEqual(t, 1, len(clusters[0].Members))

	// Cannot delete cluster with members.
	if err := m.DeleteCluster(ctx, "cluster1"); err == nil {
		t.Fatal("expected delete-with-members error")
	}

	// Stop / start.
	requireNoError(t, m.StopCluster(ctx, "cluster1"))
	requireNoError(t, m.StartCluster(ctx, "cluster1"))

	// Delete instance, then cluster.
	requireNoError(t, m.DeleteInstance(ctx, "cluster1-instance-1"))
	requireNoError(t, m.DeleteCluster(ctx, "cluster1"))
}

func TestSnapshotAndRestore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:               "src",
		Engine:           "mysql",
		AllocatedStorage: 50,
	})
	requireNoError(t, err)

	snap, err := m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{
		ID:         "snap-1",
		InstanceID: "src",
	})
	requireNoError(t, err)

	assertEqual(t, "available", snap.State)
	assertEqual(t, 50, snap.AllocatedStorage)

	// Restore into a new instance.
	restored, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{
		NewInstanceID: "restored",
		SnapshotID:    "snap-1",
	})
	requireNoError(t, err)

	assertEqual(t, "restored", restored.ID)
	assertEqual(t, 50, restored.AllocatedStorage)
	assertEqual(t, "mysql", restored.Engine)

	// Delete snapshot.
	requireNoError(t, m.DeleteSnapshot(ctx, "snap-1"))
}

// TestRestoreFromSnapshotAfterSourceDeleted verifies that RestoreDBInstanceFromDBSnapshot
// restores DBName, MasterUsername, and Port from the snapshot's own captured metadata, not
// a live lookup of the source instance. Snapshots are meant to outlive their source instance
// (a normal, common scenario), so the source being deleted before restore must not lose or
// default these attributes. See AWS API docs for RestoreDBInstanceFromDBSnapshot: "The target
// database is created from the source database restore point with most of the source's
// original configuration" and Port "Default: The same port as the original DB instance".
func TestRestoreFromSnapshotAfterSourceDeleted(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	const nonDefaultPort = 5555

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:             "src2",
		Engine:         "mysql",
		MasterUsername: "appadmin",
		DBName:         "appdb",
		Port:           nonDefaultPort,
	})
	requireNoError(t, err)

	_, err = m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{
		ID:         "snap-2",
		InstanceID: "src2",
	})
	requireNoError(t, err)

	// Snapshots outlive their source instance; delete it before restoring.
	requireNoError(t, m.DeleteInstance(ctx, "src2"))

	restored, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{
		NewInstanceID: "restored2",
		SnapshotID:    "snap-2",
	})
	requireNoError(t, err)

	assertEqual(t, "appdb", restored.DBName)
	assertEqual(t, "appadmin", restored.MasterUsername)
	assertEqual(t, nonDefaultPort, restored.Port)
}

// TestRestoreFromSnapshotReproducesCapturedInstanceShape guards that
// RestoreDBInstanceFromDBSnapshot reproduces the source instance's
// DBInstanceClass, StorageType, and Iops from the snapshot rather than
// falling back to the emulator's generic defaults. Per the AWS API docs,
// DBInstanceClass "Default: The same DBInstanceClass as the original DB
// instance" and Iops "If this parameter isn't specified, the IOPS value is
// taken from the backup." Before this fix, a restore always reported
// defaultInstanceClass/defaultStorageType/zero Iops regardless of what the
// source instance actually had.
func TestRestoreFromSnapshotReproducesCapturedInstanceShape(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	const nonDefaultIops = 3000

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:               "shape-src",
		Engine:           "mysql",
		InstanceClass:    "db.m5.large", // deliberately NOT the emulator default (db.t3.micro)
		AllocatedStorage: 200,
		StorageType:      "io1",
	})
	requireNoError(t, err)

	// Iops is a ModifyDBInstance-only attribute (CreateDBInstance's own path
	// doesn't model it separately from StorageType).
	_, err = m.ModifyInstance(ctx, "shape-src", rdsdriver.ModifyInstanceInput{Iops: nonDefaultIops, ApplyImmediately: true})
	requireNoError(t, err)

	_, err = m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{
		ID:         "shape-snap",
		InstanceID: "shape-src",
	})
	requireNoError(t, err)

	// The source instance being deleted first pins that the snapshot itself
	// (not a live source lookup) captured the shape.
	requireNoError(t, m.DeleteInstance(ctx, "shape-src"))

	restored, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{
		NewInstanceID: "shape-restored",
		SnapshotID:    "shape-snap",
	})
	requireNoError(t, err)

	assertEqual(t, "db.m5.large", restored.InstanceClass)
	assertEqual(t, "io1", restored.StorageType)
	assertEqual(t, nonDefaultIops, restored.Iops)
	assertEqual(t, 200, restored.AllocatedStorage)

	// An explicit restore-request override still wins over the snapshot.
	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:               "shape-src2",
		Engine:           "mysql",
		InstanceClass:    "db.m5.large",
		AllocatedStorage: 200,
	})
	requireNoError(t, err)

	_, err = m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "shape-snap2", InstanceID: "shape-src2"})
	requireNoError(t, err)

	overridden, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{
		NewInstanceID: "shape-restored2",
		SnapshotID:    "shape-snap2",
		InstanceClass: "db.r5.xlarge",
	})
	requireNoError(t, err)

	assertEqual(t, "db.r5.xlarge", overridden.InstanceClass)
}

// TestClusterRestoreFromSnapshotReproducesCapturedShape guards that
// RestoreDBClusterFromSnapshot reproduces the source cluster's
// AllocatedStorage and EngineMode from the snapshot instead of leaving the
// restored cluster with the Go zero value.
func TestClusterRestoreFromSnapshotReproducesCapturedShape(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	const nonDefaultStorage = 123

	_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:               "shape-src-cluster",
		Engine:           "aurora-postgresql",
		EngineMode:       "serverless",
		AllocatedStorage: nonDefaultStorage,
	})
	requireNoError(t, err)

	_, err = m.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{
		ID:        "shape-csnap",
		ClusterID: "shape-src-cluster",
	})
	requireNoError(t, err)

	requireNoError(t, m.DeleteCluster(ctx, "shape-src-cluster"))

	restored, err := m.RestoreClusterFromSnapshot(ctx, rdsdriver.RestoreClusterInput{
		NewClusterID: "shape-restored-cluster",
		SnapshotID:   "shape-csnap",
	})
	requireNoError(t, err)

	assertEqual(t, nonDefaultStorage, restored.AllocatedStorage)
	assertEqual(t, "serverless", restored.EngineMode)
}

func TestClusterSnapshotAndRestore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:     "src-cluster",
		Engine: "aurora-mysql",
	})
	requireNoError(t, err)

	snap, err := m.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{
		ID:        "csnap-1",
		ClusterID: "src-cluster",
	})
	requireNoError(t, err)

	assertEqual(t, "available", snap.State)

	restored, err := m.RestoreClusterFromSnapshot(ctx, rdsdriver.RestoreClusterInput{
		NewClusterID: "restored-cluster",
		SnapshotID:   "csnap-1",
	})
	requireNoError(t, err)

	assertEqual(t, "restored-cluster", restored.ID)
	assertEqual(t, "aurora-mysql", restored.Engine)

	requireNoError(t, m.DeleteClusterSnapshot(ctx, "csnap-1"))
}

func TestDefaultPortFor(t *testing.T) {
	tests := []struct {
		engine string
		want   int
	}{
		{"mysql", 3306},
		{"mariadb", 3306},
		{"aurora-mysql", 3306},
		{"postgres", 5432},
		{"aurora-postgresql", 5432},
		{"neptune", 8182},
		{"docdb", 27017},
	}

	for _, tc := range tests {
		t.Run(tc.engine, func(t *testing.T) {
			if got := defaultPortFor(tc.engine); got != tc.want {
				t.Errorf("defaultPortFor(%q)=%d, want %d", tc.engine, got, tc.want)
			}
		})
	}
}

func TestNamespaceFor(t *testing.T) {
	tests := []struct {
		engine string
		want   string
	}{
		{"mysql", "AWS/RDS"},
		{"postgres", "AWS/RDS"},
		{"aurora-mysql", "AWS/RDS"},
		{"neptune", "AWS/Neptune"},
		{"docdb", "AWS/DocDB"},
	}

	for _, tc := range tests {
		t.Run(tc.engine, func(t *testing.T) {
			if got := namespaceFor(tc.engine); got != tc.want {
				t.Errorf("namespaceFor(%q)=%q, want %q", tc.engine, got, tc.want)
			}
		})
	}
}

// requireNoError fails the test immediately if err is non-nil.
func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// assertError asserts that err matches the expectErr expectation.
func assertError(t *testing.T, err error, expectErr bool) {
	t.Helper()

	switch {
	case expectErr && err == nil:
		t.Fatal("expected error, got nil")
	case !expectErr && err != nil:
		t.Fatalf("unexpected error: %v", err)
	}
}

// assertEqual asserts that expected and actual are equal.
func assertEqual(t *testing.T, expected, actual any) {
	t.Helper()

	if expected != actual {
		t.Errorf("expected %v, got %v", expected, actual)
	}
}

// assertNotEmpty asserts that s is non-empty.
func assertNotEmpty(t *testing.T, s string) {
	t.Helper()

	if s == "" {
		t.Error("expected non-empty string")
	}
}

// assertTrue asserts val is true.
func assertTrue(t *testing.T, val bool, msg string) {
	t.Helper()

	if !val {
		t.Errorf("expected true: %s", msg)
	}
}

// TestAsyncSettleInstanceSnapshotReboot pins the AsyncSettle transitions:
// instance creating->available, snapshot creating->available, and the
// reboot available->rebooting->available transient dip, all driven by the
// FakeClock. Default (settle off) behavior is covered by the other tests.
func TestAsyncSettleInstanceSnapshotReboot(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"),
		config.WithAccountID("123456789012"), config.WithAsyncSettle()))
	ctx := context.Background()

	created, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db1", Engine: "mysql", MasterUsername: "admin"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	if created.State != rdsdriver.StateCreating {
		t.Fatalf("create response State = %q, want creating", created.State)
	}

	got, err := m.DescribeInstances(ctx, []string{"db1"})
	if err != nil || got[0].State != rdsdriver.StateCreating {
		t.Fatalf("describe before settle = %q (err %v), want creating", got[0].State, err)
	}

	fc.Advance(4 * time.Second) // past DefaultDBInstanceSettle (3s)
	got, _ = m.DescribeInstances(ctx, []string{"db1"})
	if got[0].State != rdsdriver.StateAvailable {
		t.Fatalf("describe after settle = %q, want available", got[0].State)
	}

	snap, err := m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap1", InstanceID: "db1"})
	if err != nil || snap.State != rdsdriver.SnapshotCreating {
		t.Fatalf("snapshot create State = %q (err %v), want creating", snap.State, err)
	}
	fc.Advance(3 * time.Second) // past DefaultDBSnapshotSettle (2s)
	snaps, _ := m.DescribeSnapshots(ctx, []string{"snap1"}, "")
	if snaps[0].State != rdsdriver.SnapshotAvailable {
		t.Fatalf("snapshot after settle = %q, want available", snaps[0].State)
	}

	if err := m.RebootInstance(ctx, "db1"); err != nil {
		t.Fatalf("RebootInstance: %v", err)
	}
	got, _ = m.DescribeInstances(ctx, []string{"db1"})
	if got[0].State != rdsdriver.StateRebooting {
		t.Fatalf("describe during reboot = %q, want rebooting", got[0].State)
	}
	fc.Advance(2 * time.Second) // past DefaultDBRebootSettle (1s)
	got, _ = m.DescribeInstances(ctx, []string{"db1"})
	if got[0].State != rdsdriver.StateAvailable {
		t.Fatalf("describe after reboot = %q, want available", got[0].State)
	}

	// A lifecycle stop must clear the create window: a fresh instance stopped
	// mid-settle reports stopped, not a stale creating.
	fresh, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "db2", Engine: "mysql", MasterUsername: "admin"})
	if err != nil || fresh.State != rdsdriver.StateCreating {
		t.Fatalf("CreateInstance db2 = %q (err %v), want creating", fresh.State, err)
	}
	if err := m.StopInstance(ctx, "db2"); err != nil {
		t.Fatalf("StopInstance: %v", err)
	}
	got, _ = m.DescribeInstances(ctx, []string{"db2"})
	if got[0].State != rdsdriver.StateStopped {
		t.Fatalf("stopped db2 = %q, want stopped (window must be cleared)", got[0].State)
	}
}
