package dataplex

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	dpdriver "github.com/stackshy/cloudemu/v2/services/dataplex/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*dpdriver.Operation, string, error), get func(context.Context, string) (*dpdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*dpdriver.Operation, string, error) {
			_, op, err := m.CreateLake(ctx, &dpdriver.Config{Project: "p", Location: "us-central1", ID: "l"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
