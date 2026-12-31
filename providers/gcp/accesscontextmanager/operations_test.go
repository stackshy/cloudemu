package accesscontextmanager

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	acmdriver "github.com/stackshy/cloudemu/v2/services/accesscontextmanager/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*acmdriver.Operation, string, error), get func(context.Context, string) (*acmdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*acmdriver.Operation, string, error) {
			_, op, err := m.CreatePolicy(ctx, &acmdriver.PolicyConfig{Fields: map[string]json.RawMessage{
				"parent": json.RawMessage(`"organizations/1"`), "title": json.RawMessage(`"t"`),
			}})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}
