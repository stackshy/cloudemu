package acr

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

	_, err := m.CreateRepository(context.Background(), driver.RepositoryConfig{Name: "r"})
	if err != nil {
		t.Fatal(err)
	}

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.PutImage(ctx, &driver.ImageManifest{Repository: "r", Tag: "v1", SizeBytes: 1})

		return err
	})
	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		_, err := m.GetImage(ctx, "r", "v1")

		return err
	})
}
