package cosmospostgresql

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	cpgdriver "github.com/stackshy/cloudemu/v2/services/cosmospostgresql/driver"
)

// TestEngineCallDoesNotHoldServiceLock stops each operation in the middle of
// its engine call and reads the service meanwhile: a real engine can take
// seconds, and other clients must not wait for it.
func TestEngineCallDoesNotHoldServiceLock(t *testing.T) {
	ctx := context.Background()
	create := func(m *Mock) error {
		_, _, err := m.CreateOrUpdateCluster(ctx, cpgdriver.CreateClusterConfig{ResourceGroup: "rg", Name: "c1", AdministratorLoginPassword: "secret"})

		return err
	}
	remove := func(m *Mock) error { return m.DeleteCluster(ctx, "rg", "c1") }

	for _, tc := range []struct {
		name, call string
		op         func(m *Mock) error
	}{
		{"create", "database.Provision", create},
		{"delete", "database.Deprovision", func(m *Mock) error {
			if err := create(m); err != nil {
				return err
			}

			return remove(m)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.ListClustersBySubscription(ctx)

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

	if _, _, err := m.CreateOrUpdateCluster(ctx, cpgdriver.CreateClusterConfig{ResourceGroup: "rg", Name: "c1", AdministratorLoginPassword: "secret"}); err != nil {
		t.Fatal(err)
	}

	gap := &servetest.Gap{Issues: []string{"B3"}, Symptom: "the delete failed with its engine"}

	servetest.Expect(t, gap, "delete despite an engine failure", func() error {
		return rec.DeleteDespiteFailure(t, func() error { return m.DeleteCluster(ctx, "rg", "c1") }, func() bool {
			_, err := m.GetCluster(ctx, "rg", "c1")

			return err == nil
		})
	})
}
