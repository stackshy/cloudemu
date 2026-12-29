package managedkafka

import (
	"context"
	"strconv"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func TestOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*mkdriver.Operation, string, error), get func(context.Context, string) (*mkdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*mkdriver.Operation, string, error) {
			_, op, err := m.CreateCluster(ctx, cluster("c1"))
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}

// TestOperationStoreIsBounded: the operations of the service count against the
// caps of the shared store, which drops the oldest first.
func TestOperationStoreIsBounded(t *testing.T) {
	const limit = 10

	ctx := context.Background()
	ops := operations.New(config.RealClock{}, operations.Limits{PerParent: limit})
	m := New(config.NewOptions(config.WithProjectID(proj)), ops)

	_, first, err := m.CreateCluster(ctx, cluster("c1"))
	if err != nil {
		t.Fatal(err)
	}

	last := first

	for i := range limit {
		c := cluster("c1")
		c.Labels = map[string]string{"i": strconv.Itoa(i)}

		if _, last, err = m.UpdateCluster(ctx, c, []string{"labels"}); err != nil {
			t.Fatalf("update %d: %v", i, err)
		}
	}

	got, err := ops.ListOperations(ctx, "projects/"+proj+"/locations/"+region, opdriver.Filter{})
	if err != nil || len(got) != limit {
		t.Fatalf("%d operations, %v; want %d", len(got), err, limit)
	}

	if _, err := m.GetOperation(ctx, first.Name); !cerrors.IsNotFound(err) {
		t.Errorf("oldest operation: %v, want NotFound", err)
	}

	if _, err := m.GetOperation(ctx, last.Name); err != nil {
		t.Errorf("newest operation: %v", err)
	}
}
