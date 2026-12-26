package dataproc

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	dpdriver "github.com/stackshy/cloudemu/v2/services/dataproc/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*dpdriver.Operation, string, error), get func(context.Context, string) (*dpdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*dpdriver.Operation, string, error) {
			_, op, err := m.CreateCluster(ctx, &dpdriver.CreateClusterConfig{ProjectID: "p", Region: "us-central1", ClusterName: "c"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
