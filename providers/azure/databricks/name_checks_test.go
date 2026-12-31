package databricks

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func TestSQLWarehouseNameAndSize(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	first, err := m.CreateSQLWarehouse(ctx, "", warehouseConfig("one"))
	requireNoError(t, err)

	second, err := m.CreateSQLWarehouse(ctx, "", warehouseConfig("two"))
	requireNoError(t, err)

	_, err = m.CreateSQLWarehouse(ctx, "", warehouseConfig("one"))
	assertEqual(t, true, errors.IsAlreadyExists(err))

	big := warehouseConfig("big")
	big.ClusterSize = "Huge"
	_, err = m.CreateSQLWarehouse(ctx, "", big)
	assertEqual(t, true, errors.IsInvalidArgument(err))

	_, err = m.CreateSQLWarehouse(ctx, "", warehouseConfig(strings.Repeat("n", 101)))
	assertEqual(t, true, errors.IsInvalidArgument(err))

	// A rename onto a taken name and an unknown size change nothing.
	err = m.EditSQLWarehouse(ctx, "", second.ID, driver.SQLWarehouseEdit{Name: "one", ClusterSize: "Small"})
	assertEqual(t, true, errors.IsAlreadyExists(err))

	err = m.EditSQLWarehouse(ctx, "", second.ID, driver.SQLWarehouseEdit{ClusterSize: "small"})
	assertEqual(t, true, errors.IsInvalidArgument(err))

	got, err := m.GetSQLWarehouse(ctx, "", second.ID)
	requireNoError(t, err)
	assertEqual(t, "two X-Small", got.Name+" "+got.ClusterSize)

	// Keeping its own name is not a clash, and a deleted name is free again.
	requireNoError(t, m.EditSQLWarehouse(ctx, "", first.ID, driver.SQLWarehouseEdit{Name: "one", ClusterSize: "Large"}))
	requireNoError(t, m.DeleteSQLWarehouse(ctx, "", first.ID))
	requireNoError(t, m.EditSQLWarehouse(ctx, "", second.ID, driver.SQLWarehouseEdit{Name: "one"}))
}

func TestSecretScopeName(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	for _, name := range []string{"has space", "a/b", "c:d", strings.Repeat("s", 129)} {
		err := m.CreateSecretScope(ctx, "", driver.SecretScope{Name: name})
		assertEqual(t, true, errors.IsInvalidArgument(err))
	}

	requireNoError(t, m.CreateSecretScope(ctx, "", driver.SecretScope{Name: "Team_a-1.@x"}))
	requireNoError(t, m.CreateSecretScope(ctx, "", driver.SecretScope{Name: strings.Repeat("s", 128)}))

	list, err := m.ListSecretScopes(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 2, len(list))
}
