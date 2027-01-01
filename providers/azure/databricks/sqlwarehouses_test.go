package databricks

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func warehouseConfig(name string) *driver.SQLWarehouseConfig {
	return &driver.SQLWarehouseConfig{SQLWarehouseEdit: driver.SQLWarehouseEdit{Name: name, Tags: map[string]string{"name": name}}}
}

func warehouseObjects() workspaceObjects {
	return workspaceObjects{
		lines: 1,
		add: func(ctx context.Context, m *Mock, ws string, n int) error {
			_, err := m.CreateSQLWarehouse(ctx, ws, warehouseConfig(fmt.Sprintf("w%d", n)))

			return err
		},
		read: func(ctx context.Context, m *Mock, ws string) ([]string, error) {
			list, err := m.ListSQLWarehouses(ctx, ws)

			return each(list), err
		},
	}
}

func TestSQLWarehousesPerWorkspace(t *testing.T) { checkWorkspaceObjects(t, warehouseObjects()) }

func TestSQLWarehousesConcurrent(t *testing.T) { checkConcurrentObjects(t, warehouseObjects()) }

func TestSQLWarehouseLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cfg := warehouseConfig("w")
	made, err := m.CreateSQLWarehouse(ctx, "", cfg)
	requireNoError(t, err)

	want := driver.SQLWarehouse{
		ID: made.ID, Name: "w", ClusterSize: "X-Small", State: driver.WarehouseRunning, AutoStopMins: 120,
		MaxNumClusters: 1, MinNumClusters: 1, NumClusters: 1, Tags: map[string]string{"name": "w"},
	}
	assertEqual(t, fmt.Sprint(want), fmt.Sprint(*made))

	// Neither the request nor an answer shares its tags with the store.
	cfg.Tags["name"], made.Tags["name"] = "x", "y"

	got, err := m.GetSQLWarehouse(ctx, "", made.ID)
	requireNoError(t, err)
	assertEqual(t, "w", got.Tags["name"])

	list, err := m.ListSQLWarehouses(ctx, "")
	requireNoError(t, err)

	got.Tags["name"], list[0].Tags["name"] = "x", "y"

	got, err = m.GetSQLWarehouse(ctx, "", made.ID)
	requireNoError(t, err)
	assertEqual(t, "w", got.Tags["name"])

	never := 0

	requireNoError(t, m.EditSQLWarehouse(ctx, "", made.ID, driver.SQLWarehouseEdit{AutoStopMins: &never, MaxNumClusters: 3}))
	requireNoError(t, m.EditSQLWarehouse(ctx, "", made.ID, driver.SQLWarehouseEdit{Tags: map[string]string{"a": "b"}}))
	requireNoError(t, m.StopSQLWarehouse(ctx, "", made.ID))

	want.AutoStopMins, want.MaxNumClusters, want.State, want.Tags = 0, 3, driver.WarehouseStopped, map[string]string{"a": "b"}
	got, err = m.GetSQLWarehouse(ctx, "", made.ID)
	requireNoError(t, err)
	assertEqual(t, fmt.Sprint(want), fmt.Sprint(*got))

	requireNoError(t, m.StartSQLWarehouse(ctx, "", made.ID))
	got, err = m.GetSQLWarehouse(ctx, "", made.ID)
	requireNoError(t, err)
	assertEqual(t, driver.WarehouseRunning, got.State)
	requireNoError(t, m.DeleteSQLWarehouse(ctx, "", made.ID))

	_, err = m.GetSQLWarehouse(ctx, "", made.ID)
	assertEqual(t, errors.NotFound, errors.GetCode(err))

	for _, err := range []error{
		m.EditSQLWarehouse(ctx, "", made.ID, driver.SQLWarehouseEdit{Name: "n"}),
		m.StartSQLWarehouse(ctx, "", made.ID),
		m.StopSQLWarehouse(ctx, "", made.ID),
		m.DeleteSQLWarehouse(ctx, "", made.ID),
		m.DeleteSQLWarehouse(ctx, "1", made.ID),
		m.StopSQLWarehouse(ctx, "1", made.ID),
	} {
		assertEqual(t, errors.NotFound, errors.GetCode(err))
	}

	_, err = m.CreateSQLWarehouse(ctx, "", warehouseConfig(" "))
	assertEqual(t, errors.InvalidArgument, errors.GetCode(err))
}
