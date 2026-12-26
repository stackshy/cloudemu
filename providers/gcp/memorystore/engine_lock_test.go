package memorystore

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	driver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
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
		{"delete", "cache.Deprovision", func(m *Mock) error {
			return m.DeleteCache(ctx, "c1")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithCacheEngine(rec.Cache())))

			if _, err := m.CreateCache(ctx, driver.CacheConfig{Name: "c1", Engine: "redis"}); err != nil {
				t.Fatal(err)
			}

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.ListCaches(ctx, scope.Scope{})

				return err
			})
		})
	}
}
