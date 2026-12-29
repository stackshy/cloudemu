// Package driver holds the types of Azure Batch (Microsoft.Batch)
// implementations: accounts, their keys and pools, and the inputs that write
// them. AWS Batch is a different API with its own driver, services/batch/driver.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.Batch"
	// AccountType is the ARM account resource type segment.
	AccountType = "batchAccounts"
	// PoolType is the ARM child resource type segment.
	PoolType = "pools"
)

// Account is a stored Microsoft.Batch/batchAccounts resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create and never regenerated on a read.
type Account struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`

	PoolAllocationMode   string `json:"poolAllocationMode"`
	AutoStorageAccountID string `json:"autoStorageAccountId,omitempty"`

	// Computed, stable fields.
	AccountEndpoint                       string `json:"accountEndpoint"`
	NodeManagementEndpoint                string `json:"nodeManagementEndpoint"`
	ProvisioningState                     string `json:"provisioningState"`
	DedicatedCoreQuota                    int    `json:"dedicatedCoreQuota"`
	LowPriorityCoreQuota                  int    `json:"lowPriorityCoreQuota"`
	DedicatedCoreQuotaPerVMFamilyEnforced bool   `json:"dedicatedCoreQuotaPerVMFamilyEnforced"`
	PoolQuota                             int    `json:"poolQuota"`
	ActiveJobAndJobScheduleQuota          int    `json:"activeJobAndJobScheduleQuota"`

	// Account keys, minted once at create and regenerated only on demand. The
	// generation counters make a regenerate deterministic yet distinct: the key
	// derives from the seed plus its generation, so regenerating one key never
	// perturbs the other.
	PrimaryKey      string `json:"primaryKey"`
	SecondaryKey    string `json:"secondaryKey"`
	PrimaryKeyGen   int    `json:"primaryKeyGen"`
	SecondaryKeyGen int    `json:"secondaryKeyGen"`
}

// ARMID returns the fully-qualified ARM resource id of the account.
func (a *Account) ARMID() string {
	return idgen.AzureID(a.Subscription, a.ResourceGroup, ProviderNamespace, AccountType, a.Name)
}

// AccountKeys is the {accountName, primary, secondary} triple listKeys and
// regenerateKey return.
type AccountKeys struct {
	AccountName string
	Primary     string
	Secondary   string
}

// AccountInput carries the mutable fields of an account create/update request.
// The pointer fields distinguish "not supplied" (nil, preserve existing) from an
// explicit value, so a PATCH overlays only what it names.
type AccountInput struct {
	Tags                 map[string]string
	PoolAllocationMode   *string
	AutoStorageAccountID *string
}

// Batch is the interface that a Batch provider implements.
//
//cloudemu:primary
type Batch interface {
	CreateOrUpdateAccount(
		ctx context.Context, sub, rg, name, location string, in *AccountInput,
	) (Account, bool, error)
	GetAccount(ctx context.Context, sub, rg, name string) (Account, error)
	DeleteAccount(ctx context.Context, sub, rg, name string) (bool, error)
	ListAccountsByResourceGroup(ctx context.Context, sub, rg string) ([]Account, error)
	ListAccountsBySubscription(ctx context.Context, sub string) ([]Account, error)
	ListKeys(ctx context.Context, sub, rg, name string) (AccountKeys, error)
	RegenerateKey(ctx context.Context, sub, rg, name, keyName string) (AccountKeys, error)
	// SyncAutoStorageKeys reads the keys of the linked storage account again,
	// or returns NotFound without the Batch account.
	SyncAutoStorageKeys(ctx context.Context, sub, rg, name string) error

	CreateOrUpdatePool(
		ctx context.Context, sub, rg, account, name string, in *PoolInput,
	) (Pool, bool, error)
	GetPool(ctx context.Context, sub, rg, account, name string) (Pool, error)
	DeletePool(ctx context.Context, sub, rg, account, name string) (bool, error)
	ListPoolsByAccount(ctx context.Context, sub, rg, account string) ([]Pool, error)
	Resize(
		ctx context.Context, sub, rg, account, name string, targetDedicated, targetLowPriority *int,
	) (Pool, error)
	StopResize(ctx context.Context, sub, rg, account, name string) (Pool, error)
}
