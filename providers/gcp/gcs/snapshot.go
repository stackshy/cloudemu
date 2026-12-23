package gcs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// gcsSnapshot is the full serialized state of the GCS mock: every bucket keyed
// by name with its metadata, configuration sub-resources, and current objects,
// plus the mock-level object-generation and notification-id counters so a
// restore keeps minting past the restored maxima. In-progress multipart uploads
// are transient and intentionally not captured.
type gcsSnapshot struct {
	Buckets  map[string]*bucketSnapshot `json:"buckets,omitempty"`
	Gen      int64                      `json:"gen,omitempty"`
	NotifGen int64                      `json:"notifGen,omitempty"`
	HMACKeys map[string]*hmacKeyRecord  `json:"hmacKeys,omitempty"`
}

type bucketSnapshot struct {
	Name                   string                                  `json:"name"`
	Region                 string                                  `json:"region,omitempty"`
	Project                string                                  `json:"project,omitempty"`
	CreatedAt              string                                  `json:"createdAt,omitempty"`
	Versioning             bool                                    `json:"versioning,omitempty"`
	VersioningSet          bool                                    `json:"versioningSet,omitempty"`
	Lifecycle              *driver.LifecycleConfig                 `json:"lifecycle,omitempty"`
	LifecycleRaw           []byte                                  `json:"lifecycleRaw,omitempty"`
	Policy                 *driver.BucketPolicy                    `json:"policy,omitempty"`
	CORS                   *driver.CORSConfig                      `json:"cors,omitempty"`
	Encryption             *driver.EncryptionConfig                `json:"encryption,omitempty"`
	Tags                   map[string]string                       `json:"tags,omitempty"`
	Location               string                                  `json:"location,omitempty"`
	StorageClass           string                                  `json:"storageClass,omitempty"`
	Metageneration         int64                                   `json:"metageneration,omitempty"`
	Updated                string                                  `json:"updated,omitempty"`
	IAMPolicy              []byte                                  `json:"iamPolicy,omitempty"`
	UBLAEnabled            bool                                    `json:"ublaEnabled,omitempty"`
	UBLALockedTime         string                                  `json:"ublaLockedTime,omitempty"`
	PublicAccessPrevention string                                  `json:"publicAccessPrevention,omitempty"`
	RetentionPeriod        int64                                   `json:"retentionPeriod,omitempty"`
	RetentionEffectiveTime string                                  `json:"retentionEffectiveTime,omitempty"`
	RetentionLocked        bool                                    `json:"retentionLocked,omitempty"`
	Objects                map[string]*objectSnapshot              `json:"objects,omitempty"`
	Versions               map[string][]*objectSnapshot            `json:"versions,omitempty"`
	Notifications          map[string]driver.GCSNotificationConfig `json:"notifications,omitempty"`
	ACL                    []aclEntry                              `json:"acl"`
	DefaultObjectACL       []aclEntry                              `json:"defaultObjectAcl"`
	SoftDeleteSeconds      int64                                   `json:"softDeleteSeconds,omitempty"`
	SoftDeleteEffective    string                                  `json:"softDeleteEffective,omitempty"`
	SoftDeleted            map[string][]*objectSnapshot            `json:"softDeleted,omitempty"`
	ObjectRetention        bool                                    `json:"objectRetention,omitempty"`
	DefaultEventBasedHold  bool                                    `json:"defaultEventBasedHold,omitempty"`
	Extras                 map[string]json.RawMessage              `json:"extras,omitempty"`
}

// objectSnapshot mirrors gcsObject (all exported already), but Data is dropped
// in a metadata-only (includeAssets=false) snapshot while Size is kept so the
// metadata stays correct.
type objectSnapshot struct {
	Key                string            `json:"key"`
	Data               []byte            `json:"data,omitempty"`
	Size               int64             `json:"size"`
	ContentType        string            `json:"contentType,omitempty"`
	LastModified       string            `json:"lastModified,omitempty"`
	Created            string            `json:"created,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
	Tags               map[string]string `json:"tags,omitempty"`
	Generation         int64             `json:"generation,omitempty"`
	Metageneration     int64             `json:"metageneration,omitempty"`
	MD5                string            `json:"md5,omitempty"`
	CRC32C             string            `json:"crc32c,omitempty"`
	CacheControl       string            `json:"cacheControl,omitempty"`
	ContentEncoding    string            `json:"contentEncoding,omitempty"`
	ContentDisposition string            `json:"contentDisposition,omitempty"`
	ContentLanguage    string            `json:"contentLanguage,omitempty"`
	StorageClass       string            `json:"storageClass,omitempty"`
	TemporaryHold      bool              `json:"temporaryHold,omitempty"`
	EventBasedHold     bool              `json:"eventBasedHold,omitempty"`
	RetentionRef       string            `json:"retentionRef,omitempty"`
	ACL                []aclEntry        `json:"acl,omitempty"`
	ComponentCount     int               `json:"componentCount,omitempty"`
	CustomerKeySHA256  string            `json:"customerKeySha256,omitempty"`
	RetentionMode      string            `json:"retentionMode,omitempty"`
	RetainUntil        string            `json:"retainUntil,omitempty"`
	SoftDeleteTime     string            `json:"softDeleteTime,omitempty"`
	HardDeleteTime     string            `json:"hardDeleteTime,omitempty"`
}

// Snapshot captures every bucket's state as JSON. When includeAssets is false
// the object bytes are omitted (metadata-only).
func (m *Mock) Snapshot(_ context.Context, includeAssets bool) (json.RawMessage, error) {
	snap := gcsSnapshot{
		Buckets:  make(map[string]*bucketSnapshot, m.buckets.Len()),
		Gen:      m.gen.Load(),
		NotifGen: m.notifGen.Load(),
	}

	for name, bkt := range m.buckets.All() {
		snap.Buckets[name] = snapshotBucket(bkt, includeAssets)
	}

	if keys := m.hmacKeys.All(); len(keys) > 0 {
		snap.HMACKeys = make(map[string]*hmacKeyRecord, len(keys))

		for id, rec := range keys {
			cp := *rec
			snap.HMACKeys[id] = &cp
		}
	}

	return json.Marshal(snap)
}

func snapshotBucket(bkt *bucketMeta, includeAssets bool) *bucketSnapshot {
	bs := &bucketSnapshot{
		Name: bkt.Name, Region: bkt.Region, Project: bkt.Project, CreatedAt: bkt.CreatedAt,
		Versioning: bkt.versioning, VersioningSet: bkt.versioningSet,
		Lifecycle: bkt.lifecycle, LifecycleRaw: bkt.gcsLifecycleRaw, Policy: bkt.policy,
		CORS: bkt.corsConfig, Encryption: bkt.encryption, Tags: bkt.tags,
		Location: bkt.location, StorageClass: bkt.storageClass,
		Metageneration: bkt.metageneration, Updated: bkt.updated, IAMPolicy: bkt.iamPolicy,
		UBLAEnabled: bkt.ublaEnabled, UBLALockedTime: bkt.ublaLockedTime,
		PublicAccessPrevention: bkt.publicAccessPrevention,
		RetentionPeriod:        bkt.retentionPeriod,
		RetentionEffectiveTime: bkt.retentionEffectiveTime,
		RetentionLocked:        bkt.retentionLocked,
		Objects:                make(map[string]*objectSnapshot, bkt.objects.Len()),
	}

	for key, obj := range bkt.objects.All() {
		bs.Objects[key] = objectToSnapshot(obj, includeAssets)
	}

	snapshotBucketVersionsAndNotifications(bkt, bs, includeAssets)

	return bs
}

// snapshotBucketVersionsAndNotifications captures the archived (noncurrent)
// object generations and the bucket's Pub/Sub notification configs, both guarded
// by bkt.mu.
func snapshotBucketVersionsAndNotifications(bkt *bucketMeta, bs *bucketSnapshot, includeAssets bool) {
	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	bs.Versions = snapshotChains(bkt.versions, includeAssets)
	bs.SoftDeleted = snapshotChains(bkt.softDeleted, includeAssets)
	bs.SoftDeleteSeconds, bs.SoftDeleteEffective = bkt.softDeleteSeconds, bkt.softDeleteEffective
	bs.ObjectRetention, bs.DefaultEventBasedHold = bkt.objectRetention, bkt.defaultEventBasedHold
	bs.Extras = bkt.extras

	bs.ACL = bkt.acl
	bs.DefaultObjectACL = bkt.defaultObjectACL

	if len(bkt.notifications) > 0 {
		bs.Notifications = make(map[string]driver.GCSNotificationConfig, len(bkt.notifications))
		for id, cfg := range bkt.notifications {
			bs.Notifications[id] = cfg
		}
	}
}

// snapshotChains serializes per-key generation chains, nil when there are none.
func snapshotChains(chains map[string][]*gcsObject, includeAssets bool) map[string][]*objectSnapshot {
	if len(chains) == 0 {
		return nil
	}

	out := make(map[string][]*objectSnapshot, len(chains))

	for key, chain := range chains {
		list := make([]*objectSnapshot, 0, len(chain))
		for _, v := range chain {
			list = append(list, objectToSnapshot(v, includeAssets))
		}

		out[key] = list
	}

	return out
}

// objectToSnapshot projects a stored gcsObject into its serializable form,
// dropping the bytes for a metadata-only snapshot. Shared by the current-object
// and archived-version paths so both carry identical fields.
func objectToSnapshot(obj *gcsObject, includeAssets bool) *objectSnapshot {
	return &objectSnapshot{
		Key: obj.Key, Data: assetBytes(obj.Data, includeAssets), Size: obj.Size,
		ContentType: obj.ContentType, LastModified: obj.LastModified,
		Created: obj.Created, Metadata: obj.Metadata, Tags: obj.Tags,
		Generation: obj.Generation, Metageneration: obj.Metageneration,
		MD5: obj.MD5, CRC32C: obj.CRC32C, CacheControl: obj.CacheControl,
		ContentEncoding: obj.ContentEncoding, ContentDisposition: obj.ContentDisposition,
		ContentLanguage: obj.ContentLanguage, StorageClass: obj.StorageClass,
		TemporaryHold: obj.TemporaryHold, EventBasedHold: obj.EventBasedHold,
		RetentionRef: obj.RetentionRef, ACL: obj.ACL,
		ComponentCount: obj.ComponentCount, CustomerKeySHA256: obj.CustomerKeySHA256,
		RetentionMode: obj.RetentionMode, RetainUntil: obj.RetainUntil,
		SoftDeleteTime: obj.SoftDeleteTime, HardDeleteTime: obj.HardDeleteTime,
	}
}

// assetBytes returns data only when assets are included, so metadata-only
// snapshots omit object bodies.
func assetBytes(data []byte, includeAssets bool) []byte {
	if !includeAssets {
		return nil
	}

	return data
}

// Restore rebuilds every bucket under its original name with its objects and
// configuration intact. A bucket from a snapshot taken before project scoping
// has no owner and is adopted into the default project.
func (m *Mock) Restore(_ context.Context, data json.RawMessage) error {
	var snap gcsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("gcs: parse snapshot: %w", err)
	}

	m.gen.Store(snap.Gen)
	m.notifGen.Store(snap.NotifGen)

	adopted := 0

	for name, bs := range snap.Buckets {
		bkt := restoreBucket(bs)
		if bkt.Project == "" {
			bkt.Project = m.opts.ProjectID
			adopted++
		}

		m.buckets.Set(name, bkt)
	}

	projectctx.WarnAdopted("gcs", adopted, m.opts.ProjectID)

	for id, rec := range snap.HMACKeys {
		cp := *rec
		m.hmacKeys.Set(id, &cp)
	}

	return nil
}

func restoreBucket(bs *bucketSnapshot) *bucketMeta {
	metagen := bs.Metageneration
	if metagen == 0 {
		metagen = 1
	}

	bkt := &bucketMeta{
		Name: bs.Name, Region: bs.Region, Project: bs.Project, CreatedAt: bs.CreatedAt,
		objects:    memstore.New[*gcsObject](),
		multiparts: memstore.New[*gcsMultipartUpload](),
		versioning: bs.Versioning, versioningSet: bs.VersioningSet,
		lifecycle: bs.Lifecycle, gcsLifecycleRaw: bs.LifecycleRaw, policy: bs.Policy, corsConfig: bs.CORS,
		encryption: bs.Encryption, tags: bs.Tags,
		location: bs.Location, storageClass: bs.StorageClass,
		metageneration: metagen, updated: bs.Updated, iamPolicy: bs.IAMPolicy,
		ublaEnabled: bs.UBLAEnabled, ublaLockedTime: bs.UBLALockedTime,
		publicAccessPrevention: bs.PublicAccessPrevention,
		retentionPeriod:        bs.RetentionPeriod,
		retentionEffectiveTime: bs.RetentionEffectiveTime,
		retentionLocked:        bs.RetentionLocked,
		versions:               restoreVersions(bs.Versions),
		notifications:          bs.Notifications,
		acl:                    bs.ACL,
		defaultObjectACL:       bs.DefaultObjectACL,
		softDeleteSeconds:      bs.SoftDeleteSeconds,
		softDeleteEffective:    bs.SoftDeleteEffective,
		objectRetention:        bs.ObjectRetention,
		defaultEventBasedHold:  bs.DefaultEventBasedHold,
		extras:                 bs.Extras,
	}

	for key, os := range bs.Objects {
		bkt.objects.Set(key, snapshotToObject(os))
	}

	for _, chain := range restoreVersions(bs.SoftDeleted) {
		for _, obj := range chain {
			addSoftDeletedLocked(bkt, obj)
		}
	}

	return bkt
}

// restoreVersions rebuilds the archived (noncurrent) generation chains,
// preserving order. An empty history yields a fresh, non-nil map so the write
// path can append without a nil check.
func restoreVersions(snap map[string][]*objectSnapshot) map[string][]*gcsObject {
	versions := make(map[string][]*gcsObject, len(snap))

	for key, chain := range snap {
		out := make([]*gcsObject, 0, len(chain))
		for _, os := range chain {
			out = append(out, snapshotToObject(os))
		}

		versions[key] = out
	}

	return versions
}

// snapshotToObject reconstructs a stored gcsObject from its serialized form.
func snapshotToObject(os *objectSnapshot) *gcsObject {
	return &gcsObject{
		Key: os.Key, Data: os.Data, Size: os.Size, ContentType: os.ContentType,
		LastModified: os.LastModified, Created: os.Created,
		Metadata: os.Metadata, Tags: os.Tags,
		Generation: os.Generation, Metageneration: os.Metageneration,
		MD5: os.MD5, CRC32C: os.CRC32C, CacheControl: os.CacheControl,
		ContentEncoding: os.ContentEncoding, ContentDisposition: os.ContentDisposition,
		ContentLanguage: os.ContentLanguage, StorageClass: os.StorageClass,
		TemporaryHold: os.TemporaryHold, EventBasedHold: os.EventBasedHold,
		RetentionRef: os.RetentionRef, ACL: os.ACL,
		ComponentCount: os.ComponentCount, CustomerKeySHA256: os.CustomerKeySHA256,
		RetentionMode: os.RetentionMode, RetainUntil: os.RetainUntil,
		SoftDeleteTime: os.SoftDeleteTime, HardDeleteTime: os.HardDeleteTime,
	}
}
