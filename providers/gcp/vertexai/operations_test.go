package vertexai

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*driver.Operation, string, error), get func(context.Context, string) (*driver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*driver.Operation, string, error) {
			op, _, err := m.UploadModel(ctx, driver.ModelConfig{Location: "us-central1", DisplayName: "m"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
