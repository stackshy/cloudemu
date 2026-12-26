package networkconnectivity

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	nccdriver "github.com/stackshy/cloudemu/v2/services/networkconnectivity/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*nccdriver.Operation, string, error), get func(context.Context, string) (*nccdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*nccdriver.Operation, string, error) {
			_, op, err := m.CreateHub(ctx, &nccdriver.Config{Project: "p", Location: "global", ID: "r"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
