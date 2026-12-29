package loadbalancer

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

func TestAzureLBRefusesBadChildren(t *testing.T) {
	rule := func(r driver.AzureLBRule) driver.AzureLoadBalancer {
		return driver.AzureLoadBalancer{Rules: []driver.AzureLBRule{r}}
	}

	for name, lb := range map[string]driver.AzureLoadBalancer{
		"repeated frontend":      {Frontends: []driver.AzureLBFrontend{{Name: "a"}, {Name: "a"}}},
		"repeated pool":          {BackendPools: []string{"a", "a"}},
		"repeated probe":         {Probes: []driver.AzureLBProbe{{Name: "a"}, {Name: "a"}}},
		"repeated rule":          {Rules: []driver.AzureLBRule{{Name: "a"}, {Name: "a"}}},
		"repeated NAT rule":      {NatRules: []driver.AzureLBNatRule{{Name: "a"}, {Name: "a"}}},
		"repeated NAT pool":      {NatPools: []driver.AzureLBNatPool{{Name: "a"}, {Name: "a"}}},
		"repeated outbound rule": {OutboundRules: []driver.AzureLBOutboundRule{{Name: "a"}, {Name: "a"}}},
		"missing frontend":       rule(driver.AzureLBRule{Name: "a", FrontendName: "ghost"}),
		"missing pool":           rule(driver.AzureLBRule{Name: "a", BackendPoolName: "ghost"}),
		"missing probe":          rule(driver.AzureLBRule{Name: "a", ProbeName: "ghost"}),
	} {
		_, err := newTestMock().CreateOrUpdateAzureLoadBalancer(context.Background(), "rg", "lb", lb)
		assert.True(t, cerrors.IsInvalidArgument(err), "%s: %v", name, err)
	}
}

func TestAzureLBDefaults(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	lb, err := m.CreateOrUpdateAzureLoadBalancer(ctx, "rg", "lb", driver.AzureLoadBalancer{
		Probes: []driver.AzureLBProbe{{Name: "p"}},
		Rules:  []driver.AzureLBRule{{Name: "r", FrontendPort: 80}},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"eastus", "Standard", "Regional"}, []string{lb.Location, lb.SKUName, lb.SKUTier})
	assert.Equal(t, driver.AzureLBProbe{Name: "p", IntervalInSeconds: 15, NumberOfProbes: 2, ProbeThreshold: 1}, lb.Probes[0])
	assert.Equal(t, driver.AzureLBRule{
		Name: "r", Protocol: "Tcp", FrontendPort: 80, BackendPort: 80, IdleTimeoutMin: 4, LoadDistribution: "Default",
	}, lb.Rules[0])

	lb, err = m.UpsertAzureLBNatRule(ctx, "rg", "lb", "n", driver.AzureLBNatRule{FrontendPort: 22})
	require.NoError(t, err)
	assert.Equal(t, driver.AzureLBNatRule{Name: "n", Protocol: "Tcp", FrontendPort: 22, BackendPort: 22, IdleTimeoutMin: 4}, lb.NatRules[0])
}

func TestGetAzureLBChild(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateOrUpdateAzureLoadBalancer(ctx, "rg", "lb", driver.AzureLoadBalancer{BackendPools: []string{"pool"}})
	require.NoError(t, err)

	_, err = m.GetAzureLoadBalancerChild(ctx, "rg", "lb", "backendAddressPools", "POOL")
	require.NoError(t, err)

	_, err = m.GetAzureLoadBalancerChild(ctx, "rg", "lb", "probes", "pool")
	assert.Equal(t, driver.AzureReasonChildNotFound, cerrors.ReasonOf(err))
}
