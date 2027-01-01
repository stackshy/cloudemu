package managedcassandra

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	mcdriver "github.com/stackshy/cloudemu/v2/services/managedcassandra/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// OperationInvokeCommand is the type of the operation InvokeCommand starts.
	// Its Result is the command output, a JSON string.
	OperationInvokeCommand = "invokeCommand"

	providerNamespace = "Microsoft.DocumentDB"

	// operationLocation is the location in the poll URL of a cluster action.
	operationLocation = "global"
)

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func (m *Mock) clusterOperation(ctx context.Context, action, rg, name string) opdriver.Start {
	sub := scope.SubscriptionOr(ctx, m.opts.AccountID)

	return opdriver.ARMStart(idgen.AzureOperationPath(sub, operationLocation, providerNamespace, idgen.UUID()),
		providerNamespace, action, idgen.AzureID(sub, rg, providerNamespace, "cassandraClusters", name))
}

func (m *Mock) deallocateClusterOperation(ctx context.Context, rg, name string, _ *mcdriver.Cluster) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, "deallocate", rg, name), true
}

func (m *Mock) startClusterOperation(ctx context.Context, rg, name string, _ *mcdriver.Cluster) (opdriver.Start, bool) {
	return m.clusterOperation(ctx, "start", rg, name), true
}

func (m *Mock) invokeCommandOperation(ctx context.Context, rg, name, _, _, out string) (opdriver.Start, bool) {
	result, err := json.Marshal(out)
	if err != nil {
		return opdriver.Start{}, false
	}

	s := m.clusterOperation(ctx, OperationInvokeCommand, rg, name)
	s.ResultPath = s.Name // the poll of the Location URL returns the output
	s.Result = result

	return s, true
}
