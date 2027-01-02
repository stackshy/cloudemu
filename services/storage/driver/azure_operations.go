package driver

import "context"

// AzureOperation describes one RBAC operation exposed at
// GET /providers/Microsoft.Storage/operations.
type AzureOperation struct {
	Name        string
	Origin      string
	Provider    string
	Resource    string
	Operation   string
	Description string
}

// AzureOperations exposes the Microsoft.Storage provider operations catalog.
// Only the Azure blobstorage mock implements it.
type AzureOperations interface {
	// ListOperations returns the Microsoft.Storage provider operations catalog.
	ListOperations(ctx context.Context) ([]AzureOperation, error)
}
