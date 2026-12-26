package gkehub

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	gdriver "github.com/stackshy/cloudemu/v2/services/gkehub/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*gdriver.Operation, string, error), get func(context.Context, string) (*gdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*gdriver.Operation, string, error) {
			_, op, err := m.CreateMembership(ctx, &gdriver.Config{Project: "p", Location: "global", ID: "r"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
