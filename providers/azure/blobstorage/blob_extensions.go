package blobstorage

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// Blob service error codes shared by several operations.
const (
	msgInvalidBlobType = "The blob type is invalid for this operation."
)

const (
	blobTypeBlock  = "BlockBlob"
	blobTypeAppend = "AppendBlob"
	snapshotFormat = "2006-01-02T15:04:05."
	octetStream    = "application/octet-stream"

	accessTierHot     = "Hot"
	accessTierCool    = "Cool"
	accessTierCold    = "Cold"
	accessTierArchive = "Archive"

	// Lease Blob states. See
	// https://learn.microsoft.com/en-us/rest/api/storageservices/lease-blob.
	leaseStateAvailable = ""
	leaseStateLeased    = "leased"
	leaseStateBreaking  = "breaking"
	leaseStateBroken    = "broken"
	leaseStateExpired   = "expired"

	leaseDurationInfinite int32 = -1
	leaseDurationMinSec   int32 = 15
	leaseDurationMaxSec   int32 = 60
)

// Compile-time check that Mock satisfies the optional AzureBlobExtensions
// capability the blob wire handler reaches by type assertion.
var _ driver.AzureBlobExtensions = (*Mock)(nil)

// StageBlock buffers an uncommitted block for a blob under blockID. All
// uncommitted blocks of a blob have an ID of the same length.
func (m *Mock) StageBlock(_ context.Context, container, blob, blockID string, data []byte) error {
	if blockID == "" {
		return cerrors.NewReason(cerrors.InvalidArgument, "InvalidQueryParameterValue", "missing blockid")
	}

	ctr, ok := m.containers.Get(container)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	dataCopy := make([]byte, len(data))
	copy(dataCopy, data)

	now := m.opts.Clock.Now()
	otherLength := false

	// The block goes in while Update holds the staging record. A commit that
	// deletes the record in between starts a new one, so no block is lost.
	for !ctr.staging.Update(blob, func(stg *blockStaging) *blockStaging {
		if stg.expired(now) {
			stg.blocks = memstore.New[[]byte]()
		}

		// The staged IDs all have one length, so the first one tells it.
		stg.blocks.Any(func(id string, _ []byte) bool {
			otherLength = len(id) != len(blockID)

			return true
		})

		if otherLength {
			return stg
		}

		stg.blocks.Set(blockID, dataCopy)
		stg.stagedAt = now

		return stg
	}) {
		ctr.staging.SetIfAbsent(blob, &blockStaging{blocks: memstore.New[[]byte](), stagedAt: now})
	}

	if otherLength {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.BlobReasonInvalidBlobOrBlock,
			"The specified blob or block content is invalid.")
	}

	return nil
}

// CommitBlockList assembles a block blob from the given block entries. Each
// entry is resolved against its source list (Committed/Uncommitted/Latest), so
// a commit can re-reference blocks already committed on the blob, the "append
// by re-committing existing blocks plus a new one" pattern.
func (m *Mock) CommitBlockList(
	ctx context.Context, container, blob string, blocks []driver.BlockListEntry,
	contentType string, props *driver.BlobProperties, metadata map[string]string,
) (*driver.ObjectInfo, error) {
	if len(blocks) == 0 {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, "InvalidBlockList", "InvalidArgument: block list is empty")
	}

	ctr, ok := m.containers.Get(container)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	// Immutable storage (WORM): overwriting a protected blob is blocked.
	if err := m.enforceImmutable(ctr, blob); err != nil {
		return nil, err
	}

	existing, _ := ctr.objects.Get(blob)

	data, blockInfos, committedData, err := assembleBlocks(stagedBlocks(ctr, blob, m.opts.Clock.Now()), blob, blocks, existing)
	if err != nil {
		return nil, err
	}

	if contentType == "" {
		contentType = octetStream
	}

	obj := &blobObject{
		Key: blob, Size: int64(len(data)), ContentType: contentType,
		LastModified: m.opts.Clock.Now().UTC().Format(blobTimeFormat),
		Metadata:     maps.Clone(metadata), BlobType: blobTypeBlock,
		CommittedBlocks: blockInfos, committedBlockData: committedData,
	}

	if props != nil {
		obj.ContentEncoding = props.ContentEncoding
		obj.ContentLanguage = props.ContentLanguage
		obj.ContentDisposition = props.ContentDisposition
		obj.CacheControl = props.CacheControl
	}

	obj.ETag = fmt.Sprintf("%x", sha256.Sum256(data))

	obj.Data, err = m.newBody(ctx, container, blob, data, contentType, obj.Metadata)
	if err != nil {
		return nil, err
	}

	m.storeBlob(ctx, ctr, obj)
	ctr.staging.Delete(blob)

	m.emitMetric(ctx, container, map[string]float64{metricTransactions: 1, metricIngress: float64(len(data))})
	m.emitBlobCreatedAPI(ctx, obj, container, blobEventAPIPutBlockList)
	m.dispatchFunctionTrigger(ctx, obj, container)

	info := objectInfo(obj)

	return &info, nil
}

// assembleBlocks concatenates the requested blocks in order, resolving each
// against its source list, and returns the assembled bytes, the per-block
// id/size list for Get Block List, and the retained per-block bytes so a later
// commit can re-reference these now-committed blocks.
func assembleBlocks(
	staged map[string][]byte, blob string, entries []driver.BlockListEntry, existing *blobObject,
) (data []byte, blocks []driver.BlockInfo, committedData map[string][]byte, err error) {
	var committed map[string][]byte
	if existing != nil {
		committed = existing.committedBlockData
	}

	committedData = make(map[string][]byte, len(entries))
	blocks = make([]driver.BlockInfo, 0, len(entries))

	for _, e := range entries {
		block, ok := resolveBlock(e, staged, committed)
		if !ok {
			return nil, nil, nil, cerrors.NewReasonf(cerrors.InvalidArgument, driver.BlobReasonInvalidBlockList,
				"The specified block list is invalid: block %q (%s) not found for blob %q.", e.ID, e.List, blob)
		}

		data = append(data, block...)
		blocks = append(blocks, driver.BlockInfo{Name: e.ID, Size: int64(len(block))})
		committedData[e.ID] = block
	}

	return data, blocks, committedData, nil
}

// resolveBlock returns a block's bytes from the source list named by the entry:
// Committed reads the blob's existing committed blocks, Uncommitted reads the
// freshly staged blocks, and Latest (the default) prefers a staged block, then
// falls back to a committed one.
func resolveBlock(e driver.BlockListEntry, staged, committed map[string][]byte) ([]byte, bool) {
	switch e.List {
	case driver.BlockListCommitted:
		block, ok := committed[e.ID]
		return block, ok
	case driver.BlockListUncommitted:
		block, ok := staged[e.ID]
		return block, ok
	default: // Latest: staged first, else committed.
		if block, ok := staged[e.ID]; ok {
			return block, true
		}

		block, ok := committed[e.ID]

		return block, ok
	}
}

// stagedBlocks returns a blob's staged blocks by id, nil when it has none or
// they expired. The bytes of a staged block never change, so block resolution
// reads them without a copy.
func stagedBlocks(ctr *containerMeta, blob string, now time.Time) map[string][]byte {
	stg, ok := ctr.staging.Get(blob)
	if !ok || stg.expired(now) {
		return nil
	}

	return stg.blocks.All()
}

// SetBlobMetadata replaces only a blob's metadata, preserving its content.
func (m *Mock) SetBlobMetadata(_ context.Context, container, blob string, metadata map[string]string) (*driver.ObjectInfo, error) {
	var info driver.ObjectInfo

	err := m.mutateBlob(container, blob, func(ctr *containerMeta, obj *blobObject) error {
		obj.Metadata = maps.Clone(metadata)
		obj.LastModified = m.opts.Clock.Now().UTC().Format(blobTimeFormat)
		obj.ETag = computeBlobETag(obj)

		m.recordVersion(ctr, obj)

		info = objectInfo(obj)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &info, nil
}

// SetBlobProperties replaces only a blob's system properties. Per Azure's
// "Versioning on write operations" list this is an in-place update that does
// NOT mint a new version (only Put Blob / Put Block List / Copy Blob / Set Blob
// Metadata do).
func (m *Mock) SetBlobProperties(_ context.Context, container, blob string, props *driver.BlobProperties) (*driver.ObjectInfo, error) {
	var info driver.ObjectInfo

	err := m.mutateBlob(container, blob, func(_ *containerMeta, obj *blobObject) error {
		obj.ContentType = props.ContentType
		obj.ContentEncoding = props.ContentEncoding
		obj.ContentLanguage = props.ContentLanguage
		obj.ContentDisposition = props.ContentDisposition
		obj.CacheControl = props.CacheControl
		obj.LastModified = m.opts.Clock.Now().UTC().Format(blobTimeFormat)
		obj.ETag = computeBlobETag(obj)

		info = objectInfo(obj)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &info, nil
}

// SetBlobTier sets a blob's access tier, preserving its content and ETag.
// Valid tiers for a block blob are Hot/Cool/Cold/Archive; anything else is
// rejected. Moving a blob out of Archive returns 202 (rehydration pending)
// rather than 200, matching real Azure's status-code table.
// https://learn.microsoft.com/en-us/rest/api/storageservices/set-blob-tier
func (m *Mock) SetBlobTier(_ context.Context, container, blob, tier string) (int, error) {
	if tier == "" {
		return 0, cerrors.NewReason(cerrors.InvalidArgument, "MissingRequiredHeader", "x-ms-access-tier is required")
	}

	if !validAccessTier(tier) {
		return 0, invalidTierError(tier)
	}

	status := driver.BlobTierChanged

	err := m.mutateBlob(container, blob, func(_ *containerMeta, obj *blobObject) error {
		if obj.AccessTier == accessTierArchive && tier != accessTierArchive {
			status = driver.BlobTierRehydrating
		}

		obj.AccessTier = tier

		return nil
	})
	if err != nil {
		return 0, err
	}

	return status, nil
}

// validAccessTier reports whether tier is one of the four block-blob access
// tiers cloudemu supports (Hot/Cool/Cold/Archive). Real Azure also accepts
// premium page-blob tiers (P4..P60) and the Smart preview tier; cloudemu's
// in-memory blobs are block blobs only, so those are rejected here.
func validAccessTier(tier string) bool {
	switch tier {
	case accessTierHot, accessTierCool, accessTierCold, accessTierArchive:
		return true
	default:
		return false
	}
}

// invalidTierError is the 400 InvalidHeaderValue real Azure returns for an
// x-ms-access-tier value it does not know.
func invalidTierError(tier string) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.BlobReasonInvalidHeaderValue,
		"invalid x-ms-access-tier %q: must be one of Hot, Cool, Cold, Archive", tier)
}

// CreateBlobSnapshot captures an immutable snapshot of a blob. Snapshots are
// stored on the container so they outlive a base-blob overwrite.
func (m *Mock) CreateBlobSnapshot(_ context.Context, container, blob string) (string, *driver.ObjectInfo, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return "", nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	now := m.opts.Clock.Now().UTC()

	// Under recordMu an overwrite cannot drop the bytes the snapshot is about to use.
	m.recordMu.Lock()
	defer m.recordMu.Unlock()

	obj, ok := ctr.objects.Get(blob)
	if !ok {
		return "", nil, cerrors.Newf(cerrors.NotFound, "blob %q not found in container %q", blob, container)
	}

	var seq int

	if err := m.mutateContainer(container, func(c *containerMeta) {
		c.snapshotSeq++
		seq = c.snapshotSeq
	}); err != nil {
		return "", nil, err
	}

	snapshotID := now.Format(snapshotFormat) + fmt.Sprintf("%07dZ", seq)

	snap := &blobObject{
		Key: obj.Key, Data: obj.Data, Size: obj.Size,
		ContentType: obj.ContentType, ETag: obj.ETag, LastModified: obj.LastModified,
		Metadata: maps.Clone(obj.Metadata), BlobType: blobTypeOf(obj), AccessTier: obj.AccessTier,
		ContentEncoding: obj.ContentEncoding, ContentLanguage: obj.ContentLanguage,
		ContentDisposition: obj.ContentDisposition, CacheControl: obj.CacheControl,
	}
	info := objectInfo(obj)

	ctr.snapshots.Set(snapshotKey(blob, snapshotID), snap)

	return snapshotID, &info, nil
}

// GetBlobSnapshot reads a previously captured snapshot.
func (m *Mock) GetBlobSnapshot(ctx context.Context, container, blob, snapshot string) (*driver.Object, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	snap, ok := ctr.snapshots.Get(snapshotKey(blob, snapshot))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "snapshot %q not found for blob %q", snapshot, blob)
	}

	data, err := storageengine.Load(ctx, m.opts.StorageEngine, snap.Data)
	if err != nil {
		return nil, err
	}

	return &driver.Object{Info: objectInfo(snap), Data: data}, nil
}

// snapshotKey namespaces a snapshot by its blob so distinct blobs don't collide.
func snapshotKey(blob, snapshot string) string {
	return blob + "\x00" + snapshot
}

// CreateAppendBlob creates an empty append blob.
func (m *Mock) CreateAppendBlob(
	ctx context.Context, container, blob, contentType string, metadata map[string]string,
) (*driver.ObjectInfo, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	// Immutable storage (WORM): re-creating an append blob over a protected key
	// would replace its content with empty: block it. A fresh key passes.
	if err := m.enforceImmutable(ctr, blob); err != nil {
		return nil, err
	}

	if contentType == "" {
		contentType = octetStream
	}

	obj := &blobObject{
		Key: blob, ContentType: contentType,
		LastModified: m.opts.Clock.Now().UTC().Format(blobTimeFormat),
		Metadata:     maps.Clone(metadata), BlobType: blobTypeAppend,
	}
	obj.ETag = computeBlobETag(obj)

	m.editBlob(ctx, ctr, blob, func() {
		ctr.staging.Delete(blob) // Put Blob drops the uncommitted blocks, see storePutBlob.
		m.recordVersion(ctr, obj)
		ctr.objects.Set(blob, obj)
	})

	info := objectInfo(obj)

	return &info, nil
}

// AppendBlock appends a block to the end of an append blob.
func (m *Mock) AppendBlock(
	ctx context.Context, container, blob string, data []byte,
) (offset int64, committedBlocks int, info *driver.ObjectInfo, err error) {
	return m.AppendBlockWithConditions(ctx, container, blob, data, driver.AppendBlockConditions{})
}

// AppendBlockWithConditions appends a block after checking the Append Block
// size and position preconditions in the same edit as the append. See
// https://learn.microsoft.com/en-us/rest/api/storageservices/append-block.
func (m *Mock) AppendBlockWithConditions(
	ctx context.Context, container, blob string, data []byte, cond driver.AppendBlockConditions,
) (offset int64, committedBlocks int, info *driver.ObjectInfo, err error) {
	var out driver.ObjectInfo

	err = m.mutateBlob(container, blob, func(ctr *containerMeta, obj *blobObject) error {
		if obj.BlobType != blobTypeAppend {
			return cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonInvalidBlobType, msgInvalidBlobType)
		}

		// Immutable storage (WORM): appending to a protected append blob is blocked.
		if berr := immutabilityBlock(obj, m.opts.Clock.Now().UTC()); berr != nil {
			return berr
		}

		if cerr := checkAppendConditions(obj.Size, int64(len(data)), cond); cerr != nil {
			return cerr
		}

		offset = obj.Size
		obj.Data = obj.Data.Append(data)
		obj.Size = obj.Data.Len()
		obj.appendBlocks++
		obj.LastModified = m.opts.Clock.Now().UTC().Format(blobTimeFormat)
		obj.ETag = computeBlobETag(obj)

		m.recordVersion(ctr, obj)

		committedBlocks, out = obj.appendBlocks, objectInfo(obj)

		return nil
	})
	if err != nil {
		return 0, 0, nil, err
	}

	m.emitMetric(ctx, container, map[string]float64{metricTransactions: 1, metricIngress: float64(len(data))})

	return offset, committedBlocks, &out, nil
}

// checkAppendConditions applies x-ms-blob-condition-maxsize and
// x-ms-blob-condition-appendpos to an append of n bytes onto a blob of size.
func checkAppendConditions(size, n int64, cond driver.AppendBlockConditions) error {
	if cond.MaxSize != nil && size+n > *cond.MaxSize {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonMaxBlobSizeConditionNotMet,
			"The max blob size condition specified was not met.")
	}

	if cond.AppendPosition != nil && size != *cond.AppendPosition {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonAppendPositionConditionNotMet,
			"The append position condition specified was not met.")
	}

	return nil
}

// SetContainerMetadata replaces a container's metadata.
func (m *Mock) SetContainerMetadata(_ context.Context, container string, metadata map[string]string) error {
	return m.mutateContainer(container, func(c *containerMeta) { c.metadata = maps.Clone(metadata) })
}

// ContainerMetadata returns a container's metadata.
func (m *Mock) ContainerMetadata(_ context.Context, container string) (map[string]string, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	return maps.Clone(ctr.metadata), nil
}

// getBlobObject fetches a blob's in-memory record, erroring if the container or
// blob is absent.
func (m *Mock) getBlobObject(container, blob string) (*blobObject, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	obj, ok := ctr.objects.Get(blob)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "blob %q not found in container %q", blob, container)
	}

	return obj, nil
}

// computeBlobETag derives an ETag from a blob's content and mutable system
// state, so a metadata/property/append update yields a changed ETag (as real
// Azure does). The content goes in as its chunk digests, which are kept, so a
// page write to a large blob hashes the pages' chunk and not the whole blob.
func computeBlobETag(obj *blobObject) string {
	h := sha256.New()

	if ref, ok := obj.Data.Stored(); ok {
		h.Write([]byte(ref.Version))
	}

	for _, c := range obj.Data.Chunks() {
		h.Write([]byte(c.Digest()))
	}

	fmt.Fprintf(h, "\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s",
		obj.BlobType, obj.ContentType, obj.ContentEncoding,
		obj.ContentLanguage, obj.ContentDisposition, obj.CacheControl)

	keys := make([]string, 0, len(obj.Metadata))
	for k := range obj.Metadata {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	for _, k := range keys {
		fmt.Fprintf(h, "\x00%s=%s", k, obj.Metadata[k])
	}

	return fmt.Sprintf("%x", h.Sum(nil))
}

// GetBlockList returns the blob's committed blocks (from the most recent Put
// Block List commit) and its currently staged, uncommitted blocks.
func (m *Mock) GetBlockList(_ context.Context, container, blob string) (committed, uncommitted []driver.BlockInfo, err error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return nil, nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	obj, objOk := ctr.objects.Get(blob)
	staged := stagedBlocks(ctr, blob, m.opts.Clock.Now())

	if !objOk && staged == nil {
		return nil, nil, cerrors.Newf(cerrors.NotFound, "blob %q not found in container %q", blob, container)
	}

	if objOk && obj.BlobType == blobTypeBlock {
		committed = append(committed, obj.CommittedBlocks...)
	}

	for id, data := range staged {
		uncommitted = append(uncommitted, driver.BlockInfo{Name: id, Size: int64(len(data))})
	}

	// Real Azure returns the uncommitted list in alphabetical order.
	sort.Slice(uncommitted, func(i, j int) bool { return uncommitted[i].Name < uncommitted[j].Name })

	return committed, uncommitted, nil
}

// DeleteBlobSnapshots applies the Azure delete-snapshots directive ahead of a
// Delete Blob. See
// https://learn.microsoft.com/en-us/rest/api/storageservices/delete-blob.
func (m *Mock) DeleteBlobSnapshots(ctx context.Context, container, blob, mode string) (bool, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return false, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	prefix := snapshotKey(blob, "")

	var snapKeys []string

	for _, k := range ctr.snapshots.Keys() {
		if strings.HasPrefix(k, prefix) {
			snapKeys = append(snapKeys, k)
		}
	}

	switch mode {
	case "":
		if len(snapKeys) > 0 {
			return false, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonSnapshotsPresent,
				"the specified blob has snapshots and no x-ms-delete-snapshots header was specified")
		}

		return true, nil
	case "only":
		m.dropSnapshots(ctx, ctr, blob, snapKeys)

		return false, nil
	case "include":
		m.dropSnapshots(ctx, ctr, blob, snapKeys)

		return true, nil
	default:
		return false, cerrors.Newf(cerrors.InvalidArgument, "invalid x-ms-delete-snapshots value %q", mode)
	}
}

// DeleteBlobSnapshot removes one snapshot of a blob.
func (m *Mock) DeleteBlobSnapshot(ctx context.Context, container, blob, snapshot, mode string) error {
	if mode != "" {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.BlobReasonInvalidOperation,
			"x-ms-delete-snapshots is not allowed on a request for a blob snapshot")
	}

	ctr, ok := m.containers.Get(container)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	key := snapshotKey(blob, snapshot)
	found := false

	m.editBlob(ctx, ctr, blob, func() {
		if found = ctr.snapshots.Has(key); found {
			ctr.snapshots.Delete(key)
		}
	})

	if !found {
		return cerrors.Newf(cerrors.NotFound, "snapshot %q not found for blob %q", snapshot, blob)
	}

	return nil
}

func (m *Mock) dropSnapshots(ctx context.Context, ctr *containerMeta, blob string, keys []string) {
	m.editBlob(ctx, ctr, blob, func() {
		for _, k := range keys {
			ctr.snapshots.Delete(k)
		}
	})
}

// maxAccessPolicies is Azure's limit on the stored access policies of a container.
const maxAccessPolicies = 5

// SetContainerAccessPolicy sets a container's public access level and stored
// access policies.
func (m *Mock) SetContainerAccessPolicy(
	_ context.Context, container, publicAccess string, policies []driver.SignedIdentifier,
) error {
	if len(policies) > maxAccessPolicies {
		return cerrors.New(cerrors.InvalidArgument, "a container has at most five stored access policies")
	}

	return m.mutateContainer(container, func(c *containerMeta) {
		c.publicAccess, c.accessPolicies = publicAccess, append([]driver.SignedIdentifier(nil), policies...)
	})
}

// ContainerAccessPolicy returns a container's public access level and stored
// access policies.
func (m *Mock) ContainerAccessPolicy(_ context.Context, container string) (string, []driver.SignedIdentifier, error) {
	ctr, ok := m.containers.Get(container)
	if !ok {
		return "", nil, cerrors.Newf(cerrors.NotFound, "container %q not found", container)
	}

	return ctr.publicAccess, append([]driver.SignedIdentifier(nil), ctr.accessPolicies...), nil
}

// CheckWriteConditions judges the conditional headers of a write. The ETag
// conditions come before those on time.
//
//cloudemu:nointercept a check before every conditional write; no Azure operation
func (*Mock) CheckWriteConditions(cond *driver.AzureBlobConditions, blob *driver.ObjectInfo, isCreate bool) error {
	if blob == nil {
		if cond.IfMatch != "" {
			return errConditionNotMet()
		}

		return nil
	}

	switch {
	case cond.IfNoneMatch == "*" && isCreate:
		return cerrors.NewReason(cerrors.AlreadyExists, "BlobAlreadyExists", "the specified blob already exists")
	case cond.IfNoneMatch == "*",
		cond.IfMatch != "" && !sameETag(cond.IfMatch, blob.ETag),
		cond.IfNoneMatch != "" && sameETag(cond.IfNoneMatch, blob.ETag),
		cond.IfUnmodifiedSince != nil && modifiedSince(blob, cond.IfUnmodifiedSince),
		cond.IfModifiedSince != nil && !modifiedSince(blob, cond.IfModifiedSince):
		return errConditionNotMet()
	}

	return nil
}

// CheckReadConditions judges the conditional headers of a read. If-Match comes
// before If-Unmodified-Since, and If-None-Match before If-Modified-Since.
//
//cloudemu:nointercept a check before every conditional read; no Azure operation
func (*Mock) CheckReadConditions(cond *driver.AzureBlobConditions, blob *driver.ObjectInfo) (notModified bool, err error) {
	matches := func(header string) bool { return strings.TrimSpace(header) == "*" || sameETag(header, blob.ETag) }

	switch {
	case cond.IfMatch != "" && !matches(cond.IfMatch),
		cond.IfMatch == "" && cond.IfUnmodifiedSince != nil && modifiedSince(blob, cond.IfUnmodifiedSince):
		return false, errConditionNotMet()
	case cond.IfNoneMatch != "":
		return matches(cond.IfNoneMatch), nil
	default:
		return cond.IfModifiedSince != nil && !modifiedSince(blob, cond.IfModifiedSince), nil
	}
}

// errConditionNotMet is a request whose condition the blob does not meet.
func errConditionNotMet() error {
	return cerrors.New(cerrors.Aborted, "the condition specified using HTTP conditional header(s) is not met")
}

// sameETag compares the ETag of a header, which may be quoted, with a stored one.
func sameETag(header, stored string) bool {
	return strings.Trim(header, `"`) == strings.Trim(stored, `"`)
}

// modifiedSince reports whether the blob changed after since. It is false when
// either time is unknown.
func modifiedSince(blob *driver.ObjectInfo, since *time.Time) bool {
	modified, err := time.Parse(time.RFC3339, blob.LastModified)

	return err == nil && !since.IsZero() && modified.After(*since)
}
