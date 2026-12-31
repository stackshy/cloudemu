package functions

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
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
		{"create", "function.Deploy", func(m *Mock) error {
			cfg := engineFuncConfig()
			cfg.Name = "other"
			_, err := m.CreateFunction(ctx, cfg)

			return err
		}},
		{"update", "function.Deploy", func(m *Mock) error {
			_, err := m.UpdateFunction(ctx, "real-fn", engineFuncConfig())

			return err
		}},
		{"delete", "function.Remove", func(m *Mock) error {
			return m.DeleteFunction(ctx, "real-fn")
		}},
		{"delete site", "function.Remove", func(m *Mock) error {
			return m.DeleteFunctionScoped(ctx, "sub", "rg", "real-fn")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithFunctionEngine(rec.Function())))

			if _, err := m.CreateFunction(ctx, engineFuncConfig()); err != nil {
				t.Fatal(err)
			}

			if _, err := m.UpsertSiteMeta(ctx, driver.SiteMeta{Name: "real-fn", Subscription: "sub", ResourceGroup: "rg"}); err != nil {
				t.Fatal(err)
			}

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.ListSiteMeta(ctx, "sub", "rg")

				return err
			})
		})
	}
}
