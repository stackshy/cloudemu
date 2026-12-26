package datastream

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	dsdriver "github.com/stackshy/cloudemu/v2/services/datastream/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*dsdriver.Operation, string, error), get func(context.Context, string) (*dsdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*dsdriver.Operation, string, error) {
			_, op, err := m.CreateConnectionProfile(ctx, &dsdriver.Config{Project: "p", Location: "us-central1", ID: "c"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
