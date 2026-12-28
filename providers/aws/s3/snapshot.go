package s3

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// s3Snapshot is the full serialized state of the S3 mock: every bucket keyed by
// name, plus the object-event sequence counter.
type s3Snapshot struct {
	Buckets  map[string]*bucketSnapshot `json:"buckets,omitempty"`
	EventSeq uint64                     `json:"eventSeq,omitempty"`
}

// bucketSnapshot captures a bucket's metadata, configuration sub-resources,
// current objects, full version history and open multipart uploads. Object keys and version ids are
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
	Notifications []driver.BucketNotification   `json:"notifications,omitempty"`
	RawConfigs    map[string][]byte             `json:"rawConfigs,omitempty"`
	Objects       map[string]*objectSnapshot    `json:"objects,omitempty"`
	Versions      map[string][]*versionSnapshot `json:"versions,omitempty"`

	// Multiparts are the uploads in progress, by upload id.
	Multiparts map[string]*multipartSnapshot `json:"multiparts,omitempty"`

	// ObjectLockDefault is the bucket's default Object Lock retention.
	ObjectLockDefault *lockDefaultSnapshot `json:"objectLockDefault,omitempty"`

	// Metrics holds the request metrics configurations, sorted by ID.
	Metrics []driver.MetricsConfiguration `json:"metrics,omitempty"`
}

// multipartSnapshot is an upload in progress. Parts holds the bytes by part
// number, only when the snapshot includes bodies.
type multipartSnapshot struct {
	Key         string                       `json:"key"`
	ContentType string                       `json:"contentType,omitempty"`
	Tags        map[string]string            `json:"tags,omitempty"`
	Parts       map[string]*snapshot.BodyRef `json:"parts,omitempty"`
	CreatedAt   string                       `json:"createdAt,omitempty"`
}

// objectSnapshot is a current object. Body is nil in the state of an older
// build whose StorageEngine held the bytes; Size is the size of the object.
type objectSnapshot struct {
	Key          string            `json:"key"`
	Body         *snapshot.BodyRef `json:"body,omitempty"`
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
	Body         *snapshot.BodyRef `json:"body,omitempty"`
	Size         int64             `json:"size"`
	ContentType  string            `json:"contentType,omitempty"`
	ETag         string            `json:"etag,omitempty"`
	LastModified string            `json:"lastModified,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
	DeleteMarker bool              `json:"deleteMarker,omitempty"`
	Lock         *lockSnapshot     `json:"lock,omitempty"`
	// SystemProps are the version's storage class and S3 system properties.
	SystemProps *driver.ObjectSystemProps `json:"systemProps,omitempty"`
	Restore     *restoreSnapshot          `json:"restore,omitempty"`
}

// Snapshot captures every bucket's state. When IncludeBodies is false the
// object and version bytes are left out (metadata-only), mirroring the persist
// default that keeps snapshot files small.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	f := &frozenState{options: o, eventSeq: m.eventSeq.Load()}

	for _, bkt := range m.buckets.All() {
		fb := frozenBucket{bucketMeta: bkt, config: bkt.config.Load(), vers: bkt.vers.Load(), objects: bkt.objects.View()}

		for _, mp := range bkt.multiparts.All() {
			fb.multiparts = append(fb.multiparts, frozenUpload{multipartUpload: mp, parts: mp.parts.All()})
		}

		f.buckets = append(f.buckets, fb)
	}

	return f, nil
}

// frozenState is the state at the moment of a Snapshot. Writers replace what
// it holds whole, so its saved form is built after they resume.
type frozenState struct {
	options  snapshot.Options
	eventSeq uint64
	buckets  []frozenBucket
}

// frozenBucket is a bucket whose fields that change hide those of bucketMeta.
type frozenBucket struct {
	*bucketMeta
	config     bucketConfig
	vers       versionState
	objects    memstore.View[*s3Object]
	multiparts []frozenUpload
}

// frozenUpload is an upload whose parts hide the ones that still change.
type frozenUpload struct {
	*multipartUpload
	parts map[string][]byte
}

func (f *frozenState) Encode(ctx context.Context, e *snapshot.Encoder) error {
	snap := s3Snapshot{Buckets: make(map[string]*bucketSnapshot, len(f.buckets)), EventSeq: f.eventSeq}
	bodies := &snapshot.Bodies{Options: f.options}

	for i := range f.buckets {
		snap.Buckets[f.buckets[i].Name] = snapshotBucket(&f.buckets[i], bodies)
	}

	return bodies.Frozen(snap).Encode(ctx, e)
}

func snapshotBucket(bkt *frozenBucket, bodies *snapshot.Bodies) *bucketSnapshot {
	cfg := &bkt.config
	bs := &bucketSnapshot{
		Name: bkt.Name, Region: bkt.Region, CreatedAt: bkt.CreatedAt,
		Tags: cfg.tags, Lifecycle: cfg.lifecycle, Policy: cfg.policy,
		CORS: cfg.corsConfig, Encryption: cfg.encryption, Notifications: cfg.notifications,
		Metrics: cfg.metrics,
		Objects: make(map[string]*objectSnapshot, bkt.objects.Len()),
	}

	for key, obj := range bkt.objects.All() {
		bs.Objects[key] = &objectSnapshot{
			Key: obj.Key, Body: bodies.Ref(obj.Data), Size: obj.Size,
			ContentType: obj.ContentType, ETag: obj.ETag, LastModified: obj.LastModified,
			Metadata: obj.Metadata, Tags: obj.Tags, VersionID: obj.VersionID,
			Lock: lockToSnapshot(obj.lock), SystemProps: systemPropsToSnapshot(&obj.SystemProps),
			Restore: restoreToSnapshot(obj.restore),
		}
	}

	snapshotBucketVersions(&bkt.vers, bs, bodies)
	snapshotBucketRawConfigs(cfg.rawConfigs, bs)
	snapshotMultiparts(bkt, bs, bodies)

	return bs
}

func snapshotMultiparts(bkt *frozenBucket, bs *bucketSnapshot, bodies *snapshot.Bodies) {
	if len(bkt.multiparts) == 0 {
		return
	}

	bs.Multiparts = make(map[string]*multipartSnapshot, len(bkt.multiparts))

	for _, mp := range bkt.multiparts {
		bs.Multiparts[mp.id] = &multipartSnapshot{
			Key: mp.key, ContentType: mp.contentType, Tags: mp.tags, Parts: bodies.PiecesOf(mp.parts), CreatedAt: mp.createdAt,
		}
	}
}

func snapshotBucketVersions(vs *versionState, bs *bucketSnapshot, bodies *snapshot.Bodies) {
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
				VersionID: v.versionID, Body: bodies.Ref(v.data), Size: v.size,
				ContentType: v.contentType, ETag: v.etag, LastModified: v.lastModified,
				Metadata: v.metadata, Tags: v.tags, DeleteMarker: v.deleteMarker, Lock: lockToSnapshot(v.lock),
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

// Restore rebuilds every bucket under its original name with its objects,
// version history, configuration and open multipart uploads intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap s3Snapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("s3: parse snapshot: %w", err)
	}

	m.eventSeq.Store(snap.EventSeq)

	for name, bs := range snap.Buckets {
		bkt, err := m.restoreBucket(&seg, bs)
		if err != nil {
			return fmt.Errorf("s3: bucket %s: %w", name, err)
		}

		m.buckets.Set(name, bkt)
		// Re-claim the name in the shared cross-region namespace so a post-restore
		// CreateBucket still sees restored names as taken. A nil reservation (the
		// single-region library path) makes this a no-op.
		m.bucketNames.reserve(driver.BucketInfo{Name: name, Region: m.opts.Region, CreatedAt: bkt.CreatedAt})
	}

	return nil
}

// restoredBody returns the body and ETag of a saved object. An object whose bytes
// were left out of the snapshot comes back empty. at is where an older build,
// which saves no ref then, put the bytes in the StorageEngine.
func restoredBody(seg *snapshot.Segment, ref *snapshot.BodyRef, size int64, etag string, at config.StorageRef) (
	body memstore.Body, newETag string, err error,
) {
	if ref == nil {
		if size == 0 {
			return memstore.Body{}, etag, nil
		}

		return memstore.StoredBody(memstore.StoredRef(at), size), etag, nil
	}

	body, omitted, err := seg.Body(*ref)
	if omitted {
		etag = md5Hex(nil)
	}

	return body, etag, err
}

// oldRef is the reference an older build gave the bytes of an object version.
func (m *Mock) oldRef(bucket, key, version string) config.StorageRef {
	ref := m.engineRef(bucket, key)
	ref.Version = version

	return ref
}

func (m *Mock) restoreBucket(seg *snapshot.Segment, bs *bucketSnapshot) (*bucketMeta, error) {
	bkt := &bucketMeta{
		Name: bs.Name, Region: bs.Region, CreatedAt: bs.CreatedAt,
		objects:    memstore.New[*s3Object](),
		multiparts: memstore.New[*multipartUpload](),
		config: memstore.NewCell(bucketConfig{
			lifecycle: bs.Lifecycle, policy: bs.Policy, corsConfig: bs.CORS,
			encryption: bs.Encryption, tags: bs.Tags, notifications: bs.Notifications,
			rawConfigs: bs.RawConfigs, metrics: bs.Metrics,
		}),
	}

	for key, os := range bs.Objects {
		data, etag, err := restoredBody(seg, os.Body, os.Size, os.ETag, m.oldRef(bs.Name, key, os.VersionID))
		if err != nil {
			return nil, fmt.Errorf("object %s: %w", key, err)
		}

		bkt.objects.Set(key, &s3Object{
			Key: os.Key, Data: data, Size: data.Len(), ContentType: os.ContentType,
			ETag: etag, LastModified: os.LastModified, Metadata: os.Metadata,
			Tags: os.Tags, VersionID: os.VersionID, lock: lockFromSnapshot(os.Lock),
			SystemProps: systemPropsFromSnapshot(os.SystemProps), restore: restoreFromSnapshot(os.Restore),
		})
	}

	vs := versionState{objectLockEnabled: bs.ObjectLock, versionStatus: bs.VersionStatus, keys: memstore.New[struct{}]()}
	if d := bs.ObjectLockDefault; d != nil {
		vs.lockDefault = &objectLockDefault{mode: d.Mode, days: d.Days, years: d.Years}
	}

	if err := m.restoreBucketVersions(seg, &vs, bs); err != nil {
		return nil, err
	}

	bkt.vers = memstore.NewCell(vs)

	return bkt, restoreMultiparts(seg, bkt, bs)
}

func restoreMultiparts(seg *snapshot.Segment, bkt *bucketMeta, bs *bucketSnapshot) error {
	for id, mp := range bs.Multiparts {
		parts, err := seg.Pieces(mp.Parts)
		if err != nil {
			return fmt.Errorf("upload %s: %w", id, err)
		}

		bkt.multiparts.Set(id, &multipartUpload{
			id: id, key: mp.Key, contentType: mp.ContentType, tags: mp.Tags, parts: parts, createdAt: mp.CreatedAt,
		})
	}

	return nil
}

func (m *Mock) restoreBucketVersions(seg *snapshot.Segment, vs *versionState, bs *bucketSnapshot) error {
	if len(bs.Versions) == 0 {
		return nil
	}

	vs.versions = make(map[string][]*s3Version, len(bs.Versions))

	for key, chain := range bs.Versions {
		out := make([]*s3Version, 0, len(chain))

		for _, v := range chain {
			data, etag, err := restoredBody(seg, v.Body, v.Size, v.ETag, m.oldRef(bs.Name, key, v.VersionID))
			if err != nil {
				return fmt.Errorf("object %s version %s: %w", key, v.VersionID, err)
			}

			tags := v.Tags
			if cur := bs.Objects[key]; len(tags) == 0 && cur != nil && cur.VersionID == v.VersionID {
				tags = maps.Clone(cur.Tags) // an older build stored the tags on the current object only
			}

			out = append(out, &s3Version{
				versionID: v.VersionID, data: data, size: data.Len(), contentType: v.ContentType,
				etag: etag, lastModified: v.LastModified, metadata: v.Metadata, tags: tags, deleteMarker: v.DeleteMarker,
				lock: lockFromSnapshot(v.Lock), systemProps: systemPropsFromSnapshot(v.SystemProps),
				restore: restoreFromSnapshot(v.Restore),
			})
		}

		for _, v := range out {
			vs.number(v)
		}

		vs.versions[key] = out
		vs.keys.Set(key, struct{}{})
	}

	return nil
}
