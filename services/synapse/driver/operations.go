package driver

import "context"

// Operation describes one RBAC operation exposed at
// GET /providers/Microsoft.Synapse/operations. IsDataAction is a string
// because the Azure Synapse REST/SDK contract encodes it as "true"/"false".
type Operation struct {
	Name         string
	Origin       string
	IsDataAction string
	Provider     string
	Resource     string
	Operation    string
	Description  string
}

// Operations exposes the Microsoft.Synapse provider operations catalog.
type Operations interface {
	// ListOperations returns the Microsoft.Synapse provider operations catalog.
	ListOperations(ctx context.Context) ([]Operation, error)
}
