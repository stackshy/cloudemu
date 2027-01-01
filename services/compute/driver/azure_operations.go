package driver

import "context"

// AzureOperation describes one RBAC operation exposed at
// GET /providers/Microsoft.Compute/operations.
type AzureOperation struct {
	Name        string
	Origin      string
	Provider    string
	Resource    string
	Operation   string
	Description string
}

// AzureOperations exposes the Microsoft.Compute provider operations catalog.
// Only the Azure virtualmachines mock implements it.
type AzureOperations interface {
	// ListOperations returns the Microsoft.Compute provider operations catalog.
	ListOperations(ctx context.Context) ([]AzureOperation, error)
}
