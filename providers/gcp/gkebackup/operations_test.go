package gkebackup

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	gkbdriver "github.com/stackshy/cloudemu/v2/services/gkebackup/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*gkbdriver.Operation, string, error), get func(context.Context, string) (*gkbdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*gkbdriver.Operation, string, error) {
			_, op, err := m.CreateBackupPlan(ctx, &gkbdriver.Config{Project: "p", Location: "us-central1", ID: "r"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
