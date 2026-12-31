package vpcaccess

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*vpcdriver.Operation, string, error), get func(context.Context, string) (*vpcdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*vpcdriver.Operation, string, error) {
			_, op, err := m.CreateConnector(ctx, &vpcdriver.Config{
				Project: "p", Location: "us-central1", ID: "conn",
				Fields: rawFields(map[string]string{"network": "default", "ipCidrRange": "10.8.0.0/28"}),
			})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
