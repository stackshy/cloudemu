package blobstorage

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// blobSnapshot is the full serialized state of the Azure Blob Storage mock:
// every container keyed by name, plus the account-level sub-resource stores.
type blobSnapshot struct {
	Containers        map[string]*containerSnapshot `json:"containers,omitempty"`
	BucketAttrs       json.RawMessage               `json:"bucketAttrs,omitempty"`
	AccountKeys       json.RawMessage               `json:"accountKeys,omitempty"`
	BlobServiceProps  json.RawMessage               `json:"blobServiceProps,omitempty"`
	AccountEncryption json.RawMessage               `json:"accountEncryption,omitempty"`
	AccountSettings   json.RawMessage               `json:"accountSettings,omitempty"`
	EncryptionScopes  json.RawMessage               `json:"encryptionScopes,omitempty"`
	// Accounts is the storage-account store.
	Accounts json.RawMessage `json:"accounts,omitempty"`
	// EventSeq is the last sequencer given to a blob event.
	EventSeq uint64 `json:"eventSeq,omitempty"`
}

type containerSnapshot struct {
	Name           string                    `json:"name"`
	Region         string                    `json:"region,omitempty"`
	CreatedAt      string                    `json:"createdAt,omitempty"`
	Versioning     bool                      `json:"versioning,omitempty"`
	Lifecycle      *driver.LifecycleConfig   `json:"lifecycle,omitempty"`
	Policy         *driver.BucketPolicy      `json:"policy,omitempty"`
	CORS           *driver.CORSConfig        `json:"cors,omitempty"`
	Encryption     *driver.EncryptionConfig  `json:"encryption,omitempty"`
	Tags           map[string]string         `json:"tags,omitempty"`
	Metadata       map[string]string         `json:"metadata,omitempty"`
	PublicAccess   string                    `json:"publicAccess,omitempty"`
	AccessPolicies []driver.SignedIdentifier `json:"accessPolicies,omitempty"`
	// EncryptionScope is the ARM container encryption scope setting, nil when
	// unset.
	EncryptionScope *driver.ContainerEncryptionScope `json:"encryptionScope,omitempty"`
	SnapshotSeq     int                              `json:"snapshotSeq,omitempty"`
	VersionSeq      int                              `json:"versionSeq,omitempty"`
	Objects         map[string]*blobObjectSnapshot   `json:"objects,omitempty"`
	Snapshots       map[string]*blobObjectSnapshot   `json:"snapshots,omitempty"`
	Versions        map[string]*blobObjectSnapshot   `json:"versions,omitempty"`
	SoftDeleted     map[string]*blobObjectSnapshot   `json:"softDeleted,omitempty"`
	// Lease is the Lease Container state, nil when the container has none.
	Lease *leaseSnapshot `json:"lease,omitempty"`
	// Multiparts are the uploads in progress, by upload id.
	Multiparts map[string]*multipartSnapshot `json:"multiparts,omitempty"`
	// Staged are the uncommitted blocks, by blob name.
	Staged map[string]*stagedSnapshot `json:"staged,omitempty"`
}

// multipartSnapshot is an upload in progress. Parts holds the bytes by part
// number, only when the snapshot includes bodies.
type multipartSnapshot struct {
	Key         string                       `json:"key"`
	ContentType string                       `json:"contentType,omitempty"`
	Parts       map[string]*snapshot.BodyRef `json:"parts,omitempty"`
	CreatedAt   string                       `json:"createdAt,omitempty"`
}

// stagedSnapshot is the uncommitted block list of one blob, by block id.
type stagedSnapshot struct {
	Blocks   map[string]*snapshot.BodyRef `json:"blocks"`
	StagedAt time.Time                    `json:"stagedAt"`
}

// blobObjectSnapshot mirrors blobObject, promoting its meaningful unexported
// fields (append count and the full Lease Blob state) to exported ones so they
// survive JSON. Body is nil when the
// StorageEngine holds the bytes; Size is then the size of the blob.
type blobObjectSnapshot struct {
	Key                   string             `json:"key"`
	Body                  *snapshot.BodyRef  `json:"body,omitempty"`
	Size                  int64              `json:"size"`
	ContentType           string             `json:"contentType,omitempty"`
	ETag                  string             `json:"etag,omitempty"`
	LastModified          string             `json:"lastModified,omitempty"`
	Metadata              map[string]string  `json:"metadata,omitempty"`
	Tags                  map[string]string  `json:"tags,omitempty"`
	BlobType              string             `json:"blobType,omitempty"`
	VersionID             string             `json:"versionId,omitempty"`
	AccessTier            string             `json:"accessTier,omitempty"`
	DeletedTime           string             `json:"deletedTime,omitempty"`
	DeletedRetentionDays  int                `json:"deletedRetentionDays,omitempty"`
	ContentEncoding       string             `json:"contentEncoding,omitempty"`
	ContentLanguage       string             `json:"contentLanguage,omitempty"`
	ContentDisposition    string             `json:"contentDisposition,omitempty"`
	CacheControl          string             `json:"cacheControl,omitempty"`
	CommittedBlocks       []driver.BlockInfo `json:"committedBlocks,omitempty"`
	AppendBlocks          int                `json:"appendBlocks,omitempty"`
	Pages                 map[int64]bool     `json:"pages,omitempty"`
	LeaseState            string             `json:"leaseState,omitempty"`
	LeaseID               string             `json:"leaseId,omitempty"`
	LeaseDurationSec      int32              `json:"leaseDurationSec,omitempty"`
	LeaseExpiresAt        time.Time          `json:"leaseExpiresAt,omitempty"`
	LeaseBreakAt          time.Time          `json:"leaseBreakAt,omitempty"`
	LeaseModTimeAtAcquire string             `json:"leaseModTimeAtAcquire,omitempty"`
	ImmutabilityMode      string             `json:"immutabilityMode,omitempty"`
	ImmutabilityExpiry    time.Time          `json:"immutabilityExpiry,omitempty"`
	LegalHold             bool               `json:"legalHold,omitempty"`

	// CommittedBlockData is the bytes of each committed block by id, which a
	// later Put Block List may name again.
	CommittedBlockData map[string]*snapshot.BodyRef `json:"committedBlockData,omitempty"`
}

// Snapshot captures every container's state. When IncludeBodies is false the
// blob bytes are left out (metadata-only).
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	snap := blobSnapshot{Containers: make(map[string]*containerSnapshot, m.containers.Len())}

	snap.EventSeq = m.blobEventSeq.Load()

	bodies := &snapshot.Bodies{Options: o}

	for name, c := range m.containers.All() {
		snap.Containers[name] = snapshotContainer(c, bodies, m.opts.Clock.Now())
	}

	if err := m.snapshotAccountStores(&snap); err != nil {
		return nil, err
	}

	return bodies.Frozen(snap), nil
}

func (m *Mock) snapshotAccountStores(snap *blobSnapshot) error {
	dumps := []struct {
		dst *json.RawMessage
		fn  func() ([]byte, error)
	}{
		{&snap.BucketAttrs, m.bucketAttrs.Snapshot},
		{&snap.AccountKeys, m.accountKeys.Snapshot},
		{&snap.BlobServiceProps, m.blobServiceProps.Snapshot},
		{&snap.AccountEncryption, m.accountEncryption.Snapshot},
		{&snap.AccountSettings, m.acctSettings.Snapshot},
		{&snap.EncryptionScopes, m.encryptionScopes.Snapshot},
		{&snap.Accounts, m.accounts.Snapshot},
	}

	for _, d := range dumps {
		b, err := d.fn()
		if err != nil {
			return fmt.Errorf("blobstorage: snapshot account store: %w", err)
		}

		*d.dst = b
	}

	return nil
}

func snapshotContainer(c *containerMeta, bodies *snapshot.Bodies, now time.Time) *containerSnapshot {
	cs := &containerSnapshot{
		Name: c.Name, Region: c.Region, CreatedAt: c.CreatedAt,
		Versioning: c.versioning, Lifecycle: c.lifecycle, Policy: c.policy,
		CORS: c.corsConfig, Encryption: c.encryption, Tags: c.tags,
		Metadata: c.metadata, PublicAccess: c.publicAccess, AccessPolicies: c.accessPolicies,
		Objects:     make(map[string]*blobObjectSnapshot, c.objects.Len()),
		Snapshots:   make(map[string]*blobObjectSnapshot, c.snapshots.Len()),
		Versions:    make(map[string]*blobObjectSnapshot, c.versions.Len()),
		SoftDeleted: make(map[string]*blobObjectSnapshot, c.softDeleted.Len()),
	}

	cs.SnapshotSeq = c.snapshotSeq
	cs.VersionSeq = c.versionSeq
	cs.Lease = c.lease.snapshot()

	if c.encryptionScope != (driver.ContainerEncryptionScope{}) {
		scope := c.encryptionScope
		cs.EncryptionScope = &scope
	}

	for key, obj := range c.objects.All() {
		cs.Objects[key] = snapshotBlob(obj, bodies)
	}

	for key, obj := range c.snapshots.All() {
		cs.Snapshots[key] = snapshotBlob(obj, bodies)
	}

	for key, obj := range c.versions.All() {
		cs.Versions[key] = snapshotBlob(obj, bodies)
	}

	for key, obj := range c.softDeleted.All() {
		cs.SoftDeleted[key] = snapshotBlob(obj, bodies)
	}

	snapshotUploads(c, cs, bodies, now)

	return cs
}

// snapshotUploads captures the uploads in progress and the uncommitted blocks
// that have not expired. Blocks without their bytes are left out.
func snapshotUploads(c *containerMeta, cs *containerSnapshot, bodies *snapshot.Bodies, now time.Time) {
	for _, mp := range c.multiparts.All() {
		if cs.Multiparts == nil {
			cs.Multiparts = make(map[string]*multipartSnapshot)
		}

		cs.Multiparts[mp.id] = &multipartSnapshot{
			Key: mp.key, ContentType: mp.contentType, Parts: bodies.Pieces(mp.parts), CreatedAt: mp.createdAt,
		}
	}

	for blob, stg := range c.staging.All() {
		blocks := bodies.Pieces(stg.blocks)
		if blocks == nil || stg.expired(now) {
			continue
		}

		if cs.Staged == nil {
			cs.Staged = make(map[string]*stagedSnapshot)
		}

		cs.Staged[blob] = &stagedSnapshot{Blocks: blocks, StagedAt: stg.stagedAt}
	}
}

// restoreUploads is the inverse of snapshotUploads.
func restoreUploads(seg snapshot.Segment, c *containerMeta, cs *containerSnapshot) error {
	for id, mp := range cs.Multiparts {
		parts, err := seg.Pieces(mp.Parts)
		if err != nil {
			return fmt.Errorf("upload %s: %w", id, err)
		}

		c.multiparts.Set(id, &blobMultipartUpload{
			id: id, key: mp.Key, contentType: mp.ContentType, parts: parts, createdAt: mp.CreatedAt,
		})
	}

	for blob, stg := range cs.Staged {
		blocks, err := seg.Pieces(stg.Blocks)
		if err != nil {
			return fmt.Errorf("uncommitted blocks of %s: %w", blob, err)
		}

		c.staging.Set(blob, &blockStaging{blocks: blocks, stagedAt: stg.StagedAt})
	}

	return nil
}

// snapshotBlocks returns a ref per committed block, nil without bodies.
func snapshotBlocks(blocks map[string][]byte, bodies *snapshot.Bodies) map[string]*snapshot.BodyRef {
	if !bodies.IncludeBodies || len(blocks) == 0 {
		return nil
	}

	out := make(map[string]*snapshot.BodyRef, len(blocks))
	for id, b := range blocks {
		out[id] = bodies.Ref(memstore.NewBody(b))
	}

	return out
}

// restoreBlocks is the inverse of snapshotBlocks.
func restoreBlocks(seg snapshot.Segment, refs map[string]*snapshot.BodyRef) (map[string][]byte, error) {
	if len(refs) == 0 {
		return nil, nil
	}

	blocks, err := seg.Pieces(refs)
	if err != nil {
		return nil, err
	}

	return blocks.All(), nil
}

func snapshotBlob(obj *blobObject, bodies *snapshot.Bodies) *blobObjectSnapshot {
	var body *snapshot.BodyRef
	if obj.Data.Len() == obj.Size {
		body = bodies.Ref(obj.Data)
	}

	return &blobObjectSnapshot{
		Key: obj.Key, Body: body, Size: obj.Size, ContentType: obj.ContentType,
		ETag: obj.ETag, LastModified: obj.LastModified, Metadata: obj.Metadata, Tags: obj.Tags,
		BlobType: obj.BlobType, VersionID: obj.VersionID, AccessTier: obj.AccessTier, ContentEncoding: obj.ContentEncoding,
		DeletedTime: obj.DeletedTime, DeletedRetentionDays: obj.deletedRetentionDays,
		ContentLanguage: obj.ContentLanguage, ContentDisposition: obj.ContentDisposition,
		CacheControl: obj.CacheControl, CommittedBlocks: obj.CommittedBlocks, AppendBlocks: obj.appendBlocks,
		CommittedBlockData: snapshotBlocks(obj.committedBlockData, bodies),
		Pages:              maps.Clone(obj.pages),
		LeaseState:         obj.leaseState, LeaseID: obj.leaseID, LeaseDurationSec: obj.leaseDurationSec,
		LeaseExpiresAt: obj.leaseExpiresAt, LeaseBreakAt: obj.leaseBreakAt,
		LeaseModTimeAtAcquire: obj.leaseModTimeAtAcquire,
		ImmutabilityMode:      obj.immutabilityMode,
		ImmutabilityExpiry:    obj.immutabilityExpiry,
		LegalHold:             obj.legalHold,
	}
}

// Restore rebuilds every container under its original name with its blobs,
// snapshots, configuration, open uploads and uncommitted blocks intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap blobSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("blobstorage: parse snapshot: %w", err)
	}

	for name, cs := range snap.Containers {
		c, err := restoreContainer(seg, cs)
		if err != nil {
			return fmt.Errorf("blobstorage: container %s: %w", name, err)
		}

		m.containers.Set(name, c)
	}

	// The sequence only moves forward, so a restore never repeats a sequencer.
	if snap.EventSeq > m.blobEventSeq.Load() {
		m.blobEventSeq.Store(snap.EventSeq)
	}

	return m.restoreAccountStores(&snap)
}

func (m *Mock) restoreAccountStores(snap *blobSnapshot) error {
	loads := []struct {
		src json.RawMessage
		fn  func([]byte) error
	}{
		{snap.BucketAttrs, m.bucketAttrs.LoadSnapshot},
		{snap.AccountKeys, m.accountKeys.LoadSnapshot},
		{snap.BlobServiceProps, m.blobServiceProps.LoadSnapshot},
		{snap.AccountEncryption, m.accountEncryption.LoadSnapshot},
		{snap.AccountSettings, m.acctSettings.LoadSnapshot},
		{snap.EncryptionScopes, m.encryptionScopes.LoadSnapshot},
		{snap.Accounts, m.accounts.LoadSnapshot},
	}

	for _, l := range loads {
		if len(l.src) == 0 {
			continue
		}

		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("blobstorage: restore account store: %w", err)
		}
	}

	return nil
}

func restoreContainer(seg snapshot.Segment, cs *containerSnapshot) (*containerMeta, error) {
	c := &containerMeta{
		Name: cs.Name, Region: cs.Region, CreatedAt: cs.CreatedAt,
		objects:    memstore.New[*blobObject](),
		multiparts: memstore.New[*blobMultipartUpload](),
		versioning: cs.Versioning,
		lifecycle:  cs.Lifecycle, policy: cs.Policy, corsConfig: cs.CORS,
		encryption: cs.Encryption, tags: cs.Tags, metadata: cs.Metadata,
		publicAccess: cs.PublicAccess, accessPolicies: cs.AccessPolicies,
		staging:     memstore.New[*blockStaging](),
		snapshots:   memstore.New[*blobObject](),
		versions:    memstore.New[*blobObject](),
		softDeleted: memstore.New[*blobObject](),
		snapshotSeq: cs.SnapshotSeq,
		versionSeq:  cs.VersionSeq,
		lease:       restoreLease(cs.Lease),
	}

	if cs.EncryptionScope != nil {
		c.encryptionScope = *cs.EncryptionScope
	}

	for _, l := range []struct {
		src map[string]*blobObjectSnapshot
		dst *memstore.Store[*blobObject]
	}{
		{cs.Objects, c.objects}, {cs.Snapshots, c.snapshots}, {cs.Versions, c.versions}, {cs.SoftDeleted, c.softDeleted},
	} {
		for key, os := range l.src {
			obj, err := restoreBlob(seg, os)
			if err != nil {
				return nil, err
			}

			l.dst.Set(key, obj)
		}
	}

	return c, restoreUploads(seg, c, cs)
}

// restoreBlob rebuilds one blob. A blob whose bytes were left out of the
// snapshot comes back empty: no pages, no blocks, and the ETag of no content.
func restoreBlob(seg snapshot.Segment, os *blobObjectSnapshot) (*blobObject, error) {
	obj := &blobObject{
		Key: os.Key, Size: os.Size, ContentType: os.ContentType,
		ETag: os.ETag, LastModified: os.LastModified, Metadata: os.Metadata, Tags: os.Tags,
		BlobType: os.BlobType, VersionID: os.VersionID, AccessTier: os.AccessTier, ContentEncoding: os.ContentEncoding,
		DeletedTime: os.DeletedTime, deletedRetentionDays: os.DeletedRetentionDays,
		ContentLanguage: os.ContentLanguage, ContentDisposition: os.ContentDisposition,
		CacheControl: os.CacheControl, CommittedBlocks: os.CommittedBlocks, appendBlocks: os.AppendBlocks,
		pages: maps.Clone(os.Pages),
		leaseRecord: leaseRecord{
			leaseState: os.LeaseState, leaseID: os.LeaseID, leaseDurationSec: os.LeaseDurationSec,
			leaseExpiresAt: os.LeaseExpiresAt, leaseBreakAt: os.LeaseBreakAt,
			leaseModTimeAtAcquire: os.LeaseModTimeAtAcquire,
		},
		immutabilityMode:   os.ImmutabilityMode,
		immutabilityExpiry: os.ImmutabilityExpiry,
		legalHold:          os.LegalHold,
	}

	blocks, err := restoreBlocks(seg, os.CommittedBlockData)
	if err != nil {
		return nil, fmt.Errorf("blob %s: %w", os.Key, err)
	}

	obj.committedBlockData = blocks

	if os.Body == nil {
		return obj, nil
	}

	body, omitted, err := seg.Body(*os.Body)
	if err != nil {
		return nil, fmt.Errorf("blob %s: %w", os.Key, err)
	}

	obj.Data, obj.Size = body, body.Len()

	if omitted {
		obj.CommittedBlocks, obj.appendBlocks, obj.pages = nil, 0, nil
		obj.ETag = computeBlobETag(obj)
	}

	return obj, nil
}
