package aws_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/aws"
)

// TestEveryDriverCallIsIntercepted calls every driver method of every AWS
// service field through a deny-all interceptor: each call reaches the chain
// with its labels and stops there.
func TestEveryDriverCallIsIntercepted(t *testing.T) {
	drivertest.RunEveryCallIntercepted(t, func(o ...config.Option) any { return aws.New(o...) }, nil)
}

// TestGuardWiringUsesRawMocksAWS checks that no AWS mock, and nothing the
// provider wires into one, holds a service's API.
func TestGuardWiringUsesRawMocksAWS(t *testing.T) {
	drivertest.CheckWiringUsesRawMocks(t, aws.New())
}
