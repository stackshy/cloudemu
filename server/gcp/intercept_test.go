package gcp_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestGuardServedWiringUsesRawMocksGCP checks that building the server wires no
// service's API into a mock.
func TestGuardServedWiringUsesRawMocksGCP(t *testing.T) {
	p := gcpprovider.New()
	gcpserver.NewFromProvider(p)

	drivertest.CheckWiringUsesRawMocks(t, p)
}
