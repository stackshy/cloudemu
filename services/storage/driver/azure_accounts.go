package driver

import (
	"cmp"
	"context"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// AzureDefaultStorageAccount is the account that owns the default blob
// namespace: containers created without an account (the bare data-plane host
// and every portable Bucket call) belong to it.
const AzureDefaultStorageAccount = "cloudemu"

// StorageAccountRef is an Azure storage account as its own resource, separate
// from the blob containers it holds. Subscription is empty only when a Go
// library caller created the account without one; an empty subscription
// matches any caller.
type StorageAccountRef struct {
	Name          string
	Subscription  string
	ResourceGroup string
	CreatedAt     string
}

// AzureReasonAccountExists is an AlreadyExists for a storage account name
// another resource group or subscription owns.
const AzureReasonAccountExists = "AccountExists"

// AzureReasonPublicAccess is a FailedPrecondition for public access to a
// container of an account that does not allow it.
const AzureReasonPublicAccess = "PublicAccessNotPermitted"

// AzureAccountOf returns the name of the account that owns the container with
// this store key.
func AzureAccountOf(containerKey string) string {
	account, _ := SplitAzureContainerKey(containerKey)

	return cmp.Or(account, AzureDefaultStorageAccount)
}

// CheckPublicAccess refuses a public access level for an account that was set
// to allow none.
func (a *AccountAttributes) CheckPublicAccess(level string) error {
	if level == "" || a.AllowBlobPublicAccess == nil || *a.AllowBlobPublicAccess {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, AzureReasonPublicAccess,
		"Public access is not permitted on this storage account.")
}

// AzureAccountOwner is the detail of an AzureReasonAccountExists error: the
// resource group and subscription that own the name. Both are empty for the
// reserved default account.
type AzureAccountOwner struct {
	Subscription  string
	ResourceGroup string
}

// Refusal is the answer to a create of account name from subscription, when o
// owns the name. An owner without a resource group is the reserved default
// account, which no caller owns.
func (o AzureAccountOwner) Refusal(name, subscription string) error {
	if o.ResourceGroup == "" ||
		(o.Subscription != "" && subscription != "" && !strings.EqualFold(o.Subscription, subscription)) {
		return cerrors.NewReason(cerrors.AlreadyExists, "StorageAccountAlreadyTaken",
			"The storage account named "+name+" is already taken.")
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, "StorageAccountInAnotherResourceGroup",
		"The account "+name+" is already in another resource group in this subscription.")
}

// ContainerEncryptionScope is the per-container encryption scope setting of
// the ARM blob container resource (defaultEncryptionScope and
// denyEncryptionScopeOverride). An empty DefaultEncryptionScope means the
// account default ($account-encryption-key).
type ContainerEncryptionScope struct {
	DefaultEncryptionScope      string
	DenyEncryptionScopeOverride bool
}

// AzureAccountAttributes keeps the settings of the storage accounts. Only the
// Azure blob mock implements it.
type AzureAccountAttributes interface {
	BucketAttributes

	// SetBucketAttributes replaces the attributes of an account.
	SetBucketAttributes(name string, attrs AccountAttributes)
	// UpdateBucketAttributes applies fn to the stored attributes in one step, so
	// two concurrent updates both count.
	UpdateBucketAttributes(
		ctx context.Context, bucket string, fn func(AccountAttributes) AccountAttributes,
	) (AccountAttributes, error)
}

// AzureStorageAccountMover is an OPTIONAL Azure-only capability, discovered by
// type assertion, backing the ARM moveResources action. Account names are
// global, so a move only re-records the owning subscription and resource
// group; the account's containers, blobs, keys and settings stay with it.
type AzureStorageAccountMover interface {
	// MoveStorageAccount re-homes the named account into sub/rg. It returns a
	// NotFound error when the account does not exist.
	MoveStorageAccount(ctx context.Context, name, sub, rg string) error
}

// AzureStorageAccounts is an OPTIONAL Azure-only capability, discovered by type
// assertion. It models storage accounts as a namespace of their own: an
// account is not a container, and each account holds its own containers. The
// shared Bucket interface is unchanged; containers of a named account are
// addressed through AzureContainerKey and never appear in ListBuckets.
type AzureStorageAccounts interface {
	// CreateStorageAccount registers the account. It reports created=false and
	// no error when the account already exists in the same resource group and a
	// compatible subscription. Any other owner yields AzureReasonAccountExists.
	CreateStorageAccount(ctx context.Context, a StorageAccountRef) (created bool, err error)
	GetStorageAccount(ctx context.Context, name string) (StorageAccountRef, error)
	ListStorageAccounts(ctx context.Context) ([]StorageAccountRef, error)
	// DeleteStorageAccount removes the account and all of its data: containers
	// (with their blobs), keys and account-level settings.
	DeleteStorageAccount(ctx context.Context, name string) error
	// ListAccountContainers lists the containers of one account by bare name.
	ListAccountContainers(ctx context.Context, account string) ([]BucketInfo, error)
	// ForceDeleteContainer deletes a container together with its blobs, the
	// way the ARM blob container DELETE does.
	ForceDeleteContainer(ctx context.Context, container string) error
	SetContainerEncryptionScope(ctx context.Context, container string, scope ContainerEncryptionScope) error
	ContainerEncryptionScope(ctx context.Context, container string) (ContainerEncryptionScope, error)

	// StorageAccountInScope returns the account of that name, or NotFound when
	// it lives in another subscription or resource group than ref names.
	StorageAccountInScope(ref *StorageAccountRef) (StorageAccountRef, error)
	// CheckStorageAccountName refuses a name no storage account can have.
	CheckStorageAccountName(name string) error
	// CheckStorageAccountSKU refuses a missing or unknown SKU name.
	CheckStorageAccountSKU(sku string) error
	// CheckStorageAccountProperties refuses an access tier or minimum TLS version Azure does not define.
	CheckStorageAccountProperties(accessTier, minTLS string) error
	// CheckStorageAccountLocation refuses a location that is no Azure region.
	CheckStorageAccountLocation(location string) error
	// CheckAccountSAS and CheckServiceSAS refuse a request for a shared access
	// signature that misses a parameter.
	CheckAccountSAS(req *AzureSASRequest) error
	CheckServiceSAS(req *AzureSASRequest) error
	// SASKey returns the value of the key a signature is made with: the one
	// named keyToSign, or key1.
	SASKey(keys []AccountKey, keyToSign string) (string, error)
	// CheckContainerResource, CheckQueueResource and CheckTableResource refuse the
	// name of a container, queue or table that is created through ARM.
	CheckContainerResource(name string) error
	CheckQueueResource(name string) error
	CheckTableResource(name string) error
	// CheckManagementPolicy returns NotFound for an account without a
	// management policy.
	CheckManagementPolicy(account string) error
	// CheckManagementPolicyName returns NotFound for any policy but "default".
	CheckManagementPolicyName(account, name string) error
	// CheckBlobServiceName refuses any blob service name but "default".
	CheckBlobServiceName(name string) error
}

// AzureSASRequest holds the parameters that ListAccountSas and ListServiceSas
// may require.
type AzureSASRequest struct {
	Services, ResourceTypes, Permission, Expiry string
	// CanonicalizedResource and Identifier belong to a service SAS.
	CanonicalizedResource, Identifier string
}

// AzureManagementPolicyKind is the AccountServiceSettings kind of an account's
// management policy.
const AzureManagementPolicyKind = "managementPolicies"

// AzureTableACLKind is the AccountServiceSettings kind that holds a table's
// stored access policies (a JSON []SignedIdentifier). The ARM table resource
// and the Table data plane's Get/Set Table ACL share it, and it goes away with
// the account.
func AzureTableACLKind(table string) string {
	return "tableacl/" + table
}

// AzureContainerKey returns the store key of container name in account. The
// default account's containers keep their bare name, so every existing caller
// is unchanged; other accounts' containers are qualified "account/name".
// Container names cannot contain "/", so the two forms never collide.
func AzureContainerKey(account, name string) string {
	if account == "" || account == AzureDefaultStorageAccount {
		return name
	}

	return account + "/" + name
}

// SplitAzureContainerKey is the inverse of AzureContainerKey. A bare key
// belongs to the default account, reported as "".
func SplitAzureContainerKey(key string) (account, name string) {
	if i := strings.IndexByte(key, '/'); i >= 0 {
		return key[:i], key[i+1:]
	}

	return "", key
}

// AzureOwner is SplitAzureContainerKey with the name of the default account for a
// bare key.
func AzureOwner(key string) (account, name string) {
	account, name = SplitAzureContainerKey(key)

	return cmp.Or(account, AzureDefaultStorageAccount), name
}

const (
	minAzureContainerNameLen = 3
	maxAzureContainerNameLen = 63
)

// ValidAzureContainerName reports whether name follows the Azure container
// naming rule: 3-63 characters of lower-case letters, digits and hyphens,
// starting and ending with a letter or digit, with no consecutive hyphens.
// "$root", "$web", "$logs" and "$blobchangefeed" are the system containers and are also valid.
func ValidAzureContainerName(name string) bool {
	switch name {
	case "$root", "$web", "$logs", "$blobchangefeed":
		return true
	}

	if len(name) < minAzureContainerNameLen || len(name) > maxAzureContainerNameLen {
		return false
	}

	if name[0] == '-' || name[len(name)-1] == '-' || strings.Contains(name, "--") {
		return false
	}

	return strings.IndexFunc(name, notContainerNameRune) < 0
}

// notContainerNameRune reports whether c is outside the container name
// alphabet (lower-case letters, digits and hyphen).
func notContainerNameRune(c rune) bool {
	return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-'
}

// queueNamePattern and tableNamePattern are the Azure naming rules: a queue is
// 3-63 lower-case letters, digits and single hyphens starting and ending with a
// letter or digit; a table is 3-63 letters and digits starting with a letter.
var (
	queueNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9]|-[a-z0-9])+$`)
	tableNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{2,62}$`)
)

// AzureStorageNameLengthOK reports whether a container or queue name has a
// legal length (3-63 characters). Real Azure answers a length violation with
// OutOfRangeInput and a bad character with InvalidResourceName, so the wire
// handlers check the length first.
func AzureStorageNameLengthOK(name string) bool {
	return len(name) >= minAzureContainerNameLen && len(name) <= maxAzureContainerNameLen
}

// ValidAzureQueueName reports whether name is a legal Azure queue name.
func ValidAzureQueueName(name string) bool {
	return len(name) >= minAzureContainerNameLen && len(name) <= maxAzureContainerNameLen && queueNamePattern.MatchString(name)
}

// ValidAzureTableName reports whether name is a legal Azure table name.
func ValidAzureTableName(name string) bool {
	return tableNamePattern.MatchString(name)
}
