// Package storageaccount implements the Azure Storage-account ARM control plane
// (Microsoft.Storage/storageAccounts) as a server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage
// AccountsClient clients configured with a custom endpoint hit this handler the
// same way they hit management.azure.com.
//
// This is the management-plane counterpart to the blob data-plane handler. A
// storage account is its own resource (the driver's AzureStorageAccounts
// capability), recorded with its subscription and resource group, and owns
// its blob containers. The account's SKU / kind / access-tier cost attributes
// are stored via the driver's optional BucketAttributes capability so a
// discovery + cost consumer can price it.
//
// Coverage:
//
//	PUT    .../providers/Microsoft.Storage/storageAccounts/{name} : create/update
//	GET    .../providers/Microsoft.Storage/storageAccounts/{name} : get
//	PATCH  .../providers/Microsoft.Storage/storageAccounts/{name} : partial update
//	DELETE .../providers/Microsoft.Storage/storageAccounts/{name} : delete
//	GET/PUT .../storageAccounts/{name}/blobServices/default : blob service properties
//	                                       (versioning/soft-delete/change-feed/CORS)
//	PUT/GET/PATCH/DELETE .../blobServices/default/containers/{c} : blob containers
//	GET    .../blobServices/default/containers : list containers
//	GET/PUT .../{queue,table,file}Services/default : service properties
//	GET/PUT/DELETE .../managementPolicies/default : lifecycle management policy
//	GET    .../accountMigrations[/default] : redundancy migration status (none)
//
// Every other child path is answered without touching the account: child
// types real Azure has read as empty or not found and their writes are 501,
// anything else is 404 InvalidResourceType.
//
// Create is a long-running operation in real Azure; the emulator completes it
// synchronously by returning 200 with the resource body inline so the SDK's LRO
// poller terminates on the first response.
package storageaccount

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	tabledriver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

const (
	providerName        = "Microsoft.Storage"
	resourceType        = "storageAccounts"
	checkNameActionType = "checkNameAvailability"
	defaultLocation     = "eastus"

	skuStandardPrefix = "Standard"
	skuPremiumPrefix  = "Premium"

	minAccountNameLen = 3
	maxAccountNameLen = 24

	// Real-Azure defaults reported for a new account that omits these toggles:
	// minimum TLS 1.2, public network access enabled, HTTPS-only on, blob public
	// access off, shared-key access on. Modeled here (rather than left to the
	// echo-properties overlay) so an explicitly-false value survives round-trip
	// and a create that omits them still reads back real defaults.
	// The REST reference's property text calls TLS 1.0 the "default
	// interpretation", but its own GetProperties sample response reports
	// "TLS1_2", and the azurerm provider always sends min_tls_version=TLS1_2
	// explicitly, so TLS1_2 matches the documented example, causes no Terraform
	// drift, and reflects modern Azure hardening.
	defaultMinTLSVersion       = "TLS1_2"
	defaultPublicNetworkAccess = "Enabled"
	defaultHTTPSTrafficOnly    = true
	defaultBlobPublicAccess    = false
	defaultSharedKeyAccess     = true

	// identityNone is the managed-identity type that clears the identity block;
	// emulatorTenantID is the single Azure AD directory every emulated resource
	// reports (shared with the ACR/AKS/VM handlers).
	// Depths of the path tail after …/storageAccounts/{name}: blobServices and
	// blobServices/default are the service properties, then the container
	// collection and a single container.
	blobServicePropsDepth = 2
	containerListDepth    = 3
	containerItemDepth    = 4

	identityNone     = "None"
	systemAssigned   = "SystemAssigned"
	emulatorTenantID = "11111111-1111-1111-1111-111111111111"
)

// attrBackend is the optional storage-account attribute capability. The Azure
// blob mock implements it; S3/GCS buckets don't (their ARM control plane is not
// served here anyway).
type attrBackend interface {
	SetBucketAttributes(name string, attrs storagedriver.AccountAttributes)
	BucketAttributes(ctx context.Context, bucket string) (storagedriver.AccountAttributes, error)
	// UpdateBucketAttributes atomically applies fn to the stored attributes,
	// backing the PATCH (AccountsClient.Update) partial-update handler.
	UpdateBucketAttributes(
		ctx context.Context, bucket string, fn func(storagedriver.AccountAttributes) storagedriver.AccountAttributes,
	) (storagedriver.AccountAttributes, error)
}

// Handler serves Microsoft.Storage/storageAccounts ARM requests against a
// storage bucket driver.
type Handler struct {
	bucket     storagedriver.Bucket
	accounts   storagedriver.AzureStorageAccounts     // nil when the driver doesn't model accounts
	mover      storagedriver.AzureStorageAccountMover // nil when the driver can't move accounts
	containers containerBackend                       // nil when the driver doesn't expose container properties
	attrs      attrBackend                            // nil when the driver doesn't expose account attributes
	keys       storagedriver.StorageAccountKeys       // nil when the driver doesn't expose access keys
	blobSvc    storagedriver.BlobServiceConfig        // nil when the driver doesn't expose blob service properties
	encryption storagedriver.AccountEncryptionConfig  // nil when the driver doesn't expose account encryption
	settings   storagedriver.AccountServiceSettings   // nil when the driver doesn't keep account settings
	queues     mqdriver.MessageQueue                  // nil unless WithQueues wires the Queue Storage plane
	tables     tabledriver.TableStorage               // nil unless WithTables wires the Table Storage plane
}

// New returns a storage-account handler backed by b.
func New(b storagedriver.Bucket) *Handler {
	h := &Handler{bucket: b}
	if a, ok := b.(storagedriver.AzureStorageAccounts); ok {
		h.accounts = a
	}

	if mv, ok := b.(storagedriver.AzureStorageAccountMover); ok {
		h.mover = mv
	}

	if c, ok := b.(containerBackend); ok {
		h.containers = c
	}

	if a, ok := b.(attrBackend); ok {
		h.attrs = a
	}

	if k, ok := b.(storagedriver.StorageAccountKeys); ok {
		h.keys = k
	}

	if bs, ok := b.(storagedriver.BlobServiceConfig); ok {
		h.blobSvc = bs
	}

	if e, ok := b.(storagedriver.AccountEncryptionConfig); ok {
		h.encryption = e
	}

	if st, ok := b.(storagedriver.AccountServiceSettings); ok {
		h.settings = st
	}

	return h
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts the ARM management path for storage accounts plus the
// subscription-scoped checkNameAvailability action. It never claims the blob
// data-plane path (blob.core.windows.net-style URLs never start with
// /subscriptions/), so blob routing is undisturbed.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	if !strings.EqualFold(rp.Provider, providerName) {
		return false
	}

	return strings.EqualFold(rp.ResourceType, resourceType) ||
		strings.EqualFold(rp.ResourceType, checkNameActionType)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, resourceType, checkNameActionType)
}

// ServeHTTP routes the request based on path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	if h.serveNonAccountRoute(w, r, &rp) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, &rp)
	case http.MethodGet:
		h.get(w, r, &rp)
	case http.MethodPatch:
		h.update(w, r, &rp)
	case http.MethodDelete:
		h.deleteAccount(w, r, &rp)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

// serveNonAccountRoute handles the request shapes that are not a plain
// create/get/update/delete on the account resource itself: the
// checkNameAvailability action, the account collection (list), the
// blobServices/default sub-resource, and the listKeys/regenerateKey POST
// actions. Reports whether it handled the request (the caller must not fall
// through to the account-resource switch when true).
func (h *Handler) serveNonAccountRoute(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) bool {
	// POST /subscriptions/{sub}/providers/Microsoft.Storage/checkNameAvailability
	// (AccountsClient.CheckNameAvailability). Subscription-scoped, no resource
	// group or account name in the path.
	if strings.EqualFold(rp.ResourceType, checkNameActionType) {
		h.checkNameAvailability(w, r)
		return true
	}

	// An empty resource name is a collection path: a subscription- or
	// resource-group-scoped list (…/storageAccounts). Route it to the list
	// handler rather than rejecting it, so a management-plane inventory sees
	// accounts created by PUT (matching real Azure and the disks/vnet handlers).
	if rp.ResourceName == "" {
		h.serveCollection(w, r, rp)
		return true
	}

	// An extension resource (…/storageAccounts/{name}/providers/…) that no
	// extension handler claimed is never the account.
	if rp.IsExtension() {
		azurearm.WriteExtensionNotImplemented(w, rp)
		return true
	}

	if route, ok := h.subResourceRoutes()[strings.ToLower(rp.SubResource)]; ok {
		route(w, r, rp)
		return true
	}

	// POST .../storageAccounts/{name}/{action}: key management (listKeys,
	// regenerateKey). These carry a sub-resource action segment.
	if r.Method == http.MethodPost && rp.SubResource != "" && rp.SubResourceName == "" {
		h.serveAction(w, r, rp)
		return true
	}

	// Any other child path is answered here and never falls through to the
	// account switch, which would overwrite or delete the account.
	return azurearm.GuardLeaf(w, r, rp, deferredAccountChildren()...)
}

// deferredAccountChildren are storageAccounts child types real Azure has that
// cloudemu does not model: reads are empty or not found, writes are 501.
func deferredAccountChildren() []string {
	return []string{
		"inventoryPolicies", "objectReplicationPolicies", "privateEndpointConnections",
		"privateLinkResources", "localUsers",
		"networkSecurityPerimeterConfigurations", "storageTaskAssignments",
	}
}

// isDeferredAccountAction reports whether action is a storageAccounts POST
// action real Azure has that cloudemu does not model.
func isDeferredAccountAction(action string) bool {
	for _, a := range []string{
		"failover", "restoreBlobRanges", "hnsonmigration", "aborthnsonmigration", "startAccountMigration",
	} {
		if strings.EqualFold(a, action) {
			return true
		}
	}

	return false
}

// subResourceRoutes maps a lower-cased account sub-resource segment
// (…/storageAccounts/{name}/{segment}/…) to its handler. A segment with no row
// goes to the POST actions or the child guard.
func (h *Handler) subResourceRoutes() map[string]func(http.ResponseWriter, *http.Request, *azurearm.ResourcePath) {
	return map[string]func(http.ResponseWriter, *http.Request, *azurearm.ResourcePath){
		"blobservices":       h.serveBlobServiceRoute,
		kindQueueServices:    h.serveServiceSettings,
		kindTableServices:    h.serveServiceSettings,
		kindFileServices:     h.serveServiceSettings,
		"managementpolicies": h.serveManagementPolicy,
		"accountmigrations":  h.serveAccountMigrations,
		"encryptionscopes":   h.serveEncryptionScopes,
	}
}

// serveBlobServiceRoute serves the blobServices sub-resource tree:
//
//	…/blobServices/default                     : blob service properties
//	…/blobServices/default/containers          : container list
//	…/blobServices/default/containers/{name}   : one container
//
// The blob service properties are a distinct resource from the account itself
// and must never fall through to createOrUpdate, which would silently wipe the
// account's SKU/properties on every "enable versioning" call. Any other tail
// (for example a container's lease or legalHold action) is not modeled and
// fails closed with 404 rather than faking success.
func (h *Handler) serveBlobServiceRoute(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	tail := accountTail(r.URL.Path)

	switch {
	case len(tail) <= blobServicePropsDepth:
		h.serveBlobService(w, r, rp)
	case strings.EqualFold(tail[2], "containers") && len(tail) == containerListDepth:
		h.serveContainerCollection(w, r, rp)
	case strings.EqualFold(tail[2], "containers") && len(tail) == containerItemDepth:
		h.serveContainer(w, r, rp, tail[3])
	default:
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
			"the sub-resource '"+strings.Join(tail[2:], "/")+"' is not supported")
	}
}

// accountTail returns the path segments after
// providers/Microsoft.Storage/storageAccounts/{name}, read from the raw URL
// because azurearm.ParsePath keeps only the first three. The match is anchored
// on the provider segment so a resource group literally named
// "storageAccounts" is not mistaken for the resource type.
func accountTail(urlPath string) []string {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")

	const anchor = 3 // providers, Microsoft.Storage, storageAccounts

	for i := 0; i+anchor < len(parts); i++ {
		if strings.EqualFold(parts[i], "providers") &&
			strings.EqualFold(parts[i+1], "Microsoft.Storage") &&
			strings.EqualFold(parts[i+2], resourceType) {
			return parts[i+anchor+1:]
		}
	}

	return nil
}

// serveAction routes the POST action sub-resources (listKeys, regenerateKey,
// ListAccountSas, ListServiceSas, revokeUserDelegationKeys).
func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, ok := h.lookup(w, r, rp); !ok {
		return
	}

	switch strings.ToLower(rp.SubResource) {
	case "listkeys":
		h.listKeys(w, r, rp)
	case "regeneratekey":
		h.regenerateKey(w, r, rp)
	case "listaccountsas":
		h.listAccountSas(w, r, rp)
	case "listservicesas":
		h.listServiceSas(w, r, rp)
	case "revokeuserdelegationkeys":
		h.revokeUserDelegationKeys(w, r, rp)
	default:
		if isDeferredAccountAction(rp.SubResource) {
			azurearm.WriteChildNotImplemented(w, rp)
			return
		}

		azurearm.WriteUnknownType(w, r, rp)
	}
}

// listKeys serves POST .../storageAccounts/{name}/listKeys.
func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if h.keys == nil {
		azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented", "key management not supported")
		return
	}

	keys, err := h.keys.ListStorageAccountKeys(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMKeyList(keys))
}

// regenerateKey serves POST .../storageAccounts/{name}/regenerateKey.
func (h *Handler) regenerateKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if h.keys == nil {
		azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented", "key management not supported")
		return
	}

	var body armRegenerateKey
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	keys, err := h.keys.RegenerateStorageAccountKey(r.Context(), rp.ResourceName, body.KeyName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMKeyList(keys))
}

// checkNameAvailability serves POST
// .../providers/Microsoft.Storage/checkNameAvailability (AccountsClient.
// CheckNameAvailability): real Azure validates the name's charset/length and,
// only when that passes, checks it against every storage account name already
// taken anywhere in Azure. The emulator is single-estate, so "taken" means an
// account of that name already exists here.
func (h *Handler) checkNameAvailability(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	var body armCheckNameAvailabilityReq
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if msg, ok := accountNameError(body.Name); !ok {
		azurearm.WriteJSON(w, http.StatusOK, armCheckNameAvailabilityResult{
			NameAvailable: false, Reason: "AccountNameInvalid", Message: msg,
		})

		return
	}

	if h.accountNameTaken(r.Context(), body.Name) {
		azurearm.WriteJSON(w, http.StatusOK, armCheckNameAvailabilityResult{
			NameAvailable: false, Reason: "AlreadyExists",
			Message: "The storage account named " + body.Name + " is already taken.",
		})

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, armCheckNameAvailabilityResult{NameAvailable: true})
}

// accountNameError reports whether name satisfies real Azure's storage
// account naming rule (3-24 characters, lower-case letters and numbers only),
// returning ok=false and the exact real-Azure AccountNameInvalid message
// otherwise.
func accountNameError(name string) (msg string, ok bool) {
	if len(name) < minAccountNameLen || len(name) > maxAccountNameLen || !isLowerAlnum(name) {
		return name + " is not a valid storage account name. Storage account name must be between 3 and 24 " +
			"characters in length and use numbers and lower-case letters only.", false
	}

	return "", true
}

// skuStandardLRS is the default storage account SKU.
const skuStandardLRS = "Standard_LRS"

// validSKUNames are the storage account SKU names Azure accepts.
var validSKUNames = map[string]bool{ //nolint:gochecknoglobals // immutable lookup table
	skuStandardLRS: true, "Standard_GRS": true, "Standard_RAGRS": true, "Standard_ZRS": true,
	"Standard_GZRS": true, "Standard_RAGZRS": true, "Premium_LRS": true, "Premium_ZRS": true,
	"StandardV2_LRS": true, "StandardV2_GRS": true, "StandardV2_ZRS": true, "StandardV2_GZRS": true,
	"PremiumV2_LRS": true, "PremiumV2_ZRS": true,
}

// skuError validates the sku of a storage account create-or-update: the sku
// is required, and its name must be one Azure knows. It returns an empty code
// when the sku is acceptable.
func skuError(sku *armSKU) (code, msg string) {
	if sku == nil || sku.Name == "" {
		return "MissingRequiredParameter", "Required parameter sku is missing (null)."
	}

	if !validSKUNames[sku.Name] {
		return "InvalidSkuName", "The sku name '" + sku.Name + "' is not a valid storage account sku."
	}

	return "", ""
}

// isLowerAlnum reports whether s consists only of lower-case ASCII letters and
// digits: the character set real Azure enforces for a storage account name.
func isLowerAlnum(s string) bool {
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}

	return true
}

// toARMKeyList maps driver keys to the ARM StorageAccountListKeysResult shape.
func toARMKeyList(keys []storagedriver.AccountKey) armKeyList {
	out := armKeyList{Keys: make([]armKey, 0, len(keys))}
	for _, k := range keys {
		out.Keys = append(out.Keys, armKey{
			KeyName: k.KeyName, Value: k.Value, Permissions: k.Permissions, CreationTime: k.CreationTime,
		})
	}

	return out
}

// serveCollection lists storage accounts at the subscription or resource-group
// scope (GET …/storageAccounts) in a {"value":[…]} envelope. A resource-group
// list returns only that group's accounts; a subscription list returns the
// subscription's accounts, each with its own resource group in its id. Blob
// containers are never listed here.
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	if !h.requireAccounts(w) {
		return
	}

	accounts, err := h.accounts.ListStorageAccounts(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]armAccount, 0, len(accounts))

	for i := range accounts {
		a := &accounts[i]
		if !strings.EqualFold(a.Subscription, rp.Subscription) {
			continue
		}

		if rp.ResourceGroup != "" && !strings.EqualFold(a.ResourceGroup, rp.ResourceGroup) {
			continue
		}

		scope := *rp
		scope.ResourceName = a.Name
		scope.ResourceGroup = a.ResourceGroup

		out = append(out, h.toARMAccount(r.Context(), &scope))
	}

	azurearm.WriteJSON(w, http.StatusOK, armAccountList{Value: out})
}

func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body armAccountCreate
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	name := rp.ResourceName

	if msg, ok := accountNameError(name); !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "AccountNameInvalid", msg)
		return
	}

	if code, msg := skuError(body.SKU); code != "" {
		azurearm.WriteError(w, http.StatusBadRequest, code, msg)
		return
	}

	if !h.requireAccounts(w) {
		return
	}

	// Create-or-update: the same name in the same resource group re-applies the
	// account's attributes. A name owned elsewhere fails like real Azure, where
	// account names are globally unique.
	if _, err := h.accounts.CreateStorageAccount(r.Context(), storagedriver.StorageAccountRef{
		Name: name, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup,
	}); err != nil {
		writeCreateError(w, err, name, rp.Subscription)
		return
	}

	attrs := storagedriver.AccountAttributes{
		Kind: body.Kind, Location: body.Location, ResourceGroup: rp.ResourceGroup, Tags: body.Tags,
	}
	if body.SKU != nil {
		attrs.SKU = body.SKU.Name
	}

	var encryption storagedriver.AccountEncryption

	if body.Properties != nil {
		attrs.AccessTier = body.Properties.AccessTier
		attrs.MinimumTLSVersion = body.Properties.MinimumTLSVersion
		attrs.PublicNetworkAccess = body.Properties.PublicNetworkAccess
		attrs.EnableHTTPSTrafficOnly = body.Properties.SupportsHTTPSTrafficOnly
		attrs.AllowBlobPublicAccess = body.Properties.AllowBlobPublicAccess
		attrs.AllowSharedKeyAccess = body.Properties.AllowSharedKeyAccess
		encryption = fromARMEncryptionReq(body.Properties.Encryption)
	}

	// Full-replace like the rest of create-or-update: an omitted identity block
	// clears any previously attached managed identity.
	applyIdentity(&attrs, body.Identity, rp.ResourceGroup, name)

	if h.attrs != nil {
		h.attrs.SetBucketAttributes(name, attrs)
	}

	// Full-replace like the rest of the account attributes above: a create-or-
	// update body with no encryption block resets to the platform-managed
	// default, matching how SKU/kind/tags behave on this same call.
	if h.encryption != nil {
		h.encryption.SetAccountEncryption(name, encryption)
	}

	// Storage account create-or-update is a long-running operation in the ARM
	// SDK: armstorage AccountsClient.BeginCreate accepts only 200 (synchronous
	// terminal) or 202 (async) as the initial status and rejects 201. So this
	// path answers 200 with the terminal resource on both create and update;
	// do not "fix" it to 201, which would break the real SDK poller.
	azurearm.WriteJSON(w, http.StatusOK, h.toARMAccount(r.Context(), rp))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, ok := h.lookup(w, r, rp); !ok {
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, h.toARMAccount(r.Context(), rp))
}

// update serves PATCH …/storageAccounts/{name} (AccountsClient.Update),
// applying a non-destructive partial update: only the fields present in the
// request body (tags/sku/kind/accessTier/encryption) change, everything else
// on the account is preserved. The mutation runs through attrBackend's atomic
// UpdateBucketAttributes rather than a read-then-write pair, so a concurrent
// PATCH never loses an update.
func (h *Handler) update(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, ok := h.lookup(w, r, rp); !ok {
		return
	}

	var body armAccountUpdate
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if body.SKU != nil && body.SKU.Name != "" {
		if code, msg := skuError(body.SKU); code != "" {
			azurearm.WriteError(w, http.StatusBadRequest, code, msg)
			return
		}
	}

	if h.attrs != nil {
		if _, err := h.attrs.UpdateBucketAttributes(r.Context(), rp.ResourceName, func(
			cur storagedriver.AccountAttributes,
		) storagedriver.AccountAttributes {
			applyAccountUpdate(&cur, &body, rp.ResourceGroup, rp.ResourceName)

			return cur
		}); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}
	}

	// Encryption lives in its own store (see AccountEncryptionConfig), so only
	// touch it when the PATCH actually submitted an encryption block;
	// otherwise a PATCH that only changes, say, tags would blindly reset any
	// previously configured customer-managed key.
	if h.encryption != nil && body.Properties != nil && body.Properties.Encryption != nil {
		if enc := fromARMEncryptionReq(body.Properties.Encryption); enc.KeySource != "" {
			h.encryption.SetAccountEncryption(rp.ResourceName, enc)
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, h.toARMAccount(r.Context(), rp))
}

// applyAccountUpdate merges the fields present on a PATCH body onto cur in
// place, leaving every field the request omitted untouched. rg/name seed the
// synthesized principal id when a PATCH turns on a system-assigned identity.
func applyAccountUpdate(cur *storagedriver.AccountAttributes, body *armAccountUpdate, rg, name string) {
	if body.Kind != "" {
		cur.Kind = body.Kind
	}

	if body.SKU != nil && body.SKU.Name != "" {
		cur.SKU = body.SKU.Name
	}

	if body.Tags != nil {
		cur.Tags = body.Tags
	}

	// A PATCH that carries an identity block replaces the identity outright
	// (the SDK sends the full desired type + user-assigned set); one that omits
	// it leaves the attached identity untouched.
	if body.Identity != nil {
		applyIdentity(cur, body.Identity, rg, name)
	}

	if body.Properties == nil {
		return
	}

	if body.Properties.AccessTier != "" {
		cur.AccessTier = body.Properties.AccessTier
	}

	if body.Properties.MinimumTLSVersion != "" {
		cur.MinimumTLSVersion = body.Properties.MinimumTLSVersion
	}

	if body.Properties.PublicNetworkAccess != "" {
		cur.PublicNetworkAccess = body.Properties.PublicNetworkAccess
	}

	applySecurityToggles(cur, body.Properties)
}

// applySecurityToggles PATCH-merges the *bool security toggles on presence: a
// non-nil pointer overwrites the stored value (including an explicit false), a
// nil one leaves it untouched.
func applySecurityToggles(cur *storagedriver.AccountAttributes, props *armAccountPropsReq) {
	if props.SupportsHTTPSTrafficOnly != nil {
		cur.EnableHTTPSTrafficOnly = props.SupportsHTTPSTrafficOnly
	}

	if props.AllowBlobPublicAccess != nil {
		cur.AllowBlobPublicAccess = props.AllowBlobPublicAccess
	}

	if props.AllowSharedKeyAccess != nil {
		cur.AllowSharedKeyAccess = props.AllowSharedKeyAccess
	}
}

// applyIdentity stores the managed-identity block on attrs, synthesizing the
// system-assigned principal/tenant ids the way real Azure returns them. A type
// of "" or "None" clears the block; a system-assigned type keeps an already
// synthesized principal id stable across updates. rg/name seed the deterministic
// principal id so it is stable per account.
func applyIdentity(attrs *storagedriver.AccountAttributes, id *armIdentity, rg, name string) {
	if id == nil {
		return
	}

	if id.Type == "" || strings.EqualFold(id.Type, identityNone) {
		attrs.IdentityType = ""
		attrs.UserAssignedIdentities = nil
		attrs.IdentityPrincipalID = ""
		attrs.IdentityTenantID = ""

		return
	}

	attrs.IdentityType = id.Type
	attrs.UserAssignedIdentities = identityKeys(id.UserAssignedIdentities)

	if identityHasSystemAssigned(id.Type) {
		if attrs.IdentityPrincipalID == "" {
			attrs.IdentityPrincipalID = idgen.SyntheticGUID("principal/storageAccount/" + rg + "/" + name)
		}

		attrs.IdentityTenantID = emulatorTenantID

		return
	}

	attrs.IdentityPrincipalID = ""
	attrs.IdentityTenantID = ""
}

// identityHasSystemAssigned reports whether an identity type string includes the
// system-assigned identity (covers "SystemAssigned" and the combined
// "SystemAssigned,UserAssigned").
func identityHasSystemAssigned(t string) bool {
	return strings.Contains(t, systemAssigned)
}

// identityKeys returns the user-assigned identity resource IDs (the request map
// keys) in deterministic order so synthesized pairs are stable.
func identityKeys(m map[string]*armUserAssignedIdentity) []string {
	if len(m) == 0 {
		return nil
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// armIdentityFor renders the account's managed-identity response block, or nil
// when no identity is attached. Each user-assigned identity is echoed with a
// synthesized principal/client pair keyed by its resource ID, matching real
// Azure.
func armIdentityFor(attrs *storagedriver.AccountAttributes) *armIdentity {
	if attrs.IdentityType == "" || strings.EqualFold(attrs.IdentityType, identityNone) {
		return nil
	}

	out := &armIdentity{
		Type:        attrs.IdentityType,
		PrincipalID: attrs.IdentityPrincipalID,
		TenantID:    attrs.IdentityTenantID,
	}

	if len(attrs.UserAssignedIdentities) == 0 {
		return out
	}

	out.UserAssignedIdentities = make(map[string]*armUserAssignedIdentity, len(attrs.UserAssignedIdentities))
	for _, uaID := range attrs.UserAssignedIdentities {
		out.UserAssignedIdentities[uaID] = &armUserAssignedIdentity{
			PrincipalID: idgen.SyntheticGUID("uai-principal/" + uaID),
			ClientID:    idgen.SyntheticGUID("uai-client/" + uaID),
		}
	}

	return out
}

// deleteAccount serves DELETE …/storageAccounts/{name}. Real Azure answers
// 200 when it deleted the account and 204 when there was nothing to delete;
// an account in another resource group does not exist from the caller's
// group, so it is a 204 too and is left alone.
func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if !h.requireAccounts(w) {
		return
	}

	a, err := h.accounts.GetStorageAccount(r.Context(), rp.ResourceName)
	if cerrors.IsNotFound(err) || (err == nil && !inScope(&a, rp)) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err := h.accounts.DeleteStorageAccount(r.Context(), rp.ResourceName); err != nil {
		if cerrors.IsNotFound(err) {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		azurearm.WriteCErr(w, err)

		return
	}

	if err := h.purgeQueuesAndTables(r.Context(), a.Name); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// PurgeResourceGroup deletes every storage account created under the given
// resource group, with all of their containers and data, backing the
// resource-group cascade delete. A driver that does not model accounts holds
// none, so nothing matches.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	if h.accounts == nil {
		return nil
	}

	accounts, err := h.accounts.ListStorageAccounts(ctx)
	if err != nil {
		return err
	}

	rp := azurearm.ResourcePath{Subscription: subscription, ResourceGroup: resourceGroup}

	for i := range accounts {
		if !inScope(&accounts[i], &rp) {
			continue
		}

		if err := h.purgeQueuesAndTables(ctx, accounts[i].Name); err != nil {
			return err
		}
	}

	return h.accounts.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

// requireAccounts writes 501 and reports false when the driver does not model
// storage accounts.
func (h *Handler) requireAccounts(w http.ResponseWriter) bool {
	if h.accounts != nil {
		return true
	}

	azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented", "storage accounts not supported")

	return false
}

// lookup returns the account the request addresses. An account that does not
// exist, or exists in another resource group or subscription, is answered with
// the real 404 ResourceNotFound and ok=false.
func (h *Handler) lookup(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) (storagedriver.StorageAccountRef, bool) {
	if !h.requireAccounts(w) {
		return storagedriver.StorageAccountRef{}, false
	}

	a, err := h.accounts.GetStorageAccount(r.Context(), rp.ResourceName)
	if err != nil && !cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, err)
		return storagedriver.StorageAccountRef{}, false
	}

	if err != nil || !inScope(&a, rp) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound",
			"The Resource '"+providerName+"/"+resourceType+"/"+rp.ResourceName+
				"' under resource group '"+rp.ResourceGroup+"' was not found.")

		return storagedriver.StorageAccountRef{}, false
	}

	return a, true
}

// inScope reports whether account a lives in the request's subscription and
// resource group.
func inScope(a *storagedriver.StorageAccountRef, rp *azurearm.ResourcePath) bool {
	return strings.EqualFold(a.ResourceGroup, rp.ResourceGroup) && strings.EqualFold(a.Subscription, rp.Subscription)
}

// writeCreateError maps a CreateStorageAccount failure to the real ARM error.
// A name owned by another subscription is StorageAccountAlreadyTaken; a name
// owned by another resource group of the same subscription is
// StorageAccountInAnotherResourceGroup.
func writeCreateError(w http.ResponseWriter, err error, name, subscription string) {
	var exists *storagedriver.AccountExistsError
	if !errors.As(err, &exists) {
		azurearm.WriteCErr(w, err)
		return
	}

	// An owner with no resource group is the reserved default account, which
	// no caller owns.
	if exists.ResourceGroup == "" ||
		(exists.Subscription != "" && subscription != "" && !strings.EqualFold(exists.Subscription, subscription)) {
		azurearm.WriteError(w, http.StatusConflict, "StorageAccountAlreadyTaken",
			"The storage account named "+name+" is already taken.")

		return
	}

	azurearm.WriteError(w, http.StatusConflict, "StorageAccountInAnotherResourceGroup",
		"The account "+name+" is already in another resource group in this subscription.")
}

// accountNameTaken reports whether a storage account of that name exists.
func (h *Handler) accountNameTaken(ctx context.Context, name string) bool {
	if name == storagedriver.AzureDefaultStorageAccount {
		return true
	}

	if h.accounts == nil {
		return false
	}

	_, err := h.accounts.GetStorageAccount(ctx, name)

	return err == nil
}

// toARMAccount renders the ARM storage-account wire shape, reading the stored
// attributes (SKU / kind / access tier / location / tags) back through the
// driver.
func (h *Handler) toARMAccount(ctx context.Context, rp *azurearm.ResourcePath) armAccount {
	attrs := storagedriver.AccountAttributes{SKU: skuStandardLRS, Kind: "StorageV2", AccessTier: "Hot"}
	if h.attrs != nil {
		if a, err := h.attrs.BucketAttributes(ctx, rp.ResourceName); err == nil {
			attrs = a
		}
	}

	location := attrs.Location
	if location == "" {
		location = defaultLocation
	}

	var encryption storagedriver.AccountEncryption
	if h.encryption != nil {
		if e, err := h.encryption.AccountEncryption(ctx, rp.ResourceName); err == nil {
			encryption = e
		}
	}

	props := &armAccountProps{
		AccessTier:               reportedAccessTier(attrs.Kind, attrs.AccessTier),
		ProvisioningState:        "Succeeded",
		PrimaryLocation:          location,
		StatusOfPrimary:          "available",
		CreationTime:             h.accountCreatedAt(ctx, rp.ResourceName),
		PrimaryEndpoints:         accountEndpoints(rp.ResourceName),
		Encryption:               armEncryptionFor(encryption),
		MinimumTLSVersion:        strOr(attrs.MinimumTLSVersion, defaultMinTLSVersion),
		PublicNetworkAccess:      strOr(attrs.PublicNetworkAccess, defaultPublicNetworkAccess),
		SupportsHTTPSTrafficOnly: boolOr(attrs.EnableHTTPSTrafficOnly, defaultHTTPSTrafficOnly),
		AllowBlobPublicAccess:    boolOr(attrs.AllowBlobPublicAccess, defaultBlobPublicAccess),
		AllowSharedKeyAccess:     boolOr(attrs.AllowSharedKeyAccess, defaultSharedKeyAccess),
	}

	// GRS/RA-GRS/GZRS/RA-GZRS replicate to a documented paired region;
	// secondaryEndpoints is only readable (and thus only reported) on the
	// read-access (RA-*) variants, matching real Azure.
	if skuIsGeoRedundant(attrs.SKU) {
		if secondary := secondaryLocationFor(location); secondary != "" {
			props.SecondaryLocation = secondary
			props.StatusOfSecondary = "available"

			if skuIsReadAccessGeoRedundant(attrs.SKU) {
				props.SecondaryEndpoints = secondaryAccountEndpoints(rp.ResourceName)
			}
		}
	}

	return armAccount{
		ID:         azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, resourceType, rp.ResourceName),
		Name:       rp.ResourceName,
		Type:       providerName + "/" + resourceType,
		Location:   location,
		Kind:       attrs.Kind,
		Tags:       attrs.Tags,
		Identity:   armIdentityFor(&attrs),
		SKU:        &armSKU{Name: attrs.SKU, Tier: skuTier(attrs.SKU)},
		Properties: props,
	}
}

// accountEndpoints builds the primaryEndpoints service URLs for an account.
func accountEndpoints(account string) *armEndpoints {
	return &armEndpoints{
		Blob:  "https://" + account + ".blob.core.windows.net/",
		Queue: "https://" + account + ".queue.core.windows.net/",
		Table: "https://" + account + ".table.core.windows.net/",
		File:  "https://" + account + ".file.core.windows.net/",
	}
}

// secondaryAccountEndpoints builds the secondaryEndpoints service URLs a
// read-access geo-redundant (RA-GRS/RA-GZRS) account reports: the real Azure
// convention appends "-secondary" to the account name on the same domains.
func secondaryAccountEndpoints(account string) *armEndpoints {
	secondary := account + "-secondary"

	return &armEndpoints{
		Blob:  "https://" + secondary + ".blob.core.windows.net/",
		Queue: "https://" + secondary + ".queue.core.windows.net/",
		Table: "https://" + secondary + ".table.core.windows.net/",
		File:  "https://" + secondary + ".file.core.windows.net/",
	}
}

// skuIsGeoRedundant reports whether sku replicates to a secondary region
// (Standard_GRS, Standard_RAGRS, Standard_GZRS, Standard_RAGZRS).
func skuIsGeoRedundant(sku string) bool {
	return strings.Contains(sku, "GRS") || strings.Contains(sku, "GZRS")
}

// skuIsReadAccessGeoRedundant reports whether sku additionally exposes its
// secondary region for reads (the RA-GRS/RA-GZRS variants).
func skuIsReadAccessGeoRedundant(sku string) bool {
	return strings.Contains(sku, "RAGRS") || strings.Contains(sku, "RAGZRS")
}

// secondaryLocationFor returns the documented geo-replication partner region
// for a primary location, or "" for a region with no listed pair. See
// https://learn.microsoft.com/en-us/azure/reliability/regions-paired
func secondaryLocationFor(location string) string {
	pairs := map[string]string{
		"eastus": "westus", "westus": "eastus",
		"eastus2": "centralus", "centralus": "eastus2",
		"westus2": "westcentralus", "westcentralus": "westus2",
		"westus3":        "eastus",
		"northcentralus": "southcentralus", "southcentralus": "northcentralus",
		"canadacentral": "canadaeast", "canadaeast": "canadacentral",
		"brazilsouth":        "southcentralus",
		"northeurope":        "westeurope",
		"westeurope":         "northeurope",
		"uksouth":            "ukwest",
		"ukwest":             "uksouth",
		"germanywestcentral": "germanynorth",
		"switzerlandnorth":   "switzerlandwest",
		"swedencentral":      "swedensouth",
		"norwayeast":         "norwaywest",
		"japaneast":          "japanwest", "japanwest": "japaneast",
		"koreacentral": "koreasouth", "koreasouth": "koreacentral",
		"australiaeast": "australiasoutheast", "australiasoutheast": "australiaeast",
		"centralindia": "southindia", "southindia": "centralindia",
		"westindia":        "southindia",
		"eastasia":         "southeastasia",
		"southeastasia":    "eastasia",
		"uaenorth":         "uaecentral",
		"southafricanorth": "southafricawest",
	}

	return pairs[strings.ToLower(strings.ReplaceAll(location, " ", ""))]
}

// armEncryptionFor renders the account encryption response block: the
// always-on platform-managed default (Microsoft.Storage), or, when the
// account was created/updated with a customer-managed key, the
// Microsoft.Keyvault key source and its key-vault properties, echoed back
// exactly as requested instead of always reporting the platform default.
func armEncryptionFor(enc storagedriver.AccountEncryption) *armEncryption {
	if enc.KeySource != "Microsoft.Keyvault" {
		return defaultEncryption()
	}

	svc := &armEncryptionService{Enabled: true, KeyType: "Account"}
	e := &armEncryption{
		KeySource: "Microsoft.Keyvault",
		Services:  &armEncryptionServices{Blob: svc, File: svc},
	}

	if enc.KeyVaultURI != "" || enc.KeyName != "" || enc.KeyVersion != "" {
		e.KeyVaultProperties = &armKeyVaultProperties{
			KeyVaultURI: enc.KeyVaultURI,
			KeyName:     enc.KeyName,
			KeyVersion:  enc.KeyVersion,
		}
	}

	return e
}

// fromARMEncryptionReq maps a create/update request's encryption block to the
// driver's AccountEncryption. A nil or keySource-less request yields the zero
// value, which armEncryptionFor renders as the platform-managed default.
func fromARMEncryptionReq(req *armEncryptionReq) storagedriver.AccountEncryption {
	if req == nil || req.KeySource == "" {
		return storagedriver.AccountEncryption{}
	}

	enc := storagedriver.AccountEncryption{KeySource: req.KeySource}
	if req.KeyVaultProperties != nil {
		enc.KeyVaultURI = req.KeyVaultProperties.KeyVaultURI
		enc.KeyName = req.KeyVaultProperties.KeyName
		enc.KeyVersion = req.KeyVaultProperties.KeyVersion
	}

	return enc
}

// defaultEncryption returns the always-on service-side encryption block real
// Azure storage accounts report when no customer-managed key is configured.
func defaultEncryption() *armEncryption {
	svc := &armEncryptionService{Enabled: true, KeyType: "Account"}

	return &armEncryption{
		KeySource: "Microsoft.Storage",
		Services:  &armEncryptionServices{Blob: svc, File: svc},
	}
}

// accountCreatedAt returns the account's creation timestamp, falling back to
// a stable default when unavailable.
func (h *Handler) accountCreatedAt(ctx context.Context, name string) string {
	const fallback = "2020-01-01T00:00:00.0000000Z"

	if h.accounts == nil {
		return fallback
	}

	a, err := h.accounts.GetStorageAccount(ctx, name)
	if err != nil || a.CreatedAt == "" {
		return fallback
	}

	return a.CreatedAt
}

// reportedAccessTier is the accessTier an account reports. Premium file and
// block blob accounts (FileStorage, BlockBlobStorage) report none: azurerm
// rejects a planned access_tier on a BlockBlobStorage account, so reporting
// Premium there breaks the next terraform plan.
func reportedAccessTier(kind, tier string) *string {
	if strings.EqualFold(kind, "FileStorage") || strings.EqualFold(kind, "BlockBlobStorage") {
		return nil
	}

	if tier == "" {
		return nil
	}

	return &tier
}

// strOr returns v when non-empty, else the real-Azure default def.
func strOr(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

// boolOr dereferences p when set, else returns the real-Azure default def:
// letting an explicitly-stored false survive while an unset toggle reads back
// its documented default.
func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}

	return *p
}

// skuTier derives the read-only SKU tier from the SKU name (Standard_LRS ->
// Standard, Premium_LRS -> Premium).
func skuTier(sku string) string {
	switch {
	case strings.HasPrefix(sku, skuPremiumPrefix):
		return skuPremiumPrefix
	case strings.HasPrefix(sku, skuStandardPrefix):
		return skuStandardPrefix
	default:
		return ""
	}
}
