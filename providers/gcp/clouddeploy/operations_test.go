package clouddeploy

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	cdriver "github.com/stackshy/cloudemu/v2/services/clouddeploy/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*cdriver.Operation, string, error), get func(context.Context, string) (*cdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*cdriver.Operation, string, error) {
			_, op, err := m.CreateTarget(ctx, &cdriver.Config{
				Project: "p", Location: "us-central1", ID: "t", Fields: fields(map[string]string{"run": "set"}),
			})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
