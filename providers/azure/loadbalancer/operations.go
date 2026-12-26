package loadbalancer

import (
	"cmp"
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	providerNamespace = "Microsoft.Network"

	// defaultOperationLocation is the location of an operation on a load
	// balancer that has none.
	defaultOperationLocation = "eastus"
)

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

// putOperation describes the PUT of lb, or of its child.
func (m *Mock) putOperation(ctx context.Context, lb *driver.AzureLoadBalancer, child string) opdriver.Start {
	sub := scope.SubscriptionOr(ctx, m.opts.AccountID)
	loc := cmp.Or(strings.ToLower(strings.ReplaceAll(lb.Location, " ", "")), defaultOperationLocation)

	return opdriver.ARMStart(idgen.AzureOperationPath(sub, loc, providerNamespace, idgen.UUID()), providerNamespace, "createOrUpdate",
		idgen.AzureID(sub, lb.ResourceGroup, providerNamespace, "loadBalancers", lb.Name)+child)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createOrUpdateAzureLoadBalancerOperation(
	ctx context.Context, _, _ string, _ driver.AzureLoadBalancer, out *driver.AzureLoadBalancer,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out, ""), true
}

func (m *Mock) upsertAzureLBBackendPoolOperation(
	ctx context.Context, _, _, poolName string, out *driver.AzureLoadBalancer,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out, "/backendAddressPools/"+poolName), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) upsertAzureLBNatRuleOperation(
	ctx context.Context, _, _, natRuleName string, _ driver.AzureLBNatRule, out *driver.AzureLoadBalancer,
) (opdriver.Start, bool) {
	return m.putOperation(ctx, out, "/inboundNatRules/"+natRuleName), true
}
