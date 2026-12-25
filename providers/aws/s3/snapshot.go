package s3

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// s3Snapshot is the full serialized state of the S3 mock: every bucket keyed by
// name, plus the object-event sequence counter. In-progress multipart uploads
// are transient and intentionally not captured.
type s3Snapshot struct {
	Buckets  map[string]*bucketSnapshot `json:"buckets,omitempty"`
	EventSeq uint64                     `json:"eventSeq,omitempty"`
}

// bucketSnapshot captures a bucket's metadata, configuration sub-resources,
// current objects, and full version history. Object keys and version ids are
// preserved so a restore is transparent to clients.
type bucketSnapshot struct {
	Name          string                        `json:"name"`
	Region        string                        `json:"region,omitempty"`
	CreatedAt     string                        `json:"createdAt,omitempty"`
	VersionStatus string                        `json:"versionStatus,omitempty"`
	ObjectLock    bool                          `json:"objectLock,omitempty"`
	Tags          map[string]string             `json:"tags,omitempty"`
	Lifecycle     *driver.LifecycleConfig       `json:"lifecycle,omitempty"`
	Policy        *driver.BucketPolicy          `json:"policy,omitempty"`
	CORS          *driver.CORSConfig            `json:"cors,omitempty"`
	Encryption    *driver.EncryptionConfig      `json:"encryption,omitempty"`
	Notifications []BucketNotification          `json:"notifications,omitempty"`
	RawConfigs    map[string][]byte             `json:"rawConfigs,omitempty"`
	Objects       map[string]*objectSnapshot    `json:"objects,omitempty"`
	Versions      map[string][]*versionSnapshot `json:"versions,omitempty"`

	// ObjectLockDefault is the bucket's default Object Lock retention.
	ObjectLockDefault *lockDefaultSnapshot `json:"objectLockDefault,omitempty"`
}

// objectSnapshot is a current object. Data is omitted in a metadata-only
// (IncludeBodies=false) snapshot; Size is kept independently so metadata stays
// correct.
type objectSnapshot struct {
	Key          string            `json:"key"`
	Data         []byte            `json:"data,omitempty"`
	Size         int64             `json:"size"`
	ContentType  string            `json:"contentType,omitempty"`
	ETag         string            `json:"etag,omitempty"`
	LastModified string            `json:"lastModified,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
	VersionID    string            `json:"versionId,omitempty"`
	Lock         *lockSnapshot     `json:"lock,omitempty"`
	// SystemProps are the object's storage class and S3 system properties.
	SystemProps *driver.ObjectSystemProps `json:"systemProps,omitempty"`
	Restore     *restoreSnapshot          `json:"restore,omitempty"`
}

// restoreSnapshot serializes an object version's RestoreObject state.
type restoreSnapshot struct {
	Tier      string `json:"tier,omitempty"`
	Days      int    `json:"days,omitempty"`
	ReadyAt   string `json:"readyAt"`
	ExpiresAt string `json:"expiresAt"`
}

// restoreToSnapshot serializes a restoreState, nil when no restore was made.
func restoreToSnapshot(r restoreState) *restoreSnapshot {
	if r.readyAt.IsZero() {
		return nil
	}

	return &restoreSnapshot{
		Tier: r.tier, Days: r.days,
		ReadyAt:   r.readyAt.UTC().Format(time.RFC3339Nano),
		ExpiresAt: r.expiresAt.UTC().Format(time.RFC3339Nano),
	}
}

// restoreFromSnapshot rebuilds a restoreState; a malformed time drops it.
func restoreFromSnapshot(rs *restoreSnapshot) restoreState {
	if rs == nil {
		return restoreState{}
	}

	ready, err1 := time.Parse(time.RFC3339Nano, rs.ReadyAt)
	expires, err2 := time.Parse(time.RFC3339Nano, rs.ExpiresAt)

	if err1 != nil || err2 != nil {
		return restoreState{}
	}

	return restoreState{tier: rs.Tier, days: rs.Days, readyAt: ready, expiresAt: expires}
}

// systemPropsToSnapshot returns nil for unset properties, so default objects
// add nothing to the snapshot.
func systemPropsToSnapshot(p *driver.ObjectSystemProps) *driver.ObjectSystemProps {
	if *p == (driver.ObjectSystemProps{}) {
		return nil
	}

	cp := *p

	return &cp
}

// systemPropsFromSnapshot is the inverse of systemPropsToSnapshot.
func systemPropsFromSnapshot(p *driver.ObjectSystemProps) driver.ObjectSystemProps {
	if p == nil {
		return driver.ObjectSystemProps{}
	}

	return *p
}

// lockDefaultSnapshot serializes a bucket's default Object Lock retention.
type lockDefaultSnapshot struct {
	Mode  string `json:"mode"`
	Days  int    `json:"days,omitempty"`
	Years int    `json:"years,omitempty"`
}

// lockSnapshot serializes an object version's S3 Object Lock state.
type lockSnapshot struct {
	RetentionMode string `json:"retentionMode,omitempty"`
	RetainUntil   string `json:"retainUntil,omitempty"`
	LegalHold     bool   `json:"legalHold,omitempty"`
}

// lockToSnapshot serializes an objectLock, returning nil when it is unset so
// unprotected objects add nothing to the snapshot.
func lockToSnapshot(l objectLock) *lockSnapshot {
	if l.retentionMode == "" && l.retainUntil.IsZero() && !l.legalHold {
		return nil
	}

	ls := &lockSnapshot{RetentionMode: l.retentionMode, LegalHold: l.legalHold}
	if !l.retainUntil.IsZero() {
		ls.RetainUntil = l.retainUntil.UTC().Format(time.RFC3339Nano)
	}

	return ls
}

// lockFromSnapshot rebuilds an objectLock from its serialized form.
func lockFromSnapshot(ls *lockSnapshot) objectLock {
	if ls == nil {
		return objectLock{}
	}

	l := objectLock{retentionMode: ls.RetentionMode, legalHold: ls.LegalHold}

	if ls.RetainUntil != "" {
		if t, err := time.Parse(time.RFC3339Nano, ls.RetainUntil); err == nil {
			l.retainUntil = t
		}
	}

	return l
}

// versionSnapshot is one entry in a key's version history (a stored version or a
// delete marker). Its fields mirror the unexported s3Version, since json.Marshal
// cannot see that type's unexported data.
type versionSnapshot struct {
	VersionID    string            `json:"versionId"`
	Data         []byte            `json:"data,omitempty"`
	Size         int64             `json:"size"`
	ContentType  string            `json:"contentType,omitempty"`
	ETag         string            `json:"etag,omitempty"`
	LastModified string            `json:"lastModified,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	DeleteMarker bool              `json:"deleteMarker,omitempty"`
	Lock         *lockSnapshot     `json:"lock,omitempty"`
	// SystemProps are the version's storage class and S3 system properties.
	SystemProps *driver.ObjectSystemProps `json:"systemProps,omitempty"`
	Restore     *restoreSnapshot          `json:"restore,omitempty"`
}

// Snapshot captures every bucket's state as JSON. When IncludeBodies is false
// the object and version bytes are omitted (metadata-only), mirroring the
// persist default that keeps snapshot files small.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	snap := s3Snapshot{
		Buckets:  make(map[string]*bucketSnapshot, m.buckets.Len()),
		EventSeq: m.eventSeq.Load(),
	}

	for name, bkt := range m.buckets.All() {
		snap.Buckets[name] = snapshotBucket(bkt, o.IncludeBodies)
	}

	return snapshot.Encoded(snap)
}

func snapshotBucket(bkt *bucketMeta, includeAssets bool) *bucketSnapshot {
	cfg := bkt.config.Load()
	bs := &bucketSnapshot{
		Name: bkt.Name, Region: bkt.Region, CreatedAt: bkt.CreatedAt,
		Tags: cfg.tags, Lifecycle: cfg.lifecycle, Policy: cfg.policy,
		CORS: cfg.corsConfig, Encryption: cfg.encryption, Notifications: cfg.notifications,
		Objects: make(map[string]*objectSnapshot, bkt.objects.Len()),
	}

	for key, obj := range bkt.objects.All() {
		bs.Objects[key] = &objectSnapshot{
			Key: obj.Key, Data: assetBytes(obj.Data, includeAssets), Size: obj.Size,
			ContentType: obj.ContentType, ETag: obj.ETag, LastModified: obj.LastModified,
			Metadata: obj.Metadata, Tags: obj.Tags, VersionID: obj.VersionID,
			Lock: lockToSnapshot(obj.lock), SystemProps: systemPropsToSnapshot(&obj.SystemProps),
			Restore: restoreToSnapshot(obj.restore),
		}
	}

	snapshotBucketVersions(bkt.vers.Load(), bs, includeAssets)
	snapshotBucketRawConfigs(cfg.rawConfigs, bs)

	return bs
}

func snapshotBucketVersions(vs versionState, bs *bucketSnapshot, includeAssets bool) {
	bs.VersionStatus = vs.versionStatus
	bs.ObjectLock = vs.objectLockEnabled

	if d := vs.lockDefault; d != nil {
		bs.ObjectLockDefault = &lockDefaultSnapshot{Mode: d.mode, Days: d.days, Years: d.years}
	}

	if len(vs.versions) == 0 {
		return
	}

	bs.Versions = make(map[string][]*versionSnapshot, len(vs.versions))

	for key, chain := range vs.versions {
		out := make([]*versionSnapshot, 0, len(chain))

		for _, v := range chain {
			out = append(out, &versionSnapshot{
				VersionID: v.versionID, Data: assetBytes(v.data, includeAssets), Size: v.size,
				ContentType: v.contentType, ETag: v.etag, LastModified: v.lastModified,
				Metadata: v.metadata, DeleteMarker: v.deleteMarker, Lock: lockToSnapshot(v.lock),
				SystemProps: systemPropsToSnapshot(&v.systemProps), Restore: restoreToSnapshot(v.restore),
			})
		}

		bs.Versions[key] = out
	}
}

func snapshotBucketRawConfigs(rawConfigs map[string][]byte, bs *bucketSnapshot) {
	if len(rawConfigs) == 0 {
		return
	}

	bs.RawConfigs = make(map[string][]byte, len(rawConfigs))
	for k, v := range rawConfigs {
		bs.RawConfigs[k] = v
	}
}

// assetBytes returns data only when assets are included, so metadata-only
// snapshots omit object/version bodies.
func assetBytes(data []byte, includeAssets bool) []byte {
	if !includeAssets {
		return nil
	}

	return data
}

// Restore rebuilds every bucket under its original name with its objects,
// version history, and configuration intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap s3Snapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("s3: parse snapshot: %w", err)
	}

	m.eventSeq.Store(snap.EventSeq)

	for name, bs := range snap.Buckets {
		m.buckets.Set(name, restoreBucket(bs))
		// Re-claim the name in the shared cross-region namespace so a post-restore
		// CreateBucket still sees restored names as taken. A nil reservation (the
		// single-region library path) makes this a no-op.
		m.bucketNames.reserve(name)
	}

	return nil
}

func restoreBucket(bs *bucketSnapshot) *bucketMeta {
	bkt := &bucketMeta{
		Name: bs.Name, Region: bs.Region, CreatedAt: bs.CreatedAt,
		objects:    memstore.New[*s3Object](),
		multiparts: memstore.New[*multipartUpload](),
		config: memstore.NewCell(bucketConfig{
			lifecycle: bs.Lifecycle, policy: bs.Policy, corsConfig: bs.CORS,
			encryption: bs.Encryption, tags: bs.Tags, notifications: bs.Notifications,
			rawConfigs: bs.RawConfigs,
		}),
	}

	for key, os := range bs.Objects {
		bkt.objects.Set(key, &s3Object{
			Key: os.Key, Data: os.Data, Size: os.Size, ContentType: os.ContentType,
			ETag: os.ETag, LastModified: os.LastModified, Metadata: os.Metadata,
			Tags: os.Tags, VersionID: os.VersionID, lock: lockFromSnapshot(os.Lock),
			SystemProps: systemPropsFromSnapshot(os.SystemProps), restore: restoreFromSnapshot(os.Restore),
		})
	}

	vs := versionState{objectLockEnabled: bs.ObjectLock, versionStatus: bs.VersionStatus}
	if d := bs.ObjectLockDefault; d != nil {
		vs.lockDefault = &objectLockDefault{mode: d.Mode, days: d.Days, years: d.Years}
	}

	restoreBucketVersions(&vs, bs)
	bkt.vers = memstore.NewCell(vs)

	return bkt
}

func restoreBucketVersions(vs *versionState, bs *bucketSnapshot) {
	if len(bs.Versions) == 0 {
		return
	}

	vs.versions = make(map[string][]*s3Version, len(bs.Versions))

	for key, chain := range bs.Versions {
		out := make([]*s3Version, 0, len(chain))

		for _, v := range chain {
			out = append(out, &s3Version{
				versionID: v.VersionID, data: v.Data, size: v.Size, contentType: v.ContentType,
				etag: v.ETag, lastModified: v.LastModified, metadata: v.Metadata, deleteMarker: v.DeleteMarker,
				lock: lockFromSnapshot(v.Lock), systemProps: systemPropsFromSnapshot(v.SystemProps),
				restore: restoreFromSnapshot(v.Restore),
			})
		}

		for _, v := range out {
			vs.number(v)
		}

		vs.versions[key] = out
	}
}
