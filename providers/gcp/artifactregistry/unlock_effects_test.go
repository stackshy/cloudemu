package artifactregistry

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// TestUnlockEffects has a monitoring service that reads the registry before it
// answers: a slow one holds up nobody else.
func TestUnlockEffects(t *testing.T) {
	m, _ := newTestMock()
	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _, _ = m.ListRepositories(ctx) }
	m.SetMonitoring(mon)

	if _, err := m.CreateRepository(context.Background(), driver.RepositoryConfig{Name: "r"}); err != nil {
		t.Fatal(err)
	}

	calls := []struct {
		name string
		call func(ctx context.Context) error
	}{
		{"push", func(ctx context.Context) error {
			_, err := m.PutImage(ctx, &driver.ImageManifest{Repository: "r", Tag: "v1", SizeBytes: 1})

			return err
		}},
		{"pull", func(ctx context.Context) error { _, err := m.GetImage(ctx, "r", "v1"); return err }},
	}

	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) { lifecycletest.Deferred(t, &mon.Reentrant, c.call) })
	}
}
