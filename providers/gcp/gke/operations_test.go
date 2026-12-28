package gke

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*gkedriver.Operation, string, error), get func(context.Context, string) (*gkedriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*gkedriver.Operation, string, error) {
				_, op, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "c", Location: "us-central1"})
				if err != nil {
					return nil, "", err
				}

				return op, op.Name, nil
			}, func(ctx context.Context, name string) (*gkedriver.Operation, error) {
				return m.GetOperation(ctx, "us-central1", name)
			}
	})
}
