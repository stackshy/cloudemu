package cosmospostgresql

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// operationLocation is the location in the poll URL of a cluster action.
const operationLocation = "global"

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func (m *Mock) clusterOperation(ctx context.Context, action, rg, name string) (opdriver.Start, bool) {
	s := opdriver.ARMStart(
		idgen.AzureOperationPath(scope.SubscriptionOr(ctx, m.opts.AccountID), operationLocation, providerNamespace, idgen.UUID()),
		providerNamespace, action, m.clusterResourceID(rg, name))
	s.ResultPath = s.Name // ARM answers these actions with Location only

	return s, true
}

func (m *Mock) restartClusterOperation(ctx context.Context, rg, name string) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, "restart", rg, name)
}

func (m *Mock) startClusterOperation(ctx context.Context, rg, name string) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, "start", rg, name)
}

func (m *Mock) stopClusterOperation(ctx context.Context, rg, name string) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, "stop", rg, name)
}

func (m *Mock) promoteReadReplicaOperation(ctx context.Context, rg, name string) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, "promote", rg, name)
}
