// Package driver defines the contract for Azure Synapse Analytics
// (Microsoft.Synapse/workspaces): workspaces and their dedicated SQL pools,
// Spark (big data) pools, integration runtimes, IP firewall rules and managed
// identity SQL control setting.
//
// Synapse is Azure-only, so AWS and GCP have no counterpart. The contract is
// the ARM control plane; no SQL or Spark query runs.
//
// A get, a create or a list under a missing parent returns NotFound; when the
// workspace of a child is missing, the error's reason is ReasonParentNotFound.
// A delete reports whether the resource existed, because ARM answers the
// delete of an absent resource with success.
package driver

// ReasonParentNotFound is the reason of a NotFound error about the workspace
// of a child resource, not the child itself.
const ReasonParentNotFound = "ParentNotFound"

// Synapse is the Synapse Analytics control plane.
//
//cloudemu:primary
type Synapse interface {
	Workspaces
	SQLPools
	BigDataPools
	IntegrationRuntimes
	SQLControls
	FirewallRules
	Operations
}
