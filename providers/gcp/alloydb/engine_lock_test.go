package alloydb

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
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
		{"create", "database.Provision", func(m *Mock) error {
			_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ClusterID: "empty", ID: "i1"})

			return err
		}},
		{"create read pool", "database.Provision", func(m *Mock) error {
			_, err := m.CreateAlloyDBInstance(ctx, rdsdriver.AlloyDBInstanceConfig{
				ClusterID: "c1", ID: "i2", InstanceType: "READ_POOL", NodeCount: 1,
			})

			return err
		}},
		{"delete", "database.Deprovision", func(m *Mock) error {
			return m.DeleteInstance(ctx, "c1/i1")
		}},
		{"delete cluster", "database.Deprovision", func(m *Mock) error {
			return m.DeleteCluster(ctx, "c1")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))

			for _, id := range []string{"c1", "empty"} {
				if _, err := m.CreateAlloyDBCluster(ctx, rdsdriver.AlloyDBClusterConfig{
					ID: id, DatabaseVersion: "POSTGRES_15", InitialUser: "postgres", InitialPassword: "secret",
				}); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ClusterID: "c1", ID: "i1"}); err != nil {
				t.Fatal(err)
			}

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.DescribeClusters(ctx, nil)

				return err
			})
		})
	}
}
