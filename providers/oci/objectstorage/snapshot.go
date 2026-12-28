package objectstorage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ snapshot.Versioned = (*Mock)(nil)

// storageSnapshot is the full serialized state of the Object Storage mock:
// every bucket keyed by name. The namespace is derived from the tenancy rather
// than captured, so a restore into a differently configured emulator keeps that
// emulator's namespace instead of resurrecting a stale one.
type storageSnapshot struct {
	Buckets map[string]*bucketSnapshot `json:"buckets,omitempty"`
}

// bucketSnapshot captures a bucket's OCI settings, its current objects, its
// full version history, its pre-authenticated requests, its retention rules,
// its lifecycle policy and its uncommitted multipart uploads. Object names,
// version ids, PAR OCIDs and redemption tokens are preserved, so an access URI
// issued before the snapshot still redeems after the restore.
type bucketSnapshot struct {
	ID                  string                        `json:"id"`
	Name                string                        `json:"name"`
	CompartmentID       string                        `json:"compartmentId,omitempty"`
	CreatedBy           string                        `json:"createdBy,omitempty"`
	TimeCreated         string                        `json:"timeCreated,omitempty"`
	ETag                string                        `json:"etag,omitempty"`
	PublicAccessType    string                        `json:"publicAccessType,omitempty"`
	StorageTier         string                        `json:"storageTier,omitempty"`
	Versioning          string                        `json:"versioning,omitempty"`
	KMSKeyID            string                        `json:"kmsKeyId,omitempty"`
	AutoTiering         string                        `json:"autoTiering,omitempty"`
	ObjectEventsEnabled bool                          `json:"objectEventsEnabled,omitempty"`
	Metadata            map[string]string             `json:"metadata,omitempty"`
	FreeformTags        map[string]string             `json:"freeformTags,omitempty"`
	DefinedTags         map[string]map[string]string  `json:"definedTags,omitempty"`
	Lifecycle           *driver.OCILifecyclePolicy    `json:"lifecycle,omitempty"`
	Objects             map[string]*objectSnapshot    `json:"objects,omitempty"`
	Versions            map[string][]*versionSnapshot `json:"versions,omitempty"`
	PARs                []*parSnapshot                `json:"pars,omitempty"`
	Retention           []*retentionSnapshot          `json:"retention,omitempty"`
	Multiparts          map[string]*multipartSnapshot `json:"multiparts,omitempty"`
}

// multipartSnapshot is an uncommitted upload. Parts holds the bytes by part
// number, only when the snapshot includes bodies.
type multipartSnapshot struct {
	Object      string                    `json:"object"`
	ContentType string                    `json:"contentType,omitempty"`
	Metadata    map[string]string         `json:"metadata,omitempty"`
	StorageTier string                    `json:"storageTier,omitempty"`
	Parts       map[int]*snapshot.BodyRef `json:"parts,omitempty"`
	TimeCreated string                    `json:"timeCreated,omitempty"`
}

// objectSnapshot is a current object. Body is nil when the StorageEngine holds
// the bytes; Size is then the size of the object.
type objectSnapshot struct {
	Name         string            `json:"name"`
	Body         *snapshot.BodyRef `json:"body,omitempty"`
	Size         int64             `json:"size"`
	ContentType  string            `json:"contentType,omitempty"`
	ContentMD5   string            `json:"contentMd5,omitempty"`
	MultipartMD5 string            `json:"multipartMd5,omitempty"`
	ETag         string            `json:"etag,omitempty"`
	TimeCreated  string            `json:"timeCreated,omitempty"`
	TimeModified string            `json:"timeModified,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	StorageTier  string            `json:"storageTier,omitempty"`
	VersionID    string            `json:"versionId,omitempty"`
}

// versionSnapshot is one entry in a name's version chain, oldest first. Its
// fields mirror the unexported objectVersion, which json.Marshal cannot see.
type versionSnapshot struct {
	VersionID    string            `json:"versionId"`
	Body         *snapshot.BodyRef `json:"body,omitempty"`
	Size         int64             `json:"size"`
	ContentType  string            `json:"contentType,omitempty"`
	ContentMD5   string            `json:"contentMd5,omitempty"`
	MultipartMD5 string            `json:"multipartMd5,omitempty"`
	ETag         string            `json:"etag,omitempty"`
	TimeModified string            `json:"timeModified,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	StorageTier  string            `json:"storageTier,omitempty"`
	DeleteMarker bool              `json:"deleteMarker,omitempty"`
}

// parSnapshot carries the redemption token as well as the OCID, so an access
// URI handed out before the snapshot still resolves afterwards.
type parSnapshot struct {
	ID                  string `json:"id"`
	Name                string `json:"name,omitempty"`
	Bucket              string `json:"bucket,omitempty"`
	ObjectName          string `json:"objectName,omitempty"`
	AccessType          string `json:"accessType,omitempty"`
	BucketListingAction string `json:"bucketListingAction,omitempty"`
	TimeCreated         string `json:"timeCreated,omitempty"`
	TimeExpires         string `json:"timeExpires,omitempty"`
	Token               string `json:"token,omitempty"`
}

type retentionSnapshot struct {
	ID             string                       `json:"id"`
	DisplayName    string                       `json:"displayName,omitempty"`
	Duration       *driver.OCIRetentionDuration `json:"duration,omitempty"`
	TimeRuleLocked string                       `json:"timeRuleLocked,omitempty"`
	TimeCreated    string                       `json:"timeCreated,omitempty"`
	TimeModified   string                       `json:"timeModified,omitempty"`
	ETag           string                       `json:"etag,omitempty"`
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot captures every bucket's state. When IncludeBodies is false the
// object and version bytes are left out, mirroring the persist default that
// keeps snapshot files small.
func (m *Mock) Snapshot(_ context.Context, o snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := storageSnapshot{Buckets: make(map[string]*bucketSnapshot, m.buckets.Len())}

	bodies := &snapshot.Bodies{Options: o}

	for name, bkt := range m.buckets.All() {
		snap.Buckets[name] = snapshotBucket(bkt, bodies)
	}

	return bodies.Frozen(snap), nil
}

func snapshotBucket(bkt *bucketData, bodies *snapshot.Bodies) *bucketSnapshot {
	bs := &bucketSnapshot{
		ID: bkt.ID, Name: bkt.Name, CompartmentID: bkt.CompartmentID, CreatedBy: bkt.CreatedBy,
		TimeCreated: bkt.TimeCreated, ETag: bkt.ETag, PublicAccessType: bkt.PublicAccessType,
		StorageTier: bkt.StorageTier, Versioning: bkt.Versioning, KMSKeyID: bkt.KMSKeyID,
		AutoTiering: bkt.AutoTiering, ObjectEventsEnabled: bkt.ObjectEventsEnabled,
		Metadata: bkt.Metadata, FreeformTags: bkt.FreeformTags, DefinedTags: bkt.DefinedTags,
		Lifecycle: bkt.lifecycle,
		Objects:   make(map[string]*objectSnapshot, bkt.objects.Len()),
	}

	for name, obj := range bkt.objects.All() {
		bs.Objects[name] = &objectSnapshot{
			Name: obj.Name, Body: bodies.Ref(obj.Data), Size: obj.Size,
			ContentType: obj.ContentType, ContentMD5: obj.ContentMD5, MultipartMD5: obj.MultipartMD5, ETag: obj.ETag,
			TimeCreated: obj.TimeCreated, TimeModified: obj.TimeModified,
			Metadata: obj.Metadata, StorageTier: obj.StorageTier, VersionID: obj.VersionID,
		}
	}

	snapshotVersions(bkt, bs, bodies)
	snapshotPARs(bkt, bs)
	snapshotRetention(bkt, bs)
	snapshotMultiparts(bkt, bs, bodies)

	return bs
}

func snapshotMultiparts(bkt *bucketData, bs *bucketSnapshot, bodies *snapshot.Bodies) {
	if bkt.multiparts.Len() == 0 {
		return
	}

	bs.Multiparts = make(map[string]*multipartSnapshot, bkt.multiparts.Len())

	for _, mp := range bkt.multiparts.All() {
		ms := &multipartSnapshot{
			Object: mp.object, ContentType: mp.contentType, Metadata: mp.metadata,
			StorageTier: mp.storageTier, TimeCreated: mp.timeCreated,
		}

		if bodies.IncludeBodies {
			ms.Parts = make(map[int]*snapshot.BodyRef, mp.parts.Len())

			for key, data := range mp.parts.All() {
				n, _ := strconv.Atoi(key) // partKey wrote it
				ms.Parts[n] = bodies.Ref(memstore.NewBody(data))
			}
		}

		bs.Multiparts[mp.id] = ms
	}
}

func snapshotVersions(bkt *bucketData, bs *bucketSnapshot, bodies *snapshot.Bodies) {
	if bkt.versions.Len() == 0 {
		return
	}

	bs.Versions = make(map[string][]*versionSnapshot, bkt.versions.Len())

	for name, chain := range bkt.versions.All() {
		out := make([]*versionSnapshot, 0, len(chain))

		for _, v := range chain {
			out = append(out, &versionSnapshot{
				VersionID: v.versionID, Body: bodies.Ref(v.data), Size: v.size,
				ContentType: v.contentType, ContentMD5: v.contentMD5, MultipartMD5: v.multipartMD5, ETag: v.etag,
				TimeModified: v.timeModified, Metadata: v.metadata,
				StorageTier: v.storageTier, DeleteMarker: v.deleteMarker,
			})
		}

		bs.Versions[name] = out
	}
}

func snapshotPARs(bkt *bucketData, bs *bucketSnapshot) {
	if bkt.pars.Len() == 0 {
		return
	}

	bs.PARs = make([]*parSnapshot, 0, bkt.pars.Len())

	for _, id := range slices.Sorted(slices.Values(bkt.pars.Keys())) {
		par, ok := bkt.pars.Get(id)
		if !ok {
			continue
		}

		ps := &parSnapshot{
			ID: par.ID, Name: par.Name, Bucket: par.Bucket, ObjectName: par.ObjectName,
			AccessType: par.AccessType, BucketListingAction: par.BucketListingAction,
			TimeCreated: par.TimeCreated, Token: par.token,
		}

		if !par.TimeExpires.IsZero() {
			ps.TimeExpires = par.TimeExpires.UTC().Format(timeFormat)
		}

		bs.PARs = append(bs.PARs, ps)
	}
}

func snapshotRetention(bkt *bucketData, bs *bucketSnapshot) {
	if bkt.retention.Len() == 0 {
		return
	}

	bs.Retention = make([]*retentionSnapshot, 0, bkt.retention.Len())

	for _, id := range slices.Sorted(slices.Values(bkt.retention.Keys())) {
		rule, ok := bkt.retention.Get(id)
		if !ok {
			continue
		}

		bs.Retention = append(bs.Retention, &retentionSnapshot{
			ID: rule.ID, DisplayName: rule.DisplayName, Duration: rule.Duration,
			TimeRuleLocked: rule.TimeRuleLocked, TimeCreated: rule.TimeCreated,
			TimeModified: rule.TimeModified, ETag: rule.ETag,
		})
	}
}

// Restore rebuilds every bucket under its original name, with its objects,
// version history, PARs, retention rules, lifecycle policy and uncommitted
// multipart uploads intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap storageSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("objectstorage: parse snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for name, bs := range snap.Buckets {
		bkt, err := m.restoreBucket(&seg, bs, m.namespace, memstore.WithCounter(m.writes))
		if err != nil {
			return fmt.Errorf("objectstorage: bucket %s: %w", name, err)
		}

		m.buckets.Set(name, bkt)
	}

	return nil
}

// oldRef is the reference an older build gave the bytes of an object version.
func (m *Mock) oldRef(bucket, key, version string) config.StorageRef {
	ref := m.engineRef(bucket, key)
	ref.Version = version

	return ref
}

func (m *Mock) restoreBucket(seg *snapshot.Segment, bs *bucketSnapshot, namespace string, counted memstore.Option) (*bucketData, error) {
	bkt := &bucketData{
		ID: bs.ID, Name: bs.Name, Namespace: namespace, CompartmentID: bs.CompartmentID,
		CreatedBy: bs.CreatedBy, TimeCreated: bs.TimeCreated, ETag: bs.ETag,
		PublicAccessType: bs.PublicAccessType, StorageTier: bs.StorageTier,
		Versioning: bs.Versioning, KMSKeyID: bs.KMSKeyID, AutoTiering: bs.AutoTiering,
		ObjectEventsEnabled: bs.ObjectEventsEnabled, Metadata: bs.Metadata,
		FreeformTags: bs.FreeformTags, DefinedTags: bs.DefinedTags,
		objects:    memstore.New[*objectData](counted),
		multiparts: memstore.New[*multipartUpload](counted),
		pars:       memstore.New[*parData](counted),
		retention:  memstore.New[*retentionRuleData](counted),
		versions:   memstore.New[[]*objectVersion](counted),
		lifecycle:  bs.Lifecycle,
	}

	for name, os := range bs.Objects {
		saved := &content{size: os.Size, md5: os.ContentMD5, multipartMD5: os.MultipartMD5}

		c, err := restoreContent(seg, os.Body, saved, m.oldRef(bs.Name, name, os.VersionID))
		if err != nil {
			return nil, fmt.Errorf("object %s: %w", name, err)
		}

		bkt.objects.Set(name, &objectData{
			Name: os.Name, Data: c.body, Size: c.size, ContentType: orDefault(os.ContentType, defaultContentType),
			ContentMD5: c.md5, MultipartMD5: c.multipartMD5, ETag: os.ETag, TimeCreated: os.TimeCreated,
			TimeModified: os.TimeModified, Metadata: os.Metadata,
			StorageTier: os.StorageTier, VersionID: os.VersionID,
		})
	}

	if err := m.restoreVersions(seg, bkt, bs); err != nil {
		return nil, err
	}

	restorePARs(bkt, bs)
	restoreRetention(bkt, bs)

	return bkt, restoreMultiparts(seg, bkt, bs, counted)
}

func restoreMultiparts(seg *snapshot.Segment, bkt *bucketData, bs *bucketSnapshot, counted memstore.Option) error {
	for id, ms := range bs.Multiparts {
		mp := &multipartUpload{
			id: id, object: ms.Object, contentType: orDefault(ms.ContentType, defaultContentType), metadata: ms.Metadata,
			storageTier: ms.StorageTier, parts: memstore.New[[]byte](counted), timeCreated: ms.TimeCreated,
		}

		for n, ref := range ms.Parts {
			body, omitted, err := seg.Body(*ref)
			if err != nil {
				return fmt.Errorf("upload %s part %d: %w", id, n, err)
			}

			if !omitted {
				mp.parts.Set(partKey(n), body.Bytes())
			}
		}

		bkt.multiparts.Set(id, mp)
	}

	return nil
}

// content is the bytes of a restored object with the values computed from them.
type content struct {
	body         memstore.Body
	size         int64
	md5          string
	multipartMD5 string
}

// restoreContent returns saved with the bytes ref names. An object whose bytes
// were left out of the snapshot comes back empty, with the MD5 of no bytes. at is
// where an older build, which saves no ref then, put the bytes in the
// StorageEngine.
func restoreContent(seg *snapshot.Segment, ref *snapshot.BodyRef, saved *content, at config.StorageRef) (content, error) {
	if ref == nil {
		if saved.size > 0 {
			saved.body = memstore.StoredBody(memstore.StoredRef(at), saved.size)
		}

		return *saved, nil
	}

	body, omitted, err := seg.Body(*ref)
	if omitted {
		return content{md5: contentMD5(nil)}, nil
	}

	saved.body, saved.size = body, body.Len()

	return *saved, err
}

func (m *Mock) restoreVersions(seg *snapshot.Segment, bkt *bucketData, bs *bucketSnapshot) error {
	for name, chain := range bs.Versions {
		out := make([]*objectVersion, 0, len(chain))

		for _, v := range chain {
			c, err := restoreContent(seg, v.Body, &content{size: v.Size, md5: v.ContentMD5, multipartMD5: v.MultipartMD5},
				m.oldRef(bs.Name, name, v.VersionID))
			if err != nil {
				return fmt.Errorf("object %s version %s: %w", name, v.VersionID, err)
			}

			out = append(out, &objectVersion{
				versionID: v.VersionID, data: c.body, size: c.size, contentType: orDefault(v.ContentType, defaultContentType),
				contentMD5: c.md5, multipartMD5: c.multipartMD5, etag: v.ETag, timeModified: v.TimeModified,
				metadata: v.Metadata, storageTier: v.StorageTier, deleteMarker: v.DeleteMarker,
			})
		}

		bkt.versions.Set(name, out)
	}

	return nil
}

func restorePARs(bkt *bucketData, bs *bucketSnapshot) {
	for _, ps := range bs.PARs {
		par := &parData{
			ID: ps.ID, Name: ps.Name, Bucket: ps.Bucket, ObjectName: ps.ObjectName,
			AccessType: ps.AccessType, BucketListingAction: ps.BucketListingAction,
			TimeCreated: ps.TimeCreated, token: ps.Token,
		}

		if ps.TimeExpires != "" {
			if t, err := time.Parse(timeFormat, ps.TimeExpires); err == nil {
				par.TimeExpires = t
			}
		}

		bkt.pars.Set(par.ID, par)
	}
}

func restoreRetention(bkt *bucketData, bs *bucketSnapshot) {
	for _, rs := range bs.Retention {
		bkt.retention.Set(rs.ID, &retentionRuleData{
			ID: rs.ID, DisplayName: rs.DisplayName, Duration: rs.Duration,
			TimeRuleLocked: rs.TimeRuleLocked, TimeCreated: rs.TimeCreated,
			TimeModified: rs.TimeModified, ETag: rs.ETag,
		})
	}
}
