package cloudfunctions

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func TestHandlerSeesEffectsOfItsCalls(t *testing.T) {
	m := newTestMock()

	if _, err := m.CreateFunction(context.Background(), driver.FunctionConfig{Name: "f", Runtime: "go126", Handler: "main"}); err != nil {
		t.Fatal(err)
	}

	lifecycletest.PerCall(t, func(ctx context.Context, body func(ctx context.Context)) error {
		m.RegisterHandler("f", func(ctx context.Context, _ []byte) ([]byte, error) {
			body(ctx)
			return nil, nil
		})

		_, err := m.Invoke(ctx, driver.InvokeInput{FunctionName: "f"})

		return err
	})
}
