// Package gcs provides an in-memory mock implementation of Google Cloud Storage.
package gcs

import (
	"cmp"
	"context"
	"crypto/md5" //nolint:gosec // GCS md5Hash is a content digest, not a security primitive
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	riamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

const (
	// etagGenerationTag and etagMetagenerationTag are the protobuf tags (field 1
	// and 2, varint) of the message a GCS object etag encodes.
	etagGenerationTag     = 0x08
	etagMetagenerationTag = 0x10

	gcsDefaultPresignExpiry = 15 * time.Minute
	gcsMaxPresignExpiry     = 7 * 24 * time.Hour
	gcsDefaultMaxKeys       = 1000
	gcsTimeFormat           = "2006-01-02T15:04:05Z"
	dimBucketName           = "bucket_name"
	gcsHoursPerDay          = 24
	gcsDefaultStorageClass  = "STANDARD"
)

// Compile-time check that Mock implements driver.Bucket and the GCS-specific
// optional capability.
var (
	_ driver.Bucket        = (*Mock)(nil)
	_ driver.GCSExtensions = (*Mock)(nil)
)

type gcsObject struct {
	Key                string
	Data               memstore.Body //clonegen:share
	Size               int64
	ContentType        string
	LastModified       string
	Created            string
	Metadata           map[string]string
	Tags               map[string]string
	Generation         int64
	Metageneration     int64
	MD5                string
	CRC32C             string
	CacheControl       string
	ContentEncoding    string
	ContentDisposition string
	ContentLanguage    string
	StorageClass       string
	// TemporaryHold / EventBasedHold are the object's WORM holds. While either is
	// set the object cannot be deleted or overwritten regardless of retention.
	TemporaryHold  bool
	EventBasedHold bool
	// RetentionRef is the RFC3339 instant from which the bucket retention period
	// is measured for this object. It starts at Created and is reset to "now" when
	// an eventBasedHold is released, restarting the retention clock. Empty falls
	// back to Created.
	RetentionRef string
	// ACL is the object's legacy access-control list, snapshotted from the
	// bucket's default object ACL when the generation is written.
	ACL []aclEntry
	// ComponentCount is the number of non-composite objects in a composite.
	ComponentCount int
	// CustomerKeySHA256 identifies the customer-supplied key, if any.
	CustomerKeySHA256 string
	// RetentionMode / RetainUntil are the object's own retention configuration.
	RetentionMode string
	RetainUntil   string
	// SoftDeleteTime / HardDeleteTime are set on soft-deleted generations.
	SoftDeleteTime string
	HardDeleteTime string
	// Deleted is the RFC3339 instant this generation became noncurrent (archived
	// on overwrite, or archived by a live delete on a versioning-enabled bucket).
	// Empty for the live generation.
	Deleted string
}

type gcsMultipartUpload struct {
	id          string
	key         string
	contentType string
	// parts holds each part's bytes keyed by partKey: the SDK uploader sends
	// parts concurrently while ListParts/CompleteMultipartUpload read them.
	parts     *memstore.Store[[]byte] //clonegen:share
	createdAt string
}

// bucketMeta is a stored bucket. Its own fields never change after create;
// everything that does lives behind the stores and cells, which every clone
// shares. A writer of an object holds it (Mock.objectOps), so a precondition
// check and the write it guards are one step, and takes the bucket's record
// lock (lockWrites) while it moves records between objects, versions and
// softDeleted.
type bucketMeta struct {
	Name   string
	Region string
	// Project owns the bucket. Bucket names are global across projects, so the
	// store stays keyed by name and only buckets.list filters on the owner.
	Project    string
	CreatedAt  string
	objects    *memstore.Store[*gcsObject]          //clonegen:share
	multiparts *memstore.Store[*gcsMultipartUpload] //clonegen:share
	settings   *memstore.Cell[*bucketSettings]      //clonegen:share
	// versions holds archived (non-current) object generations keyed by object
	// key, oldest-first, populated on overwrite when versioning is enabled.
	versions *memstore.Store[[]*gcsObject] //clonegen:share
	// softDeleted holds the soft-deleted generations per key.
	softDeleted *memstore.Store[[]*gcsObject] //clonegen:share
	// softExpiry is the earliest hardDeleteTime in softDeleted, zero when there
	// is none, so a write only sweeps once something has expired.
	softExpiry *memstore.Cell[time.Time] //clonegen:share
}

// bucketSettings is everything a bucket patch changes. The configuration
// documents are replaced, never edited in place, so clones share them.
type bucketSettings struct {
	versioning bool
	// versioningSet records whether versioning has ever been explicitly
	// configured, so the GCS wire layer can return {enabled:false} for a bucket
	// that was disabled versus omitting the field for one never configured.
	versioningSet  bool
	lifecycle      *driver.LifecycleConfig  //clonegen:share
	policy         *driver.BucketPolicy     //clonegen:share
	corsConfig     *driver.CORSConfig       //clonegen:share
	encryption     *driver.EncryptionConfig //clonegen:share
	tags           map[string]string
	location       string
	storageClass   string
	metageneration int64
	updated        string
	iamPolicy      []byte //clonegen:share
	// ublaEnabled / ublaLockedTime / publicAccessPrevention hold the bucket's
	// iamConfiguration (Uniform Bucket-Level Access + Public Access Prevention).
	// ublaLockedTime is stamped when UBLA is enabled and cleared when disabled,
	// mirroring the 90-day lock window real GCS reports.
	ublaEnabled            bool
	ublaLockedTime         string
	publicAccessPrevention string
	// retentionPeriod / retentionEffectiveTime / retentionLocked hold the bucket
	// retention policy (WORM). A period > 0 means objects cannot be deleted or
	// overwritten until (now - object.RetentionRef) >= period. retentionLocked
	// makes the policy permanent: it can then only be increased, never shortened
	// or removed.
	retentionPeriod        int64
	retentionEffectiveTime string
	retentionLocked        bool
	// gcsLifecycleRaw is the bucket's lifecycle configuration stored verbatim as
	// GCS JSON ({"rule":[...]}), preserving every rule condition the wire layer
	// received. It is the authoritative source for EvaluateLifecycle and
	// ApplyLifecycleGCS; lifecycle (the portable subset) mirrors its age rules.
	gcsLifecycleRaw []byte //clonegen:share
	// notifications holds the bucket's Pub/Sub notification configs keyed by
	// their minted numeric id, lazily created on first insert.
	notifications map[string]driver.GCSNotificationConfig
	// acl / defaultObjectACL are the bucket's legacy ACL and the default ACL
	// stamped on new objects. A new bucket starts with projectPrivate.
	acl              []aclEntry
	defaultObjectACL []aclEntry
	// softDeleteSeconds is the soft delete retention (0 disables it).
	softDeleteSeconds   int64
	softDeleteEffective string
	// objectRetention reports whether objects may carry retention configs.
	objectRetention       bool
	defaultEventBasedHold bool
	// extras holds bucket settings stored verbatim (website, logging, ...).
	extras map[string]json.RawMessage
}

// writeStripes is how many locks the buckets' writers share.
const writeStripes = 64

// Mock is an in-memory mock implementation of Google Cloud Storage.
type Mock struct {
	buckets *memstore.Store[*bucketMeta]

	// objectOps holds an object while it is written, copied or deleted, so its
	// precondition check, its bytes in a storage engine and its record change as
	// one step while other objects stay available.
	objectOps idempotency.Keys

	opts       *config.Options
	monitoring mondriver.Monitoring
	// publisher and receivers get the object events; see notifications.go.
	publisher EventPublisher
	receivers []EventReceiver
	// gen is the source of unique, monotonically increasing object generations.
	gen atomic.Int64
	// notifGen is the source of unique, monotonically increasing notification
	// config ids (numeric strings, as real GCS mints).
	notifGen atomic.Int64
	// hmacKeys holds project-scoped service-account HMAC keys keyed by access id
	// (Projects.hmacKeys). Lazily created in New so the store is always non-nil.
	hmacKeys *memstore.Store[*hmacKeyRecord]
	// projectNumbers answers a project's number; see project_number.go.
	projectNumbers func(project string) string
	// resumables holds the open resumable upload sessions.
	resumables resumableUploads
	// writeMu serializes the changes to a bucket's live, noncurrent and
	// soft-deleted records, so a generation moves between them in one step; a
	// bucket always hashes to the same stripe. It is taken after objectOps, one
	// stripe at a time, and never held during storage engine I/O.
	writeMu [writeStripes]sync.Mutex
}

// lockWrites takes the bucket's record lock and returns its unlock.
func (m *Mock) lockWrites(bucket string) (unlock func()) {
	mu := &m.writeMu[crc32.ChecksumIEEE([]byte(bucket))%writeStripes]
	mu.Lock()

	return mu.Unlock
}

// editSettings changes a bucket's settings as one step. A failing fn leaves
// them as they were.
func (m *Mock) editSettings(bucket string, fn func(*bucketSettings) error) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	return bkt.settings.Mutate(func(p **bucketSettings) error { return fn(*p) })
}

// settingsOf returns a bucket's current settings, shared and read-only.
func (m *Mock) settingsOf(bucket string) (*bucketSettings, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	return bkt.settings.Load(), nil
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{
		{
			Namespace:  "storage.googleapis.com",
			MetricName: metricName,
			Value:      value,
			Unit:       metricUnit(metricName),
			Dimensions: dims,
			Timestamp:  m.opts.Clock.Now(),
		},
	})
}

// metricUnit is the Cloud Monitoring unit of a storage metric. The network
// byte counts are in bytes ("By"). api/request_count is unit "1".
func metricUnit(name string) string {
	if strings.HasPrefix(name, "network/") {
		return "By"
	}

	return "1"
}

// New creates a new GCS mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		buckets:  memstore.New[*bucketMeta](),
		opts:     opts,
		hmacKeys: memstore.New[*hmacKeyRecord](),
	}
}

func (m *Mock) CreateBucket(ctx context.Context, name string) error {
	if err := validateBucketName(name); err != nil {
		return err
	}

	if m.buckets.Has(name) {
		return cerrors.Newf(cerrors.AlreadyExists, "bucket %q already exists", name)
	}

	now := m.opts.Clock.Now().UTC().Format(gcsTimeFormat)

	project := scope.ProjectOr(ctx, m.opts.ProjectID)
	number := m.projectNumber(project)

	bkt := newBucketMeta(&bucketSettings{
		metageneration:      1,
		updated:             now,
		acl:                 projectPrivateACL(number),
		defaultObjectACL:    projectPrivateACL(number),
		softDeleteSeconds:   defaultSoftDeleteSeconds,
		softDeleteEffective: now,
	})
	bkt.Name, bkt.Region, bkt.CreatedAt = name, m.opts.Region, now
	bkt.Project = project

	m.buckets.Set(name, bkt)

	return nil
}

// newBucketMeta returns an unnamed bucket without objects.
func newBucketMeta(settings *bucketSettings) *bucketMeta {
	return &bucketMeta{
		objects:     memstore.New[*gcsObject](),
		multiparts:  memstore.New[*gcsMultipartUpload](),
		settings:    memstore.NewCell(settings),
		versions:    memstore.New[[]*gcsObject](),
		softDeleted: memstore.New[[]*gcsObject](),
		softExpiry:  memstore.NewCell(time.Time{}),
	}
}

// objectETag derives GCS's opaque object etag: the base64 of a protobuf
// message holding the generation (field 1) and metageneration (field 2), so it
// changes on every data write and every metadata update, e.g. "CJ...EAE=".
func objectETag(generation, metageneration int64) string {
	buf := []byte{etagGenerationTag}
	buf = binary.AppendUvarint(buf, uint64(generation)) //nolint:gosec // generations are positive counters
	buf = append(buf, etagMetagenerationTag)
	buf = binary.AppendUvarint(buf, uint64(metageneration)) //nolint:gosec // metagenerations are positive counters

	return base64.StdEncoding.EncodeToString(buf)
}

// checksums returns the base64-encoded MD5 (GCS md5Hash) and big-endian CRC32C
// (Castagnoli, GCS crc32c) of data.
func checksums(data []byte) (md5b64, crc32cb64 string) {
	sum := md5.Sum(data) //nolint:gosec // GCS md5Hash is a content digest, not security
	md5b64 = base64.StdEncoding.EncodeToString(sum[:])

	crc := crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli))

	var b [crc32.Size]byte

	binary.BigEndian.PutUint32(b[:], crc)
	crc32cb64 = base64.StdEncoding.EncodeToString(b[:])

	return md5b64, crc32cb64
}

// objectChecksums is checksums for a stored object; a composite object keeps
// only its crc32c.
func objectChecksums(data []byte, composite bool) (md5b64, crc32cb64 string) {
	md5b64, crc32cb64 = checksums(data)
	if composite {
		md5b64 = ""
	}

	return md5b64, crc32cb64
}

// toInfo projects a stored object into the driver's ObjectInfo, with its own
// copy of the metadata.
func toInfo(o *gcsObject) driver.ObjectInfo {
	return driver.ObjectInfo{
		Key: o.Key, Size: o.Size, ContentType: o.ContentType, ETag: objectETag(o.Generation, o.Metageneration),
		LastModified: o.LastModified, Created: o.Created, Metadata: maps.Clone(o.Metadata),
		Generation: o.Generation, Metageneration: o.Metageneration,
		MD5: o.MD5, CRC32C: o.CRC32C,
		CacheControl: o.CacheControl, ContentEncoding: o.ContentEncoding,
		ContentDisposition: o.ContentDisposition, ContentLanguage: o.ContentLanguage,
		StorageClass:  o.StorageClass,
		TemporaryHold: o.TemporaryHold, EventBasedHold: o.EventBasedHold,
		Deleted:        o.Deleted,
		ComponentCount: o.ComponentCount, CustomerKeySHA256: o.CustomerKeySHA256,
		RetentionMode: o.RetentionMode, RetainUntilTime: o.RetainUntil,
		SoftDeleteTime: o.SoftDeleteTime, HardDeleteTime: o.HardDeleteTime,
	}
}

func (m *Mock) DeleteBucket(ctx context.Context, name string) error {
	bkt, ok := m.buckets.Get(name)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", name)
	}

	// Real GCS also refuses to delete a bucket that still holds noncurrent
	// versions, with a 409 not-empty.
	if bkt.objects.Len() > 0 || bkt.versions.Len() > 0 {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonNotEmpty, "The bucket you tried to delete was not empty.")
	}

	m.buckets.Delete(name)

	for _, chain := range bkt.softDeleted.All() {
		storageengine.Retire(ctx, m.opts.StorageEngine, bodiesOf(chain)...)
	}

	return nil
}

// BucketProject returns the project that owns bucket name.
func (m *Mock) BucketProject(_ context.Context, name string) (string, error) {
	bkt, ok := m.buckets.Get(name)
	if !ok {
		return "", cerrors.Newf(cerrors.NotFound, "bucket %q not found", name)
	}

	return bkt.Project, nil
}

// ListBuckets lists every bucket in every project. Bucket names are global, so
// the GCS wire layer filters buckets.list by owner through BucketProject.
func (m *Mock) ListBuckets(_ context.Context) ([]driver.BucketInfo, error) {
	keys := m.buckets.Keys()
	sort.Strings(keys)

	result := make([]driver.BucketInfo, 0, len(keys))

	for _, k := range keys {
		bkt, ok := m.buckets.Get(k)
		if !ok {
			continue
		}

		result = append(result, driver.BucketInfo{
			Name:      bkt.Name,
			Region:    bkt.Region,
			CreatedAt: bkt.CreatedAt,
		})
	}

	return result, nil
}

// objectOp is the objectOps key of an object; a bucket name has no slash.
func objectOp(bucket, key string) string { return bucket + "/" + key }

func (m *Mock) PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string) error {
	_, err := m.putObject(ctx, bucket, key, data, contentType, metadata, nil, driver.GCSPrecondition{})

	return err
}

// PutObjectInProject is PutObject into a bucket of project. The owner is checked
// on the bucket that takes the write, so one recreated by another project in the
// meantime gets nothing.
//
//cloudemu:name PutObject
func (m *Mock) PutObjectInProject(
	ctx context.Context, project, bucket, key string, data []byte, contentType string, metadata map[string]string,
) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	if bkt.Project != "" && bkt.Project != project {
		return cerrors.Newf(cerrors.PermissionDenied, "bucket %s belongs to another project", bucket)
	}

	w := objectWrite{data: data, contentType: contentType, metadata: metadata}
	_, err := m.storeIn(ctx, bkt, bucket, key, &w)

	return err
}

// putObject is the shared write path behind PutObject and PutObjectGCS. It
// evaluates any preconditions, archives the current generation when versioning
// is enabled, mints a fresh generation, and returns the stored object's info. A
// non-nil attrs persists the insert-time system properties.
func (m *Mock) putObject(
	ctx context.Context, bucket, key string, data []byte, contentType string,
	metadata map[string]string, attrs *driver.GCSObjectAttrs, pre driver.GCSPrecondition,
) (*driver.ObjectInfo, error) {
	if err := validateNewObject(key, attrs); err != nil {
		return nil, err
	}

	return m.storeObject(ctx, bucket, key, data, contentType, metadata, attrs, pre, 0)
}

// storeObject writes a new object generation. A composite object (components >
// 0, the result of compose) carries a crc32c but no md5Hash, as in real GCS.
func (m *Mock) storeObject(
	ctx context.Context, bucket, key string, data []byte, contentType string,
	metadata map[string]string, attrs *driver.GCSObjectAttrs, pre driver.GCSPrecondition, components int,
) (*driver.ObjectInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	w := objectWrite{data: data, contentType: contentType, metadata: metadata, pre: pre, components: components}
	if attrs != nil {
		w.attrs = *attrs
	}

	if err := verifyChecksums(data, w.attrs.ExpectedMD5, w.attrs.ExpectedCRC32C); err != nil {
		return nil, err
	}

	return m.storeIn(ctx, bkt, bucket, key, &w)
}

// storeIn writes one object generation into bkt, the bucket named bucket.
func (m *Mock) storeIn(
	ctx context.Context, bkt *bucketMeta, bucket, key string, w *objectWrite,
) (*driver.ObjectInfo, error) {
	info, changes, err := m.writeObject(ctx, bkt, key, w)
	if err != nil {
		return nil, err
	}

	m.emit(ctx, bucket, changes...)

	dims := map[string]string{dimBucketName: bucket}
	m.emitMetric(ctx, "api/request_count", 1, dims)
	m.emitMetric(ctx, "network/received_bytes_count", float64(len(w.data)), dims)

	return info, nil
}

// objectWrite is one object generation to be written.
type objectWrite struct {
	data        []byte
	contentType string
	metadata    map[string]string
	attrs       driver.GCSObjectAttrs
	pre         driver.GCSPrecondition
	components  int
}

// writeObject stores a new generation of key while it holds the object.
func (m *Mock) writeObject(
	ctx context.Context, bkt *bucketMeta, key string, w *objectWrite,
) (*driver.ObjectInfo, []objectChange, error) {
	named := m.buildNamedACL(bkt, &w.attrs)

	release := m.objectOps.HoldKeys(ctx, objectOp(bkt.Name, key))
	defer release()

	current, exists, err := m.checkWrite(bkt, key, w.pre, &w.attrs)
	if err != nil {
		return nil, nil, err
	}

	replaced, err := m.prepareReplace(bkt, current, exists)
	if err != nil {
		return nil, nil, err
	}

	objACL, err := m.newObjectACL(bkt, &w.attrs, named)
	if err != nil {
		return nil, nil, err
	}

	metaCopy := make(map[string]string, len(w.metadata))
	maps.Copy(metaCopy, w.metadata)

	body, err := m.newBody(ctx, bkt, key, w.data, w.contentType, metaCopy)
	if err != nil {
		return nil, nil, err
	}

	now := m.opts.Clock.Now().UTC().Format(gcsTimeFormat)

	md5b64, crc32cb64 := objectChecksums(w.data, w.components > 0)

	obj := &gcsObject{
		Key:                key,
		Data:               body,
		Size:               int64(len(w.data)),
		ContentType:        w.contentType,
		LastModified:       now,
		Created:            now,
		RetentionRef:       now,
		Metadata:           metaCopy,
		Generation:         m.gen.Add(1),
		Metageneration:     1,
		MD5:                md5b64,
		CRC32C:             crc32cb64,
		CacheControl:       w.attrs.CacheControl,
		ContentEncoding:    w.attrs.ContentEncoding,
		ContentDisposition: w.attrs.ContentDisposition,
		ContentLanguage:    w.attrs.ContentLanguage,
		StorageClass:       defaultObjectStorageClass(bkt, w.attrs.StorageClass),
		ACL:                objACL,
		ComponentCount:     w.components,
		CustomerKeySHA256:  w.attrs.CustomerKeySHA256,
		TemporaryHold:      w.attrs.TemporaryHold,
		EventBasedHold:     requestedHold(bkt, w.attrs.EventBasedHold),
	}

	if r := w.attrs.Retention; r != nil {
		obj.RetentionMode, obj.RetainUntil = r.Mode, r.RetainUntilTime
	}

	changes := m.replaceObject(ctx, bkt, obj, replaced, now)

	info := toInfo(obj)
	info.RetentionExpiration = retentionExpiration(bkt, obj)

	return &info, changes, nil
}

// checkWrite returns the live object under key after evaluating the write's
// preconditions. A bad retention is rejected here, before any bytes reach the
// storage engine. The caller holds the object's key.
func (m *Mock) checkWrite(
	bkt *bucketMeta, key string, pre driver.GCSPrecondition, attrs *driver.GCSObjectAttrs,
) (current *gcsObject, exists bool, err error) {
	current, exists = bkt.objects.Get(key)
	if err := checkPrecondition(pre, current, exists); err != nil {
		return nil, false, err
	}

	if attrs.Retention != nil {
		if err := m.checkRetention(bkt, requestedHold(bkt, attrs.EventBasedHold), attrs.Retention); err != nil {
			return nil, false, err
		}
	}

	return current, exists, nil
}

// checkPrecondition evaluates GCS write preconditions against the object
// currently stored under the key, returning driver.GCSReasonConditionNotMet when
// a condition is not met.
func checkPrecondition(pre driver.GCSPrecondition, current *gcsObject, exists bool) error {
	var gen, metagen int64
	if exists {
		gen, metagen = current.Generation, current.Metageneration
	}

	if err := checkGenerationMatch(pre.IfGenerationMatch, gen, exists); err != nil {
		return err
	}

	if err := checkGenerationNotMatch(pre.IfGenerationNotMatch, gen, exists); err != nil {
		return err
	}

	return checkMetagenerationConditions(pre, metagen, exists)
}

func checkGenerationMatch(want *int64, gen int64, exists bool) error {
	if want == nil {
		return nil
	}

	if (*want == 0 && exists) || (*want != 0 && (!exists || gen != *want)) {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, "conditionNotMet: ifGenerationMatch")
	}

	return nil
}

func checkGenerationNotMatch(want *int64, gen int64, exists bool) error {
	if want == nil {
		return nil
	}

	if (*want == 0 && !exists) || (exists && gen == *want) {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, "conditionNotMet: ifGenerationNotMatch")
	}

	return nil
}

func checkMetagenerationConditions(pre driver.GCSPrecondition, metagen int64, exists bool) error {
	if want := pre.IfMetagenerationMatch; want != nil && (!exists || metagen != *want) {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, "conditionNotMet: ifMetagenerationMatch")
	}

	if want := pre.IfMetagenerationNotMatch; want != nil && exists && metagen == *want {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet,
			"conditionNotMet: ifMetagenerationNotMatch")
	}

	return nil
}

// archiveVersion keeps a replaced generation of a versioned bucket, so a
// versions=true listing can still surface it. deletedAt stamps the generation's
// GCS timeDeleted (the instant it became noncurrent), the same way real GCS
// reports when a version was superseded or explicitly deleted. The caller holds
// the record lock.
func archiveVersion(bkt *bucketMeta, key string, replaced *gcsObject, deletedAt string) {
	gone := replaced.Clone()
	gone.Deleted = deletedAt

	appendGeneration(bkt.versions, key, gone)
}

// appendGeneration adds obj to key's chain. A chain is append-only: a removal
// builds a new one, so a reader's chain never changes under it. The caller
// holds the record lock.
func appendGeneration(chains *memstore.Store[[]*gcsObject], key string, obj *gcsObject) {
	if !chains.Update(key, func(chain []*gcsObject) []*gcsObject { return append(chain, obj) }) {
		chains.Set(key, []*gcsObject{obj})
	}
}

// defaultObjectStorageClass resolves an object's storage class: the explicit
// class when supplied, else the bucket's default class, else STANDARD.
func defaultObjectStorageClass(bkt *bucketMeta, explicit string) string {
	if explicit != "" {
		return strings.ToUpper(explicit)
	}

	if class := bkt.settings.Load().storageClass; class != "" {
		return class
	}

	return gcsDefaultStorageClass
}

// errNoSuchBucket is the error of an object read from a missing bucket.
func errNoSuchBucket(bucket string) error {
	return cerrors.NewReasonf(cerrors.NotFound, driver.GCSReasonNoSuchBucket, "bucket %q not found", bucket)
}

func (m *Mock) GetObject(ctx context.Context, bucket, key string) (*driver.Object, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, errNoSuchBucket(bucket)
	}

	obj, dataCopy, err := m.readGeneration(ctx, bkt, key, nil)
	if err != nil {
		return nil, err
	}

	dims := map[string]string{dimBucketName: bucket}
	m.emitMetric(ctx, "api/request_count", 1, dims)
	m.emitMetric(ctx, "network/sent_bytes_count", float64(obj.Size), dims)

	return &driver.Object{
		Info: toInfo(obj),
		Data: dataCopy,
	}, nil
}

// engineRef addresses the bytes of the bucket's object key in the storage
// engine, under the project that owns the bucket.
func (b *bucketMeta) engineRef(key string) config.StorageRef {
	return config.StorageRef{Namespace: "gcp/gcs/" + b.Project, Bucket: b.Name, Key: key}
}

// newBody returns the body of a generation about to be stored, in the storage
// engine when one is configured.
func (m *Mock) newBody(
	ctx context.Context, bkt *bucketMeta, key string, data []byte, contentType string, metadata map[string]string,
) (memstore.Body, error) {
	ref := bkt.engineRef(key)

	return storageengine.Store(ctx, m.opts.StorageEngine, config.StorageObject{
		Namespace: ref.Namespace, Bucket: ref.Bucket, Key: ref.Key, Data: data, ContentType: contentType, Metadata: metadata,
	})
}

// objectBytes returns a copy of the bytes of obj.
func (m *Mock) objectBytes(ctx context.Context, obj *gcsObject) ([]byte, error) {
	return storageengine.Load(ctx, m.opts.StorageEngine, obj.Data)
}

// readGeneration returns a generation of key, the live one when generation is
// nil, and its bytes.
func (m *Mock) readGeneration(ctx context.Context, bkt *bucketMeta, key string, generation *int64) (*gcsObject, []byte, error) {
	return storageengine.Read(ctx, m.opts.StorageEngine, func() (*gcsObject, memstore.Body, error) {
		obj, ok := findGeneration(bkt, key, generation)
		if !ok {
			return nil, memstore.Body{}, cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bkt.Name)
		}

		return obj, obj.Data, nil
	})
}

func (m *Mock) DeleteObject(ctx context.Context, bucket, key string) error {
	return m.deleteObject(ctx, bucket, key, nil, driver.GCSPrecondition{})
}

// deleteObject is the shared delete path. Preconditions are evaluated against
// the generation being deleted (the live object when none is given). A
// generation-addressed delete is always permanent; a live delete on a
// versioning-enabled bucket archives the current generation as noncurrent
// instead of removing it.
func (m *Mock) deleteObject(ctx context.Context, bucket, key string, generation *int64, pre driver.GCSPrecondition) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	gone, err := m.removeObject(ctx, bkt, key, generation, pre)
	if err != nil {
		return err
	}

	m.emit(ctx, bucket, gone)

	m.emitMetric(ctx, "api/request_count", 1, map[string]string{dimBucketName: bucket})

	return nil
}

// removeObject is deleteObject while it holds the object. It
// returns the event of the generation that went.
func (m *Mock) removeObject(
	ctx context.Context, bkt *bucketMeta, key string, generation *int64, pre driver.GCSPrecondition,
) (objectChange, error) {
	release := m.objectOps.HoldKeys(ctx, objectOp(bkt.Name, key))
	defer release()

	current, exists := bkt.objects.Get(key)

	if err := checkDeletePrecondition(bkt, key, generation, pre); err != nil {
		return objectChange{}, err
	}

	if generation != nil {
		gone, err := m.deleteGeneration(ctx, bkt, key, *generation, current, exists)
		if err != nil {
			return objectChange{}, err
		}

		return m.change(bkt, eventDelete, gone, nil), nil
	}

	if !exists {
		return objectChange{}, cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bkt.Name)
	}

	versioning := bkt.settings.Load().versioning

	// A retained-or-held live object cannot be deleted (WORM). On a versioned
	// bucket a live delete only makes it noncurrent, which object retention
	// allows.
	if err := m.objectImmutable(bkt, current, versioning); err != nil {
		return objectChange{}, err
	}

	// Versioning-enabled live delete archives the current generation (it becomes
	// noncurrent): real GCS retains it, listable via versions=true.
	if versioning {
		unlock := m.lockWrites(bkt.Name)
		defer unlock()

		archiveVersion(bkt, key, current, m.opts.Clock.Now().UTC().Format(gcsTimeFormat))
		bkt.objects.Delete(key)

		return m.change(bkt, eventArchive, current, nil), nil
	}

	m.deleteLive(ctx, bkt, current)

	return m.change(bkt, eventDelete, current, nil), nil
}

// checkDeletePrecondition evaluates a delete's preconditions against the
// generation it targets. A zero ifGenerationMatch or ifGenerationNotMatch asks
// whether a live version exists, so it always looks at the live object.
func checkDeletePrecondition(bkt *bucketMeta, key string, generation *int64, pre driver.GCSPrecondition) error {
	live, liveExists := bkt.objects.Get(key)
	if generation == nil {
		return checkPrecondition(pre, live, liveExists)
	}

	var livePre driver.GCSPrecondition

	if want := pre.IfGenerationMatch; want != nil && *want == 0 {
		livePre.IfGenerationMatch, pre.IfGenerationMatch = want, nil
	}

	if want := pre.IfGenerationNotMatch; want != nil && *want == 0 {
		livePre.IfGenerationNotMatch, pre.IfGenerationNotMatch = want, nil
	}

	if err := checkPrecondition(livePre, live, liveExists); err != nil {
		return err
	}

	target, exists := findGeneration(bkt, key, generation)

	return checkPrecondition(pre, target, exists)
}

// DeleteObjectGCS deletes an object honoring pre and optional generation
// addressing.
func (m *Mock) DeleteObjectGCS(ctx context.Context, bucket, key string, generation *int64, pre driver.GCSPrecondition) error {
	return m.deleteObject(ctx, bucket, key, generation, pre)
}

// deleteGeneration permanently removes one specific generation (live or
// archived) of a key. Deletions addressed by generation are never archived. The
// caller holds the object. It returns the generation.
func (m *Mock) deleteGeneration(
	ctx context.Context, bkt *bucketMeta, key string, gen int64, current *gcsObject, liveExists bool,
) (*gcsObject, error) {
	if liveExists && current.Generation == gen {
		if err := m.objectImmutable(bkt, current, false); err != nil {
			return nil, err
		}

		m.deleteLive(ctx, bkt, current)

		return current, nil
	}

	gone, bodies, err := m.deleteVersion(bkt, key, gen)
	storageengine.Retire(ctx, m.opts.StorageEngine, bodies...)

	return gone, err
}

// deleteVersion removes one noncurrent generation of key. It returns the
// generation and the bodies nothing uses any more.
func (m *Mock) deleteVersion(bkt *bucketMeta, key string, gen int64) (*gcsObject, []memstore.Body, error) {
	unlock := m.lockWrites(bkt.Name)
	defer unlock()

	versions, _ := bkt.versions.Get(key)

	i := slices.IndexFunc(versions, func(v *gcsObject) bool { return v.Generation == gen })
	if i < 0 {
		return nil, nil, cerrors.Newf(cerrors.NotFound, "object %q generation %d not found in bucket %q", key, gen, bkt.Name)
	}

	if err := m.objectImmutable(bkt, versions[i], false); err != nil {
		return nil, nil, err
	}

	gone := versions[i]
	bodies := m.softDelete(bkt, gone)
	setChain(bkt.versions, key, slices.Concat(versions[:i], versions[i+1:]))

	return gone, bodies, nil
}

// setChain replaces key's chain; an empty one is removed.
func setChain(chains *memstore.Store[[]*gcsObject], key string, chain []*gcsObject) {
	if len(chain) == 0 {
		chains.Delete(key)
		return
	}

	chains.Set(key, chain)
}

// GetObjectGCS returns an object's bytes+info, selecting a specific generation
// when generation is non-nil (else the live object).
func (m *Mock) GetObjectGCS(ctx context.Context, bucket, key string, generation *int64) (*driver.Object, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, errNoSuchBucket(bucket)
	}

	obj, dataCopy, err := m.readGeneration(ctx, bkt, key, generation)
	if err != nil {
		return nil, err
	}

	dims := map[string]string{dimBucketName: bucket}
	m.emitMetric(ctx, "api/request_count", 1, dims)
	m.emitMetric(ctx, "network/sent_bytes_count", float64(obj.Size), dims)

	info := toInfo(obj)
	info.RetentionExpiration = retentionExpiration(bkt, obj)

	return &driver.Object{Info: info, Data: dataCopy}, nil
}

// HeadMediaGCS keeps direct media HEAD distinct from JSON metadata reads.
//
//cloudemu:name HeadObject
func (m *Mock) HeadMediaGCS(ctx context.Context, bucket, key string, generation *int64) (*driver.ObjectInfo, error) {
	return m.HeadObjectGCS(ctx, bucket, key, generation)
}

// HeadObjectGCS returns an object's info, selecting a specific generation when
// generation is non-nil (else the live object).
func (m *Mock) HeadObjectGCS(_ context.Context, bucket, key string, generation *int64) (*driver.ObjectInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, errNoSuchBucket(bucket)
	}

	obj, ok := findGeneration(bkt, key, generation)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bucket)
	}

	info := toInfo(obj)
	info.RetentionExpiration = retentionExpiration(bkt, obj)

	return &info, nil
}

// findGeneration resolves a key to its live object (generation nil, or matching
// the live generation) or an archived generation.
func findGeneration(bkt *bucketMeta, key string, generation *int64) (*gcsObject, bool) {
	current, exists := bkt.objects.Get(key)
	if generation == nil {
		return current, exists
	}

	if exists && current.Generation == *generation {
		return current, true
	}

	versions, _ := bkt.versions.Get(key)

	for _, v := range versions {
		if v.Generation == *generation {
			return v, true
		}
	}

	return nil, false
}

func (m *Mock) HeadObject(_ context.Context, bucket, key string) (*driver.ObjectInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, errNoSuchBucket(bucket)
	}

	obj, ok := bkt.objects.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bucket)
	}

	info := toInfo(obj)

	return &info, nil
}

func (m *Mock) CopyObject(ctx context.Context, dstBucket, dstKey string, src driver.CopySource) error {
	if err := validateObjectName(dstKey); err != nil {
		return err
	}

	// Both objects are held: the source's bytes must not change between reading
	// its metadata and the storage engine copying them.
	release := m.objectOps.HoldKeys(ctx, objectOp(dstBucket, dstKey), objectOp(src.Bucket, src.Key))
	defer release()

	srcBkt, ok := m.buckets.Get(src.Bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "source bucket %q not found", src.Bucket)
	}

	srcObj, ok := srcBkt.objects.Get(src.Key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "source object %q not found", src.Key)
	}

	dstBkt, ok := m.buckets.Get(dstBucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "destination bucket %q not found", dstBucket)
	}

	changes, err := m.writeCopy(ctx, dstBkt, dstKey, srcObj)
	if err != nil {
		return err
	}

	release()

	m.emit(ctx, dstBucket, changes...)

	dims := map[string]string{dimBucketName: dstBucket}
	m.emitMetric(ctx, "api/request_count", 1, dims)

	return nil
}

// writeCopy stores a copy of srcObj as a new generation of dstKey. The caller
// holds both objects.
func (m *Mock) writeCopy(ctx context.Context, dstBkt *bucketMeta, dstKey string, srcObj *gcsObject) ([]objectChange, error) {
	dstCurrent, dstExists := dstBkt.objects.Get(dstKey)

	replaced, err := m.prepareReplace(dstBkt, dstCurrent, dstExists)
	if err != nil {
		return nil, err
	}

	meta := make(map[string]string, len(srcObj.Metadata))
	maps.Copy(meta, srcObj.Metadata)

	copyNow := m.opts.Clock.Now().UTC().Format(gcsTimeFormat)

	dstACL, err := m.newObjectACL(dstBkt, &driver.GCSObjectAttrs{}, namedACL{})
	if err != nil {
		return nil, err
	}

	body, err := storageengine.Copy(ctx, m.opts.StorageEngine, dstBkt.engineRef(dstKey), srcObj.Data)
	if err != nil {
		return nil, err
	}

	return m.replaceObject(ctx, dstBkt, &gcsObject{
		Key: dstKey, Data: body, Size: srcObj.Size, ContentType: srcObj.ContentType,
		LastModified: copyNow, Created: copyNow, RetentionRef: copyNow,
		Metadata: meta, Generation: m.gen.Add(1), Metageneration: 1,
		MD5: srcObj.MD5, CRC32C: srcObj.CRC32C,
		CacheControl: srcObj.CacheControl, ContentEncoding: srcObj.ContentEncoding,
		ContentDisposition: srcObj.ContentDisposition, ContentLanguage: srcObj.ContentLanguage,
		StorageClass:      defaultObjectStorageClass(dstBkt, srcObj.StorageClass),
		ACL:               dstACL,
		ComponentCount:    srcObj.ComponentCount,
		CustomerKeySHA256: srcObj.CustomerKeySHA256,
		EventBasedHold:    bucketDefaultHold(dstBkt),
	}, replaced, copyNow), nil
}

// GeneratePresignedURL generates a mock presigned URL.
// Note: expiry is tracked in the URL but not enforced on use, a mock limitation.
func (m *Mock) GeneratePresignedURL(_ context.Context, req driver.PresignedURLRequest) (*driver.PresignedURL, error) {
	if req.Method != driver.PresignedMethodGet && req.Method != driver.PresignedMethodPut {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "method must be GET or PUT, got %q", req.Method)
	}

	if !m.buckets.Has(req.Bucket) {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", req.Bucket)
	}

	expiry := req.ExpiresIn
	if expiry <= 0 {
		expiry = gcsDefaultPresignExpiry
	}

	if expiry > gcsMaxPresignExpiry {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "expiry %v exceeds maximum of 7 days", expiry)
	}

	now := m.opts.Clock.Now().UTC()
	sig := fmt.Sprintf("%x", sha256.Sum256([]byte(req.Bucket+req.Key+now.String())))
	expiresAt := now.Add(expiry)
	seconds := int(expiry.Seconds())

	url := fmt.Sprintf(
		"https://storage.googleapis.com/%s/%s?X-Goog-Signature=%s&X-Goog-Expires=%d",
		req.Bucket, req.Key, sig, seconds,
	)

	return &driver.PresignedURL{URL: url, Method: req.Method, ExpiresAt: expiresAt}, nil
}

func (m *Mock) CreateMultipartUpload(
	_ context.Context, bucket, key, contentType string,
) (*driver.MultipartUpload, error) {
	if err := validateObjectName(key); err != nil {
		return nil, err
	}

	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	uploadID := idgen.GenerateID("upload-")
	now := m.opts.Clock.Now().UTC().Format(gcsTimeFormat)

	bkt.multiparts.Set(uploadID, &gcsMultipartUpload{
		id:          uploadID,
		key:         key,
		contentType: contentType,
		parts:       memstore.New[[]byte](),
		createdAt:   now,
	})

	return &driver.MultipartUpload{
		UploadID: uploadID, Bucket: bucket, Key: key, CreatedAt: now,
	}, nil
}

// uploadFor returns the in-progress upload uploadID of key. An upload ID is
// bound to the object name it was created for, so it cannot be used to write an
// object under another name, or one whose name was never checked.
func uploadFor(bkt *bucketMeta, key, uploadID string) (*gcsMultipartUpload, error) {
	mp, ok := bkt.multiparts.Get(uploadID)
	if !ok || mp.key != key {
		return nil, cerrors.Newf(cerrors.NotFound, "upload %q not found", uploadID)
	}

	return mp, nil
}

func (m *Mock) UploadPart(
	_ context.Context, bucket, key, uploadID string, partNumber int, data []byte,
) (*driver.UploadPart, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	mp, err := uploadFor(bkt, key, uploadID)
	if err != nil {
		return nil, err
	}

	dataCopy := make([]byte, len(data))
	copy(dataCopy, data)

	mp.parts.Set(partKey(partNumber), dataCopy)

	etag := fmt.Sprintf("%x", sha256.Sum256(data))

	return &driver.UploadPart{
		PartNumber: partNumber, ETag: etag, Size: int64(len(data)),
	}, nil
}

// ListParts returns the parts buffered so far for an in-progress upload,
// ordered by part number.
func (m *Mock) ListParts(_ context.Context, bucket, key, uploadID string) ([]driver.UploadPart, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	mp, err := uploadFor(bkt, key, uploadID)
	if err != nil {
		return nil, err
	}

	parts := mp.parts.All()
	out := make([]driver.UploadPart, 0, len(parts))

	for k, data := range parts {
		n, _ := strconv.Atoi(k)
		out = append(out, driver.UploadPart{
			PartNumber: n,
			ETag:       fmt.Sprintf("%x", sha256.Sum256(data)),
			Size:       int64(len(data)),
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].PartNumber < out[j].PartNumber })

	return out, nil
}

// partKey is the key of a part in an upload's parts store.
func partKey(partNumber int) string {
	return strconv.Itoa(partNumber)
}

func (m *Mock) CompleteMultipartUpload(
	ctx context.Context, bucket, key, uploadID string, parts []driver.UploadPart,
) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	mp, err := uploadFor(bkt, key, uploadID)
	if err != nil {
		return err
	}

	data, err := assembleParts(mp, parts)
	if err != nil {
		return err
	}

	changes, err := m.writeMultipart(ctx, bkt, key, mp, data)
	if err != nil {
		return err
	}

	m.emit(ctx, bucket, changes...)

	dims := map[string]string{dimBucketName: bucket}
	m.emitMetric(ctx, "api/request_count", 1, dims)
	m.emitMetric(ctx, "network/received_bytes_count", float64(len(data)), dims)

	return nil
}

// writeMultipart stores the assembled parts of mp as a new generation of key
// and ends the upload.
func (m *Mock) writeMultipart(
	ctx context.Context, bkt *bucketMeta, key string, mp *gcsMultipartUpload, data []byte,
) ([]objectChange, error) {
	release := m.objectOps.HoldKeys(ctx, objectOp(bkt.Name, key))
	defer release()

	// Another call may have completed or aborted the upload meanwhile.
	if !bkt.multiparts.Has(mp.id) {
		return nil, cerrors.Newf(cerrors.NotFound, "upload %q not found", mp.id)
	}

	current, exists := bkt.objects.Get(key)

	replaced, err := m.prepareReplace(bkt, current, exists)
	if err != nil {
		return nil, err
	}

	completeNow := m.opts.Clock.Now().UTC().Format(gcsTimeFormat)

	mpACL, err := m.newObjectACL(bkt, &driver.GCSObjectAttrs{}, namedACL{})
	if err != nil {
		return nil, err
	}

	body, err := m.newBody(ctx, bkt, key, data, mp.contentType, nil)
	if err != nil {
		return nil, err
	}

	md5b64, crc32cb64 := checksums(data)

	changes := m.replaceObject(ctx, bkt, &gcsObject{
		Key:            key,
		Data:           body,
		Size:           int64(len(data)),
		ContentType:    mp.contentType,
		LastModified:   completeNow,
		Created:        completeNow,
		RetentionRef:   completeNow,
		Metadata:       make(map[string]string),
		Generation:     m.gen.Add(1),
		Metageneration: 1,
		MD5:            md5b64,
		CRC32C:         crc32cb64,
		StorageClass:   defaultObjectStorageClass(bkt, ""),
		ACL:            mpACL,
		EventBasedHold: bucketDefaultHold(bkt),
	}, replaced, completeNow)

	bkt.multiparts.Delete(mp.id)

	return changes, nil
}

// assembleParts joins the listed parts in the order given.
func assembleParts(mp *gcsMultipartUpload, parts []driver.UploadPart) ([]byte, error) {
	var data []byte

	for _, p := range parts {
		part, ok := mp.parts.Get(partKey(p.PartNumber))
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "part %d not found in upload %q", p.PartNumber, mp.id)
		}

		data = append(data, part...)
	}

	return data, nil
}

func (m *Mock) AbortMultipartUpload(_ context.Context, bucket, key, uploadID string) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	if _, err := uploadFor(bkt, key, uploadID); err != nil {
		return err
	}

	if !bkt.multiparts.Delete(uploadID) {
		return cerrors.Newf(cerrors.NotFound, "upload %q not found", uploadID)
	}

	return nil
}

func (m *Mock) ListMultipartUploads(_ context.Context, bucket string) ([]driver.MultipartUpload, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	keys := bkt.multiparts.Keys()
	sort.Strings(keys)

	result := make([]driver.MultipartUpload, 0, len(keys))

	for _, k := range keys {
		mp, mpOk := bkt.multiparts.Get(k)
		if !mpOk {
			continue
		}

		result = append(result, driver.MultipartUpload{
			UploadID: mp.id, Bucket: bucket, Key: mp.key, CreatedAt: mp.createdAt,
		})
	}

	return result, nil
}

// SetBucketVersioning enables or disables versioning on a bucket.
// Note: this sets the flag but does not maintain object version history, a mock limitation.
func (m *Mock) SetBucketVersioning(_ context.Context, bucket string, enabled bool) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.versioning, s.versioningSet = enabled, true

		return nil
	})
}

func (m *Mock) GetBucketVersioning(_ context.Context, bucket string) (bool, error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return false, err
	}

	return s.versioning, nil
}

func (m *Mock) PutBucketPolicy(_ context.Context, bucket string, policy driver.BucketPolicy) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.policy = &policy

		return nil
	})
}

func (m *Mock) GetBucketPolicy(_ context.Context, bucket string) (*driver.BucketPolicy, error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return nil, err
	}

	if s.policy == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "no policy set for bucket %q", bucket)
	}

	out := *s.policy

	return &out, nil
}

func (m *Mock) DeleteBucketPolicy(_ context.Context, bucket string) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.policy = nil

		return nil
	})
}

func (m *Mock) PutCORSConfig(_ context.Context, bucket string, cfg driver.CORSConfig) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.corsConfig = &cfg

		return nil
	})
}

func (m *Mock) GetCORSConfig(_ context.Context, bucket string) (*driver.CORSConfig, error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return nil, err
	}

	if s.corsConfig == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "no CORS config set for bucket %q", bucket)
	}

	out := *s.corsConfig

	return &out, nil
}

func (m *Mock) DeleteCORSConfig(_ context.Context, bucket string) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.corsConfig = nil

		return nil
	})
}

func (m *Mock) PutEncryptionConfig(_ context.Context, bucket string, cfg driver.EncryptionConfig) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.encryption = &cfg

		return nil
	})
}

func (m *Mock) GetEncryptionConfig(_ context.Context, bucket string) (*driver.EncryptionConfig, error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return nil, err
	}

	if s.encryption == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "no encryption config set for bucket %q", bucket)
	}

	out := *s.encryption

	return &out, nil
}

// PutObjectTagging sets labels on an object.
func (m *Mock) PutObjectTagging(ctx context.Context, bucket, key string, tags map[string]string) error {
	copied := make(map[string]string, len(tags))
	maps.Copy(copied, tags)

	return m.setObjectTags(ctx, bucket, key, copied)
}

// setObjectTags replaces the labels of a live object.
func (m *Mock) setObjectTags(ctx context.Context, bucket, key string, tags map[string]string) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	release := m.objectOps.HoldKeys(ctx, objectOp(bucket, key))
	defer release()

	found, err := bkt.objects.Mutate(key, func(p **gcsObject) error {
		(*p).Tags = tags

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bucket)
	}

	return err
}

// GetObjectTagging returns labels for an object.
func (m *Mock) GetObjectTagging(_ context.Context, bucket, key string) (map[string]string, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	obj, ok := bkt.objects.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bucket)
	}

	if obj.Tags == nil {
		return map[string]string{}, nil
	}

	copied := make(map[string]string, len(obj.Tags))
	for k, v := range obj.Tags {
		copied[k] = v
	}

	return copied, nil
}

// DeleteObjectTagging removes all labels from an object.
func (m *Mock) DeleteObjectTagging(ctx context.Context, bucket, key string) error {
	return m.setObjectTags(ctx, bucket, key, nil)
}

// PutBucketTagging replaces the labels on a bucket.
func (m *Mock) PutBucketTagging(_ context.Context, bucket string, tags map[string]string) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		if err := validateLabels(tags); err != nil {
			return err
		}

		s.tags = make(map[string]string, len(tags))
		maps.Copy(s.tags, tags)

		return nil
	})
}

// GetBucketTagging returns labels for a bucket.
func (m *Mock) GetBucketTagging(_ context.Context, bucket string) (map[string]string, error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return nil, err
	}

	tags := make(map[string]string, len(s.tags))
	maps.Copy(tags, s.tags)

	return tags, nil
}

// DeleteBucketTagging removes all labels from a bucket.
func (m *Mock) DeleteBucketTagging(_ context.Context, bucket string) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.tags = nil

		return nil
	})
}

// PutObjectGCS writes an object honoring GCS write preconditions and returns the
// stored object's info with the newly minted generation.
func (m *Mock) PutObjectGCS(
	ctx context.Context, bucket, key string, data []byte, contentType string,
	metadata map[string]string, attrs *driver.GCSObjectAttrs, pre driver.GCSPrecondition,
) (*driver.ObjectInfo, error) {
	return m.putObject(ctx, bucket, key, data, cmp.Or(contentType, defaultContentType), metadata, attrs, pre)
}

// UpdateObjectGCS mutates an existing object's system properties and/or custom
// metadata without touching its data, bumping metageneration. A failed pre
// returns driver.GCSReasonConditionNotMet.
//
//nolint:gocritic // upd is passed by value to match the driver interface contract.
func (m *Mock) UpdateObjectGCS(
	ctx context.Context, bucket, key string, upd driver.GCSObjectUpdate, pre driver.GCSPrecondition,
) (*driver.ObjectInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	release := m.objectOps.HoldKeys(ctx, objectOp(bucket, key))
	defer release()

	cur, ok := bkt.objects.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "object %q not found in bucket %q", key, bucket)
	}

	if err := checkPrecondition(pre, cur, true); err != nil {
		return nil, err
	}

	next := cur.Clone()
	if err := m.updateRetention(bkt, cur, next, &upd); err != nil {
		return nil, err
	}

	next.Metageneration = cur.Metageneration + 1
	// A metadata-only patch advances the update time but leaves the object's
	// creation time (timeCreated) fixed: real GCS bumps only `updated`.
	next.LastModified = m.opts.Clock.Now().UTC().Format(gcsTimeFormat)

	if upd.Replace {
		clearMutableProperties(next)
		next.Metadata = mergeMetadata(nil, upd.Metadata)
	} else {
		next.Metadata = mergeMetadata(cur.Metadata, upd.Metadata)
	}

	applyStringUpdate(&next.ContentType, upd.ContentType)
	applyStringUpdate(&next.CacheControl, upd.CacheControl)
	applyStringUpdate(&next.ContentEncoding, upd.ContentEncoding)
	applyStringUpdate(&next.ContentDisposition, upd.ContentDisposition)
	applyStringUpdate(&next.ContentLanguage, upd.ContentLanguage)

	if upd.TemporaryHold != nil {
		next.TemporaryHold = *upd.TemporaryHold
	}

	// Releasing an event-based hold (true→false) restarts the retention clock:
	// the object's retention reference resets to now, so the full retention period
	// must elapse again before it can be deleted or overwritten.
	if upd.EventBasedHold != nil {
		if cur.EventBasedHold && !*upd.EventBasedHold {
			next.RetentionRef = next.LastModified
		}

		next.EventBasedHold = *upd.EventBasedHold
	}

	bkt.objects.Set(key, next)
	updated := m.change(bkt, eventMetadataUpdate, next, nil)

	release()

	m.emit(ctx, bucket, updated)

	info := toInfo(next)
	info.RetentionExpiration = retentionExpiration(bkt, next)

	return &info, nil
}

// clearMutableProperties resets the settable object properties for a full
// replace (Objects: update); ContentType is left as stored.
func clearMutableProperties(o *gcsObject) {
	o.CacheControl, o.ContentEncoding, o.ContentDisposition, o.ContentLanguage = "", "", "", ""
	o.TemporaryHold = false
	o.EventBasedHold = false
}

func applyStringUpdate(dst, v *string) {
	if v != nil {
		*dst = *v
	}
}

// mergeMetadata clones cur and applies patch: a nil-valued patch entry deletes
// the key, a non-nil value sets it. A nil patch map leaves metadata unchanged.
func mergeMetadata(cur map[string]string, patch map[string]*string) map[string]string {
	out := maps.Clone(cur)
	if out == nil {
		out = make(map[string]string)
	}

	for k, v := range patch {
		if v == nil {
			delete(out, k)
			continue
		}

		out[k] = *v
	}

	return out
}

// SetBucketAttrsGCS records the bucket's location and default storage class;
// empty values leave the current value unchanged.
func (m *Mock) SetBucketAttrsGCS(_ context.Context, bucket, location, storageClass string) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		if location != "" {
			// Real GCS normalizes and returns bucket locations in upper case
			// (e.g. "US-CENTRAL1", "EU"), regardless of the case supplied at create.
			s.location = strings.ToUpper(location)
			if err := validateLocation(s.location); err != nil {
				return err
			}
		}

		if storageClass != "" {
			if err := validateStorageClass(storageClass); err != nil {
				return err
			}

			s.storageClass = strings.ToUpper(storageClass)
		}

		return nil
	})
}

// BucketAttrsGCS returns the bucket's GCS-specific attributes, with the
// defaults of those that were never set.
func (m *Mock) BucketAttrsGCS(_ context.Context, bucket string) (driver.GCSBucketMeta, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return driver.GCSBucketMeta{}, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	s := bkt.settings.Load()

	return driver.GCSBucketMeta{
		Location:       cmp.Or(s.location, defaultBucketLocation),
		StorageClass:   cmp.Or(s.storageClass, defaultStorageClass),
		Metageneration: max(s.metageneration, 1),
		Updated:        s.updated,
		Versioning:     s.versioning,
		VersioningSet:  s.versioningSet,
		ProjectNumber:  m.projectNumber(bkt.Project),
	}, nil
}

// TouchBucket bumps the bucket's metageneration and updated timestamp.
func (m *Mock) TouchBucket(_ context.Context, bucket string) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.metageneration++
		s.updated = m.opts.Clock.Now().UTC().Format(gcsTimeFormat)

		return nil
	})
}

// CompareAndSetBucketIAMPolicy atomically checks expectedEtag against the
// bucket's current stored IAM policy etag and, only on a match (or an empty
// expectedEtag, an unconditional write), replaces the policy. See
// driver.GCSExtensions for why the check and the write must share one lock.
func (m *Mock) CompareAndSetBucketIAMPolicy(_ context.Context, bucket, expectedEtag string, policyJSON []byte) ([]byte, error) {
	var out []byte

	err := m.editSettings(bucket, func(s *bucketSettings) error {
		prepared, err := prepareBucketIAMPolicy(policyJSON)
		if err != nil {
			return err
		}

		currentEtag := bucketIAMPolicyEtag(s.iamPolicy)
		if expectedEtag != "" && expectedEtag != currentEtag {
			return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet,
				"conditionNotMet: bucket IAM policy etag mismatch")
		}

		if !s.ublaEnabled && hasIAMConditions(policyJSON) {
			return cerrors.New(cerrors.InvalidArgument,
				"Uniform bucket-level access must be enabled to add IAM Conditions to a bucket.")
		}

		if blockErr := publicPolicyBlocked(s, policyJSON); blockErr != nil {
			return blockErr
		}

		stamped, err := stampIAMPolicy(prepared, bucket, riamdriver.NextEtag(currentEtag))
		if err != nil {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid IAM policy document: %v", err)
		}

		s.iamPolicy = stamped
		out = append([]byte(nil), stamped...)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return out, nil
}

// BucketIAMPolicy returns the bucket's IAM policy document. A bucket whose
// policy was never set reports the GCS default: the legacy owner/reader roles
// bound to the project's editors, owners and viewers.
func (m *Mock) BucketIAMPolicy(_ context.Context, bucket string) ([]byte, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	policy := bkt.settings.Load().iamPolicy
	if policy == nil {
		return defaultBucketIAMPolicy(bucket, bkt.Project)
	}

	return append([]byte(nil), policy...), nil
}

// BucketIAMPolicyAtVersionGCS returns the bucket's IAM policy document when the
// requested policy version can express it.
//
//cloudemu:name BucketIAMPolicy
func (m *Mock) BucketIAMPolicyAtVersionGCS(ctx context.Context, bucket string, requested *int64) ([]byte, error) {
	raw, err := m.BucketIAMPolicy(ctx, bucket)
	if err != nil {
		return nil, err
	}

	version := int64(defaultPolicyVersion)
	if requested != nil {
		version = *requested
	}

	if version < conditionalPolicyVersion && hasIAMConditions(raw) {
		return nil, &driver.GCSInvalidParameterError{
			Name: driver.GCSRequestedPolicyVersionParam,
			Message: fmt.Sprintf("%s is %d, but the policy of bucket %s has IAM Conditions, which need version %d or greater.",
				driver.GCSRequestedPolicyVersionParam, version, bucket, conditionalPolicyVersion),
		}
	}

	return raw, nil
}

// prepareBucketIAMPolicy checks a new IAM policy document and fills in its
// version, keeping every other field.
func prepareBucketIAMPolicy(policyJSON []byte) ([]byte, error) {
	version, err := validateIAMPolicy(policyJSON)
	if err != nil {
		return nil, err
	}

	var doc map[string]any

	err = json.Unmarshal(policyJSON, &doc)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid IAM policy document: %v", err)
	}

	if doc == nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "invalid IAM policy document: expected an object")
	}

	doc["version"] = version

	return json.Marshal(doc)
}

// CreateNotificationConfig registers a Pub/Sub notification config on the
// bucket, minting a numeric id (also used as the etag) and returning the stored
// config. The payload format defaults to the object resource as JSON.
func (m *Mock) CreateNotificationConfig(
	_ context.Context, bucket string, cfg *driver.GCSNotificationConfig,
) (driver.GCSNotificationConfig, error) {
	if cfg.Topic == "" {
		return driver.GCSNotificationConfig{}, cerrors.New(cerrors.InvalidArgument, "topic required")
	}

	stored := cfg.Clone()
	stored.PayloadFormat = cmp.Or(stored.PayloadFormat, driver.GCSPayloadFormatJSON)

	err := m.editSettings(bucket, func(s *bucketSettings) error {
		id := strconv.FormatInt(m.notifGen.Add(1), 10)
		stored.ID, stored.Etag = id, id

		if s.notifications == nil {
			s.notifications = make(map[string]driver.GCSNotificationConfig)
		}

		s.notifications[id] = stored

		return nil
	})
	if err != nil {
		return driver.GCSNotificationConfig{}, err
	}

	return stored.Clone(), nil
}

// GetNotificationConfig returns a bucket's notification config by id.
func (m *Mock) GetNotificationConfig(_ context.Context, bucket, id string) (driver.GCSNotificationConfig, error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return driver.GCSNotificationConfig{}, err
	}

	cfg, ok := s.notifications[id]
	if !ok {
		return driver.GCSNotificationConfig{}, cerrors.Newf(cerrors.NotFound, "notification %q not found", id)
	}

	return cfg.Clone(), nil
}

// ListNotificationConfigs returns every notification config on a bucket, sorted
// by id for a stable listing.
func (m *Mock) ListNotificationConfigs(_ context.Context, bucket string) ([]driver.GCSNotificationConfig, error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return nil, err
	}

	out := make([]driver.GCSNotificationConfig, 0, len(s.notifications))
	for _, cfg := range s.notifications {
		out = append(out, cfg.Clone())
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

// DeleteNotificationConfig removes a bucket's notification config by id.
func (m *Mock) DeleteNotificationConfig(_ context.Context, bucket, id string) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		if _, ok := s.notifications[id]; !ok {
			return cerrors.Newf(cerrors.NotFound, "notification %q not found", id)
		}

		delete(s.notifications, id)

		return nil
	})
}

// StoredBytes returns the bytes of the objects in bucket per storage class,
// with the noncurrent and soft-deleted generations it still keeps.
func (m *Mock) StoredBytes(_ context.Context, bucket string) (map[string]int64, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	out := map[string]int64{}
	add := func(o *gcsObject) { out[storageClassOrStandard(o.StorageClass)] += o.Size }

	for _, o := range bkt.objects.All() {
		add(o)
	}

	for _, chain := range bkt.versions.All() {
		for _, o := range chain {
			add(o)
		}
	}

	now := m.opts.Clock.Now()

	for _, chain := range bkt.softDeleted.All() {
		for _, o := range unexpired(chain, now) {
			add(o)
		}
	}

	return out, nil
}

func storageClassOrStandard(class string) string {
	if class == "" {
		return gcsDefaultStorageClass
	}

	return class
}
