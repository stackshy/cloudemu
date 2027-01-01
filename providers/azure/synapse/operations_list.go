package synapse

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

const opOrigin = "user,system"

// ListOperations returns the Microsoft.Synapse provider operations catalog.
func (*Mock) ListOperations(_ context.Context) ([]driver.Operation, error) {
	return append([]driver.Operation(nil), synapseOperations...), nil
}

// synapseOperations is a representative static catalog of the RBAC operations
// exposed by Microsoft.Synapse.
//
//nolint:gochecknoglobals // immutable static catalog
var synapseOperations = []driver.Operation{
	synOp("operations/read", "operations", "Read", "List Microsoft.Synapse operations"),
	synOp("workspaces/read", "workspaces", "Read", "Get or list Synapse workspaces"),
	synOp("workspaces/write", "workspaces", "Write", "Create or update a Synapse workspace"),
	synOp("workspaces/delete", "workspaces", "Delete", "Delete a Synapse workspace"),
	synOp("workspaces/sqlPools/read", "sqlPools", "Read", "Get or list SQL pools"),
	synOp("workspaces/sqlPools/write", "sqlPools", "Write", "Create or update a SQL pool"),
	synOp("workspaces/sqlPools/delete", "sqlPools", "Delete", "Delete a SQL pool"),
	synOp("workspaces/sqlPools/pause/action", "sqlPools", "Pause", "Pause a SQL pool"),
	synOp("workspaces/sqlPools/resume/action", "sqlPools", "Resume", "Resume a SQL pool"),
	synOp("workspaces/bigDataPools/read", "bigDataPools", "Read", "Get or list Big Data pools"),
	synOp("workspaces/bigDataPools/write", "bigDataPools", "Write", "Create or update a Big Data pool"),
	synOp("workspaces/bigDataPools/delete", "bigDataPools", "Delete", "Delete a Big Data pool"),
	synOp("workspaces/integrationRuntimes/read", "integrationRuntimes", "Read", "Get or list integration runtimes"),
	synOp("workspaces/integrationRuntimes/write", "integrationRuntimes", "Write", "Create or update an integration runtime"),
	synOp("workspaces/integrationRuntimes/delete", "integrationRuntimes", "Delete", "Delete an integration runtime"),
	synOp("workspaces/integrationRuntimes/start/action", "integrationRuntimes", "Start", "Start an integration runtime"),
	synOp("workspaces/integrationRuntimes/stop/action", "integrationRuntimes", "Stop", "Stop an integration runtime"),
	synOp("workspaces/firewallRules/read", "firewallRules", "Read", "Get or list IP firewall rules"),
	synOp("workspaces/firewallRules/write", "firewallRules", "Write", "Create or update an IP firewall rule"),
	synOp("workspaces/firewallRules/delete", "firewallRules", "Delete", "Delete an IP firewall rule"),
	synOp("workspaces/managedIdentitySqlControlSettings/read", "managedIdentitySqlControlSettings",
		"Read", "Get managed identity SQL control settings"),
	synOp("workspaces/managedIdentitySqlControlSettings/write", "managedIdentitySqlControlSettings",
		"Write", "Update managed identity SQL control settings"),
}

func synOp(name, resource, verb, description string) driver.Operation {
	return driver.Operation{
		Name:         providerNamespace + "/" + name,
		Origin:       opOrigin,
		IsDataAction: "false",
		Provider:     providerNamespace,
		Resource:     resource,
		Operation:    verb,
		Description:  description,
	}
}
