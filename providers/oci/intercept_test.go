package oci_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/oci"
)

// TestEveryDriverCallIsIntercepted calls every driver method of every OCI
// service field through a deny-all interceptor: each call reaches the chain
// with its labels and stops there.
func TestEveryDriverCallIsIntercepted(t *testing.T) {
	drivertest.RunEveryCallIntercepted(t, func(o ...config.Option) any { return oci.New(o...) }, nil)
}

// TestGuardWiringUsesRawMocksOCI checks that no OCI mock, and nothing the
// provider wires into one, holds a service's API.
func TestGuardWiringUsesRawMocksOCI(t *testing.T) {
	drivertest.CheckWiringUsesRawMocks(t, oci.New())
}
