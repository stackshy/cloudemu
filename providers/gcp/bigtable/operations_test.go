package bigtable

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	btdriver "github.com/stackshy/cloudemu/v2/services/bigtable/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*btdriver.Operation, string, error), get func(context.Context, string) (*btdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*btdriver.Operation, string, error) {
			_, op, err := m.CreateInstance(ctx, btdriver.CreateInstanceConfig{
				Name: "projects/p/instances/i", DisplayName: "one", Type: "PRODUCTION",
				Clusters: []btdriver.CreateClusterConfig{{
					Name: "projects/p/instances/i/clusters/c", Location: "projects/p/locations/us-central1-a", ServeNodes: 1,
				}},
			})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
