package gcp_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
)

// TestEveryDriverCallIsIntercepted calls every driver method of every GCP
// service field through a deny-all interceptor: each call reaches the chain
// with its labels and stops there.
func TestEveryDriverCallIsIntercepted(t *testing.T) {
	drivertest.RunEveryCallIntercepted(t, func(o ...config.Option) any { return gcp.New(o...) }, nil)
}

// TestGuardWiringUsesRawMocksGCP checks that no GCP mock, and nothing the
// provider wires into one, holds a service's API.
func TestGuardWiringUsesRawMocksGCP(t *testing.T) {
	drivertest.CheckWiringUsesRawMocks(t, gcp.New())
}
