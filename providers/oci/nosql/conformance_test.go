package nosql_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/oci/nosql"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// TestKeyedTable checks that Query and Scan page a table by key.
func TestKeyedTable(t *testing.T) {
	drivertest.RunKeyedTable(t, func(clock config.Clock) driver.Database {
		return nosql.New(config.NewOptions(config.WithClock(clock)))
	})
}
