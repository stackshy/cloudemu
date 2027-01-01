package datafactory

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

const opOrigin = "user,system"

// ListOperations returns the Microsoft.DataFactory provider operations list.
func (*Mock) ListOperations(_ context.Context) ([]driver.Operation, error) {
	return append([]driver.Operation(nil), datafactoryOperations...), nil
}

// datafactoryOperations is a representative static catalog of the RBAC
// operations exposed by Microsoft.DataFactory.
//
//nolint:gochecknoglobals // immutable static catalog
var datafactoryOperations = []driver.Operation{
	dfOp("operations/read", "operations", "Read", "List Microsoft.DataFactory operations"),
	dfOp("factories/read", "factories", "Read", "Get or list data factories"),
	dfOp("factories/write", "factories", "Write", "Create or update a data factory"),
	dfOp("factories/delete", "factories", "Delete", "Delete a data factory"),
	dfOp("factories/linkedservices/read", "linkedservices", "Read", "Get or list linked services"),
	dfOp("factories/linkedservices/write", "linkedservices", "Write", "Create or update a linked service"),
	dfOp("factories/linkedservices/delete", "linkedservices", "Delete", "Delete a linked service"),
	dfOp("factories/datasets/read", "datasets", "Read", "Get or list datasets"),
	dfOp("factories/datasets/write", "datasets", "Write", "Create or update a dataset"),
	dfOp("factories/datasets/delete", "datasets", "Delete", "Delete a dataset"),
	dfOp("factories/pipelines/read", "pipelines", "Read", "Get or list pipelines"),
	dfOp("factories/pipelines/write", "pipelines", "Write", "Create or update a pipeline"),
	dfOp("factories/pipelines/delete", "pipelines", "Delete", "Delete a pipeline"),
	dfOp("factories/pipelines/createrun/action", "pipelines", "Create run", "Create a pipeline run"),
	dfOp("factories/triggers/read", "triggers", "Read", "Get or list triggers"),
	dfOp("factories/triggers/write", "triggers", "Write", "Create or update a trigger"),
	dfOp("factories/triggers/delete", "triggers", "Delete", "Delete a trigger"),
	dfOp("factories/triggers/start/action", "triggers", "Start", "Start a trigger"),
	dfOp("factories/triggers/stop/action", "triggers", "Stop", "Stop a trigger"),
	dfOp("factories/integrationruntimes/read", "integrationruntimes", "Read", "Get or list integration runtimes"),
	dfOp("factories/integrationruntimes/write", "integrationruntimes", "Write", "Create or update an integration runtime"),
	dfOp("factories/integrationruntimes/delete", "integrationruntimes", "Delete", "Delete an integration runtime"),
	dfOp("factories/managedVirtualNetworks/read", "managedVirtualNetworks", "Read", "Get or list managed virtual networks"),
	dfOp("factories/managedVirtualNetworks/write", "managedVirtualNetworks", "Write", "Create or update a managed virtual network"),
}

func dfOp(name, resource, verb, description string) driver.Operation {
	return driver.Operation{
		Name:        providerNamespace + "/" + name,
		Origin:      opOrigin,
		Provider:    providerNamespace,
		Resource:    resource,
		Operation:   verb,
		Description: description,
	}
}
