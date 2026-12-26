package loadbalancer

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

func TestCreateLoadBalancerResourceGroup(t *testing.T) {
	ctx := context.Background()

	t.Run("empty resource group keeps cloud-mock", func(t *testing.T) {
		m := newTestMock()
		info, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "portable-lb", Type: "network"})
		require.NoError(t, err)
		assert.Equal(t,
			"/subscriptions/test-sub/resourceGroups/cloud-mock/providers/Microsoft.Network/loadBalancers/portable-lb",
			info.ARN)
	})

	t.Run("resource group is recorded in the id", func(t *testing.T) {
		m := newTestMock()
		info, err := m.CreateLoadBalancer(ctx, driver.LBConfig{
			Name: "lb1", Type: "network", ResourceGroup: "lbrg",
		})
		require.NoError(t, err)
		assert.Equal(t,
			"/subscriptions/test-sub/resourceGroups/lbrg/providers/Microsoft.Network/loadBalancers/lb1",
			info.ARN)

		require.NoError(t, m.DeleteLoadBalancer(ctx, info.ARN))

		left, err := m.DescribeLoadBalancers(ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, left)
	})
}
