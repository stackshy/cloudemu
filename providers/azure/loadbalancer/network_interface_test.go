package loadbalancer

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const memberRG = "rg-1"

// fixedNICs is a NetworkInterfaces that always lists the same NICs.
type fixedNICs []netdriver.AzureNIC

func (n fixedNICs) ListNetworkInterfaces(context.Context, string) ([]netdriver.AzureNIC, error) {
	return n, nil
}

func lbChildID(lb, child string) string {
	return "/subscriptions/sub-1/resourceGroups/RG-1/providers/Microsoft.Network/loadBalancers/" + lb + "/" + child
}

func nicOn(name string, pools, natRules []string) netdriver.AzureNIC {
	return netdriver.AzureNIC{Name: name, ResourceGroup: "rg-nic", IPConfigs: []netdriver.AzureIPConfig{
		{Name: "ipc", LBBackendPoolIDs: pools, LBInboundNatRuleIDs: natRules},
	}}
}

// Every read of a load balancer lists the ipConfigurations in its own pools,
// whatever case the NIC used, and nothing for a pool or balancer it lacks.
func TestPoolMembersOnEveryRead(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	m.SetNetworkInterfaces(fixedNICs{
		nicOn("a", []string{lbChildID("LB", "backendAddressPools/WEB")}, nil),
		nicOn("b", []string{
			lbChildID("lb", "backendAddressPools/web"), lbChildID("lb", "backendAddressPools/ghost"),
			lbChildID("other", "backendAddressPools/web"), "not-an-id",
		}, nil),
		nicOn("c", nil, []string{lbChildID("lb", "inboundNatRules/web")}),
	})

	want := map[string][]driver.AzureLBPoolMember{"web": {
		{Subscription: m.opts.AccountID, ResourceGroup: "rg-nic", NetworkInterface: "a", IPConfiguration: "ipc"},
		{Subscription: m.opts.AccountID, ResourceGroup: "rg-nic", NetworkInterface: "b", IPConfiguration: "ipc"},
	}}

	created, err := m.CreateOrUpdateAzureLoadBalancer(ctx, memberRG, "lb", driver.AzureLoadBalancer{
		BackendPools: []string{"web", "db"},
		PoolMembers:  map[string][]driver.AzureLBPoolMember{"db": {{NetworkInterface: "made-up"}}},
	})
	require.NoError(t, err)
	assert.Equal(t, want, created.PoolMembers, "create")

	got, err := m.GetAzureLoadBalancer(ctx, memberRG, "lb")
	require.NoError(t, err)
	assert.Equal(t, want, got.PoolMembers, "get")

	list, err := m.ListAzureLoadBalancers(ctx, "")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, want, list[0].PoolMembers, "list")

	upserted, err := m.UpsertAzureLBBackendPool(ctx, memberRG, "lb", "web")
	require.NoError(t, err)
	assert.Equal(t, want, upserted.PoolMembers, "pool upsert")

	stored, ok := m.azureLBs.Get(azureLBKey(m.opts.AccountID, memberRG, "lb"))
	require.True(t, ok)
	assert.Nil(t, stored.PoolMembers, "members are computed, never stored")
}

// A load balancer a NIC references cannot be deleted, except by the resource
// group cascade.
func TestDeleteReferencedLoadBalancer(t *testing.T) {
	tests := []struct {
		name string
		nic  netdriver.AzureNIC
		want string
	}{
		{"pool", nicOn("a", []string{lbChildID("LB", "backendAddressPools/web")}, nil), "network interface a through a backend address pool"},
		{"nat rule", nicOn("b", nil, []string{lbChildID("lb", "inboundNatRules/rdp")}), "network interface b through an inbound NAT rule"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newTestMock()

			_, err := m.CreateOrUpdateAzureLoadBalancer(ctx, memberRG, "lb", driver.AzureLoadBalancer{BackendPools: []string{"web"}})
			require.NoError(t, err)

			m.SetNetworkInterfaces(fixedNICs{tc.nic})

			err = m.DeleteAzureLoadBalancer(ctx, memberRG, "lb")
			require.Error(t, err)
			assert.True(t, cerrors.IsFailedPrecondition(err))
			assert.Equal(t, driver.AzureCodeLoadBalancerInUse, cerrors.ReasonOf(err))
			assert.Contains(t, cerrors.Message(err), tc.want)

			_, err = m.GetAzureLoadBalancer(ctx, memberRG, "lb")
			require.NoError(t, err, "the refused delete kept the load balancer")

			require.NoError(t, m.PurgeAzureLoadBalancer(ctx, memberRG, "lb"))
			assert.True(t, cerrors.IsNotFound(m.DeleteAzureLoadBalancer(ctx, memberRG, "lb")))
		})
	}
}
