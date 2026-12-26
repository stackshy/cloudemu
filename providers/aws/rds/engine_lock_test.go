package rds

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestEngineCallDoesNotHoldServiceLock stops each operation in the middle of
// its engine call and reads the service meanwhile: a real engine can take
// seconds, and other clients must not wait for it.
func TestEngineCallDoesNotHoldServiceLock(t *testing.T) {
	const (
		provision   = "database.Provision"
		deprovision = "database.Deprovision"
	)

	ctx := context.Background()

	for _, tc := range []struct {
		name, call string
		op         func(m *Mock) error
	}{
		{"restore from snapshot", provision, func(m *Mock) error {
			_, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{NewInstanceID: "new", SnapshotID: "snap"})

			return err
		}},
		{"restore to point in time", provision, func(m *Mock) error {
			_, err := m.RestoreDBInstanceToPointInTime(ctx, rdsdriver.RestoreInstanceToPointInTimeInput{
				SourceInstanceID: "db", TargetInstanceID: "new", UseLatestRestorableTime: true,
			})

			return err
		}},
		{"restore cluster from snapshot", provision, func(m *Mock) error {
			_, err := m.RestoreClusterFromSnapshot(ctx, rdsdriver.RestoreClusterInput{NewClusterID: "new", SnapshotID: "csnap"})

			return err
		}},
		{"rotate password", provision, func(m *Mock) error {
			_, err := m.ModifyInstance(ctx, "db", rdsdriver.ModifyInstanceInput{MasterUserPassword: "new-secret", ApplyImmediately: true})

			return err
		}},
		{"rotate cluster password", provision, func(m *Mock) error {
			_, err := m.ModifyCluster(ctx, "cl", rdsdriver.ModifyInstanceInput{MasterUserPassword: "new-secret"})

			return err
		}},
		{"delete", deprovision, func(m *Mock) error { return m.DeleteInstance(ctx, "db") }},
		{"delete cluster", deprovision, func(m *Mock) error { return m.DeleteCluster(ctx, "cl") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))
			seedEngineInstances(t, m)

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.DescribeInstances(ctx, nil)

				return err
			})
		})
	}
}

// seedEngineInstances creates the instance db with the snapshot snap and the
// cluster cl with the snapshot csnap.
func seedEngineInstances(t *testing.T, m *Mock) {
	t.Helper()

	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db", Engine: "postgres", MasterUsername: "admin", MasterUserPassword: "secret",
	}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	if _, err := m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "db"}); err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}

	if _, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID: "cl", Engine: "aurora-postgresql", MasterUsername: "admin", MasterUserPassword: "secret",
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := m.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{ID: "csnap", ClusterID: "cl"}); err != nil {
		t.Fatalf("CreateClusterSnapshot: %v", err)
	}
}

// failOnID fails the Provision of one instance.
type failOnID struct {
	recordingEngine
	id string
}

func (e *failOnID) Provision(ctx context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	if req.InstanceID == e.id {
		return failingEngine{}.Provision(ctx, req)
	}

	return e.recordingEngine.Provision(ctx, req)
}

// TestRestoreProvisionFailureStoresNothing proves a restore whose engine call
// fails leaves no instance behind.
func TestRestoreProvisionFailureStoresNothing(t *testing.T) {
	m := New(config.NewOptions(config.WithDatabaseEngine(&failOnID{id: "new"})))
	seedEngineInstances(t, m)

	ctx := context.Background()

	if _, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{NewInstanceID: "new", SnapshotID: "snap"}); err == nil {
		t.Fatal("the restore succeeded although the engine failed")
	}

	if got, err := m.DescribeInstances(ctx, []string{"new"}); err == nil {
		t.Fatalf("the failed restore stored %+v", got)
	}
}

// TestDeleteDespiteEngineFailure: a delete is accepted before the server is
// gone, so an engine that cannot stop it fails no delete.
func TestDeleteDespiteEngineFailure(t *testing.T) {
	ctx := context.Background()
	gap := &servetest.Gap{Issues: []string{"B3"}, Symptom: "the delete failed with its engine"}

	for _, tc := range []struct {
		name   string
		del    func(m *Mock) error
		exists func(m *Mock) bool
	}{
		{
			"instance",
			func(m *Mock) error { return m.DeleteInstance(ctx, "db") },
			func(m *Mock) bool { return m.instances.Has("db") },
		},
		{
			"cluster",
			func(m *Mock) error { return m.DeleteCluster(ctx, "cl") },
			func(m *Mock) bool { return m.clusters.Has("cl") },
		},
	} {
		rec := &enginetest.Recorder{}
		m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))
		seedEngineInstances(t, m)

		servetest.Expect(t, gap, tc.name, func() error {
			return rec.DeleteDespiteFailure(t, func() error { return tc.del(m) }, func() bool { return tc.exists(m) })
		})
	}
}

// TestCreateRollsBackOnCommitFailure: a restore that replaces the state while
// the engine starts the database leaves no record to commit. The create fails
// and the database it started is stopped.
func TestCreateRollsBackOnCommitFailure(t *testing.T) {
	ctx := context.Background()
	rec := &enginetest.Recorder{}
	m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))

	var createErr error

	rec.During(t, "database.Provision", func() error {
		_, createErr = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "db", Engine: "postgres", MasterUsername: "admin", MasterUserPassword: "secret",
		})

		return nil
	}, func() error {
		m.instances.Clear()

		return nil
	})

	gap := &servetest.Gap{Issues: []string{"B3"}, Symptom: "the create succeeded without a record"}

	servetest.Expect(t, gap, "create without a record to commit", func() error {
		if createErr == nil {
			return errors.New("the create succeeded without a record")
		}

		if want := []string{"database.Provision", "database.Deprovision"}; !slices.Equal(rec.Calls(), want) {
			t.Errorf("engine calls = %v, want %v", rec.Calls(), want)
		}

		return nil
	})
}
