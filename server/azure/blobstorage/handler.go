// Package blobstorage implements the Azure Blob Storage REST+XML wire protocol as a
// server.Handler. Real azure-sdk-for-go azblob clients configured with a
// custom service URL hit this handler the same way they hit
// {account}.blob.core.windows.net.
//
// Supported operations (parity with AWS S3):
//
//	GET    /?comp=list                                  : list containers
//	PUT    /{container}?restype=container               : create container
//	DELETE /{container}?restype=container               : delete container
//	GET    /{container}?restype=container&comp=list     : list blobs
//	PUT    /{container}/{blob}                          : put blob (BlockBlob)
//	PUT    /{container}/{blob} (x-ms-copy-source)       : copy blob
//	GET    /{container}/{blob}                          : get blob
//	HEAD   /{container}/{blob}                          : head blob
//	DELETE /{container}/{blob}                          : delete blob
//
// When account-level versioning is enabled, every blob write mints a new
// version (x-ms-version-id); versions are readable/deletable via ?versionid= and
// listable via include=versions. An unrecognized or unimplemented blob-PUT comp
// selector fails closed with an Azure error rather than falling through to a
// content write.
package blobstorage

import (
	"context"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	"github.com/stackshy/cloudemu/v2/services/scope"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	contentTypeXML = "application/xml"

	// maxPutBodyBytes caps single-PUT blob bodies. Real Azure limits BlockBlob
	// PUT to 5000 MiB; we use a 5 GiB cap to match S3.
	maxPutBodyBytes = 5 << 30

	// xmsVersion is the Azure Blob Storage service version we report.
	xmsVersion = "2023-11-03"

	// compList is the value of the ?comp= parameter for list operations.
	compList = "list"

	// blobTypeBlockBlob is the default Azure blob type.
	blobTypeBlockBlob = "BlockBlob"

	// comp* are the ?comp= sub-operation selectors on a blob PUT.
	compBlock       = "block"
	compBlockList   = "blocklist"
	compMetadata    = "metadata"
	compProperties  = "properties"
	compTier        = "tier"
	compSnapshot    = "snapshot"
	compAppendBlock = "appendblock"
	compLease       = "lease"
	compTags        = "tags"
	compPage        = "page"
	compPageList    = "pagelist"
	compUndelete    = "undelete"
	// compImmutabilityPolicies / compLegalHold select the blob-level immutable
	// storage (WORM) sub-operations: Set/Delete Blob Immutability Policy
	// (?comp=immutabilityPolicies) and Set Blob Legal Hold (?comp=legalhold).
	compImmutabilityPolicies = "immutabilityPolicies"
	compLegalHold            = "legalhold"
	// compBlobs is the ?comp= value for Find Blobs by Tags (GET /?comp=blobs and
	// GET /{container}?restype=container&comp=blobs).
	compBlobs = "blobs"

	// blobTypePageBlob is the Azure page-blob type.
	blobTypePageBlob = "PageBlob"

	// compACL is the ?comp= value for Set/Get Container ACL
	// (?restype=container&comp=acl).
	compACL = "acl"
)

// Handler serves Azure Blob Storage REST requests against a storage.Bucket
// driver.
type Handler struct {
	bucket storagedriver.Bucket
}

// New returns a Blob handler backed by b.
func New(b storagedriver.Bucket) *Handler {
	return &Handler{bucket: b}
}

// claims returns true for requests that look like Azure Blob calls. The
// shape: path doesn't start with /subscriptions/ (that's ARM management
// plane), and the request isn't a known REST style we delegate elsewhere.
//
// In practice this handler is registered as the data-plane fallback for the
// Azure server, so its route is permissive.
func (*Handler) claims(r *http.Request) bool {
	return !strings.HasPrefix(r.URL.Path, "/subscriptions/")
}

// Routes declares Blob Storage on a blob host, which names the service, and
// as the last member of the bare-host storage group: blob takes a bare-host
// request Table and Queue decline, except a Resource Manager path and a host
// of another Azure service.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurestorage.Storage(errorTable()), []server.Route{
		{Service: storageService, DataPlane: scope.DataPlaneStorage, Auth: AuthScheme,
			Match: server.Match{Hosts: azurearm.StorageHostPatterns(azurearm.StorageServiceBlob)}, Owns: h.claims},
		{Service: storageService, DataPlane: scope.DataPlaneStorage, Auth: AuthScheme,
			Catchall: true, Group: azurearm.StorageBareHostGroup, Owns: ownsBareHost},
	})
}

// headerCopySource is the URL Copy Blob reads from.
const headerCopySource = "X-Ms-Copy-Source"

// AuthScheme is how the callers of the blob service sign in.
const AuthScheme server.AuthScheme = "azure-blob"

// storageService is the resource provider namespace of the service.
const storageService = "Microsoft.Storage"

// ownsBareHost reports whether the bare-host fallback takes r: a host that is
// no Azure service endpoint, and a path outside the subscription, provider and
// tenant trees of Resource Manager.
func ownsBareHost(r *http.Request) bool {
	if azurearm.IsServiceHost(r.Host) || !azurearm.OutsideSubscriptions(r) {
		return false
	}

	first, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")

	return !strings.EqualFold(first, "providers") && !strings.EqualFold(first, "tenants")
}

// ServeHTTP routes the request based on path shape and query params.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	account, path := h.Address(r)
	container, blob := parseBlobPath(path)
	q := r.URL.Query()

	if container != "" {
		container = storagedriver.AzureContainerKey(account, container)
	}

	w.Header().Set("X-Ms-Version", xmsVersion)
	azurearm.SetStorageRequestIDs(w, r)

	switch {
	case container == "" && q.Get("comp") == compList:
		h.listContainers(w, r, account)
	case container == "" && q.Get("comp") == compBlobs:
		h.findBlobsByTags(w, r, account, "")
	case container == "" && azurearm.IsStorageServiceOp(q):
		h.serviceOp(w, r, account)
	case container == "":
		writeErr(w, cerrors.New(cerrors.Unimplemented, "operation not supported on root"))
	case blob == "" && q.Get("restype") == "container":
		h.containerOp(w, r, container, q)
	case blob == "":
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidURI,
			"missing restype=container query for container-level op"))
	default:
		h.blobOp(w, r, container, blob)
	}
}

// Address returns the account r is addressed to, "" for the default account, and
// the path below it.
func (h *Handler) Address(r *http.Request) (account, path string) {
	return h.resolveAccount(r, blobHostAccount(azurearm.StorageHost(r.Host)), r.URL.Path, r.URL.Query())
}

// resolveAccount applies the path-style account peel used by azblob's
// IP-endpoint style (https://host:port/{account}/...): the leading segment is
// read as a storage account, and the rest of the path is returned, only when
// the segment names an existing ARM storage account, no default-namespace
// container of that name exists (so legacy containers keep their URLs), and
// either the path continues past it (a second segment or a trailing slash) or
// the request is an account-level operation (no restype=container), such as
// azblob's List Containers "GET /{account}?comp=list". So
// "PUT /{name}?restype=container" stays a default-namespace container create.
// Otherwise the request belongs to the default account ("").
//
// A virtual-host request (host {account}.blob.core.windows.net[:port]) names
// the account in the host, so the whole path is the container and blob. The
// host account is used only when it is an existing ARM storage account; the
// default account "cloudemu" maps to the default namespace, and an unknown
// account falls through to the path rules above, as before. hostAccount is empty
// for any other host.
func (h *Handler) resolveAccount(r *http.Request, hostAccount, path string, q url.Values) (account, rest string) {
	accounts, ok := h.bucket.(storagedriver.AzureStorageAccounts)
	if !ok {
		return "", path
	}

	if acct, ok := vhostAccount(r, accounts, hostAccount); ok {
		return acct, path
	}

	trimmed := strings.TrimPrefix(path, "/")

	i := strings.IndexByte(trimmed, '/')
	if i < 0 && trimmed != "" && q.Get("restype") != "container" {
		i = len(trimmed)
	}

	if i <= 0 {
		return "", path
	}

	name := trimmed[:i]

	if _, err := accounts.GetStorageAccount(r.Context(), name); err != nil {
		return "", path
	}

	if _, exists := h.containerCreatedAt(r, name); exists {
		return "", path
	}

	rest = trimmed[i:]
	if rest == "" {
		rest = "/"
	}

	return name, rest
}

// blobHostAccount returns the account of a parsed {account}.blob.{suffix} host,
// "" for any other host.
func blobHostAccount(account, service string, ok bool) string {
	if !ok || service != "blob" {
		return ""
	}

	return account
}

// vhostAccount resolves the account acct a blob host names. ok is true when it
// is the default account (mapped to the default namespace, "") or an existing
// ARM storage account. No account or an unknown one leaves resolution to the
// path rules.
func vhostAccount(r *http.Request, accounts storagedriver.AzureStorageAccounts, acct string) (string, bool) {
	if acct == "" {
		return "", false
	}

	if acct == storagedriver.AzureDefaultStorageAccount {
		return "", true
	}

	if _, err := accounts.GetStorageAccount(r.Context(), acct); err != nil {
		return "", false
	}

	return acct, true
}

// parseBlobPath splits "/container/key/with/slashes" into ("container",
// "key/with/slashes"). Empty strings when parts are absent.
func parseBlobPath(path string) (container, blob string) {
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return "", ""
	}

	const containerAndBlob = 2
	parts := strings.SplitN(path, "/", containerAndBlob)
	container = parts[0]

	if len(parts) > 1 {
		blob = parts[1]
	}

	return container, blob
}

// containerOp handles operations targeting the container (?restype=container).
func (h *Handler) containerOp(w http.ResponseWriter, r *http.Request, container string, q url.Values) {
	switch r.Method {
	case http.MethodPut:
		switch q.Get("comp") {
		case compMetadata:
			h.setContainerMetadata(w, r, container)
		case compACL:
			h.setContainerACL(w, r, container)
		case compLease:
			h.leaseContainer(w, r, container)
		default:
			h.createContainer(w, r, container)
		}
	case http.MethodDelete:
		h.deleteContainer(w, r, container)
	case http.MethodGet, http.MethodHead:
		switch q.Get("comp") {
		case compList:
			h.listBlobs(w, r, container, q)
		case compBlobs:
			account, _ := storagedriver.SplitAzureContainerKey(container)
			h.findBlobsByTags(w, r, account, container)
		case compACL:
			h.getContainerACL(w, r, container)
		default:
			h.getContainerProperties(w, r, container)
		}
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) blobOp(w http.ResponseWriter, r *http.Request, container, blob string) {
	if err := h.checkRecord(r, container, blob); err != nil {
		writeErr(w, err)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putBlobOp(w, r, container, blob)
	case http.MethodGet:
		if r.URL.Query().Get("comp") == compTags {
			h.getBlobTags(w, r, container, blob)
			return
		}

		if ext, ok := h.bucket.(storagedriver.AzureBlobExtensions); ok && r.URL.Query().Get("comp") == compBlockList {
			h.getBlockList(w, r, ext, container, blob)
			return
		}

		if r.URL.Query().Get("comp") == compPageList {
			h.getPageRanges(w, r, container, blob)
			return
		}

		h.getBlob(w, r, container, blob)
	case http.MethodHead:
		h.headBlob(w, r, container, blob)
	case http.MethodDelete:
		h.deleteBlob(w, r, container, blob)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// putBlobOp dispatches a PUT on a blob by its ?comp= sub-operation. Azure
// overloads PUT: plain Put Blob writes content, but comp=block/blocklist/
// metadata/properties/tier/snapshot/appendblock each mean something different
// and must NOT be treated as a content write (doing so corrupts the blob).
func (h *Handler) putBlobOp(w http.ResponseWriter, r *http.Request, container, blob string) {
	// A blob PUT carrying a ?comp= selector is a distinct sub-operation, never a
	// content write. An unrecognized or unimplemented comp MUST fail closed:
	// falling through to Put Blob would write the sub-operation's request body
	// over the blob's content (silent data corruption).
	if comp := r.URL.Query().Get("comp"); comp != "" {
		h.putBlobComp(w, r, container, blob, comp)
		return
	}

	if r.Header.Get(headerCopySource) != "" {
		h.copyBlob(w, r, container, blob)
		return
	}

	blobType := r.Header.Get("X-Ms-Blob-Type")

	if ext, ok := h.bucket.(storagedriver.AzureBlobExtensions); ok && strings.EqualFold(blobType, "AppendBlob") {
		h.createAppendBlob(w, r, ext, container, blob)
		return
	}

	if strings.EqualFold(blobType, blobTypePageBlob) {
		if page, ok := h.bucket.(storagedriver.AzurePageBlob); ok {
			h.createPageBlob(w, r, page, container, blob)
			return
		}
		// Fail closed rather than silently creating a block blob (which would
		// misreport page-blob support and, on an existing blob, clobber it).
		writeErr(w, cerrors.New(cerrors.Unimplemented, "page blobs are not supported"))

		return
	}

	h.putBlob(w, r, container, blob)
}

// putBlobComp routes a blob PUT ?comp= sub-operation. Any comp it does not
// implement fails closed with an Azure error so an unknown selector can never
// fall through to a content write and corrupt the blob body.
func (h *Handler) putBlobComp(w http.ResponseWriter, r *http.Request, container, blob, comp string) {
	if comp == compTags {
		h.setBlobTags(w, r, container, blob)
		return
	}

	if comp == compUndelete {
		h.undeleteBlob(w, r, container, blob)
		return
	}

	if comp == compImmutabilityPolicies {
		h.setBlobImmutabilityPolicy(w, r, container, blob)
		return
	}

	if comp == compLegalHold {
		h.setBlobLegalHold(w, r, container, blob)
		return
	}

	if ext, ok := h.bucket.(storagedriver.AzureBlobExtensions); ok && h.dispatchBlobComp(w, r, ext, container, blob, comp) {
		return
	}

	if comp == compPage {
		if page, ok := h.bucket.(storagedriver.AzurePageBlob); ok {
			h.putPage(w, r, page, container, blob)
			return
		}

		writeErr(w, cerrors.New(cerrors.Unimplemented, "page blobs are not supported"))

		return
	}

	writeErr(w, cerrors.NewReasonf(cerrors.InvalidArgument, azurestorage.ReasonUnsupportedQueryParameter,
		"the query parameter comp=%s is not supported for a blob PUT", comp))
}

// dispatchBlobComp routes a PUT comp sub-operation to its handler, returning
// true when it handled the request and false for an unrecognized comp value.
func (h *Handler) dispatchBlobComp(
	w http.ResponseWriter, r *http.Request, ext storagedriver.AzureBlobExtensions, container, blob, comp string,
) bool {
	switch comp {
	case compBlock:
		h.stageBlock(w, r, ext, container, blob)
	case compBlockList:
		h.commitBlockList(w, r, ext, container, blob)
	case compMetadata:
		h.setBlobMetadata(w, r, ext, container, blob)
	case compProperties:
		h.setBlobProperties(w, r, ext, container, blob)
	case compTier:
		h.setBlobTier(w, r, ext, container, blob)
	case compSnapshot:
		h.snapshotBlob(w, r, ext, container, blob)
	case compAppendBlock:
		h.appendBlock(w, r, ext, container, blob)
	case compLease:
		h.leaseBlob(w, r, ext, container, blob)
	default:
		return false
	}

	return true
}

func (h *Handler) listContainers(w http.ResponseWriter, r *http.Request, account string) {
	buckets, err := h.accountContainers(r, account)
	if err != nil {
		writeErr(w, err)
		return
	}

	q := r.URL.Query()
	maxResults := parseMaxResults(q)

	page, err := pagination.KeyedPage(buckets,
		func(b storagedriver.BucketInfo) []string { return []string{b.Name} }, pagination.Ascending, q.Get("marker"), maxResults)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonOutOfRangeInput, "invalid marker"))
		return
	}

	out := listContainersResult{
		Marker:     q.Get("marker"),
		MaxResults: maxResults,
		NextMarker: page.NextPageToken,
	}

	includeMetadata := includesOption(q.Get("include"), "metadata")

	for i := range page.Items {
		b := &page.Items[i]

		out.Containers.Containers = append(out.Containers.Containers,
			h.listedContainer(r, storagedriver.AzureContainerKey(account, b.Name), b, includeMetadata))
	}

	writeXML(w, out)
}

// listedContainer renders one List Containers entry with its lease, public
// access level and, for include=metadata, its metadata.
func (h *Handler) listedContainer(
	r *http.Request, key string, b *storagedriver.BucketInfo, includeMetadata bool,
) containerXML {
	cx := containerXML{
		Name: b.Name,
		Properties: containerPropsXML{
			LastModified: httpDate(b.CreatedAt),
			ETag:         containerETag(key, b.CreatedAt),
		},
	}

	if props, ok := h.leaseProps(r, key, ""); ok {
		cx.Properties.LeaseStatus = props.Status
		cx.Properties.LeaseState = props.State
		cx.Properties.LeaseDuration = props.Duration
	}

	ext, ok := h.bucket.(blobExt)
	if !ok {
		return cx
	}

	if access, _, err := ext.ContainerAccessPolicy(r.Context(), key); err == nil {
		cx.Properties.PublicAccess = access
	}

	if includeMetadata {
		if meta, err := ext.ContainerMetadata(r.Context(), key); err == nil && len(meta) > 0 {
			cx.Metadata = &metadataXML{Items: meta}
		}
	}

	return cx
}

func (h *Handler) createContainer(w http.ResponseWriter, r *http.Request, container string) {
	name := bareContainerName(container)
	if !storagedriver.ValidAzureContainerName(name) {
		writeNameError(w, name)
		return
	}

	publicAccess := r.Header.Get("X-Ms-Blob-Public-Access")
	if !validPublicAccess(publicAccess) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidHeaderValue,
			"x-ms-blob-public-access must be container or blob"))
		return
	}

	if err := h.checkPublicAccess(r, container, publicAccess); err != nil {
		writeErr(w, err)
		return
	}

	if err := h.bucket.CreateBucket(r.Context(), container); err != nil {
		if cerrors.IsAlreadyExists(err) {
			writeErr(w, cerrors.New(cerrors.AlreadyExists, "The specified container already exists."))
			return
		}

		writeErr(w, err)

		return
	}

	if err := h.applyCreateContainerSettings(r, container, publicAccess); err != nil {
		writeErr(w, err)
		return
	}

	created, _ := h.containerCreatedAt(r, container)
	w.Header().Set("ETag", containerETag(container, created))
	setIfNonEmpty(w, "Last-Modified", httpDate(created))
	w.WriteHeader(http.StatusCreated)
}

// checkPublicAccess refuses a public container when its account allows none.
func (h *Handler) checkPublicAccess(r *http.Request, container, publicAccess string) error {
	accounts, _ := h.bucket.(storagedriver.BucketAttributes)

	return azurestorage.CheckPublicAccess(r.Context(), accounts, storagedriver.AzureAccountOf(container), publicAccess)
}

// applyCreateContainerSettings stores the metadata and public access level a
// Create Container request carries (x-ms-meta-*, x-ms-blob-public-access).
func (h *Handler) applyCreateContainerSettings(r *http.Request, container, publicAccess string) error {
	ext, ok := h.bucket.(blobExt)
	if !ok {
		return nil
	}

	if meta := extractMetadata(r.Header); len(meta) > 0 {
		if err := ext.SetContainerMetadata(r.Context(), container, meta); err != nil {
			return err
		}
	}

	if publicAccess != "" {
		return ext.SetContainerAccessPolicy(r.Context(), container, publicAccess, nil)
	}

	return nil
}

// writeNameError writes the error real Azure returns for an illegal container
// name: OutOfRangeInput for a bad length, InvalidResourceName otherwise.
func writeNameError(w http.ResponseWriter, name string) {
	if !storagedriver.AzureStorageNameLengthOK(name) && !strings.HasPrefix(name, "$") {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonOutOfRangeInput,
			"The specified resource name length is not within the permissible limits."))
		return
	}

	writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidResourceName,
		"The specified resource name contains invalid characters."))
}

// containerCreatedAt looks up a container's creation time from the driver.
func (h *Handler) containerCreatedAt(r *http.Request, container string) (string, bool) {
	account, name := storagedriver.SplitAzureContainerKey(container)

	buckets, err := h.accountContainers(r, account)
	if err != nil {
		return "", false
	}
	for _, b := range buckets {
		if b.Name == name {
			return b.CreatedAt, true
		}
	}
	return "", false
}

// accountContainers lists one account's containers by bare name: the default
// namespace for the default account (""), otherwise the named ARM account's
// containers.
func (h *Handler) accountContainers(r *http.Request, account string) ([]storagedriver.BucketInfo, error) {
	if account == "" {
		return h.bucket.ListBuckets(r.Context())
	}

	accounts, ok := h.bucket.(storagedriver.AzureStorageAccounts)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "storage account %q not found", account)
	}

	return accounts.ListAccountContainers(r.Context(), account)
}

// bareContainerName strips the account qualifier from a container key, for
// the ContainerName a response reports.
func bareContainerName(container string) string {
	_, name := storagedriver.SplitAzureContainerKey(container)
	return name
}

// containerETag derives a stable per-container ETag from the container's
// name and creation time; unique even for containers created within the
// same clock second (which is every container under a pinned fake clock).
func containerETag(name, createdAt string) string {
	sum := crc32.ChecksumIEEE([]byte(name + "|" + createdAt))
	return fmt.Sprintf("%q", "0x"+strings.ToUpper(fmt.Sprintf("%x", sum)))
}

func (h *Handler) deleteContainer(w http.ResponseWriter, r *http.Request, container string) {
	if ls, ok := h.bucket.(storagedriver.AzureLeases); ok {
		if err := ls.DeleteLeasedContainer(r.Context(), container, r.Header.Get("X-Ms-Lease-Id")); err != nil {
			h.writeBlobErr(w, r, container, err)
			return
		}

		w.WriteHeader(http.StatusAccepted)

		return
	}

	err := h.bucket.DeleteBucket(r.Context(), container)

	// Real Azure deletes a container together with its blobs; the portable
	// driver refuses non-empty deletes, so empty it here and retry.
	if err != nil && cerrors.IsFailedPrecondition(err) {
		if derr := h.emptyContainer(r, container); derr != nil {
			h.writeBlobErr(w, r, container, derr)
			return
		}
		err = h.bucket.DeleteBucket(r.Context(), container)
	}
	if err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	w.WriteHeader(http.StatusAccepted)
}

// emptyContainer deletes every blob in the container. A blob that vanishes
// between list and delete (concurrent deletes) is fine; the pass budget
// bounds the loop so a racing writer cannot spin it forever.
func (h *Handler) emptyContainer(r *http.Request, container string) error {
	const maxPasses = 1000
	for range maxPasses {
		list, err := h.bucket.ListObjects(r.Context(), container, storagedriver.ListOptions{})
		if err != nil {
			return err
		}
		if len(list.Objects) == 0 {
			return nil
		}
		for i := range list.Objects {
			err := h.bucket.DeleteObject(r.Context(), container, list.Objects[i].Key)
			if err != nil && !cerrors.IsNotFound(err) {
				return err
			}
		}
	}
	return cerrors.Newf(cerrors.FailedPrecondition,
		"container %q kept receiving blobs during delete", container)
}

func (h *Handler) getContainerProperties(w http.ResponseWriter, r *http.Request, container string) {
	created, ok := h.containerCreatedAt(r, container)
	if !ok {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, azurestorage.ReasonContainerNotFound, "container "+container+" not found"))
		return
	}
	w.Header().Set("ETag", containerETag(container, created))
	setIfNonEmpty(w, "Last-Modified", httpDate(created))

	if ext, ok := h.bucket.(storagedriver.AzureBlobExtensions); ok {
		if meta, err := ext.ContainerMetadata(r.Context(), container); err == nil {
			azurearm.WriteStorageMetadata(w, meta)
		}

		if access, _, err := ext.ContainerAccessPolicy(r.Context(), container); err == nil {
			setIfNonEmpty(w, "X-Ms-Blob-Public-Access", access)
		}
	}

	h.writeLeaseHeaders(w, r, container, "")
	w.Header().Set("X-Ms-Has-Immutability-Policy", "false")
	w.Header().Set("X-Ms-Has-Legal-Hold", "false")
	w.WriteHeader(http.StatusOK)
}

const defaultMaxResults = 5000

// parseMaxResults reads ?maxresults= off q, falling back to defaultMaxResults
// when it's absent, non-numeric, or not positive.
func parseMaxResults(q url.Values) int {
	v := q.Get("maxresults")
	if v == "" {
		return defaultMaxResults
	}

	n, convErr := strconv.Atoi(v)
	if convErr != nil || n <= 0 {
		return defaultMaxResults
	}

	return n
}

// includesOption reports whether the comma-separated ?include= value (e.g.
// "metadata,tags") contains want.
func includesOption(include, want string) bool {
	for _, part := range strings.Split(include, ",") {
		if strings.EqualFold(strings.TrimSpace(part), want) {
			return true
		}
	}

	return false
}

func (h *Handler) putBlob(w http.ResponseWriter, r *http.Request, container, blob string) {
	if h.checkLease(w, r, container, blob) {
		return
	}

	if h.conditionFailed(w, r, container, blob, true) {
		return
	}

	limited := http.MaxBytesReader(w, r.Body, maxPutBodyBytes)

	data, err := io.ReadAll(limited)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "could not read body"))
		return
	}

	// Per the Azure Put Blob spec, x-ms-blob-content-type sets the blob's
	// content type (the azblob SDK sends HTTPHeaders.BlobContentType there);
	// the request's own Content-Type header is only a fallback.
	contentType := r.Header.Get("x-ms-blob-content-type")
	if contentType == "" {
		contentType = r.Header.Get("Content-Type")
	}

	if contentType == "" {
		contentType = "application/octet-stream"
	}

	metadata := extractMetadata(r.Header)

	if err := h.storePutBlob(r, container, blob, data, contentType, metadata); err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	// The driver's ETag is the hex sha256 of the body; if a concurrent
	// delete races the read-back, fall back to computing it: a successful
	// PUT must never answer 404.
	etag := fmt.Sprintf("%x", sha256.Sum256(data))
	lastModified := ""
	if info, err := h.bucket.HeadObject(r.Context(), container, blob); err == nil {
		etag = info.ETag
		lastModified = info.LastModified
		setIfNonEmpty(w, "x-ms-version-id", info.VersionID)
	}
	w.Header().Set("ETag", fmt.Sprintf("%q", etag))
	setIfNonEmpty(w, "Last-Modified", httpDate(lastModified))
	w.Header().Set("X-Ms-Request-Server-Encrypted", "true")
	w.WriteHeader(http.StatusCreated)
}

// storePutBlob writes a Put Blob's content. When the driver implements the
// Azure extensions it routes through PutBlockBlob so the request's system
// content properties (Content-Encoding/Cache-Control/Content-Language/
// Content-Disposition) are persisted and round-trip on a later read; otherwise
// it falls back to the plain PutObject path.
func (h *Handler) storePutBlob(r *http.Request, container, blob string, data []byte, contentType string, metadata map[string]string) error {
	if ext, ok := h.bucket.(storagedriver.AzureBlobExtensions); ok {
		props := &storagedriver.BlobProperties{ContentType: contentType, AccessTier: r.Header.Get("X-Ms-Access-Tier")}
		if cp := blobContentProps(r); cp != nil {
			props.ContentEncoding = cp.ContentEncoding
			props.CacheControl = cp.CacheControl
			props.ContentLanguage = cp.ContentLanguage
			props.ContentDisposition = cp.ContentDisposition
		}

		_, err := ext.PutBlockBlob(r.Context(), container, blob, data, props, metadata)

		return err
	}

	return h.bucket.PutObject(r.Context(), container, blob, data, contentType, metadata)
}

// blobContentProps reads the four x-ms-blob-* system content-property headers
// (Content-Encoding/Cache-Control/Content-Language/Content-Disposition) into a
// BlobProperties, or returns nil when none are set. ContentType is left to the
// caller, which has its own x-ms-blob-content-type fallback chain.
func blobContentProps(r *http.Request) *storagedriver.BlobProperties {
	enc := r.Header.Get("X-Ms-Blob-Content-Encoding")
	cache := r.Header.Get("X-Ms-Blob-Cache-Control")
	lang := r.Header.Get("X-Ms-Blob-Content-Language")
	disp := r.Header.Get("X-Ms-Blob-Content-Disposition")

	if enc == "" && cache == "" && lang == "" && disp == "" {
		return nil
	}

	return &storagedriver.BlobProperties{
		ContentEncoding: enc, CacheControl: cache,
		ContentLanguage: lang, ContentDisposition: disp,
	}
}

// conditionFailed evaluates the If-None-Match / If-Match conditional write
// headers against the current blob and, if a condition is not met, writes the
// Azure error and returns true. Every mutating data-plane op must call this so
// optimistic-concurrency writes on a stale ETag are rejected rather than
// silently losing the update. isCreate selects create semantics for a
// If-None-Match:* conflict: a create (Put Blob / create Append Blob) returns
// 409 BlobAlreadyExists, every other write returns 412 (per the write-operations
// response-code table). A mismatched If-Match always yields 412.
func (h *Handler) conditionFailed(w http.ResponseWriter, r *http.Request, container, blob string, isCreate bool) bool {
	c := writeConditionsOf(r)

	if c.empty() {
		return false
	}

	var curETag, lastModified string

	exists := false
	if info, err := h.bucket.HeadObject(r.Context(), container, blob); err == nil {
		exists = true
		curETag = info.ETag
		lastModified = info.LastModified
	}

	err := evalWriteConditions(c, curETag, lastModified, exists, isCreate)
	if err == nil {
		return false
	}

	writeErr(w, err)

	return true
}

// writeConditions bundles the conditional headers evaluated on a mutating
// data-plane op: the two ETag conditions plus the two time-based conditions.
type writeConditions struct {
	ifNoneMatch       string
	ifMatch           string
	ifUnmodifiedSince string
	ifModifiedSince   string
}

func writeConditionsOf(r *http.Request) writeConditions {
	return writeConditions{
		ifNoneMatch:       r.Header.Get("If-None-Match"),
		ifMatch:           r.Header.Get("If-Match"),
		ifUnmodifiedSince: r.Header.Get("If-Unmodified-Since"),
		ifModifiedSince:   r.Header.Get("If-Modified-Since"),
	}
}

func (c writeConditions) empty() bool {
	return c.ifNoneMatch == "" && c.ifMatch == "" && c.ifUnmodifiedSince == "" && c.ifModifiedSince == ""
}

// evalWriteConditions evaluates the If-None-Match / If-Match / If-Unmodified-
// Since / If-Modified-Since write conditions against the current blob state. It
// returns the error to fail with, or nil when the write may proceed. ETag conditions are evaluated first (they take
// precedence), then the time-based conditions.
func evalWriteConditions(c writeConditions, curETag, lastModified string, exists, isCreate bool) error {
	if err := evalWriteETagConditions(c, curETag, exists, isCreate); err != nil {
		return err
	}

	return evalWriteTimeConditions(c, lastModified, exists)
}

// evalWriteETagConditions evaluates the If-None-Match / If-Match write ETag
// conditions, which take precedence over the time-based ones.
func evalWriteETagConditions(c writeConditions, curETag string, exists, isCreate bool) error {
	if c.ifNoneMatch == "*" && exists {
		if isCreate {
			return cerrors.NewReason(cerrors.AlreadyExists, azurestorage.ReasonBlobAlreadyExists, "the specified blob already exists")
		}

		return errConditionNotMet()
	}

	if c.ifMatch != "" && (!exists || !etagMatches(c.ifMatch, curETag)) {
		return errConditionNotMet()
	}

	if c.ifNoneMatch != "" && exists && etagMatches(c.ifNoneMatch, curETag) {
		return errConditionNotMet()
	}

	return nil
}

// evalWriteTimeConditions evaluates the If-Unmodified-Since / If-Modified-Since
// write conditions against the blob's LastModified.
func evalWriteTimeConditions(c writeConditions, lastModified string, exists bool) error {
	if !exists {
		return nil
	}

	if c.ifUnmodifiedSince != "" && blobModifiedSince(lastModified, c.ifUnmodifiedSince) {
		return errConditionNotMet()
	}

	if c.ifModifiedSince != "" && !blobModifiedSince(lastModified, c.ifModifiedSince) {
		return errConditionNotMet()
	}

	return nil
}

// blobModifiedSince reports whether a blob's stored LastModified (RFC3339) is
// strictly after the HTTP-date value of a conditional header. An unparseable
// timestamp on either side yields false so the condition does not fire.
func blobModifiedSince(lastModified, header string) bool {
	ht, err := http.ParseTime(strings.TrimSpace(header))
	if err != nil {
		return false
	}

	lm, err := time.Parse(time.RFC3339, lastModified)
	if err != nil {
		return false
	}

	return lm.After(ht)
}

// errConditionNotMet is a write whose condition the blob does not meet.
func errConditionNotMet() error {
	return cerrors.New(cerrors.Aborted, "the condition specified using HTTP conditional header(s) is not met")
}

// etagMatches compares a conditional-header ETag (which may be quoted) with a
// stored raw ETag.
func etagMatches(header, stored string) bool {
	return strings.Trim(header, `"`) == strings.Trim(stored, `"`)
}

func (h *Handler) getBlob(w http.ResponseWriter, r *http.Request, container, blob string) {
	if versionID := r.URL.Query().Get(paramVersionID); versionID != "" {
		h.getBlobVersion(w, r, container, blob, versionID)
		return
	}

	if snapshot := r.URL.Query().Get(paramSnapshot); snapshot != "" {
		h.getBlobSnapshot(w, r, container, blob, snapshot)
		return
	}

	obj, err := h.bucket.GetObject(r.Context(), container, blob)
	if err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	if readConditionHandled(w, r, obj.Info.ETag, obj.Info.LastModified) {
		return
	}

	h.writeImmutabilityHeaders(w, r, container, blob)
	h.writeLeaseHeaders(w, r, container, blob)
	serveBlobContent(w, r, &obj.Info, obj.Data)
}

// serveBlobContent writes a blob's body, honoring an optional byte range
// (x-ms-range preferred, else the standard Range header). With no range it
// returns the full body with 200 OK; a satisfiable range returns 206 Partial
// Content with a Content-Range header and only the requested slice; a
// syntactically invalid or unsatisfiable range returns 416 with
// Content-Range: bytes * /total, matching Azure. (x-ms-range-get-content-md5 is
// not honored: cloudemu does not compute the per-range MD5.)
func serveBlobContent(w http.ResponseWriter, r *http.Request, info *storagedriver.ObjectInfo, data []byte) {
	total := int64(len(data))

	rangeHeader := r.Header.Get("X-Ms-Range")
	if rangeHeader == "" {
		rangeHeader = r.Header.Get("Range")
	}

	if rangeHeader == "" {
		writeBlobHeaders(w, info, total)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data) //nolint:gosec // raw object bytes

		return
	}

	start, end, ok := parseByteRange(rangeHeader, total)
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidRange,
			"the range specified is invalid for the current size of the resource"))

		return
	}

	writeBlobHeaders(w, info, end-start+1)
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(data[start : end+1]) //nolint:gosec // bounded slice of object bytes
}

// parseByteRange parses a single HTTP/Azure byte-range spec ("bytes=start-end",
// "bytes=start-", or the suffix form "bytes=-N") against a total size, returning
// the inclusive [start,end] bounds. ok is false for a malformed, multi-range,
// or unsatisfiable spec (which the caller turns into a 416).
func parseByteRange(header string, total int64) (start, end int64, ok bool) {
	const prefix = "bytes="

	if !strings.HasPrefix(header, prefix) {
		return 0, 0, false
	}

	spec := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	if spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false // multi-range is not supported.
	}

	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return 0, 0, false
	}

	startStr := strings.TrimSpace(spec[:dash])
	endStr := strings.TrimSpace(spec[dash+1:])

	if startStr == "" {
		return suffixRange(endStr, total)
	}

	return boundedRange(startStr, endStr, total)
}

// suffixRange resolves a "bytes=-N" spec (the final N bytes) against total.
func suffixRange(nStr string, total int64) (start, end int64, ok bool) {
	n, err := strconv.ParseInt(nStr, 10, 64)
	if err != nil || n <= 0 || total == 0 {
		return 0, 0, false
	}

	if n > total {
		n = total
	}

	return total - n, total - 1, true
}

// boundedRange resolves a "bytes=start-" or "bytes=start-end" spec against total.
func boundedRange(startStr, endStr string, total int64) (start, end int64, ok bool) {
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 || start >= total {
		return 0, 0, false
	}

	if endStr == "" {
		return start, total - 1, true
	}

	end, err = strconv.ParseInt(endStr, 10, 64)
	if err != nil || end < start {
		return 0, 0, false
	}

	if end >= total {
		end = total - 1
	}

	return start, end, true
}

// readConditionHandled evaluates the If-Match / If-None-Match read conditional
// headers against the current blob ETag before any body is written. It returns
// true, having written the response, when the read must short-circuit: a
// mismatched If-Match yields 412 Precondition Failed, and an If-None-Match that
// matches the current ETag (including the wildcard *) yields 304 Not Modified
// with no body. Returns false to let the read proceed.
func readConditionHandled(w http.ResponseWriter, r *http.Request, curETag, lastModified string) bool {
	if !hasReadConditions(r) {
		return false
	}

	if readPreconditionFailed(r, curETag, lastModified) {
		writeErr(w, errConditionNotMet())
		return true
	}

	if readNotModified(r, curETag, lastModified) {
		w.Header().Set("ETag", fmt.Sprintf("%q", curETag))
		setIfNonEmpty(w, "Last-Modified", httpDate(lastModified))
		w.WriteHeader(http.StatusNotModified)

		return true
	}

	return false
}

// hasReadConditions reports whether the request carries any read conditional
// header (the two ETag conditions or the two time-based conditions).
func hasReadConditions(r *http.Request) bool {
	return r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Match") != "" ||
		r.Header.Get("If-Modified-Since") != "" || r.Header.Get("If-Unmodified-Since") != ""
}

// readPreconditionFailed reports whether a read must fail 412: a mismatched
// If-Match, or (when no If-Match is set) an If-Unmodified-Since the blob was
// modified after. If-Match takes precedence over If-Unmodified-Since.
func readPreconditionFailed(r *http.Request, curETag, lastModified string) bool {
	if ifMatch := r.Header.Get("If-Match"); ifMatch != "" {
		return !etagCondMatches(ifMatch, curETag)
	}

	if unmod := r.Header.Get("If-Unmodified-Since"); unmod != "" {
		return blobModifiedSince(lastModified, unmod)
	}

	return false
}

// readNotModified reports whether a read must short-circuit to 304: an
// If-None-Match that matches the current ETag, or (when no If-None-Match is set)
// an If-Modified-Since the blob has not been modified since. If-None-Match takes
// precedence over If-Modified-Since.
func readNotModified(r *http.Request, curETag, lastModified string) bool {
	if ifNoneMatch := r.Header.Get("If-None-Match"); ifNoneMatch != "" {
		return etagCondMatches(ifNoneMatch, curETag)
	}

	if mod := r.Header.Get("If-Modified-Since"); mod != "" {
		return !blobModifiedSince(lastModified, mod)
	}

	return false
}

// etagCondMatches reports whether a conditional-header ETag matches the stored
// ETag. The wildcard "*" matches any existing resource.
func etagCondMatches(header, stored string) bool {
	if strings.TrimSpace(header) == "*" {
		return true
	}

	return etagMatches(header, stored)
}

// getBlobSnapshot serves GET /{container}/{blob}?snapshot=… reading an
// immutable snapshot captured by Snapshot Blob.
func (h *Handler) getBlobSnapshot(w http.ResponseWriter, r *http.Request, container, blob, snapshot string) {
	ext, ok := h.bucket.(storagedriver.AzureBlobExtensions)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "snapshots not supported"))
		return
	}

	obj, err := ext.GetBlobSnapshot(r.Context(), container, blob, snapshot)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("X-Ms-Snapshot", snapshot)
	serveBlobContent(w, r, &obj.Info, obj.Data)
}

// getBlobVersion serves GET /{container}/{blob}?versionid=… reading a specific
// version minted while account-level versioning was enabled.
func (h *Handler) getBlobVersion(w http.ResponseWriter, r *http.Request, container, blob, versionID string) {
	ext, ok := h.bucket.(storagedriver.AzureVersionedBlob)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "blob versioning not supported"))
		return
	}

	obj, err := ext.GetBlobVersion(r.Context(), container, blob, versionID)
	if err != nil {
		writeErr(w, err)
		return
	}

	serveBlobContent(w, r, &obj.Info, obj.Data)
}

func (h *Handler) headBlob(w http.ResponseWriter, r *http.Request, container, blob string) {
	if versionID := r.URL.Query().Get(paramVersionID); versionID != "" {
		h.headBlobVersion(w, r, container, blob, versionID)
		return
	}

	if snapshot := r.URL.Query().Get(paramSnapshot); snapshot != "" {
		h.headBlobSnapshot(w, r, container, blob, snapshot)
		return
	}

	info, err := h.bucket.HeadObject(r.Context(), container, blob)
	if err != nil {
		h.writeBlobErr(w, r, container, err)
		return
	}

	if readConditionHandled(w, r, info.ETag, info.LastModified) {
		return
	}

	h.writeImmutabilityHeaders(w, r, container, blob)
	h.writeLeaseHeaders(w, r, container, blob)
	writeBlobHeaders(w, info, info.Size)
	w.WriteHeader(http.StatusOK)
}

// headBlobVersion serves HEAD /{container}/{blob}?versionid=… returning a
// specific version's headers without its body.
func (h *Handler) headBlobVersion(w http.ResponseWriter, r *http.Request, container, blob, versionID string) {
	ext, ok := h.bucket.(storagedriver.AzureVersionedBlob)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "blob versioning not supported"))
		return
	}

	info, err := ext.HeadBlobVersion(r.Context(), container, blob, versionID)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeBlobHeaders(w, info, info.Size)
	w.WriteHeader(http.StatusOK)
}

func writeBlobHeaders(w http.ResponseWriter, info *storagedriver.ObjectInfo, size int64) {
	w.Header().Set("Content-Type", info.ContentType)
	w.Header().Set("ETag", fmt.Sprintf("%q", info.ETag))
	setIfNonEmpty(w, "Last-Modified", httpDate(info.LastModified))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Accept-Ranges", "bytes")

	blobType := info.BlobType
	if blobType == "" {
		blobType = blobTypeBlockBlob
	}

	w.Header().Set("X-Ms-Blob-Type", blobType)

	if info.AccessTier != "" {
		w.Header().Set("X-Ms-Access-Tier", info.AccessTier)
	}

	// On a versioning-enabled account, reads carry the served version's id.
	setIfNonEmpty(w, "x-ms-version-id", info.VersionID)

	// System content properties round-trip on read (Get Blob / Get Blob
	// Properties) so tools like Terraform's azurerm_storage_blob don't see drift.
	setIfNonEmpty(w, "Cache-Control", info.CacheControl)
	setIfNonEmpty(w, "Content-Encoding", info.ContentEncoding)
	setIfNonEmpty(w, "Content-Language", info.ContentLanguage)
	setIfNonEmpty(w, "Content-Disposition", info.ContentDisposition)

	azurearm.WriteStorageMetadata(w, info.Metadata)
}

// setIfNonEmpty sets header key to v only when v is non-empty, so an unset
// property does not emit a blank header.
func setIfNonEmpty(w http.ResponseWriter, key, v string) {
	if v != "" {
		w.Header().Set(key, v)
	}
}

func (h *Handler) deleteBlob(w http.ResponseWriter, r *http.Request, container, blob string) {
	if r.URL.Query().Get("comp") == compImmutabilityPolicies {
		h.deleteBlobImmutabilityPolicy(w, r, container, blob)
		return
	}

	if versionID := r.URL.Query().Get(paramVersionID); versionID != "" {
		h.deleteBlobVersion(w, r, container, blob, versionID)
		return
	}

	if snapshot := r.URL.Query().Get(paramSnapshot); snapshot != "" {
		h.deleteBlobSnapshot(w, r, container, blob, snapshot)
		return
	}

	if h.checkLease(w, r, container, blob) {
		return
	}

	if h.conditionFailed(w, r, container, blob, false) {
		return
	}

	deleteBase := true

	if ext, ok := h.bucket.(storagedriver.AzureBlobExtensions); ok {
		var err error

		deleteBase, err = ext.DeleteBlobSnapshots(r.Context(), container, blob, r.Header.Get("X-Ms-Delete-Snapshots"))
		if err != nil {
			h.writeBlobErr(w, r, container, err)
			return
		}
	}

	if deleteBase {
		if err := h.bucket.DeleteObject(r.Context(), container, blob); err != nil {
			h.writeBlobErr(w, r, container, err)
			return
		}
	}

	w.WriteHeader(http.StatusAccepted)
}

// deleteBlobVersion serves DELETE /{container}/{blob}?versionid=… permanently
// removing one version. Deleting the base blob itself (no versionid) leaves the
// existing versions intact; that path runs through the normal deleteBlob flow.
func (h *Handler) deleteBlobVersion(w http.ResponseWriter, r *http.Request, container, blob, versionID string) {
	ext, ok := h.bucket.(storagedriver.AzureVersionedBlob)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "blob versioning not supported"))
		return
	}

	if err := ext.DeleteBlobVersion(r.Context(), container, blob, versionID); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusAccepted)
}

// undeleteBlob serves PUT /{container}/{blob}?comp=undelete, restoring a
// soft-deleted blob to active. Requires the AzureSoftDeleteBlob capability.
func (h *Handler) undeleteBlob(w http.ResponseWriter, r *http.Request, container, blob string) {
	ext, ok := h.bucket.(storagedriver.AzureSoftDeleteBlob)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "blob soft delete not supported"))
		return
	}

	if err := ext.UndeleteBlob(r.Context(), container, blob); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) copyBlob(w http.ResponseWriter, r *http.Request, container, blob string) {
	// Copy Blob requires the destination's lease id (if it has an active
	// lease); the source blob needs none.
	if h.checkLease(w, r, container, blob) {
		return
	}

	// The bare If-*/If-None-Match conditional headers apply to the destination
	// blob (source conditions use the x-ms-source-if-* headers, unsupported here).
	if h.conditionFailed(w, r, container, blob, false) {
		return
	}

	req := h.copyRequest(r, container, blob)

	if req.Src.Bucket == "" || req.Src.Key == "" {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid x-ms-copy-source"))
		return
	}

	if err := h.performCopy(r.Context(), req); err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("X-Ms-Copy-Id", idgen.UUID())
	w.Header().Set("X-Ms-Copy-Status", "success")
	if info, err := h.bucket.HeadObject(r.Context(), container, blob); err == nil {
		w.Header().Set("ETag", fmt.Sprintf("%q", info.ETag))
		setIfNonEmpty(w, "Last-Modified", httpDate(info.LastModified))
		setIfNonEmpty(w, "x-ms-version-id", info.VersionID)
	}
	w.WriteHeader(http.StatusAccepted)
}

// performCopy runs the server-side copy. A copy with metadata of its own, or of
// a snapshot or version, needs the ObjectCopier capability.
func (h *Handler) performCopy(ctx context.Context, req *storagedriver.CopyObjectRequest) error {
	ofRecord := req.SrcSnapshot != "" || req.SrcVersionID != ""

	if req.ReplaceMetadata || ofRecord {
		if copier, ok := h.bucket.(storagedriver.ObjectCopier); ok {
			_, err := copier.CopyObjectV2(ctx, req)

			return err
		}
	}

	if ofRecord {
		return cerrors.New(cerrors.Unimplemented, "copying a snapshot or a version is not supported")
	}

	return h.bucket.CopyObject(ctx, req.DstBucket, req.DstKey, req.Src)
}

// CopySource returns the blob a request copies from and its URL, whose query
// may hold a SAS token of its own. A URL that names no blob has an empty
// container or blob.
func (h *Handler) CopySource(r *http.Request) (account, container, blob string, u *url.URL) {
	u, err := url.Parse(r.Header.Get(headerCopySource))
	if err != nil {
		return "", "", "", nil
	}

	account, path := h.resolveAccount(r, blobHostAccount(azurearm.StorageHost(u.Host)), u.Path, u.Query())
	container, blob = parseBlobPath(path)

	return account, container, blob, u
}

// copyRequest returns the copy r asks for. Its source, a full URL like
// "https://account.blob.core.windows.net/{container}/{blob}?snapshot=…", stays
// empty when it names no blob. Metadata in the request replaces that of the
// source, without any the destination inherits it.
func (h *Handler) copyRequest(r *http.Request, container, blob string) *storagedriver.CopyObjectRequest {
	req := &storagedriver.CopyObjectRequest{DstBucket: container, DstKey: blob, Metadata: extractMetadata(r.Header)}
	req.ReplaceMetadata = req.Metadata != nil

	account, srcContainer, srcBlob, u := h.CopySource(r)
	if srcContainer == "" {
		return req
	}

	q := u.Query()
	req.Src = storagedriver.CopySource{Bucket: storagedriver.AzureContainerKey(account, srcContainer), Key: srcBlob}
	req.SrcSnapshot, req.SrcVersionID = q.Get(paramSnapshot), q.Get(paramVersionID)

	return req
}

// extractMetadata collects the x-ms-meta-{name} request headers, or nil when
// there are none.
func extractMetadata(h http.Header) map[string]string {
	meta := azurearm.StorageMetadata(h)
	if len(meta) == 0 {
		return nil
	}

	return meta
}

// httpDate renders a provider RFC3339 timestamp in the HTTP date form, or ""
// when there is none (a read-back that lost a race with a delete), so the
// caller omits the header rather than inventing a time.
func httpDate(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(http.TimeFormat)
	}

	return ""
}

// writeXML writes an XML response body. Every wire operation that returns an
// XML document (list/get) does so with 200 OK on success; a write that needs
// a different success status (201/202) sets headers and writes its own body.
func writeXML(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeXML)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(v)
}

// writeBlobErr is writeErr for an operation on a blob or container: a NotFound
// is ContainerNotFound when the container itself is missing, and BlobNotFound
// only when the container exists and the blob does not.
func (h *Handler) writeBlobErr(w http.ResponseWriter, r *http.Request, container string, err error) {
	if cerrors.IsNotFound(err) {
		if _, ok := h.containerCreatedAt(r, container); !ok {
			writeErr(w, cerrors.NewReason(cerrors.NotFound, azurestorage.ReasonContainerNotFound, "The specified container does not exist."))
			return
		}
	}

	writeErr(w, err)
}
