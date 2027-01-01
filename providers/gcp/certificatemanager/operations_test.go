package certificatemanager

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	cmdriver "github.com/stackshy/cloudemu/v2/services/certificatemanager/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*cmdriver.Operation, string, error), get func(context.Context, string) (*cmdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*cmdriver.Operation, string, error) {
			_, op, err := m.CreateCertificateMap(ctx, &cmdriver.Config{Project: "p", Location: "global", ID: "m"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
