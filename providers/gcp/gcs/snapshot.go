package gcs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// gcsSnapshot is the full serialized state of the GCS mock: every bucket keyed
// by name with its metadata, configuration sub-resources, and current objects,
// plus the mock-level object-generation and notification-id counters so a
// restore keeps minting past the restored maxima, and the open resumable upload
// sessions.
type gcsSnapshot struct {
	Buckets  map[string]*bucketSnapshot `json:"buckets,omitempty"`
	Gen      int64                      `json:"gen,omitempty"`
	NotifGen int64                      `json:"notifGen,omitempty"`
	HMACKeys map[string]*hmacKeyRecord  `json:"hmacKeys,omitempty"`
	// ResumableUploads are the open sessions by ID.
	ResumableUploads map[string]*resumableUploadSnapshot `json:"resumableUploads,omitempty"`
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
	// Multiparts are the uploads in progress, by upload id.
	Multiparts map[string]*multipartSnapshot `json:"multiparts,omitempty"`
}

// multipartSnapshot is an upload in progress. Parts holds the bytes by part
// number, only when the snapshot includes bodies.
type multipartSnapshot struct {
	Key         string                       `json:"key"`
	ContentType string                       `json:"contentType,omitempty"`
	Parts       map[string]*snapshot.BodyRef `json:"parts,omitempty"`
	CreatedAt   string                       `json:"createdAt,omitempty"`
}

// objectSnapshot mirrors gcsObject (all exported already). Body is nil when the
// StorageEngine holds the bytes; Size is then the size of the object.
type objectSnapshot struct {
	Key                string            `json:"key"`
	Body               *snapshot.BodyRef `json:"body,omitempty"`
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
	Deleted            string            `json:"deleted,omitempty"`
}

// Snapshot captures every bucket's state. When IncludeBodies is false the
// bytes of objects and open uploads are left out (metadata-only).
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	snap := gcsSnapshot{
		Buckets:  make(map[string]*bucketSnapshot, m.buckets.Len()),
		Gen:      m.gen.Load(),
		NotifGen: m.notifGen.Load(),
	}

	bodies := &snapshot.Bodies{Options: o}

	for name, bkt := range m.buckets.All() {
		snap.Buckets[name] = m.snapshotBucket(bkt, bodies)
	}

	if keys := m.hmacKeys.All(); len(keys) > 0 {
		snap.HMACKeys = make(map[string]*hmacKeyRecord, len(keys))

		for id, rec := range keys {
			cp := *rec
			snap.HMACKeys[id] = &cp
		}
	}

	snap.ResumableUploads = m.resumables.snapshot(bodies)

	return bodies.Frozen(snap), nil
}

// snapshotBucket captures one bucket. It takes the record lock, so a generation
// on its way from live to noncurrent or soft-deleted is captured exactly once.
func (m *Mock) snapshotBucket(bkt *bucketMeta, bodies *snapshot.Bodies) *bucketSnapshot {
	unlock := m.lockWrites(bkt.Name)
	defer unlock()

	s := bkt.settings.Load()
	bs := &bucketSnapshot{
		Name: bkt.Name, Region: bkt.Region, Project: bkt.Project, CreatedAt: bkt.CreatedAt,
		Versioning: s.versioning, VersioningSet: s.versioningSet,
		Lifecycle: s.lifecycle, LifecycleRaw: s.gcsLifecycleRaw, Policy: s.policy,
		CORS: s.corsConfig, Encryption: s.encryption, Tags: s.tags,
		Location: s.location, StorageClass: s.storageClass,
		Metageneration: s.metageneration, Updated: s.updated, IAMPolicy: s.iamPolicy,
		UBLAEnabled: s.ublaEnabled, UBLALockedTime: s.ublaLockedTime,
		PublicAccessPrevention: s.publicAccessPrevention,
		RetentionPeriod:        s.retentionPeriod,
		RetentionEffectiveTime: s.retentionEffectiveTime,
		RetentionLocked:        s.retentionLocked,
		Objects:                make(map[string]*objectSnapshot, bkt.objects.Len()),
		Versions:               snapshotChains(bkt.versions.All(), bodies),
		Notifications:          s.notifications,
		ACL:                    s.acl,
		DefaultObjectACL:       s.defaultObjectACL,
		SoftDeleteSeconds:      s.softDeleteSeconds,
		SoftDeleteEffective:    s.softDeleteEffective,
		SoftDeleted:            snapshotChains(bkt.softDeleted.All(), bodies),
		ObjectRetention:        s.objectRetention,
		DefaultEventBasedHold:  s.defaultEventBasedHold,
		Extras:                 s.extras,
	}

	for key, obj := range bkt.objects.All() {
		bs.Objects[key] = objectToSnapshot(obj, bodies)
	}

	bs.Multiparts = snapshotMultiparts(bkt, bodies)

	return bs
}

func snapshotMultiparts(bkt *bucketMeta, bodies *snapshot.Bodies) map[string]*multipartSnapshot {
	if bkt.multiparts.Len() == 0 {
		return nil
	}

	out := make(map[string]*multipartSnapshot, bkt.multiparts.Len())

	for _, mp := range bkt.multiparts.All() {
		out[mp.id] = &multipartSnapshot{
			Key: mp.key, ContentType: mp.contentType, Parts: bodies.Pieces(mp.parts), CreatedAt: mp.createdAt,
		}
	}

	return out
}

// snapshotChains serializes per-key generation chains, nil when there are none.
func snapshotChains(chains map[string][]*gcsObject, bodies *snapshot.Bodies) map[string][]*objectSnapshot {
	if len(chains) == 0 {
		return nil
	}

	out := make(map[string][]*objectSnapshot, len(chains))

	for key, chain := range chains {
		list := make([]*objectSnapshot, 0, len(chain))
		for _, v := range chain {
			list = append(list, objectToSnapshot(v, bodies))
		}

		out[key] = list
	}

	return out
}

// objectToSnapshot projects a stored gcsObject into its serializable form.
// Shared by the current-object and archived-version paths so both carry
// identical fields.
func objectToSnapshot(obj *gcsObject, bodies *snapshot.Bodies) *objectSnapshot {
	return &objectSnapshot{
		Key: obj.Key, Body: bodies.Ref(obj.Data), Size: obj.Size,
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
		Deleted: obj.Deleted,
	}
}

// Restore rebuilds every bucket under its original name with its objects and
// configuration intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap gcsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("gcs: parse snapshot: %w", err)
	}

	m.gen.Store(snap.Gen)
	m.notifGen.Store(snap.NotifGen)

	for name, bs := range snap.Buckets {
		bkt, err := restoreBucket(&seg, bs)
		if err != nil {
			return fmt.Errorf("gcs: bucket %s: %w", name, err)
		}

		m.buckets.Set(name, bkt)
	}

	for id, rec := range snap.HMACKeys {
		cp := *rec
		m.hmacKeys.Set(id, &cp)
	}

	if err := m.resumables.restore(&seg, snap.ResumableUploads); err != nil {
		return fmt.Errorf("gcs: %w", err)
	}

	return nil
}

func restoreBucket(seg *snapshot.Segment, bs *bucketSnapshot) (*bucketMeta, error) {
	s := &bucketSettings{
		versioning: bs.Versioning, versioningSet: bs.VersioningSet,
		lifecycle: bs.Lifecycle, gcsLifecycleRaw: bs.LifecycleRaw, policy: bs.Policy, corsConfig: bs.CORS,
		encryption: bs.Encryption, tags: bs.Tags,
		location: bs.Location, storageClass: bs.StorageClass,
		metageneration: max(bs.Metageneration, 1), updated: bs.Updated, iamPolicy: bs.IAMPolicy,
		ublaEnabled: bs.UBLAEnabled, ublaLockedTime: bs.UBLALockedTime,
		publicAccessPrevention: bs.PublicAccessPrevention,
		retentionPeriod:        bs.RetentionPeriod,
		retentionEffectiveTime: bs.RetentionEffectiveTime,
		retentionLocked:        bs.RetentionLocked,
	}
	s.notifications, s.acl, s.defaultObjectACL = bs.Notifications, bs.ACL, bs.DefaultObjectACL
	s.softDeleteSeconds, s.softDeleteEffective = bs.SoftDeleteSeconds, bs.SoftDeleteEffective
	s.objectRetention, s.defaultEventBasedHold, s.extras = bs.ObjectRetention, bs.DefaultEventBasedHold, bs.Extras

	bkt := newBucketMeta(s)
	bkt.Name, bkt.Region, bkt.Project, bkt.CreatedAt = bs.Name, bs.Region, bs.Project, bs.CreatedAt

	for key, os := range bs.Objects {
		obj, err := snapshotToObject(seg, bkt, os)
		if err != nil {
			return nil, err
		}

		bkt.objects.Set(key, obj)
	}

	for key, chain := range bs.Versions {
		for _, os := range chain {
			obj, err := snapshotToObject(seg, bkt, os)
			if err != nil {
				return nil, err
			}

			appendGeneration(bkt.versions, key, obj)
		}
	}

	for _, chain := range bs.SoftDeleted {
		for _, os := range chain {
			obj, err := snapshotToObject(seg, bkt, os)
			if err != nil {
				return nil, err
			}

			addSoftDeleted(bkt, obj)
		}
	}

	return bkt, restoreMultiparts(seg, bkt, bs)
}

func restoreMultiparts(seg *snapshot.Segment, bkt *bucketMeta, bs *bucketSnapshot) error {
	for id, mp := range bs.Multiparts {
		parts, err := seg.Pieces(mp.Parts)
		if err != nil {
			return fmt.Errorf("upload %s: %w", id, err)
		}

		bkt.multiparts.Set(id, &gcsMultipartUpload{
			id: id, key: mp.Key, contentType: mp.ContentType, parts: parts, createdAt: mp.CreatedAt,
		})
	}

	return nil
}

// snapshotToObject reconstructs a stored gcsObject from its serialized form. An
// object whose bytes were left out of the snapshot comes back empty, with the
// checksums of no bytes.
func snapshotToObject(seg *snapshot.Segment, bkt *bucketMeta, os *objectSnapshot) (*gcsObject, error) {
	obj := &gcsObject{
		Key: os.Key, Size: os.Size, ContentType: os.ContentType,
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
		Deleted: os.Deleted,
	}

	if os.Body == nil {
		// An older build saved no ref for bytes in the StorageEngine.
		if obj.Size > 0 {
			obj.Data = memstore.StoredBody(memstore.StoredRef(bkt.engineRef(os.Key)), obj.Size)
		}

		return obj, nil
	}

	body, omitted, err := seg.Body(*os.Body)
	if err != nil {
		return nil, fmt.Errorf("object %s: %w", os.Key, err)
	}

	obj.Data, obj.Size = body, body.Len()
	if omitted {
		obj.MD5, obj.CRC32C = objectChecksums(nil, os.ComponentCount > 0)
	}

	return obj, nil
}
