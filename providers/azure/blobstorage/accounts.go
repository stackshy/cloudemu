package blobstorage

import (
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// Compile-time check that Mock satisfies the Azure storage-account namespace
// capability the ARM storage-account handler reaches by type assertion.
var _ driver.AzureStorageAccounts = (*Mock)(nil)
var _ driver.AzureStorageAccountMover = (*Mock)(nil)

// CreateStorageAccount registers a storage account. An account that already
// exists in the same resource group is an update (created=false). A record with
// no subscription (a Go library caller that sent none) matches any caller and
// is stamped with the caller's subscription. Any other owner is reported as
// driver.AzureReasonAccountExists so the caller can choose the real error code.
func (m *Mock) CreateStorageAccount(ctx context.Context, a driver.StorageAccountRef) (bool, error) {
	if a.Name == "" {
		return false, cerrors.New(cerrors.InvalidArgument, "storage account name cannot be empty")
	}

	// The default account owns the default namespace (the bare data-plane
	// host and every portable Bucket call), so its name is never available.
	if isDefaultAccount(a.Name) {
		return false, accountExists(a.Name, driver.AzureAccountOwner{})
	}

	// Wait for a delete of the same name to finish removing its blobs' bytes.
	release := m.engineOps.HoldKeys(ctx, a.Name)
	defer release()

	m.accountMu.Lock()
	defer m.accountMu.Unlock()

	cur, ok := m.accounts.Get(a.Name)
	if !ok {
		if a.CreatedAt == "" {
			a.CreatedAt = m.opts.Clock.Now().UTC().Format(blobTimeFormat)
		}

		m.accounts.Set(a.Name, a)

		return true, nil
	}

	if !subscriptionsCompatible(cur.Subscription, a.Subscription) || !strings.EqualFold(cur.ResourceGroup, a.ResourceGroup) {
		return false, accountExists(cur.Name, driver.AzureAccountOwner{Subscription: cur.Subscription, ResourceGroup: cur.ResourceGroup})
	}

	if cur.Subscription == "" && a.Subscription != "" {
		cur.Subscription = a.Subscription
		m.accounts.Set(cur.Name, cur)
	}

	return false, nil
}

// subscriptionsCompatible reports whether two subscriptions may refer to the
// same owner: an empty one (a Go library caller that sent none) matches
// anything.
func subscriptionsCompatible(a, b string) bool {
	return a == "" || b == "" || strings.EqualFold(a, b)
}

// GetStorageAccount returns the named account.
func (m *Mock) GetStorageAccount(_ context.Context, name string) (driver.StorageAccountRef, error) {
	a, ok := m.accounts.Get(name)
	if !ok {
		return driver.StorageAccountRef{}, cerrors.Newf(cerrors.NotFound, "storage account %q not found", name)
	}

	return a, nil
}

// ListStorageAccounts returns every account, sorted by name.
func (m *Mock) ListStorageAccounts(_ context.Context) ([]driver.StorageAccountRef, error) {
	all := m.accounts.All()
	out := make([]driver.StorageAccountRef, 0, len(all))

	for _, a := range all {
		out = append(out, a)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// DeleteStorageAccount removes an account and everything it holds: its
// containers (force-deleted with their blobs), its access keys, blob service
// properties, encryption and attributes. The match on container keys is
// bounded by the trailing slash, so deleting "pg" never touches "pg2/...".
// A default-namespace container that merely shares the account's name is not
// the account's data and survives.
func (m *Mock) DeleteStorageAccount(ctx context.Context, name string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.accountID(ctx, name))

	release := m.engineOps.HoldKeys(ctx, name)
	defer release()

	blobs, err := m.dropAccount(name)
	if err != nil {
		return err
	}

	storageengine.Retire(ctx, m.opts.StorageEngine, blobs...)

	return nil
}

// dropAccount removes the records of an account and of everything it holds,
// and returns the blobs whose bytes a wired storage engine still keeps.
func (m *Mock) dropAccount(name string) ([]memstore.Body, error) {
	m.accountMu.Lock()
	defer m.accountMu.Unlock()

	if !m.accounts.Has(name) {
		return nil, cerrors.Newf(cerrors.NotFound, "storage account %q not found", name)
	}

	var blobs []memstore.Body
	for _, key := range m.accountContainerKeys(name) {
		blobs = append(blobs, m.dropContainer(key)...)
	}

	m.accountKeys.Delete(name)
	m.blobServiceProps.Delete(name)
	m.deleteAccountSettings(name)
	m.accountEncryption.Delete(name)
	m.deleteEncryptionScopes(name)
	m.bucketAttrs.Delete(name)
	m.accounts.Delete(name)

	return blobs, nil
}

// Purge deletes every account recorded under the resource group,
// backing the resource-group cascade delete. The group matches
// case-insensitively; an account with no recorded subscription (created by a
// Go library caller that sent none) matches any subscription.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	for _, a := range m.accounts.All() {
		if !strings.EqualFold(a.ResourceGroup, in.ResourceGroup) || !subscriptionsCompatible(a.Subscription, in.Subscription) {
			continue
		}

		if err := m.DeleteStorageAccount(ctx, a.Name); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}

// ListAccountContainers lists one account's containers under their bare names.
// The default account lists the default namespace; any other account must
// exist.
func (m *Mock) ListAccountContainers(_ context.Context, account string) ([]driver.BucketInfo, error) {
	if !isDefaultAccount(account) && !m.accounts.Has(account) {
		return nil, cerrors.Newf(cerrors.NotFound, "storage account %q not found", account)
	}

	keys := m.accountContainerKeys(account)
	sort.Strings(keys)

	out := make([]driver.BucketInfo, 0, len(keys))

	for _, k := range keys {
		ctr, ok := m.containers.Get(k)
		if !ok {
			continue
		}

		_, bare := driver.SplitAzureContainerKey(k)
		out = append(out, driver.BucketInfo{Name: bare, Region: ctr.Region, CreatedAt: ctr.CreatedAt})
	}

	return out, nil
}

// ForceDeleteContainer deletes a container together with its blobs, versions,
// snapshots and soft-deleted entries, the way the ARM blob container DELETE
// does (unlike DeleteBucket, which refuses a non-empty container).
func (m *Mock) ForceDeleteContainer(ctx context.Context, container string) error {
	if !m.containers.Has(container) {
		return cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	storageengine.Retire(ctx, m.opts.StorageEngine, m.dropContainer(container)...)

	return nil
}

// SetContainerEncryptionScope stores the container's ARM encryption scope
// settings.
func (m *Mock) SetContainerEncryptionScope(
	_ context.Context, container string, scope driver.ContainerEncryptionScope,
) error {
	return m.mutateContainer(container, func(c *containerMeta) { c.encryptionScope = scope })
}

// ContainerEncryptionScope returns the container's ARM encryption scope
// settings.
func (m *Mock) ContainerEncryptionScope(_ context.Context, container string) (driver.ContainerEncryptionScope, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return driver.ContainerEncryptionScope{}, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	return ctr.encryptionScope, nil
}

// accountContainerKeys returns the store keys of every container owned by the
// account: the bare keys for the default account, otherwise the keys under the
// "account/" prefix.
func (m *Mock) accountContainerKeys(account string) []string {
	var out []string

	if isDefaultAccount(account) {
		for _, k := range m.containers.Keys() {
			if !strings.Contains(k, "/") {
				out = append(out, k)
			}
		}

		return out
	}

	prefix := account + "/"

	for _, k := range m.containers.Keys() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}

	return out
}

// dropContainer removes a container and returns the bodies of its blobs, which a
// wired storage engine still keeps.
func (m *Mock) dropContainer(key string) []memstore.Body {
	ctr, ok := m.containers.Get(key)
	if !ok {
		return nil
	}

	m.containers.Delete(key)

	return m.containerBodies(ctr)
}

// checkQualifiedContainer validates a qualified "account/name" container key
// passed to CreateBucket: the account must exist and the name must be a valid
// container name, so a portable caller cannot fabricate a key.
func (m *Mock) checkQualifiedContainer(key string) error {
	account, name := driver.SplitAzureContainerKey(key)

	if !m.accounts.Has(account) {
		return cerrors.Newf(cerrors.NotFound, "storage account %q not found", account)
	}

	if !driver.ValidAzureContainerName(name) {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid container name %q", name)
	}

	return nil
}

func isDefaultAccount(account string) bool {
	return account == "" || account == AccountName
}

// MoveStorageAccount re-homes the named account into sub/rg, backing the ARM
// moveResources action. Only the owning subscription and resource group change;
// the account's containers, blobs, keys and settings stay with it, because
// they are keyed by the globally unique account name.
func (m *Mock) MoveStorageAccount(_ context.Context, name, sub, rg string) error {
	m.accountMu.Lock()
	defer m.accountMu.Unlock()

	ref, ok := m.accounts.Get(name)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "storage account %q not found", name)
	}

	ref.Subscription, ref.ResourceGroup = sub, rg
	m.accounts.Set(name, ref)

	m.bucketAttrs.Update(name, func(a driver.AccountAttributes) driver.AccountAttributes {
		a.ResourceGroup = rg
		return a
	})

	return nil
}

// StoredBytes returns the bytes of the blobs in a storage account, or in a
// container of the default account, per access tier. Previous versions and
// soft-deleted blobs count. Snapshots do not: Azure bills only the blocks that
// changed since, which are not tracked.
func (m *Mock) StoredBytes(ctx context.Context, bucket string) (map[string]int64, error) {
	attrs, err := m.BucketAttributes(ctx, bucket)
	if err != nil {
		return nil, err
	}

	containers, err := m.bucketContainers(bucket)
	if err != nil {
		return nil, err
	}

	out := map[string]int64{}

	for _, ctr := range containers {
		for _, blob := range m.billedBlobs(ctr) {
			tier := blob.AccessTier
			if tier == "" {
				tier = attrs.AccessTier
			}

			out[tier] += blob.Size
		}
	}

	return out, nil
}

// bucketContainers returns the containers of a storage account, or the one
// container of the default account called bucket. The default namespace may hold
// a container of an account's name, which counts too.
func (m *Mock) bucketContainers(bucket string) ([]*containerMeta, error) {
	keys := []string{bucket}

	isAccount := m.accounts.Has(bucket) && !isDefaultAccount(bucket)
	if isAccount {
		keys = append(keys, m.accountContainerKeys(bucket)...)
	}

	var out []*containerMeta

	for _, key := range keys {
		if ctr, ok := m.containers.Get(key); ok {
			out = append(out, ctr)
		}
	}

	if len(out) == 0 && !isAccount {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", bucket)
	}

	return out, nil
}

// billedBlobs returns the live blobs of ctr, their previous versions and the
// soft-deleted blobs still inside their retention window.
func (m *Mock) billedBlobs(ctr *containerMeta) []*blobObject {
	live := ctr.objects.All()
	out := make([]*blobObject, 0, len(live))

	for _, blob := range live {
		out = append(out, blob)
	}

	for _, v := range ctr.versions.All() {
		// The current version is the live blob itself.
		if cur, ok := live[v.Key]; !ok || cur.VersionID != v.VersionID {
			out = append(out, v)
		}
	}

	now := m.opts.Clock.Now().UTC()

	for _, blob := range ctr.softDeleted.All() {
		if _, expired := remainingRetentionDays(blob, now); !expired {
			out = append(out, blob)
		}
	}

	return out
}

func accountExists(name string, owner driver.AzureAccountOwner) error {
	return cerrors.NewReasonf(cerrors.AlreadyExists, driver.AzureReasonAccountExists,
		"storage account %q already exists", name).WithDetails(owner)
}

const (
	minAccountNameLen = 3
	maxAccountNameLen = 24

	reasonMissingParameter = "MissingRequiredParameter"
)

// knownAccountSKU reports whether Azure has a storage account SKU of that name.
func knownAccountSKU(name string) bool {
	switch name {
	case defaultAccountSKU, "Standard_GRS", "Standard_RAGRS", "Standard_ZRS", "Standard_GZRS", "Standard_RAGZRS",
		"Premium_LRS", "Premium_ZRS",
		"StandardV2_LRS", "StandardV2_GRS", "StandardV2_ZRS", "StandardV2_GZRS",
		"PremiumV2_LRS", "PremiumV2_ZRS":
		return true
	default:
		return false
	}
}

// StorageAccountInScope returns the account of that name when it lives in the
// subscription and resource group of ref.
//
//cloudemu:nointercept GetStorageAccount is the operation; this judges its scope
func (m *Mock) StorageAccountInScope(ref *driver.StorageAccountRef) (driver.StorageAccountRef, error) {
	a, ok := m.accounts.Get(ref.Name)
	if !ok || !strings.EqualFold(a.ResourceGroup, ref.ResourceGroup) || !strings.EqualFold(a.Subscription, ref.Subscription) {
		return driver.StorageAccountRef{}, cerrors.New(cerrors.NotFound, "The Resource 'Microsoft.Storage/storageAccounts/"+ref.Name+
			"' under resource group '"+ref.ResourceGroup+"' was not found.")
	}

	return a, nil
}

// CheckStorageAccountName refuses a name that is not 3 to 24 lower-case letters
// and digits.
//
//cloudemu:nointercept a check of the account create; no Azure operation
func (*Mock) CheckStorageAccountName(name string) error {
	illegal := func(c rune) bool { return (c < 'a' || c > 'z') && (c < '0' || c > '9') }

	if len(name) < minAccountNameLen || len(name) > maxAccountNameLen || strings.ContainsFunc(name, illegal) {
		return cerrors.NewReason(cerrors.InvalidArgument, "AccountNameInvalid",
			name+" is not a valid storage account name. Storage account name must be between 3 and 24 "+
				"characters in length and use numbers and lower-case letters only.")
	}

	return nil
}

// CheckStorageAccountSKU refuses a missing or unknown SKU name.
//
//cloudemu:nointercept a check of the account create and update; no Azure operation
func (*Mock) CheckStorageAccountSKU(sku string) error {
	if sku == "" {
		return cerrors.NewReason(cerrors.InvalidArgument, reasonMissingParameter, "Required parameter sku is missing (null).")
	}

	if !knownAccountSKU(sku) {
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidSkuName", "The sku name '"+sku+"' is not a valid storage account sku.")
	}

	return nil
}

// CheckStorageAccountProperties refuses an access tier or minimum TLS version
// that Azure does not define. An empty value is left unchanged.
//
//cloudemu:nointercept a check of the account create and update; no Azure operation
func (*Mock) CheckStorageAccountProperties(accessTier, minTLS string) error {
	if !knownAccessTier(accessTier) {
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidAccessTier", accessTier+" is not a valid access tier.")
	}

	if !knownMinTLSVersion(minTLS) {
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidMinimumTlsVersion", minTLS+" is not a valid minimum TLS version.")
	}

	return nil
}

// CheckStorageAccountLocation refuses a location that is no Azure region.
//
//cloudemu:nointercept a check of the account create; no Azure operation
func (*Mock) CheckStorageAccountLocation(location string) error {
	if location != "" && !subdriver.IsRegion(location) {
		return cerrors.NewReasonf(cerrors.InvalidArgument, "LocationNotAvailableForResourceType",
			"The provided location '%s' is not available for resource type 'Microsoft.Storage/storageAccounts'. "+
				"List of available regions can be found at the locations API.", location)
	}

	return nil
}

func knownAccessTier(accessTier string) bool {
	switch accessTier {
	case "", accessTierHot, accessTierCool, accessTierCold, "Premium":
		return true
	default:
		return false
	}
}

func knownMinTLSVersion(version string) bool {
	switch version {
	case "", "TLS1_0", "TLS1_1", "TLS1_2":
		return true
	default:
		return false
	}
}
	}

	return nil
}

// CheckContainerResource refuses an illegal container name on the ARM plane.
//
//cloudemu:nointercept a check of the container create; no Azure operation
func (*Mock) CheckContainerResource(name string) error {
	if driver.ValidAzureContainerName(name) {
		return nil
	}

	msg := "The specified resource name contains invalid characters."
	if !driver.AzureStorageNameLengthOK(name) {
		msg = "The specified resource name length is not within the permissible limits."
	}

	return cerrors.NewReason(cerrors.InvalidArgument, "ContainerOperationFailure", msg)
}

// CheckQueueResource refuses an illegal queue name on the ARM plane.
//
//cloudemu:nointercept a check of the queue create; no Azure operation
func (*Mock) CheckQueueResource(name string) error {
	if driver.ValidAzureQueueName(name) {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, "QueueNameInvalid", "Queue name must be 3-63 lowercase letters, numbers or hyphens.")
}

// CheckTableResource refuses an illegal table name on the ARM plane.
//
//cloudemu:nointercept a check of the table create; no Azure operation
func (*Mock) CheckTableResource(name string) error {
	if driver.ValidAzureTableName(name) {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, "OutOfRangeInput", "Table name must be 3-63 letters or numbers and start with a letter.")
}
