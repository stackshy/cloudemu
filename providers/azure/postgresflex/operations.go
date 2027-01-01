package postgresflex

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// operationLocation is the location in the poll URL of a server operation.
const operationLocation = "eastus"

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func (m *Mock) serverID(name string) string { return flexibleServerResourceID(m.opts.Region, name) }

func (m *Mock) operation(ctx context.Context, verb, target string) (opdriver.Start, bool) {
	path := idgen.AzureLocationPath(scope.SubscriptionOr(ctx, m.opts.AccountID), operationLocation, armProvider,
		"azureAsyncOperation", idgen.UUID())

	return opdriver.ARMStart(path, armProvider, verb, target), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createInstanceOperation(
	ctx context.Context, _ rdsdriver.InstanceConfig, out *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.operation(ctx, "create", out.ARN)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) modifyInstanceOperation(
	ctx context.Context, _ string, _ rdsdriver.ModifyInstanceInput, out *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.operation(ctx, "update", out.ARN)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) modifyInstanceInScopeOperation(
	ctx context.Context, id string, input rdsdriver.ModifyInstanceInput, _ scope.Scope, out *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.modifyInstanceOperation(ctx, id, input, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) restoreInstanceFromSnapshotOperation(
	ctx context.Context, _ rdsdriver.RestoreInstanceInput, out *rdsdriver.Instance,
) (opdriver.Start, bool) {
	return m.operation(ctx, "restore", out.ARN)
}

func (m *Mock) deleteInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.operation(ctx, "delete", m.serverID(id))
}

func (m *Mock) deleteInstanceInScopeOperation(ctx context.Context, id string, _ scope.Scope) (opdriver.Start, bool) {
	return m.operation(ctx, "delete", m.serverID(id))
}

func (m *Mock) startInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.operation(ctx, "start", m.serverID(id))
}

func (m *Mock) stopInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.operation(ctx, "stop", m.serverID(id))
}

func (m *Mock) rebootInstanceOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.operation(ctx, "restart", m.serverID(id))
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createDatabaseOperation(
	ctx context.Context, _ rdsdriver.DatabaseConfig, out *rdsdriver.Database,
) (opdriver.Start, bool) {
	return m.operation(ctx, "create", out.ARN)
}

func (m *Mock) deleteDatabaseOperation(ctx context.Context, server, name string) (opdriver.Start, bool) {
	return m.operation(ctx, "delete", m.serverID(server)+"/databases/"+name)
}

func (m *Mock) createFirewallRuleOperation(
	ctx context.Context, _ rdsdriver.FirewallRuleConfig, out *rdsdriver.FirewallRule,
) (opdriver.Start, bool) {
	return m.operation(ctx, "create", out.ARN)
}

func (m *Mock) deleteFirewallRuleOperation(ctx context.Context, server, name string) (opdriver.Start, bool) {
	return m.operation(ctx, "delete", m.serverID(server)+"/firewallRules/"+name)
}

func (m *Mock) setConfigurationOperation(
	ctx context.Context, _ rdsdriver.ConfigurationConfig, out *rdsdriver.Configuration,
) (opdriver.Start, bool) {
	return m.operation(ctx, "update", out.ARN)
}

func (m *Mock) promoteReplicaOperation(ctx context.Context, id string) (opdriver.Start, bool) {
	return m.operation(ctx, "update", m.serverID(id))
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) setServerAdministratorOperation(
	ctx context.Context, _ rdsdriver.ServerAdministratorConfig, out *rdsdriver.ServerAdministrator,
) (opdriver.Start, bool) {
	return m.operation(ctx, "update", out.ARN)
}

func (m *Mock) deleteServerAdministratorOperation(ctx context.Context, server, objectID string) (opdriver.Start, bool) {
	return m.operation(ctx, "delete", m.serverID(server)+"/administrators/"+objectID)
}

func (m *Mock) setVirtualEndpointOperation(
	ctx context.Context, _ rdsdriver.VirtualEndpointConfig, out *rdsdriver.VirtualEndpoint,
) (opdriver.Start, bool) {
	return m.operation(ctx, "create", out.ARN)
}

func (m *Mock) updateVirtualEndpointOperation(
	ctx context.Context, _ rdsdriver.VirtualEndpointConfig, out *rdsdriver.VirtualEndpoint,
) (opdriver.Start, bool) {
	return m.operation(ctx, "update", out.ARN)
}

func (m *Mock) deleteVirtualEndpointOperation(ctx context.Context, server, name string) (opdriver.Start, bool) {
	return m.operation(ctx, "delete", m.serverID(server)+"/virtualEndpoints/"+name)
}
