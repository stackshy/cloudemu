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

// AzureOperations is an optional Azure-only capability for the
// Microsoft.Compute provider operations catalog (GET /providers/Microsoft.Compute/operations).
// Only the Azure virtualmachines mock implements it.
type AzureOperations interface {
	ListOperations(ctx context.Context) ([]AzureOperation, error)
}
