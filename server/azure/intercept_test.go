package azure_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestGuardServedWiringUsesRawMocksAzure checks that building the server wires no
// service's API into a mock.
func TestGuardServedWiringUsesRawMocksAzure(t *testing.T) {
	p := azureprovider.New()
	azureserver.NewFromProvider(p)

	drivertest.CheckWiringUsesRawMocks(t, p)
}
