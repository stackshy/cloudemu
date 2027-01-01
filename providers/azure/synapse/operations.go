package synapse

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

const providerNamespace = "Microsoft.Synapse"

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func operation(ref driver.WorkspaceRef, location, verb, child string) opdriver.Start {
	loc := strings.ToLower(strings.ReplaceAll(location, " ", ""))

	return opdriver.ARMStart(idgen.AzureOperationPath(ref.Subscription, loc, providerNamespace, idgen.UUID()), providerNamespace, verb,
		idgen.AzureID(ref.Subscription, ref.ResourceGroup, providerNamespace, "workspaces", ref.Name)+child)
}

// childOperation describes an operation on a child of ws, in ws's location.
func (m *Mock) childOperation(ws driver.WorkspaceRef, verb, kind, name string) opdriver.Start {
	return operation(ws, m.location(ws), verb, "/"+kind+"/"+name)
}

func (*Mock) createOrUpdateWorkspaceOperation(
	_ context.Context, ref driver.WorkspaceRef, _ *driver.WorkspaceInput, out *driver.Workspace, _ bool,
) (opdriver.Start, bool) {
	return operation(ref, out.Location, "createOrUpdate", ""), true
}

func (*Mock) updateWorkspaceOperation(
	_ context.Context, ref driver.WorkspaceRef, _ *driver.WorkspaceInput, out *driver.Workspace,
) (opdriver.Start, bool) {
	return operation(ref, out.Location, "update", ""), true
}

func (*Mock) deleteWorkspaceOperation(_ context.Context, ref driver.WorkspaceRef, existed bool) (opdriver.Start, bool) {
	return operation(ref, "global", "delete", ""), existed
}

func (m *Mock) createOrUpdateSQLPoolOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, _ *driver.SQLPoolInput, _ *driver.SQLPool,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "createOrUpdate", "sqlPools", name), true
}

func (m *Mock) deleteSQLPoolOperation(_ context.Context, ws driver.WorkspaceRef, name string, existed bool) (opdriver.Start, bool) {
	return m.childOperation(ws, "delete", "sqlPools", name), existed
}

func (m *Mock) pauseSQLPoolOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, _ *driver.SQLPool,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "pause", "sqlPools", name), true
}

func (m *Mock) resumeSQLPoolOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, _ *driver.SQLPool,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "resume", "sqlPools", name), true
}

func (m *Mock) createOrUpdateBigDataPoolOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, _ *driver.BigDataPoolInput, _ *driver.BigDataPool,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "createOrUpdate", "bigDataPools", name), true
}

func (m *Mock) deleteBigDataPoolOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, existed bool,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "delete", "bigDataPools", name), existed
}

func (m *Mock) createOrUpdateIntegrationRuntimeOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, _ json.RawMessage, _ *driver.IntegrationRuntime,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "createOrUpdate", "integrationRuntimes", name), true
}

func (m *Mock) deleteIntegrationRuntimeOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, existed bool,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "delete", "integrationRuntimes", name), existed
}

func (m *Mock) startIntegrationRuntimeOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, _ *driver.IntegrationRuntimeStatus,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "start", "integrationRuntimes", name), true
}

func (m *Mock) stopIntegrationRuntimeOperation(_ context.Context, ws driver.WorkspaceRef, name string) (opdriver.Start, bool) {
	return m.childOperation(ws, "stop", "integrationRuntimes", name), true
}

func (m *Mock) createOrUpdateFirewallRuleOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, _ driver.FirewallRuleRange, _ *driver.FirewallRule, _ bool,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "createOrUpdate", "firewallRules", name), true
}

func (m *Mock) deleteFirewallRuleOperation(
	_ context.Context, ws driver.WorkspaceRef, name string, existed bool,
) (opdriver.Start, bool) {
	return m.childOperation(ws, "delete", "firewallRules", name), existed
}

func (m *Mock) replaceAllFirewallRulesOperation(
	_ context.Context, ws driver.WorkspaceRef, _ map[string]driver.FirewallRuleRange,
) (opdriver.Start, bool) {
	return operation(ws, m.location(ws), "replaceAllIpFirewallRules", ""), true
}

// location is the location of a workspace, which may have been deleted since.
func (m *Mock) location(ref driver.WorkspaceRef) string {
	ws, ok := m.workspaces.Get(workspaceKey(ref))
	if !ok {
		return ""
	}

	return ws.Workspace.Location
}
