package memorydb

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
)

// TestEngineCallDoesNotHoldServiceLock stops each operation in the middle of
// its engine call and reads the service meanwhile: a real engine can take
// seconds, and other clients must not wait for it.
func TestEngineCallDoesNotHoldServiceLock(t *testing.T) {
	ctx := context.Background()
	create := func(m *Mock) error {
		_, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1"})

		return err
	}
	remove := func(m *Mock) error { 
		_, err := m.DeleteCluster(ctx, "c1", "")

		return err
	 }

	for _, tc := range []struct {
		name, call string
		op         func(m *Mock) error
	}{
		{"create", "cache.Provision", create},
		{"delete", "cache.Deprovision", func(m *Mock) error {
			if err := create(m); err != nil {
				return err
			}

			return remove(m)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithCacheEngine(rec.Cache())))

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.DescribeClusters(ctx, nil)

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
	m := New(config.NewOptions(config.WithCacheEngine(rec.Cache())))

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1"}); err != nil {
		t.Fatal(err)
	}

	gap := &servetest.Gap{Issues: []string{"B3"}, Symptom: "the delete failed with its engine"}

	servetest.Expect(t, gap, "delete despite an engine failure", func() error {
		return rec.DeleteDespiteFailure(t, func() error { 
			_, err := m.DeleteCluster(ctx, "c1", "")

			return err
		 }, func() bool {
			_, err := m.DescribeClusters(ctx, []string{"c1"})

			return err == nil
		})
	})
}
