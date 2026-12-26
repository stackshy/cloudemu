package objectstorage

import (
	"context"
	"maps"
	"sort"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Encryption algorithms the bucket reports: the Oracle-managed default, or a
// customer key held in Vault.
const (
	algorithmAES256 = "AES256"
	algorithmKMS    = "oci:kms"
)

// BucketSpec is a bucket to create. Only Name is required; the compartment
// falls back to the provider's default.
type BucketSpec struct {
	Name                string
	CompartmentID       string
	PublicAccessType    string
	StorageTier         string
	Versioning          string
	KMSKeyID            string
	AutoTiering         string
	ObjectEventsEnabled bool
	Metadata            map[string]string
	FreeformTags        map[string]string
	DefinedTags         map[string]map[string]string
}

// BucketUpdate is a partial bucket update. A nil pointer leaves the field
// alone; OCI's UpdateBucket replaces only what the caller sends.
type BucketUpdate struct {
	Name                *string
	IfMatch             string
	CompartmentID       *string
	PublicAccessType    *string
	Versioning          *string
	KMSKeyID            *string
	AutoTiering         *string
	ObjectEventsEnabled *bool
	Metadata            map[string]string
	FreeformTags        map[string]string
	DefinedTags         map[string]map[string]string
}

// Bucket is a bucket as OCI reports it.
type Bucket struct {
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
	ReplicationEnabled  bool
	IsReadOnly          bool
	Metadata            map[string]string
	FreeformTags        map[string]string
	DefinedTags         map[string]map[string]string
	ApproximateCount    int64
	ApproximateSize     int64
}

// validPublicAccess and friends reject a value OCI would not accept, rather
// than storing something the emulator would report back unchanged.
func validPublicAccess(v string) bool {
	switch v {
	case AccessNone, AccessObjectRead, AccessObjectReadWithoutList:
		return true
	}

	return false
}

func validStorageTier(v string) bool {
	switch v {
	case TierStandard, TierArchive, TierInfrequentAccess:
		return true
	}

	return false
}

func validVersioning(v string) bool {
	switch v {
	case VersioningDisabled, VersioningEnabled, VersioningSuspended:
		return true
	}

	return false
}

func validAutoTiering(v string) bool {
	return v == AutoTieringDisabled || v == AutoTieringInfreq
}

// maxBucketNameLen is OCI's bucket name limit.
const maxBucketNameLen = 256

// validateBucketName enforces OCI's bucket name rule: letters, digits,
// hyphens, underscores and periods, up to 256 characters.
func validateBucketName(name string) error {
	if name == "" {
		return cerrors.New(cerrors.InvalidArgument, "bucket name cannot be empty")
	}

	if len(name) > maxBucketNameLen {
		return cerrors.Newf(cerrors.InvalidArgument, "bucket name exceeds %d characters", maxBucketNameLen)
	}

	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return cerrors.Newf(cerrors.InvalidArgument,
				"bucket name %q may hold only letters, digits, '-', '_' and '.'", name)
		}
	}

	return nil
}

// renameBucketLocked moves a bucket and everything under it to a new name. Its
// PARs follow it. Callers hold mu for writing.
func (m *Mock) renameBucketLocked(bkt *bucketData, newName string) {
	for _, id := range bkt.pars.Keys() {
		bkt.pars.Update(id, func(par *parData) *parData {
			par.Bucket = newName

			return par
		})
	}

	moved := bkt.Clone()
	moved.Name = newName

	m.buckets.Delete(bkt.Name)
	m.buckets.Set(newName, moved)
}

// bucketMovesLocked lists the byte moves that put a bucket's objects under
// newName and the objects in seeded (name to version id) under that version.
// Callers hold mu.
func (m *Mock) bucketMovesLocked(bkt *bucketData, newName string, seeded map[string]string) []engineMove {
	var moves []engineMove

	for _, ref := range engineRefsLocked(bkt) {
		version := ref.Version
		if next, ok := seeded[ref.Key]; ok {
			version = next
		}

		mv := engineMove{from: m.engineRef(bkt.Name, ref.Key, ref.Version), to: m.engineRef(newName, ref.Key, version)}
		if mv.from != mv.to {
			moves = append(moves, mv)
		}
	}

	return moves
}

// engineRefsLocked lists every engine reference a bucket's current objects and
// stored versions occupy, each once. Callers hold mu.
func engineRefsLocked(bkt *bucketData) []config.StorageRef {
	seen := make(map[config.StorageRef]bool)

	var refs []config.StorageRef

	add := func(key, version string) {
		ref := config.StorageRef{Key: key, Version: version}
		if !seen[ref] {
			seen[ref] = true

			refs = append(refs, ref)
		}
	}

	for _, name := range bkt.objects.Keys() {
		if obj, ok := bkt.objects.Get(name); ok {
			add(name, obj.VersionID)
		}
	}

	for name, chain := range bkt.versions.All() {
		for _, v := range chain {
			if !v.deleteMarker {
				add(name, v.versionID)
			}
		}
	}

	return refs
}

// CreateBucketWith creates a bucket with OCI's bucket settings, recording the
// compartment it lands in.
//
//nolint:gocritic // BucketSpec is a request shape, passed by value like the driver's own config structs.
func (m *Mock) CreateBucketWith(ctx context.Context, spec BucketSpec) (*Bucket, error) {
	if err := validateBucketName(spec.Name); err != nil {
		return nil, err
	}

	if err := validateSpec(spec); err != nil {
		return nil, err
	}

	release := m.bucketOps.HoldKeys(ctx, spec.Name)
	defer release()

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.buckets.Has(spec.Name) {
		return nil, serviceErrorf(CodeBucketAlreadyExists, cerrors.AlreadyExists, "bucket %q already exists", spec.Name)
	}

	bkt := &bucketData{
		ID:                  idgen.OCID(typeBucket, m.opts.Realm, m.opts.OCIRegion()),
		Name:                spec.Name,
		Namespace:           m.namespace,
		CompartmentID:       orDefault(spec.CompartmentID, m.opts.CompartmentID),
		CreatedBy:           m.opts.TenancyOCID,
		TimeCreated:         m.now(),
		ETag:                newETag(),
		PublicAccessType:    orDefault(spec.PublicAccessType, AccessNone),
		StorageTier:         orDefault(spec.StorageTier, TierStandard),
		Versioning:          orDefault(spec.Versioning, VersioningDisabled),
		KMSKeyID:            spec.KMSKeyID,
		AutoTiering:         orDefault(spec.AutoTiering, AutoTieringDisabled),
		ObjectEventsEnabled: spec.ObjectEventsEnabled,
		Metadata:            spec.Metadata,
		FreeformTags:        spec.FreeformTags,
		DefinedTags:         spec.DefinedTags,
		objects:             memstore.New[*objectData](),
		multiparts:          memstore.New[*multipartUpload](),
		pars:                memstore.New[*parData](),
		retention:           memstore.New[*retentionRuleData](),
		versions:            memstore.New[[]*objectVersion](),
	}

	// The clone keeps nothing of the caller's maps.
	m.buckets.Set(bkt.Name, bkt.Clone())

	return projectBucket(bkt), nil
}

//nolint:gocritic // mirrors CreateBucketWith's by-value spec.
func validateSpec(spec BucketSpec) error {
	if spec.PublicAccessType != "" && !validPublicAccess(spec.PublicAccessType) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported publicAccessType %q", spec.PublicAccessType)
	}

	if spec.StorageTier != "" && !validStorageTier(spec.StorageTier) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported storageTier %q", spec.StorageTier)
	}

	if spec.Versioning != "" && !validVersioning(spec.Versioning) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported versioning %q", spec.Versioning)
	}

	if spec.AutoTiering != "" && !validAutoTiering(spec.AutoTiering) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported autoTiering %q", spec.AutoTiering)
	}

	return nil
}

// BucketDetails returns one bucket as OCI reports it.
func (m *Mock) BucketDetails(_ context.Context, name string) (*Bucket, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(name)
	if err != nil {
		return nil, err
	}

	return projectBucket(bkt), nil
}

// UpdateBucket applies a partial update, replacing only the fields set.
//
//nolint:gocritic // BucketUpdate is a request shape, passed by value like BucketSpec.
func (m *Mock) UpdateBucket(ctx context.Context, name string, upd BucketUpdate) (*Bucket, error) {
	if err := validateUpdate(upd); err != nil {
		return nil, err
	}

	keys := []string{name}
	if renamed(name, &upd) {
		keys = append(keys, *upd.Name)
	}

	release := m.bucketOps.HoldKeys(ctx, keys...)
	defer release()

	upd = upd.Clone() // the bucket keeps the maps

	return m.changeBucket(ctx, name, &upd, func(bkt *bucketData) error { return m.checkUpdateLocked(bkt, &upd) })
}

// changeBucket applies an update to a bucket: it checks it, moves the object
// bytes a rename or a new versioning state re-addresses, and then changes the
// bucket in one step. The caller holds the keys of the old and the new name.
func (m *Mock) changeBucket(
	ctx context.Context, name string, upd *BucketUpdate, check func(*bucketData) error,
) (*Bucket, error) {
	seeded, moves, err := m.planBucketChange(name, upd, check)
	if err != nil {
		return nil, err
	}

	if err := m.moveBytes(ctx, moves); err != nil {
		return nil, err
	}

	out, err := m.commitBucketChange(name, upd, seeded)
	if err != nil {
		return nil, err
	}

	for i := range moves {
		m.purge(ctx, moves[i].from)
	}

	return out, nil
}

// planBucketChange checks an update and returns the version ids it gives to
// objects without history and the byte moves it needs.
func (m *Mock) planBucketChange(
	name string, upd *BucketUpdate, check func(*bucketData) error,
) (seeded map[string]string, moves []engineMove, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(name)
	if err != nil {
		return nil, nil, err
	}

	if err := check(bkt); err != nil {
		return nil, nil, err
	}

	if upd.Versioning != nil && *upd.Versioning == VersioningEnabled {
		seeded = seedVersionsLocked(bkt)
	}

	newName := name
	if upd.Name != nil {
		newName = *upd.Name
	}

	return seeded, m.bucketMovesLocked(bkt, newName, seeded), nil
}

func (m *Mock) commitBucketChange(name string, upd *BucketUpdate, seeded map[string]string) (*Bucket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if renamed(name, upd) {
		bkt, err := m.bucketLocked(name)
		if err != nil {
			return nil, err
		}

		m.renameBucketLocked(bkt, *upd.Name)
		name = *upd.Name
	}

	var out *Bucket

	err := m.changeBucketRecord(name, func(bkt *bucketData) error {
		if upd.Versioning != nil {
			bkt.Versioning = *upd.Versioning
			startHistoryLocked(bkt, seeded)
		}

		applyUpdate(bkt, upd)
		bkt.ETag = newETag()
		out = projectBucket(bkt)

		return nil
	})

	return out, err
}

// checkUpdateLocked applies the update's if-match and refuses a rename onto an
// existing bucket. Callers hold mu.
func (m *Mock) checkUpdateLocked(bkt *bucketData, upd *BucketUpdate) error {
	if err := checkETag(bkt.ETag, upd.IfMatch, ""); err != nil {
		return err
	}

	if renamed(bkt.Name, upd) && m.buckets.Has(*upd.Name) {
		return serviceErrorf(CodeBucketAlreadyExists, cerrors.AlreadyExists, "bucket %q already exists", *upd.Name)
	}

	return nil
}

func renamed(name string, upd *BucketUpdate) bool { return upd.Name != nil && *upd.Name != name }

//nolint:gocritic // BucketUpdate is a request shape, passed by value like BucketSpec.
func validateUpdate(upd BucketUpdate) error {
	if upd.Name != nil {
		if err := validateBucketName(*upd.Name); err != nil {
			return err
		}
	}

	if upd.Versioning != nil && *upd.Versioning == VersioningDisabled {
		return cerrors.New(cerrors.InvalidArgument,
			"versioning cannot be set back to Disabled once enabled; use Suspended")
	}

	return validateUpdateValues(&upd)
}

// validateUpdateValues rejects an enumerated setting OCI would not accept.
func validateUpdateValues(upd *BucketUpdate) error {
	if upd.PublicAccessType != nil && !validPublicAccess(*upd.PublicAccessType) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported publicAccessType %q", *upd.PublicAccessType)
	}

	if upd.Versioning != nil && !validVersioning(*upd.Versioning) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported versioning %q", *upd.Versioning)
	}

	if upd.AutoTiering != nil && !validAutoTiering(*upd.AutoTiering) {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported autoTiering %q", *upd.AutoTiering)
	}

	return nil
}

func applyUpdate(bkt *bucketData, upd *BucketUpdate) {
	if upd.CompartmentID != nil {
		bkt.CompartmentID = *upd.CompartmentID
	}

	if upd.PublicAccessType != nil {
		bkt.PublicAccessType = *upd.PublicAccessType
	}

	if upd.KMSKeyID != nil {
		bkt.KMSKeyID = *upd.KMSKeyID
	}

	if upd.AutoTiering != nil {
		bkt.AutoTiering = *upd.AutoTiering
	}

	if upd.ObjectEventsEnabled != nil {
		bkt.ObjectEventsEnabled = *upd.ObjectEventsEnabled
	}

	if upd.Metadata != nil {
		bkt.Metadata = upd.Metadata
	}

	if upd.FreeformTags != nil {
		bkt.FreeformTags = upd.FreeformTags
	}

	if upd.DefinedTags != nil {
		bkt.DefinedTags = upd.DefinedTags
	}
}

// ListBucketsIn returns the buckets in a compartment, ordered by name.
func (m *Mock) ListBucketsIn(_ context.Context, compartmentID string) ([]Bucket, error) {
	if compartmentID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "compartmentId is required")
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	names := m.buckets.Keys()
	sort.Strings(names)

	out := make([]Bucket, 0, len(names))

	for _, n := range names {
		bkt, ok := m.buckets.Get(n)
		if !ok || bkt.CompartmentID != compartmentID {
			continue
		}

		out = append(out, *projectBucket(bkt))
	}

	return out, nil
}

// projectBucket copies a bucket out from under mu, summing the objects it
// holds for the approximate counts OCI reports on request.
func projectBucket(bkt *bucketData) *Bucket {
	bkt = bkt.Clone()

	var count, size int64

	for _, name := range bkt.objects.Keys() {
		if obj, ok := bkt.objects.Get(name); ok {
			count++
			size += obj.Size
		}
	}

	return &Bucket{
		ID:                  bkt.ID,
		Name:                bkt.Name,
		Namespace:           bkt.Namespace,
		CompartmentID:       bkt.CompartmentID,
		CreatedBy:           bkt.CreatedBy,
		TimeCreated:         bkt.TimeCreated,
		ETag:                bkt.ETag,
		PublicAccessType:    bkt.PublicAccessType,
		StorageTier:         bkt.StorageTier,
		Versioning:          bkt.Versioning,
		KMSKeyID:            bkt.KMSKeyID,
		AutoTiering:         bkt.AutoTiering,
		ObjectEventsEnabled: bkt.ObjectEventsEnabled,
		Metadata:            bkt.Metadata,
		FreeformTags:        bkt.FreeformTags,
		DefinedTags:         bkt.DefinedTags,
		ApproximateCount:    count,
		ApproximateSize:     size,
	}
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}

	return v
}

// PutBucketTagging sets a bucket's freeform tags.
func (m *Mock) PutBucketTagging(_ context.Context, bucket string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.changeBucketRecord(bucket, func(bkt *bucketData) error {
		bkt.FreeformTags = maps.Clone(tags)

		return nil
	})
}

// GetBucketTagging returns a bucket's freeform tags.
func (m *Mock) GetBucketTagging(_ context.Context, bucket string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	if bkt.FreeformTags == nil {
		return map[string]string{}, nil
	}

	return maps.Clone(bkt.FreeformTags), nil
}

// DeleteBucketTagging clears a bucket's freeform tags.
func (m *Mock) DeleteBucketTagging(_ context.Context, bucket string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.changeBucketRecord(bucket, func(bkt *bucketData) error {
		bkt.FreeformTags = nil

		return nil
	})
}

// PutEncryptionConfig points a bucket at a KMS key. OCI encrypts every bucket
// with an Oracle-managed key by default, so the only thing configurable is
// which customer key replaces it — encryption itself cannot be turned off.
func (m *Mock) PutEncryptionConfig(_ context.Context, bucket string, cfg driver.EncryptionConfig) error {
	if !cfg.Enabled {
		return cerrors.New(cerrors.InvalidArgument,
			"OCI Object Storage encryption cannot be disabled; every bucket is encrypted at rest")
	}

	if cfg.Algorithm != "" && cfg.Algorithm != algorithmAES256 && cfg.Algorithm != algorithmKMS {
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported encryption algorithm %q", cfg.Algorithm)
	}

	if cfg.Algorithm == algorithmKMS && cfg.KeyID == "" {
		return cerrors.New(cerrors.InvalidArgument, "kmsKeyId is required for customer-managed encryption")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.changeBucketRecord(bucket, func(bkt *bucketData) error {
		bkt.KMSKeyID = cfg.KeyID
		bkt.ETag = newETag()

		return nil
	})
}

// GetEncryptionConfig reports the bucket's encryption. It is always enabled;
// the algorithm reflects whether a customer KMS key is assigned.
func (m *Mock) GetEncryptionConfig(_ context.Context, bucket string) (*driver.EncryptionConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	cfg := driver.EncryptionConfig{Enabled: true, Algorithm: algorithmAES256}
	if bkt.KMSKeyID != "" {
		cfg.Algorithm, cfg.KeyID = algorithmKMS, bkt.KMSKeyID
	}

	return &cfg, nil
}

// StoredBytes returns the bytes of the objects in bucket per storage tier. A
// versioned bucket pays for every version it keeps.
func (m *Mock) StoredBytes(_ context.Context, bucket string) (map[string]int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, bucketNotFound(m.namespace, bucket)
	}

	out := map[string]int64{}

	for _, chain := range bkt.versions.All() {
		for _, v := range chain {
			if !v.deleteMarker {
				out[orDefault(v.storageTier, TierStandard)] += v.size
			}
		}
	}

	for name, obj := range bkt.objects.All() {
		// The history of a name holds its current object too.
		if chain, _ := bkt.versions.Get(name); len(chain) == 0 {
			out[orDefault(obj.StorageTier, TierStandard)] += obj.Size
		}
	}

	return out, nil
}
