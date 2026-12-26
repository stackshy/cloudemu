package privateca

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	pcadriver "github.com/stackshy/cloudemu/v2/services/privateca/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*pcadriver.Operation, string, error), get func(context.Context, string) (*pcadriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*pcadriver.Operation, string, error) {
			_, op, err := m.CreateCaPool(ctx, &pcadriver.Config{Project: "p", Location: "us-central1", ID: "r"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
