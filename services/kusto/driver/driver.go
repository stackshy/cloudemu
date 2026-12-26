// Package driver defines the contract for Azure Data Explorer
// (Microsoft.Kusto/clusters): clusters, their databases, and the control
// commands clients send to a cluster's query endpoint.
//
// Kusto is Azure-only, so AWS and GCP have no counterpart.
//
// A call on a missing cluster or database returns NotFound, except a delete:
// it reports whether the resource existed, because ARM answers the delete of
// an absent resource with success.
package driver

// Kusto is the Azure Data Explorer control plane and query data plane.
//
//cloudemu:primary
type Kusto interface {
	Clusters
	Databases
	Tables
}
