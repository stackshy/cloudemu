package apigateway

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	agdriver "github.com/stackshy/cloudemu/v2/services/apigatewaygcp/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*agdriver.Operation, string, error), get func(context.Context, string) (*agdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*agdriver.Operation, string, error) {
			_, op, err := m.CreateAPI(ctx, &agdriver.Config{Project: "p", Location: "global", ID: "a"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
