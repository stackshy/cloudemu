package blobstorage

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.AzureOperations = (*Mock)(nil)

// ListOperations returns the provider catalog even before the first account is created.
func (*Mock) ListOperations(_ context.Context) ([]driver.AzureOperation, error) {
	return []driver.AzureOperation{
		storageOp("operations/read", "operations", "Read", "List Microsoft.Storage operations"),
		storageOp("checkNameAvailability/read", "storageAccounts", "Check name availability", "Check whether a storage account name is available"),
		storageOp("storageAccounts/read", "storageAccounts", "Read", "Get or list storage accounts"),
		storageOp("storageAccounts/write", "storageAccounts", "Write", "Create or update a storage account"),
		storageOp("storageAccounts/delete", "storageAccounts", "Delete", "Delete a storage account"),
		storageOp("storageAccounts/listKeys/action", "storageAccounts", "List keys", "List storage account keys"),
		storageOp("storageAccounts/regenerateKey/action", "storageAccounts", "Regenerate key", "Regenerate a storage account key"),
	}, nil
}

func storageOp(name, resource, operation, description string) driver.AzureOperation {
	return driver.AzureOperation{
		Name:        "Microsoft.Storage/" + name,
		Origin:      "user,system",
		Provider:    "Microsoft.Storage",
		Resource:    resource,
		Operation:   operation,
		Description: description,
	}
}
