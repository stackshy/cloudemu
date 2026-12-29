package composer

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	cdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*cdriver.Operation, string, error), get func(context.Context, string) (*cdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*cdriver.Operation, string, error) {
			_, op, err := m.CreateEnvironment(ctx, createCfg())
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
