package backupdr

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*bdrdriver.Operation, string, error), get func(context.Context, string) (*bdrdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*bdrdriver.Operation, string, error) {
			_, op, err := m.CreateBackupVault(ctx, vaultCfg(testVault))
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
