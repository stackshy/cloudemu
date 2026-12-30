package cloudids

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	idsdriver "github.com/stackshy/cloudemu/v2/services/cloudids/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*idsdriver.Operation, string, error), get func(context.Context, string) (*idsdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*idsdriver.Operation, string, error) {
			_, op, err := m.CreateEndpoint(ctx, &idsdriver.Config{
				Project: "p", Location: "us-central1-a", ID: "e", Fields: rawFields(map[string]string{"severity": "HIGH"}),
			})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
