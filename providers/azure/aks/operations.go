package aks

import (
	"cmp"
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// operationLocation is the location in the poll URL of a cluster operation.
const operationLocation = "eastus"

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func (m *Mock) clusterOperation(ctx context.Context, action string, c *ManagedCluster) (opdriver.Start, bool) {
	sub := cmp.Or(c.Subscription, scope.SubscriptionOr(ctx, m.opts.AccountID))

	return opdriver.ARMStart(idgen.AzureOperationPath(sub, operationLocation, armProvider, idgen.UUID()),
		armProvider, action, ClusterResourceID(sub, c.ResourceGroup, c.Name)), true
}

func (m *Mock) startClusterOperation(ctx context.Context, _, _ string, out *ManagedCluster) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, "start", out)
}

func (m *Mock) stopClusterOperation(ctx context.Context, _, _ string, out *ManagedCluster) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, "stop", out)
}
