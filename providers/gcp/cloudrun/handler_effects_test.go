package cloudrun

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

func TestHandlerSeesEffectsOfItsCalls(t *testing.T) {
	m := newMock(t, nil)

	if _, err := m.CreateService(context.Background(), svcCfg()); err != nil {
		t.Fatal(err)
	}

	lifecycletest.PerCall(t, func(ctx context.Context, body func(ctx context.Context)) error {
		m.RegisterHandler("web", func(ctx context.Context, _ driver.InvokeRequest) (driver.InvokeResponse, error) {
			body(ctx)
			return driver.InvokeResponse{StatusCode: 200}, nil
		})

		_, err := m.Invoke(ctx, "web", driver.InvokeRequest{})

		return err
	})
}
