package azure_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/azure"
)

// TestEveryDriverCallIsIntercepted calls every driver method of every Azure
// service field through a deny-all interceptor: each call reaches the chain
// with its labels and stops there. Queue Storage shares the Service Bus mock
// and carries its own native label.
func TestEveryDriverCallIsIntercepted(t *testing.T) {
	drivertest.RunEveryCallIntercepted(t, func(o ...config.Option) any { return azure.New(o...) },
		map[string]string{"QueueStorage": "queuestorage"})
}

// TestGuardWiringUsesRawMocksAzure checks that no Azure mock, and nothing
// the provider wires into one, holds a service's API.
func TestGuardWiringUsesRawMocksAzure(t *testing.T) {
	drivertest.CheckWiringUsesRawMocks(t, azure.New())
}
