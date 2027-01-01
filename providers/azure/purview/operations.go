package purview

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/purview/driver"
)

const opOrigin = "user,system"

// ListOperations returns the Microsoft.Purview provider operations catalog.
func (*Mock) ListOperations(_ context.Context) ([]driver.Operation, error) {
	return append([]driver.Operation(nil), purviewOperations...), nil
}

// purviewOperations is a representative static catalog of the RBAC operations
// exposed by Microsoft.Purview.
//
//nolint:gochecknoglobals // immutable static catalog
var purviewOperations = []driver.Operation{
	pvOp("operations/read", "operations", "Read", "List Microsoft.Purview operations"),
	pvOp("accounts/read", "accounts", "Read", "Get or list Purview accounts"),
	pvOp("accounts/write", "accounts", "Write", "Create or update a Purview account"),
	pvOp("accounts/delete", "accounts", "Delete", "Delete a Purview account"),
	pvOp("accounts/listkeys/action", "accounts", "List keys", "List keys for a Purview account"),
	pvOp("accounts/privateEndpointConnections/read", "privateEndpointConnections", "Read", "Get or list private endpoint connections"),
	pvOp("accounts/privateEndpointConnections/write", "privateEndpointConnections",
		"Write", "Create or update a private endpoint connection"),
	pvOp("accounts/privateEndpointConnections/delete", "privateEndpointConnections", "Delete", "Delete a private endpoint connection"),
	pvOp("accounts/privateLinkResources/read", "privateLinkResources", "Read", "Get or list private link resources"),
	pvOp("checkNameAvailability/action", "checkNameAvailability", "Check name availability", "Check Purview account name availability"),
}

func pvOp(name, resource, verb, description string) driver.Operation {
	return driver.Operation{
		Name:         driver.ProviderNamespace + "/" + name,
		Origin:       opOrigin,
		IsDataAction: false,
		Provider:     driver.ProviderNamespace,
		Resource:     resource,
		Operation:    verb,
		Description:  description,
	}
}
