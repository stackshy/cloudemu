package s3

import (
	"context"
	"maps"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const dimBucketName = "BucketName"

// ListObjects returns one page of the bucket's keys and rolled-up common
// prefixes, in lexicographic order. The listing starts strictly after
// opts.StartAfter (the v1 marker and the v2 start-after), or after the position
// held by opts.PageToken, which takes precedence.
//
//nolint:gocritic // opts is passed by value to satisfy driver.Bucket.
func (m *Mock) ListObjects(_ context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	after := opts.StartAfter

	if opts.PageToken != "" {
		key, err := pagination.DecodeKey(opts.PageToken)
		if err != nil {
			return nil, cerrors.New(cerrors.InvalidArgument, "The continuation token provided is incorrect")
		}

		after = key
	}

	dims := map[string]string{dimBucketName: bucket}
	m.emitMetric("AllRequests", 1, "Count", dims)
	m.emitMetric("ListRequests", 1, "Count", dims)

	return listPage(bkt.objects, &opts, after, m.opts.Clock.Now()), nil
}

// pageLimit is the most items one page may hold. S3 never returns more than
// 1000, whatever max-keys asks for.
func pageLimit(opts *driver.ListOptions) int {
	if opts.MaxKeys > s3DefaultMaxKeys || (opts.MaxKeys <= 0 && !opts.MaxKeysSet) {
		return s3DefaultMaxKeys
	}

	return max(opts.MaxKeys, 0)
}

// listPage fills one page of the bucket's objects. Keys and common prefixes
// count jointly toward the limit, and a common prefix is listed only when it
// sorts after the resume position. A limit of zero is an empty, complete page.
// The continuation token holds the last item returned, so a listing stays
// correct when keys are deleted or added between pages.
func listPage(objects pagination.Ranger[*s3Object], opts *driver.ListOptions, after string, now time.Time) *driver.ListResult {
	page := pagination.PageNames(objects,
		pagination.Names{Prefix: opts.Prefix, Delimiter: opts.Delimiter, After: after}, pageLimit(opts))

	res := &driver.ListResult{
		Objects:        make([]driver.ObjectInfo, 0, len(page.Items)),
		CommonPrefixes: append([]string{}, page.Prefixes...),
	}

	for _, obj := range page.Items {
		res.Objects = append(res.Objects, listedObject(obj, now))
	}

	if page.Next != "" {
		res.IsTruncated = true
		res.NextPageToken = pagination.EncodeKey(page.Last)
	}

	return res
}

func listedObject(obj *s3Object, now time.Time) driver.ObjectInfo {
	info := driver.ObjectInfo{
		Key: obj.Key, Size: obj.Size, ContentType: obj.ContentType,
		ETag: obj.ETag, LastModified: obj.LastModified, Metadata: maps.Clone(obj.Metadata),
	}
	applyObjectSystemProps(&info, obj, now)

	return info
}

// ListObjectVersions returns one page of the version history: keys ascending,
// newest version first within a key, resuming after opts.KeyMarker and
// opts.VersionIDMarker. Versions, delete markers and common prefixes count
// jointly toward MaxKeys.
//
//nolint:gocritic // opts is passed by value to satisfy driver.VersionedBucket.
func (m *Mock) ListObjectVersions(_ context.Context, bucket string, opts driver.ListOptions) (*driver.VersionListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	if opts.VersionIDMarker != "" && opts.KeyMarker == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "A version-id marker cannot be specified without a key marker.")
	}

	vs := bkt.vers.Load()

	if !vs.issuedVersionID(opts.KeyMarker, opts.VersionIDMarker) {
		return nil, cerrors.New(cerrors.InvalidArgument, "Invalid version id specified")
	}

	page := versionPage{opts: &opts, limit: pageLimit(&opts), result: &driver.VersionListResult{}}
	if page.limit == 0 {
		return page.result, nil
	}

	// A key put while versioning was off has no history, only its current
	// object: the null version.
	keys := pagination.MergedKeys[struct{}, *s3Object]{A: vs.keys, B: bkt.objects}

	pagination.WalkNames(keys, page.names(), func(n pagination.Name[struct{}]) bool {
		if n.CommonPrefix != "" {
			page.addPrefix(n.CommonPrefix)
		} else {
			page.addKey(bkt, vs, n.Key)
		}

		return !page.result.IsTruncated
	})

	return page.result, nil
}

// versionPage accumulates one ListObjectVersions page.
type versionPage struct {
	opts    *driver.ListOptions
	limit   int
	count   int
	lastKey string
	lastID  string
	result  *driver.VersionListResult
}

// names starts the page after the key marker, or at it when the marker names
// one of its versions.
func (p *versionPage) names() pagination.Names {
	sel := pagination.Names{Prefix: p.opts.Prefix, Delimiter: p.opts.Delimiter}
	if p.opts.VersionIDMarker == "" {
		sel.After = p.opts.KeyMarker
	} else {
		sel.From = p.opts.KeyMarker
	}

	return sel
}

func (p *versionPage) addKey(bkt *bucketMeta, vs versionState, key string) {
	var versions []driver.ObjectVersion

	if key == p.opts.KeyMarker {
		versions = versionsAfter(bkt, vs, key, p.opts.VersionIDMarker)
	} else {
		versions = keyVersions(bkt, vs, key)
	}

	for i := range versions {
		if !p.take(key, versions[i].VersionID) {
			return
		}

		p.result.Versions = append(p.result.Versions, versions[i])
	}
}

func (p *versionPage) addPrefix(prefix string) {
	if prefix > p.opts.KeyMarker && p.take(prefix, "") {
		p.result.CommonPrefixes = append(p.result.CommonPrefixes, prefix)
	}
}

// take reserves room for one more item, marking the page truncated when full.
func (p *versionPage) take(key, versionID string) bool {
	if p.count == p.limit {
		p.result.IsTruncated = true
		p.result.NextKeyMarker = p.lastKey
		p.result.NextVersionIDMarker = p.lastID

		return false
	}

	p.count++
	p.lastKey, p.lastID = key, versionID

	return true
}

// keyVersions lists a key's versions newest first. A key with no history is
// its current object, reported as the "null" version.
func keyVersions(bkt *bucketMeta, vs versionState, key string) []driver.ObjectVersion {
	chain := vs.versions[key]
	if len(chain) == 0 {
		obj, ok := bkt.objects.Get(key)
		if !ok {
			return nil
		}

		return []driver.ObjectVersion{{
			Key: key, VersionID: nullVersionID, IsLatest: true,
			Size: obj.Size, ETag: obj.ETag,
			ContentType: obj.ContentType, LastModified: obj.LastModified,
			StorageClass: obj.SystemProps.StorageClass,
		}}
	}

	versions := make([]driver.ObjectVersion, 0, len(chain))

	for i := len(chain) - 1; i >= 0; i-- {
		v := chain[i]
		versions = append(versions, driver.ObjectVersion{
			Key: key, VersionID: v.versionID, IsLatest: i == len(chain)-1,
			DeleteMarker: v.deleteMarker, Size: v.size, ETag: v.etag,
			ContentType: v.contentType, LastModified: v.lastModified,
			StorageClass: v.systemProps.StorageClass,
		})
	}

	return versions
}

// issuedVersionID reports whether versionID is one S3 would accept as key's
// version-id-marker: none, "null", a retained version or a deleted one.
func (vs versionState) issuedVersionID(key, versionID string) bool {
	if versionID == "" || versionID == nullVersionID || findVersion(vs, key, versionID) != nil {
		return true
	}

	_, removed := vs.removed[key][versionID]

	return removed
}

// versionsAfter lists the versions of key that are older than the marker, newest
// first. The marker version may have been deleted since the previous page
// (emptying a bucket does exactly that), so its remembered place in the chain is
// used. A "null" marker the key never had lists every version.
func versionsAfter(bkt *bucketMeta, vs versionState, key, marker string) []driver.ObjectVersion {
	versions := keyVersions(bkt, vs, key)

	for i := range versions {
		if versions[i].VersionID == marker {
			return versions[i+1:]
		}
	}

	seq, removed := vs.removed[key][marker]
	if !removed {
		return versions
	}

	older := 0

	for _, v := range vs.versions[key] {
		if v.seq < seq {
			older++
		}
	}

	return versions[len(versions)-older:]
}

// StoredBytes returns the bytes of the objects in bucket per storage class. A
// versioned bucket pays for every version it keeps.
func (m *Mock) StoredBytes(_ context.Context, bucket string) (map[string]int64, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	out := map[string]int64{}
	versions := bkt.vers.Load().versions

	for _, chain := range versions {
		for _, v := range chain {
			if !v.deleteMarker {
				out[storageClassOrStandard(v.systemProps.StorageClass)] += v.size
			}
		}
	}

	for key, obj := range bkt.objects.All() {
		// The history of a key holds its current object too.
		if len(versions[key]) == 0 {
			out[storageClassOrStandard(obj.SystemProps.StorageClass)] += obj.Size
		}
	}

	return out, nil
}
