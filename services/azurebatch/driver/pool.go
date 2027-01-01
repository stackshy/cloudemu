package driver

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// Pool is a stored Microsoft.Batch/batchAccounts/pools child resource. It is
// keyed under its parent account; deleting the account cascades to it.
type Pool struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	AccountName   string            `json:"accountName"`
	Name          string            `json:"name"`
	Tags          map[string]string `json:"tags,omitempty"`

	VMSize      string `json:"vmSize"`
	DisplayName string `json:"displayName,omitempty"`
	// DeploymentConfiguration round-trips verbatim (imageReference /
	// nodeAgentSkuId), so the wire body a caller sends is the one it reads back.
	DeploymentConfiguration json.RawMessage `json:"deploymentConfiguration,omitempty"`

	TargetDedicatedNodes    int    `json:"targetDedicatedNodes"`
	TargetLowPriorityNodes  int    `json:"targetLowPriorityNodes"`
	CurrentDedicatedNodes   int    `json:"currentDedicatedNodes"`
	CurrentLowPriorityNodes int    `json:"currentLowPriorityNodes"`
	ResizeTimeout           string `json:"resizeTimeout,omitempty"`

	// Computed, stable fields.
	AllocationState   string `json:"allocationState"`
	ProvisioningState string `json:"provisioningState"`
}

// ARMID returns the fully-qualified ARM resource id of the pool, nested under its
// parent account.
func (p *Pool) ARMID() string {
	return idgen.AzureID(p.Subscription, p.ResourceGroup, ProviderNamespace, AccountType, p.AccountName) +
		"/" + PoolType + "/" + p.Name
}

// PoolInput carries the mutable fields of a pool create/update request. Pointer
// fields distinguish "not supplied" (nil, preserve existing) from an explicit
// value, so a PATCH overlays only what it names.
type PoolInput struct {
	Tags                    map[string]string
	VMSize                  *string
	DisplayName             *string
	DeploymentConfiguration json.RawMessage
	TargetDedicatedNodes    *int
	TargetLowPriorityNodes  *int
	ResizeTimeout           *string
}
