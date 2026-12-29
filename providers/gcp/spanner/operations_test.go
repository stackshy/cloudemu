package spanner

import (
	"context"
	"strconv"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

func TestSpannerOperationsSharedStore(t *testing.T) {
	drivertest.RunSharedOperations(t, func(o *config.Options, ops opdriver.Store) (
		start func(context.Context) (*spdriver.Operation, string, error), get func(context.Context, string) (*spdriver.Operation, error),
	) {
		m := New(o, ops)

		return func(ctx context.Context) (*spdriver.Operation, string, error) {
			name := "projects/p1/instances/main"
			if _, _, err := m.CreateInstance(ctx, spdriver.CreateInstanceConfig{
				Name: name, Config: cfgURL, DisplayName: "main", NodeCount: 1,
			}); err != nil {
				return nil, "", err
			}

			if _, _, err := m.CreateDatabase(ctx, spdriver.CreateDatabaseConfig{Parent: name, Name: name + "/databases/orders"}); err != nil {
				return nil, "", err
			}

			_, op, err := m.UpdateDatabaseDdl(ctx, name+"/databases/orders", []string{"CREATE ROLE reader"})
			if err != nil {
				return nil, "", err
			}

			return op, op.Name, nil
		}, m.GetOperation
	})
}

// TestSpannerOperationsKeepResource: a poll answers the resource as the
// operation left it, not as it is now.
func TestSpannerOperationsKeepResource(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	inst, op, err := m.CreateInstance(ctx, spdriver.CreateInstanceConfig{
		Name: instName("main"), Config: cfgURL, DisplayName: "first", NodeCount: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.UpdateInstance(ctx, inst.Name, spdriver.UpdateInstanceConfig{
		DisplayName: "second", FieldMask: []string{"displayname"},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := m.GetOperation(ctx, op.Name)
	if err != nil || got.Instance == nil || got.Instance.DisplayName != "first" {
		t.Fatalf("GetOperation = %+v, %v; want the instance named first", got, err)
	}
}

// TestSpannerDdlOperationIDOnce: of concurrent DDL updates with one operation
// id a single one applies.
func TestSpannerDdlOperationIDOnce(t *testing.T) {
	const callers = 8

	m := newTestMock()
	ctx := t.Context()
	name := instName("main")

	if _, _, err := m.CreateInstance(ctx, spdriver.CreateInstanceConfig{
		Name: name, Config: cfgURL, DisplayName: "main", NodeCount: 1,
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.CreateDatabase(ctx, spdriver.CreateDatabaseConfig{Parent: name, Name: name + "/databases/orders"}); err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, callers)

	for i := range callers {
		go func() {
			_, _, err := m.ApplyDatabaseDdl(ctx, name+"/databases/orders", spdriver.UpdateDdlConfig{
				Statements: []string{"CREATE ROLE r" + strconv.Itoa(i)}, OperationID: "once",
			})
			errs <- err
		}()
	}

	applied := 0

	for range callers {
		if err := <-errs; err == nil {
			applied++
		} else if !cerrors.IsAlreadyExists(err) {
			t.Error(err)
		}
	}

	ddl, err := m.GetDatabaseDdl(ctx, name+"/databases/orders")
	if err != nil || applied != 1 || len(ddl) != 1 {
		t.Errorf("%d updates applied, DDL %v, %v; want one", applied, ddl, err)
	}
}
