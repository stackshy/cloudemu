package cloudsql

import (
	"context"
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
	ctx := context.Background()

	for _, tc := range []struct {
		name, call string
		op         func(m *Mock) error
	}{
		{"restore from snapshot", "database.Provision", func(m *Mock) error {
			_, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{NewInstanceID: "new", SnapshotID: "snap"})

			return err
		}},
		{"clone", "database.Provision", func(m *Mock) error {
			_, err := m.CloneInstance(ctx, "db", "new")

			return err
		}},
		{"rotate password", "database.Provision", func(m *Mock) error {
			_, err := m.ModifyInstance(ctx, "db", rdsdriver.ModifyInstanceInput{MasterUserPassword: "new-secret"})

			return err
		}},
		{"delete", "database.Deprovision", func(m *Mock) error {
			return m.DeleteInstance(ctx, "db")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))

			if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
				ID: "db", Engine: "POSTGRES_15", MasterUsername: "postgres", MasterUserPassword: "secret",
			}); err != nil {
				t.Fatal(err)
			}

			if _, err := m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "db"}); err != nil {
				t.Fatal(err)
			}

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.DescribeInstances(ctx, nil)

				return err
			})
		})
	}
}

// TestDeleteDespiteEngineFailure: a delete is accepted before the server is
// gone, so an engine that cannot stop it fails no delete.
func TestDeleteDespiteEngineFailure(t *testing.T) {
	ctx := context.Background()
	rec := &enginetest.Recorder{}
	m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db", Engine: "POSTGRES_15", MasterUsername: "postgres", MasterUserPassword: "secret",
	}); err != nil {
		t.Fatal(err)
	}

	gap := &servetest.Gap{Issues: []string{"B3"}, Symptom: "the delete failed with its engine"}

	servetest.Expect(t, gap, "delete despite an engine failure", func() error {
		return rec.DeleteDespiteFailure(t, func() error { return m.DeleteInstance(ctx, "db") }, func() bool {
			_, err := m.DescribeInstances(ctx, []string{"db"})

			return err == nil
		})
	})
}
