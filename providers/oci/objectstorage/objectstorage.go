// Package objectstorage provides an in-memory mock implementation of OCI
// Object Storage. It implements the portable storage driver: an OCI bucket is
// the bucket, an OCI object is the object. Buckets live under a tenancy
// namespace, which the driver derives from the tenancy OCID and exposes to the
// wire layer; the driver itself keys buckets by name, as the portable
// interface does.
package objectstorage

import (
	"context"
	"crypto/md5" //nolint:gosec // OCI reports object content MD5; not a security primitive
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// defaultContentType is what OCI reports for an object stored without a type.
const defaultContentType = "application/octet-stream"

const timeFormat = time.RFC3339

// OCID resource type segments.
const (
	typeBucket        = "bucket"
	typePAR           = "preauthenticatedrequest"
	typeRetentionRule = "retentionrule"
)

// namespaceLen is the length of the generated tenancy namespace. Real
// namespaces are short opaque lowercase strings, not the tenancy OCID.
const namespaceLen = 12

// Public access types a bucket may carry.
const (
	AccessNone                  = "NoPublicAccess"
	AccessObjectRead            = "ObjectRead"
	AccessObjectReadWithoutList = "ObjectReadWithoutList"
)

// Bucket storage tiers.
const (
	TierStandard         = "Standard"
	TierArchive          = "Archive"
	TierInfrequentAccess = "InfrequentAccess"
)

// Object versioning states. OCI has three, unlike S3's two.
const (
	VersioningDisabled  = "Disabled"
	VersioningEnabled   = "Enabled"
	VersioningSuspended = "Suspended"
)

// nullVersionID is the version reported for objects written while versioning
// was suspended or never enabled.
const nullVersionID = "null"

// Auto-tiering settings.
const (
	AutoTieringDisabled = "Disabled"
	AutoTieringInfreq   = "InfrequentAccess"
)

// Retention rule time units.
const (
	RetentionDays  = "DAYS"
	RetentionYears = "YEARS"
)

// PAR access types.
const (
	PARObjectRead         = "ObjectRead"
	PARObjectWrite        = "ObjectWrite"
	PARObjectReadWrite    = "ObjectReadWrite"
	PARAnyObjectRead      = "AnyObjectRead"
	PARAnyObjectWrite     = "AnyObjectWrite"
	PARAnyObjectReadWrite = "AnyObjectReadWrite"
)

// metricNamespace is the OCI Monitoring namespace Object Storage publishes to.
const metricNamespace = "oci_objectstorage"

// Compile-time check that Mock implements driver.Bucket.
var _ driver.Bucket = (*Mock)(nil)

// Optional driver capabilities, discovered by type assertion.
var _ driver.VersionedBucket = (*Mock)(nil)

// objectData is one stored object at its current version. MultipartMD5 is set
// only on an object a multipart commit assembled.
type objectData struct {
	Name         string
	Data         memstore.Body
	Size         int64
	ContentType  string
	ContentMD5   string
	MultipartMD5 string
	ETag         string
	TimeCreated  string
	TimeModified string
	Metadata     map[string]string
	StorageTier  string
	VersionID    string
}

// objectVersion is one entry in a name's version chain, oldest first. A
// delete marker carries no data.
type objectVersion struct {
	versionID    string
	data         memstore.Body
	size         int64
	contentType  string
	contentMD5   string
	multipartMD5 string
	etag         string
	timeModified string
	metadata     map[string]string
	storageTier  string
	deleteMarker bool
}

// multipartUpload is an in-progress multipart upload. Parts are buffered until
// the upload is committed.
type multipartUpload struct {
	id          string
	object      string
	contentType string
	metadata    map[string]string
	storageTier string
	// parts holds each part's bytes by partKey. An upload is never edited, so
	// clones share the store that takes its parts.
	parts       *memstore.Store[[]byte] //clonegen:share
	timeCreated string
}

// bucketData is a bucket and everything hanging off it. Its own fields change
// through changeBucketRecord; the stores under it are shared by every clone.
type bucketData struct {
	ID                  string
	Name                string
	Namespace           string
	CompartmentID       string
	CreatedBy           string
	TimeCreated         string
	ETag                string
	PublicAccessType    string
	StorageTier         string
	Versioning          string
	KMSKeyID            string
	AutoTiering         string
	ObjectEventsEnabled bool
	Metadata            map[string]string
	FreeformTags        map[string]string
	DefinedTags         map[string]map[string]string

	objects    *memstore.Store[*objectData]        //clonegen:share
	multiparts *memstore.Store[*multipartUpload]   //clonegen:share
	pars       *memstore.Store[*parData]           //clonegen:share
	retention  *memstore.Store[*retentionRuleData] //clonegen:share
	lifecycle  *driver.OCILifecyclePolicy
	// versions maps an object name to its chain, oldest first. Only populated
	// once versioning has been enabled on the bucket.
	versions *memstore.Store[[]*objectVersion] //clonegen:share
}

// Mock is an in-memory mock implementation of OCI Object Storage.
type Mock struct {
	// mu spans the reads and writes a single operation makes across a bucket's
	// stores: a version chain is read before the current object is replaced,
	// and a rename moves the bucket and its PARs in one step.
	mu sync.RWMutex

	// bucketOps orders the operations that write a bucket or its objects, so
	// object bytes can move to and from a storage engine without mu.
	bucketOps idempotency.Keys

	buckets    *memstore.Store[*bucketData]
	namespace  string
	opts       *config.Options
	monitoring mondriver.Monitoring

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new OCI Object Storage mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:    writes,
		buckets:   memstore.New[*bucketData](counted),
		namespace: namespaceFor(opts.TenancyOCID),
		opts:      opts,
	}
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.monitoring = mon
}

// namespaceFor derives the tenancy's Object Storage namespace. Real OCI mints
// an opaque short string per tenancy; deriving it keeps it stable across runs.
func namespaceFor(tenancyOCID string) string {
	sum := sha256.Sum256([]byte(tenancyOCID))

	return hex.EncodeToString(sum[:])[:namespaceLen]
}

// Namespace returns the tenancy's Object Storage namespace.
//
//cloudemu:nointercept the server compares it with the path of every request
func (m *Mock) Namespace() string { return m.namespace }

// CheckNamespace implements driver.OCINamespaceChecker. OCI answers a foreign
// namespace as it answers a missing bucket.
func (m *Mock) CheckNamespace(_ context.Context, namespace string) error {
	if namespace != m.namespace {
		return cerrors.New(cerrors.NotFound, "namespace "+namespace+" not found")
	}

	return nil
}

// Region returns the OCI region the emulated Object Storage endpoint serves.
func (m *Mock) Region() string { return m.opts.OCIRegion() }

// Scope returns the compartment a bucket was created in. It is an OPTIONAL
// capability, discovered by type assertion: the portable Bucket driver has no
// compartment parameter, so OCI scoping is exposed alongside it.
//
//cloudemu:nointercept a part of an answer; no OCI operation
func (m *Mock) Scope(bucket string) scope.Scope {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return scope.Scope{}
	}

	return scope.Scope{Compartment: bkt.CompartmentID}
}

// CreateBucket creates a bucket in the provider's default compartment. The
// OCI wire layer uses CreateBucketWith, which carries the caller's compartment
// and bucket settings.
func (m *Mock) CreateBucket(ctx context.Context, name string) error {
	_, err := m.createBucket(ctx, &driver.OCIBucketSpec{Name: name})

	return err
}

// DeleteBucket removes an empty bucket. OCI refuses to delete a bucket that
// still holds objects, uncommitted multipart uploads or pre-authenticated
// requests.
func (m *Mock) DeleteBucket(ctx context.Context, name string) error {
	return m.DeleteBucketIf(ctx, name, "")
}

// DeleteBucketIf is DeleteBucket guarded by an if-match ETag.
func (m *Mock) DeleteBucketIf(ctx context.Context, name, ifMatch string) error {
	release := m.bucketOps.HoldKeys(ctx, name)
	defer release()

	m.mu.Lock()
	defer m.mu.Unlock()

	bkt, ok := m.buckets.Get(name)
	if !ok {
		return bucketNotFound(m.namespace, name)
	}

	if err := checkETag(bkt.ETag, ifMatch, ""); err != nil {
		return err
	}

	if bkt.objects.Len() > 0 || bkt.versions.Len() > 0 {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.OCIReasonBucketInUse, "bucket %q is not empty", name)
	}

	if bkt.multiparts.Len() > 0 {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.OCIReasonBucketInUse,
			"bucket %q has uncommitted multipart uploads", name)
	}

	if bkt.pars.Len() > 0 {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.OCIReasonBucketInUse,
			"bucket %q has pre-authenticated requests", name)
	}

	m.buckets.Delete(name)

	return nil
}

// ListBuckets returns every bucket, unfiltered. The OCI wire layer uses
// ListBucketsIn, which OCI requires a compartment for.
func (m *Mock) ListBuckets(_ context.Context) ([]driver.BucketInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.bucketInfosLocked(""), nil
}

// bucketInfosLocked projects the buckets in a compartment (all of them when
// compartmentID is empty) onto the portable shape, ordered by name.
func (m *Mock) bucketInfosLocked(compartmentID string) []driver.BucketInfo {
	names := m.buckets.Keys()
	sort.Strings(names)

	out := make([]driver.BucketInfo, 0, len(names))

	for _, n := range names {
		bkt, ok := m.buckets.Get(n)
		if !ok || (compartmentID != "" && bkt.CompartmentID != compartmentID) {
			continue
		}

		out = append(out, driver.BucketInfo{
			Name:      bkt.Name,
			Region:    m.opts.OCIRegion(),
			CreatedAt: bkt.TimeCreated,
		})
	}

	return out
}

// bucketLocked fetches a bucket or the BucketNotFound error naming it.
func (m *Mock) bucketLocked(name string) (*bucketData, error) {
	bkt, ok := m.buckets.Get(name)
	if !ok {
		return nil, bucketNotFound(m.namespace, name)
	}

	return bkt, nil
}

// changeBucketRecord edits a stored bucket's own fields. A failed fn changes
// nothing. Callers hold mu for writing.
func (m *Mock) changeBucketRecord(name string, fn func(*bucketData) error) error {
	found, err := m.buckets.Mutate(name, func(p **bucketData) error { return fn(*p) })
	if !found {
		return bucketNotFound(m.namespace, name)
	}

	return err
}

// objectLocked fetches an object's current version or the ObjectNotFound
// error.
func objectLocked(bkt *bucketData, name string) (*objectData, error) {
	obj, ok := bkt.objects.Get(name)
	if !ok {
		return nil, objectNotFound(bkt.Name, name)
	}

	return obj, nil
}

func (m *Mock) now() string { return m.opts.Clock.Now().UTC().Format(timeFormat) }

// newETag mints the opaque entity tag OCI stamps on buckets and objects.
// newETag mints an opaque ETag per write. It is random rather than a content
// hash, so re-uploading identical bytes still changes it, and rather than the
// process counter, which restarts after a persist restore.
func newETag() string { return idgen.UUID() }

func contentMD5(data []byte) string {
	sum := md5.Sum(data) //nolint:gosec // OCI reports content MD5; not a security primitive

	return base64.StdEncoding.EncodeToString(sum[:])
}

// multipartMD5 is OCI's digest of a multipart object: the base64 MD5 of the
// concatenated binary MD5s of its parts, suffixed with the part count.
func multipartMD5(parts [][]byte) string {
	sums := make([]byte, 0, len(parts)*md5.Size)

	for _, p := range parts {
		sum := md5.Sum(p) //nolint:gosec // OCI reports content MD5; not a security primitive
		sums = append(sums, sum[:]...)
	}

	return contentMD5(sums) + "-" + strconv.Itoa(len(parts))
}

func objectETag(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// serviceMetricSink records a service's own metrics into a compartment, under
// the oci_ namespaces Oracle reserves for them. providers/oci/monitoring.Mock
// implements it; a portable monitoring driver cannot take a reserved namespace.
type serviceMetricSink interface {
	PostServiceMetricData(ctx context.Context, compartmentID string, data []mondriver.MetricDatum) error
}

// emitMetric publishes one Object Storage metric into the bucket's compartment,
// if monitoring is wired. Callers must not hold mu.
func (m *Mock) emitMetric(ctx context.Context, name string, value float64, unit, bucket string) {
	m.mu.RLock()
	sink, ok := m.monitoring.(serviceMetricSink)

	compartmentID := m.opts.CompartmentID
	if bkt, found := m.buckets.Get(bucket); found {
		compartmentID = bkt.CompartmentID
	}
	m.mu.RUnlock()

	if !ok {
		return
	}

	_ = sink.PostServiceMetricData(ctx, compartmentID, []mondriver.MetricDatum{{
		Namespace: metricNamespace, MetricName: name, Value: value, Unit: unit,
		Dimensions: map[string]string{"bucketName": bucket, "resourceId": bucket},
		Timestamp:  m.opts.Clock.Now(),
	}})
}

func cloneBytes(in []byte) []byte {
	out := make([]byte, len(in))
	copy(out, in)

	return out
}

// Metadata returns the namespace metadata. Both compatibility endpoints
// default to the provider's compartment.
func (m *Mock) Metadata(_ context.Context) driver.OCINamespaceMetadata {
	return driver.OCINamespaceMetadata{
		Namespace:                 m.namespace,
		DefaultS3CompartmentID:    m.opts.CompartmentID,
		DefaultSwiftCompartmentID: m.opts.CompartmentID,
	}
}
