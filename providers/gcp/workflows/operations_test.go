package workflows

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	wdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*wdriver.Operation, string, error), get func(context.Context, string) (*wdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*wdriver.Operation, string, error) {
			_, op, err := m.CreateWorkflow(ctx, &wdriver.Config{Project: "p", Location: "us-central1", ID: "r"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
