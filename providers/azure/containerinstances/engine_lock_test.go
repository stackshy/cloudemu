package containerinstances

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestEngineCallDoesNotHoldServiceLock stops each operation in the middle of
// its engine call and tags another group meanwhile: a real engine can take
// seconds, and other clients must not wait for it.
func TestEngineCallDoesNotHoldServiceLock(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name, call string
		op         func(m *Mock) error
	}{
		{"create", "container.Run", func(m *Mock) error {
			cfg := sampleConfig()
			cfg.Name = "cg2"
			_, err := m.CreateContainerGroup(ctx, cfg)

			return err
		}},
		{"replace", "container.Stop", func(m *Mock) error {
			_, err := m.CreateContainerGroup(ctx, sampleConfig())

			return err
		}},
		{"stop", "container.Stop", func(m *Mock) error {
			return m.StopContainerGroup(ctx, testSub, testRG, "cg1")
		}},
		{"restart", "container.Stop", func(m *Mock) error {
			return m.RestartContainerGroup(ctx, testSub, testRG, "cg1")
		}},
		{"delete", "container.Stop", func(m *Mock) error {
			return m.DeleteContainerGroup(ctx, testSub, testRG, "cg1")
		}},
		{"delete resource group", "container.Stop", func(m *Mock) error {
			return m.Purge(ctx, scope.Scope{Subscription: testSub, ResourceGroup: testRG})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := sampleConfig()
			other.Name, other.Scope.ResourceGroup = "other", "rg2"

			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithContainerEngine(rec.Container())))

			if _, err := m.CreateContainerGroup(ctx, sampleConfig()); err != nil {
				t.Fatal(err)
			}

			if _, err := m.CreateContainerGroup(ctx, other); err != nil {
				t.Fatal(err)
			}

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.UpdateContainerGroupTags(ctx, testSub, "rg2", "other", map[string]string{"k": "v"})

				return err
			})
		})
	}
}
